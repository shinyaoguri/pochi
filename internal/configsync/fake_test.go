package configsync

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// testToken は明らかなダミー。API のホストにだけ届くことを確かめるのに使う。
const testToken = "dummy-installation-token"

// validYAML は検査を通る最小の pochi.yaml。
const validYAML = "version: 1\nid: mac-mini-1\ngithub:\n  app_id: 123456\nrunners: []\n"

// sha は 1 文字を 40 桁に伸ばした、コミットの SHA の代わり。
func sha(c string) string { return strings.Repeat(c, 40) }

// entry は tarball に入れる 1 項目。name は GitHub が付ける先頭の 1 階層を含めて書く。
type entry struct {
	name     string
	body     string
	typeflag byte // 0 なら通常のファイル (名前が / で終われば、ディレクトリ)
	linkname string
}

// repoFiles は、設定リポジトリの中身 (相対パス → 内容) を GitHub の tarball と同じ形の項目の列にする。
func repoFiles(files map[string]string) []entry {
	entries := []entry{
		{name: "pax_global_header", typeflag: tar.TypeXGlobalHeader},
		{name: "o-r-abc1234/"},
	}
	for name, body := range files {
		entries = append(entries, entry{name: "o-r-abc1234/" + name, body: body})
	}
	return entries
}

// tarball は項目の列から tar.gz を作る。
func tarball(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: e.typeflag, Linkname: e.linkname}
		switch {
		case e.typeflag == tar.TypeXGlobalHeader:
			// git archive が先頭に置く項目。名前は読む側が pax_global_header として見る
			hdr = &tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": sha("a")}}
		case e.typeflag == 0 && strings.HasSuffix(e.name, "/"):
			hdr.Typeflag, hdr.Mode = tar.TypeDir, 0o755
		case e.typeflag == 0:
			hdr.Typeflag, hdr.Size = tar.TypeReg, int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader(%q): %v", e.name, err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("Write(%q): %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeGitHub は GitHub の代わり。API のホスト (api) と、tarball の本体を返す別のホスト (download) を持つ。
type fakeGitHub struct {
	api, download *httptest.Server

	mu       sync.Mutex
	head     string            // ブランチの先頭のコミット
	tarballs map[string][]byte // コミット → tar.gz
	// headReply と tarballReply は、nil でなければ通常の応答の代わりに呼ばれる
	headReply    http.HandlerFunc
	tarballReply http.HandlerFunc

	headCalls     int
	notModified   int
	tarballCalls  int
	downloadCalls int
	downloadAuth  []string // download へ届いた Authorization
	ifNoneMatch   []string // head へ届いた If-None-Match
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{tarballs: make(map[string][]byte)}

	g.download = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.downloadCalls++
		g.downloadAuth = append(g.downloadAuth, r.Header.Get("Authorization"))
		data, ok := g.tarballs[strings.TrimPrefix(r.URL.Path, "/dl/")]
		g.mu.Unlock()
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", http.StatusFound)
			return
		}
		if !ok || r.URL.Query().Get("token") != "temporary" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-gzip")
		_, _ = w.Write(data)
	}))
	t.Cleanup(g.download.Close)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/commits/heads/main", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.headCalls++
		g.ifNoneMatch = append(g.ifNoneMatch, r.Header.Get("If-None-Match"))
		head, reply := g.head, g.headReply
		g.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		if reply != nil {
			reply(w, r)
			return
		}
		if r.Header.Get("Accept") != "application/vnd.github.sha" {
			http.Error(w, `{"message":"unexpected Accept"}`, http.StatusBadRequest)
			return
		}
		etag := `"` + head + `"`
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			g.mu.Lock()
			g.notModified++
			g.mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(head))
	})
	mux.HandleFunc("GET /repos/o/r/tarball/{sha}", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.tarballCalls++
		reply := g.tarballReply
		g.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		if reply != nil {
			reply(w, r)
			return
		}
		http.Redirect(w, r, g.download.URL+"/dl/"+r.PathValue("sha")+"?token=temporary", http.StatusFound)
	})
	g.api = httptest.NewServer(mux)
	t.Cleanup(g.api.Close)
	return g
}

// push は、files を中身とするコミット commit を先頭にする。
func (g *fakeGitHub) push(t *testing.T, commit string, files map[string]string) {
	t.Helper()
	g.pushEntries(t, commit, repoFiles(files))
}

func (g *fakeGitHub) pushEntries(t *testing.T, commit string, entries []entry) {
	t.Helper()
	data := tarball(t, entries)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.head = commit
	g.tarballs[commit] = data
}

func (g *fakeGitHub) setHeadReply(h http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.headReply = h
}

func (g *fakeGitHub) setTarballReply(h http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tarballReply = h
}

// counts は、これまでに受けたリクエストの数を返す。
func (g *fakeGitHub) counts() (head, notModified, tarball int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.headCalls, g.notModified, g.tarballCalls
}

// fakeClock は手で進める時計。
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newSyncer は fakeGitHub を相手にする Syncer を作る。edit があれば、既定の Options を書き換えられる。
func newSyncer(t *testing.T, g *fakeGitHub, dir string, edit func(*Options)) *Syncer {
	t.Helper()
	opts := Options{
		Owner:   "o",
		Repo:    "r",
		Tokens:  ghauth.StaticToken(testToken),
		Dir:     dir,
		BaseURL: g.api.URL,
	}
	if edit != nil {
		edit(&opts)
	}
	s, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

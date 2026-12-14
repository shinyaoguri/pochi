package dist

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tarEntry は、テストの配布物に入れる 1 つ。
type tarEntry struct {
	name string
	typ  byte
	body string
}

func makeArchive(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o755, Size: int64(len(e.body))}
		if typ != tar.TypeReg {
			hdr.Size = 0
			hdr.Linkname = "elsewhere"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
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

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// fakeGitHub は、Releases API と asset の配信を兼ねる偽の GitHub。
type fakeGitHub struct {
	*httptest.Server
	// tags は、出すリリースの版 (先頭が最新)。
	tags []string
	// archive・sums は、配る中身。sums が空なら archive から作る。
	archive []byte
	sums    string
	// status は、API が返す状態 (0 なら 200)。assetStatus は asset の配信の状態。
	status      int
	assetStatus int
	// sizeOverride が 0 でなければ、リリースの情報に載せる配布物の大きさ。
	sizeOverride int64
	// omitSums は、リリースに SHA256SUMS を載せない。omitSig は、署名を載せない。
	omitSums bool
	omitSig  bool
	// key は、SHA256SUMS に署名する鍵。sig が空でなければ、署名の代わりにそれを配る。
	key ed25519.PrivateKey
	sig string
	// app は、配る表示アプリの配布物。appSizeOverride が 0 でなければ、リリースの情報に載せる大きさ。omitApp は、リリースに載せない。
	app             []byte
	appSizeOverride int64
	omitApp         bool
}

func newFakeGitHub(t *testing.T, tags ...string) *fakeGitHub {
	f := &fakeGitHub{tags: tags, archive: makeArchive(t, tarEntry{name: "pochi", body: "binary"}), key: newKey(t), app: makeAppZip(t, validApp()...)}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGitHub) release(tag string) map[string]any {
	size := int64(len(f.archive))
	if f.sizeOverride != 0 {
		size = f.sizeOverride
	}
	assets := []map[string]any{
		{"name": ArchiveName, "size": size, "browser_download_url": f.URL + "/dl/" + tag + "/" + ArchiveName},
	}
	if !f.omitApp {
		appSize := int64(len(f.app))
		if f.appSizeOverride != 0 {
			appSize = f.appSizeOverride
		}
		assets = append(assets, map[string]any{"name": AppArchiveName, "size": appSize, "browser_download_url": f.URL + "/dl/" + tag + "/" + AppArchiveName})
	}
	if !f.omitSums {
		assets = append(assets, map[string]any{"name": SumsName, "size": 100, "browser_download_url": f.URL + "/dl/" + tag + "/" + SumsName})
	}
	if !f.omitSig {
		assets = append(assets, map[string]any{"name": SigName, "size": 300, "browser_download_url": f.URL + "/dl/" + tag + "/" + SigName})
	}
	return map[string]any{"tag_name": tag, "assets": assets}
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	prefix := "/repos/" + Repo + "/releases/"
	switch {
	case strings.HasPrefix(r.URL.Path, prefix):
		if f.status != 0 {
			w.WriteHeader(f.status)
			fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, prefix)
		tag := ""
		if rest == "latest" && len(f.tags) > 0 {
			tag = f.tags[0]
		}
		for _, t := range f.tags {
			if rest == "tags/"+t {
				tag = t
			}
		}
		if tag == "" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
			return
		}
		json.NewEncoder(w).Encode(f.release(tag))
	case strings.HasPrefix(r.URL.Path, "/dl/"):
		if f.assetStatus != 0 {
			w.WriteHeader(f.assetStatus)
			return
		}
		switch filepath.Base(r.URL.Path) {
		case ArchiveName:
			w.Write(f.archive)
		case AppArchiveName:
			w.Write(f.app)
		case SumsName:
			fmt.Fprint(w, f.sumsBody())
		case SigName:
			if f.sig != "" {
				fmt.Fprint(w, f.sig)
				return
			}
			w.Write(signSSH(f.key, SignatureNamespace, []byte(f.sumsBody())))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// sumsBody は、配る SHA256SUMS の中身。
func (f *fakeGitHub) sumsBody() string {
	if f.sums != "" {
		return f.sums
	}
	return sha(f.archive) + "  " + ArchiveName + "\n" + sha(f.app) + "  " + AppArchiveName + "\n"
}

// client は、偽の GitHub を指し、その署名の鍵を信頼する Client。
func (f *fakeGitHub) client() *Client {
	return &Client{APIBaseURL: f.URL, HTTP: f.Client(), Keys: []ed25519.PublicKey{f.key.Public().(ed25519.PublicKey)}}
}

func TestLatestAndTag(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0", "v0.2.1")
	rel, err := f.client().Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "0.3.0" || !strings.HasSuffix(rel.ArchiveURL, "/v0.3.0/"+ArchiveName) || !strings.HasSuffix(rel.SumsURL, "/v0.3.0/"+SumsName) ||
		!strings.HasSuffix(rel.SigURL, "/v0.3.0/"+SigName) {
		t.Errorf("最新 = %+v", rel)
	}
	rel, err = f.client().Tag(context.Background(), "0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "0.2.1" {
		t.Errorf("版 = %q", rel.Version)
	}
}

func TestReleaseErrors(t *testing.T) {
	tests := []struct {
		name string
		prep func(f *fakeGitHub)
		tag  string
		want error
	}{
		{"無い版", nil, "9.9.9", ErrNotFound},
		{"回数制限 (403)", func(f *fakeGitHub) { f.status = http.StatusForbidden }, "", ErrUnavailable},
		{"回数制限 (429)", func(f *fakeGitHub) { f.status = http.StatusTooManyRequests }, "", ErrUnavailable},
		{"GitHub の障害 (502)", func(f *fakeGitHub) { f.status = http.StatusBadGateway }, "", ErrUnavailable},
		{"SHA256SUMS が無いリリース", func(f *fakeGitHub) { f.omitSums = true }, "", ErrNotFound},
		// 署名だけが無いリリースは、待っても直らないので「無い」ではなく「確かめられない」
		{"署名が無いリリース", func(f *fakeGitHub) { f.omitSig = true }, "", ErrBroken},
		{"大きすぎる配布物", func(f *fakeGitHub) { f.sizeOverride = maxArchiveSize + 1 }, "", ErrBroken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGitHub(t, "v0.3.0")
			if tt.prep != nil {
				tt.prep(f)
			}
			var rel Release
			var err error
			if tt.tag == "" {
				rel, err = f.client().Latest(context.Background())
			} else {
				rel, err = f.client().Tag(context.Background(), tt.tag)
			}
			if err == nil {
				err = rel.Check()
			}
			if !errors.Is(err, tt.want) {
				t.Errorf("誤り = %v (期待は %v)", err, tt.want)
			}
		})
	}
}

// GitHub に届かないときは ErrUnavailable。
func TestReleaseUnreachable(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	c := f.client()
	f.Close()
	if _, err := c.Latest(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("誤り = %v", err)
	}
}

func TestFetch(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	f.archive = makeArchive(t, tarEntry{name: "./README", body: "x"}, tarEntry{name: "./pochi", body: "the-binary"})
	rel, err := f.client().Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin, err := f.client().Fetch(context.Background(), rel, dir)
	if err != nil {
		t.Fatal(err)
	}
	if bin != filepath.Join(dir, "pochi") {
		t.Errorf("場所 = %q", bin)
	}
	got, err := os.ReadFile(bin)
	if err != nil || string(got) != "the-binary" {
		t.Errorf("中身 = %q (%v)", got, err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("実行できない: %v %v", info.Mode(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "README")); err == nil {
		t.Error("pochi 以外も取り出した")
	}
}

func TestFetchErrors(t *testing.T) {
	tests := []struct {
		name string
		prep func(t *testing.T, f *fakeGitHub)
		want error
	}{
		{"チェックサム不一致", func(_ *testing.T, f *fakeGitHub) {
			f.sums = strings.Repeat("a", 64) + "  " + ArchiveName + "\n"
		}, ErrBroken},
		{"SHA256SUMS に行が無い", func(_ *testing.T, f *fakeGitHub) {
			f.sums = strings.Repeat("a", 64) + "  other.tar.gz\n"
		}, ErrBroken},
		{"SHA256SUMS の行が 2 つで食い違う", func(_ *testing.T, f *fakeGitHub) {
			f.sums = sha(f.archive) + "  " + ArchiveName + "\n" + strings.Repeat("a", 64) + " *" + ArchiveName + "\n"
		}, ErrBroken},
		{"大きさがリリースの情報と違う", func(_ *testing.T, f *fakeGitHub) {
			f.sizeOverride = int64(len(f.archive)) + 1
		}, ErrBroken},
		{"pochi が入っていない", func(t *testing.T, f *fakeGitHub) {
			f.archive = makeArchive(t, tarEntry{name: "other", body: "x"})
		}, ErrBroken},
		{"pochi がリンク", func(t *testing.T, f *fakeGitHub) {
			f.archive = makeArchive(t, tarEntry{name: "pochi", typ: tar.TypeSymlink})
		}, ErrBroken},
		{"pochi が 2 つ", func(t *testing.T, f *fakeGitHub) {
			f.archive = makeArchive(t, tarEntry{name: "pochi", body: "a"}, tarEntry{name: "./pochi", body: "b"})
		}, ErrBroken},
		{"gzip でない", func(_ *testing.T, f *fakeGitHub) { f.archive = []byte("not gzip") }, ErrBroken},
		{"配信の障害", func(_ *testing.T, f *fakeGitHub) { f.assetStatus = http.StatusServiceUnavailable }, ErrUnavailable},
		// 署名: リリースの差し替え (鍵を持たない人が SHA256SUMS ごと作り直した) を置かない
		{"知らない鍵の署名", func(t *testing.T, f *fakeGitHub) {
			f.sig = string(signSSH(newKey(t), SignatureNamespace, []byte(f.sumsBody())))
		}, ErrBroken},
		{"別の名前空間の署名", func(_ *testing.T, f *fakeGitHub) {
			f.sig = string(signSSH(f.key, "git", []byte(f.sumsBody())))
		}, ErrBroken},
		{"別の SHA256SUMS への署名", func(_ *testing.T, f *fakeGitHub) {
			f.sig = string(signSSH(f.key, SignatureNamespace, []byte(strings.Repeat("c", 64)+"  "+ArchiveName+"\n")))
		}, ErrBroken},
		{"署名が壊れている", func(_ *testing.T, f *fakeGitHub) {
			f.sig = "-----BEGIN SSH SIGNATURE-----\nAAAA\n-----END SSH SIGNATURE-----\n"
		}, ErrBroken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGitHub(t, "v0.3.0")
			tt.prep(t, f)
			rel, err := f.client().Latest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			_, err = f.client().Fetch(context.Background(), rel, dir)
			if !errors.Is(err, tt.want) {
				t.Fatalf("誤り = %v (期待は %v)", err, tt.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "pochi")); err == nil && !strings.Contains(tt.name, "2 つ") {
				t.Error("確かめられないのに pochi を取り出した")
			}
		})
	}
}

// 配布物のそろわないリリースは、版は読めるが (Check の前)、取得しない。
func TestFetchIncompleteRelease(t *testing.T) {
	f := newFakeGitHub(t, "v0.2.1")
	f.omitSums = true
	rel, err := f.client().Latest(context.Background())
	if err != nil || rel.Version != "0.2.1" {
		t.Fatalf("版 = %q, %v", rel.Version, err)
	}
	if _, err := f.client().Fetch(context.Background(), rel, t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Errorf("誤り = %v", err)
	}
}

// 信頼する鍵が無い (埋め込んだ一覧が空) なら、どのリリースも置かない。
func TestFetchWithoutTrustedKeys(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	c := f.client()
	c.Keys = []ed25519.PublicKey{}
	rel, _ := c.Latest(context.Background())
	if _, err := c.Fetch(context.Background(), rel, t.TempDir()); !errors.Is(err, ErrBroken) {
		t.Errorf("誤り = %v", err)
	}
}

// 照合する前の配布物は展開しない: チェックサムが合わなければ、中に pochi があっても取り出さない。
func TestFetchDoesNotExtractBeforeVerifying(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	f.sums = strings.Repeat("b", 64) + "  " + ArchiveName + "\n"
	rel, _ := f.client().Latest(context.Background())
	dir := t.TempDir()
	if _, err := f.client().Fetch(context.Background(), rel, dir); !errors.Is(err, ErrBroken) {
		t.Fatalf("誤り = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pochi")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pochi を取り出した: %v", err)
	}
}

func TestVersions(t *testing.T) {
	for in, want := range map[string]string{"v1.2.3": "1.2.3", "0.10.0": "0.10.0"} {
		if got, err := ParseVersion(in); err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "v1.2", "1.2.3-rc1", "latest", "../1.2.3"} {
		if _, err := ParseVersion(in); err == nil {
			t.Errorf("ParseVersion(%q) が誤りにならない", in)
		}
	}
	for v, want := range map[string]bool{"0.3.0": true, "0.0.0": false, "0.2.2-0.20261213000000-abcdef": false, "": false} {
		if IsRelease(v) != want {
			t.Errorf("IsRelease(%q) != %v", v, want)
		}
	}
	older := []struct {
		a, b string
		want bool
	}{{"0.2.1", "0.3.0", true}, {"0.10.0", "0.9.9", false}, {"1.0.0", "1.0.0", false}}
	for _, tt := range older {
		if got, err := Older(tt.a, tt.b); err != nil || got != tt.want {
			t.Errorf("Older(%q, %q) = %v, %v", tt.a, tt.b, got, err)
		}
	}
}

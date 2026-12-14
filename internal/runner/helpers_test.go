package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/envprobe"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/runnerenv"
	"github.com/shinyaoguri/pochi/internal/service"
)

const (
	testPlatform = "osx-arm64"
	testVersion  = "2.338.2"
	testAsset    = "actions-runner-osx-arm64-2.338.2.tar.gz"
	// testAuth は API に渡すインストールトークンの代わり。
	testAuth = "installation-token"
	// testRegToken・testRemoveToken は GitHub が発行する登録・登録解除のトークンの代わり。
	testRegToken    = "REG-TOKEN-SECRET"
	testRemoveToken = "REMOVE-TOKEN-SECRET"
)

// testPublishedAt は、配布物の版が公開された時刻。
var testPublishedAt = time.Date(2026, 10, 26, 14, 45, 12, 0, time.UTC)

// tarEntry は tar の 1 項目。
type tarEntry struct {
	name     string
	typeflag byte
	mode     int64
	body     string
	linkname string
}

func file(name, body string) tarEntry {
	return tarEntry{name: name, typeflag: tar.TypeReg, mode: 0o644, body: body}
}

// makeTarGz は entries を tar.gz にする。
func makeTarGz(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: e.mode, Linkname: e.linkname}
		if e.typeflag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar のヘッダーを書けない (%s): %v", e.name, err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatalf("tar の中身を書けない (%s): %v", e.name, err)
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

// runnerTarball は、actions/runner の配布物の代わり (config.sh と run.sh があるだけ)。
func runnerTarball(t *testing.T) []byte {
	return makeTarGz(t,
		tarEntry{name: "./", typeflag: tar.TypeDir, mode: 0o755},
		tarEntry{name: "./config.sh", typeflag: tar.TypeReg, mode: 0o755, body: "#!/bin/bash\n"},
		tarEntry{name: "./run.sh", typeflag: tar.TypeReg, mode: 0o755, body: "#!/bin/bash\n"},
		tarEntry{name: "./bin/", typeflag: tar.TypeDir, mode: 0o755},
		file("./bin/Runner.Listener", "binary"),
	)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fakeGitHub は、リリースの情報・配布物・ランナーのトークンに答える GitHub の代わり。
type fakeGitHub struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// tarball は配布物の中身。digest と size は、空・0 なら tarball から計算する。
	tarball []byte
	digest  string
	size    int64
	// tokenStatus が 0 でなければ、トークンの発行をその状態コードで失敗させる。
	tokenStatus int
	// tokenBody が空でなければ、トークンの発行の応答の本文をこれにする。
	tokenBody string
	// hits はパスごとのリクエストの数。
	hits map[string]int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{t: t, tarball: runnerTarball(t), hits: map[string]int{}}
	g.srv = httptest.NewServer(g)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hits[r.URL.Path]++

	switch r.URL.Path {
	case "/release":
		if r.Header.Get("Authorization") != "" {
			g.t.Errorf("リリースの情報の取得に Authorization が付いている")
		}
		digest, size := g.digest, g.size
		if digest == "" {
			digest = "sha256:" + sha256Hex(g.tarball)
		}
		if size == 0 {
			size = int64(len(g.tarball))
		}
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v" + testVersion,
			"published_at": testPublishedAt.Format(time.RFC3339),
			"assets": []map[string]any{
				{"name": "actions-runner-linux-x64-" + testVersion + ".tar.gz", "size": 1, "digest": "sha256:" + strings.Repeat("0", 64), "browser_download_url": g.srv.URL + "/nope"},
				{"name": testAsset, "size": size, "digest": digest, "browser_download_url": g.srv.URL + "/download"},
			},
		})
	case "/download":
		// 配布物の取得元は API ではない。トークンを送らないこと (docs/decisions/0015)
		if r.Header.Get("Authorization") != "" {
			g.t.Errorf("配布物の取得に Authorization が付いている")
		}
		w.Write(g.tarball)
	case "/orgs/mylab/actions/runners/registration-token", "/orgs/mylab/actions/runners/remove-token":
		if r.Method != http.MethodPost {
			g.t.Errorf("%s が %s。POST のはず", r.URL.Path, r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAuth {
			g.t.Errorf("Authorization が %q", got)
		}
		if g.tokenStatus != 0 {
			w.WriteHeader(g.tokenStatus)
			fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		if g.tokenBody != "" {
			fmt.Fprint(w, g.tokenBody)
			return
		}
		token := testRegToken
		if strings.HasSuffix(r.URL.Path, "remove-token") {
			token = testRemoveToken
		}
		json.NewEncoder(w).Encode(map[string]any{"token": token, "expires_at": "2026-12-04T10:00:00Z"})
	case "/fail":
		// どの口でも使える、失敗する応答
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"message":"upstream is down"}`)
	default:
		g.t.Errorf("想定していないリクエスト: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

func (g *fakeGitHub) set(f func(g *fakeGitHub)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f(g)
}

func (g *fakeGitHub) hit(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hits[path]
}

// fakeCommander は実行されたコマンドを記録し、マシンには触らない。
type fakeCommander struct {
	t     *testing.T
	calls []Command
	// fail が nil でなければ、output とともにそれを返す。
	fail   error
	output string
	// onRun は実行のたびに呼ぶ (その時点のディレクトリの中身を確かめる)。
	onRun func(cmd Command)
}

func (c *fakeCommander) Run(_ context.Context, cmd Command) ([]byte, error) {
	c.calls = append(c.calls, cmd)
	if c.onRun != nil {
		c.onRun(cmd)
	}
	return []byte(c.output), c.fail
}

// newTestManager は、fakeGitHub と fakeCommander につないだ Manager を返す。ランナーの置き場は一時ディレクトリ。
func newTestManager(t *testing.T) (*Manager, *fakeGitHub, *fakeCommander) {
	t.Helper()
	gh := newFakeGitHub(t)
	cmd := &fakeCommander{t: t}
	layout := service.DefaultLayout()
	// macOS の一時ディレクトリは /var → /private/var のリンクの下にある。パスの比較がずれないよう解決しておく
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	layout.RunnersDir = filepath.Join(dir, "runners")
	layout.HooksDir = filepath.Join(dir, "hooks")
	layout.HookInboxDir = filepath.Join(dir, "hooks", "inbox")
	layout.JobsDir = filepath.Join(dir, "jobs")
	for _, d := range []string{layout.RunnersDir, layout.JobsDir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &Manager{
		Layout:     layout,
		Tokens:     ghauth.StaticToken(testAuth),
		Cmd:        cmd,
		HTTPClient: gh.srv.Client(),
		APIBaseURL: gh.srv.URL,
		ReleaseURL: gh.srv.URL + "/release",
		Platform:   testPlatform,
		Probe:      okProbe,
	}, gh, cmd
}

// okProbe は、確かめたことにして合格を返す Probe (確かめる中身は internal/envprobe のテストが見る)。
func okProbe(context.Context, envprobe.Env, []runnerenv.Item) envprobe.Result {
	return envprobe.Result{{Name: "テスト", State: envprobe.OK, Detail: "合格"}}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s が残っている (err = %v)", path, err)
	}
}

func mustContain(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("エラーにならない")
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("エラー %q が %q を含まない", err, want)
		}
	}
}

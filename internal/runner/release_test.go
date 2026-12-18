package runner

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPlatformFor(t *testing.T) {
	for _, tt := range []struct{ goos, goarch, want string }{
		{"darwin", "arm64", "osx-arm64"},
		{"darwin", "amd64", ""},
		{"linux", "amd64", ""},
		{"darwin", "riscv64", ""},
	} {
		got, err := platformFor(tt.goos, tt.goarch)
		if got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("platformFor(%s, %s) = %q, %v。want %q", tt.goos, tt.goarch, got, err, tt.want)
		}
	}
}

func TestLatestRelease(t *testing.T) {
	m, gh, _ := newTestManager(t)
	rel, err := m.LatestRelease(context.Background())
	if err != nil {
		t.Fatalf("LatestRelease: %v", err)
	}
	want := Release{
		Version:     testVersion,
		AssetName:   testAsset,
		URL:         gh.srv.URL + "/download",
		SHA256:      sha256Hex(gh.tarball),
		Size:        int64(len(gh.tarball)),
		PublishedAt: testPublishedAt,
	}
	if rel != want {
		t.Errorf("LatestRelease = %+v, want %+v", rel, want)
	}
}

// 公開された時刻は導入には使わないので、読めなくても配布物は選べる。
func TestParseReleaseWithoutPublishedAt(t *testing.T) {
	assets := `"assets":[{"name":"` + testAsset + `","size":10,"digest":"sha256:` + strings.Repeat("a", 64) + `","browser_download_url":"https://example.test/a"}]`
	for name, published := range map[string]string{
		"無い": ``, "null": `"published_at":null,`, "時刻でない": `"published_at":"きのう",`,
	} {
		rel, err := parseRelease([]byte(`{"tag_name":"v2.338.2",`+published+assets+`}`), testPlatform)
		if err != nil || rel.Version != testVersion || !rel.PublishedAt.IsZero() {
			t.Errorf("%s: parseRelease = %+v, %v", name, rel, err)
		}
	}
}

func TestParseReleaseErrors(t *testing.T) {
	sum := strings.Repeat("a", 64)
	asset := func(name, digest string) string {
		return `{"name":"` + name + `","size":10,"digest":"` + digest + `","browser_download_url":"https://example.test/a"}`
	}
	tests := []struct {
		name, body, want string
	}{
		{"JSON でない", `<html>`, "解釈できない"},
		{"タグが版でない", `{"tag_name":"v2.338.2/../x","assets":[]}`, "版として読めない"},
		{"このプラットフォームの配布物が無い", `{"tag_name":"v2.338.2","assets":[` + asset("actions-runner-osx-x64-2.338.2.tar.gz", "sha256:"+sum) + `]}`, testAsset + " が無い"},
		{"digest が無い", `{"tag_name":"v2.338.2","assets":[` + asset(testAsset, "") + `]}`, "SHA-256 がリリースの情報に無い"},
		{"digest が sha256 でない", `{"tag_name":"v2.338.2","assets":[` + asset(testAsset, "sha512:"+sum) + `]}`, "SHA-256 がリリースの情報に無い"},
		{"digest の長さが違う", `{"tag_name":"v2.338.2","assets":[` + asset(testAsset, "sha256:abc") + `]}`, "SHA-256 がリリースの情報に無い"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseRelease([]byte(tt.body), testPlatform)
			mustContain(t, err, tt.want)
		})
	}
}

func TestLatestReleaseHTTPError(t *testing.T) {
	m, gh, _ := newTestManager(t)
	m.ReleaseURL = gh.srv.URL + "/fail"
	_, err := m.LatestRelease(context.Background())
	mustContain(t, err, "502", "upstream is down")
}

func testRelease(gh *fakeGitHub) Release {
	return Release{
		Version:   testVersion,
		AssetName: testAsset,
		URL:       gh.srv.URL + "/download",
		SHA256:    sha256Hex(gh.tarball),
		Size:      int64(len(gh.tarball)),
	}
}

func TestFetchDownloadsVerifiesAndCaches(t *testing.T) {
	m, gh, _ := newTestManager(t)
	rel := testRelease(gh)
	cache := filepath.Join(m.Layout.RunnersDir, cacheDirName)
	// 古い版の配布物と、途中で止まった古い取得の残りは消える。動いているかもしれない新しい一時ファイルは残る
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(cache, "actions-runner-osx-arm64-2.300.0.tar.gz")
	stale := filepath.Join(cache, ".download-stale")
	fresh := filepath.Join(cache, ".download-fresh")
	for _, p := range []string{old, stale, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}

	path, err := m.fetch(context.Background(), rel)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if want := filepath.Join(cache, testAsset); path != want {
		t.Errorf("場所 = %s, want %s", path, want)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(gh.tarball) {
		t.Errorf("保存した中身が配布物と違う (err = %v)", err)
	}
	mustNotExist(t, old)
	mustNotExist(t, stale)
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("新しい一時ファイルが消えた: %v", err)
	}

	// 2 回目は取り直さない
	if _, err := m.fetch(context.Background(), rel); err != nil {
		t.Fatalf("2 回目の fetch: %v", err)
	}
	if n := gh.hit("/download"); n != 1 {
		t.Errorf("取得が %d 回。残してある配布物を使うので 1 回のはず", n)
	}

	// 残してある配布物が壊れていたら、取り直す
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.fetch(context.Background(), rel); err != nil {
		t.Fatalf("壊れたあとの fetch: %v", err)
	}
	if n := gh.hit("/download"); n != 2 {
		t.Errorf("取得が %d 回。壊れていたら取り直すので 2 回のはず", n)
	}
	if got, _ := os.ReadFile(path); string(got) != string(gh.tarball) {
		t.Errorf("取り直したあとの中身が配布物と違う")
	}
}

func TestFetchRejectsMismatch(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(rel *Release)
		want   string
	}{
		{"SHA-256 が違う", func(rel *Release) { rel.SHA256 = strings.Repeat("0", 64) }, "SHA-256"},
		{"言われたより大きい", func(rel *Release) { rel.Size-- }, "大きさ"},
		{"言われたより小さい", func(rel *Release) { rel.Size++ }, "大きさ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, gh, _ := newTestManager(t)
			rel := testRelease(gh)
			tt.mutate(&rel)
			_, err := m.fetch(context.Background(), rel)
			if !errors.Is(err, ErrChecksum) {
				t.Fatalf("fetch のエラーが ErrChecksum でない: %v", err)
			}
			mustContain(t, err, tt.want)
			// 確かめられなかった配布物を、置き場に残さない
			entries, err := os.ReadDir(filepath.Join(m.Layout.RunnersDir, cacheDirName))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("置き場に %d 個残っている: %v", len(entries), entries)
			}
		})
	}
}

func TestFetchRejectsBadName(t *testing.T) {
	m, gh, _ := newTestManager(t)
	for _, name := range []string{"", "../x.tar.gz", "a/b.tar.gz", ".hidden"} {
		rel := testRelease(gh)
		rel.AssetName = name
		if _, err := m.fetch(context.Background(), rel); err == nil {
			t.Errorf("名前 %q を受け付けた", name)
		}
	}
	if n := gh.hit("/download"); n != 0 {
		t.Errorf("名前が使えないのに取得した (%d 回)", n)
	}
}

func TestFetchHTTPError(t *testing.T) {
	m, gh, _ := newTestManager(t)
	rel := testRelease(gh)
	rel.URL = gh.srv.URL + "/fail"
	_, err := m.fetch(context.Background(), rel)
	mustContain(t, err, "502")
}

// slowServer は、配布物の取得の遅れを再現する取得元。fakeGitHub は応答の間ロックを持つので、別に立てる。
// handler が止まったままでもテストの後始末で抜けられるよう、release が閉じたら戻る。
type slowServer struct {
	srv     *httptest.Server
	release chan struct{}
	data    []byte
}

func newSlowServer(t *testing.T, handler func(s *slowServer, w http.ResponseWriter, r *http.Request)) *slowServer {
	t.Helper()
	s := &slowServer{release: make(chan struct{}), data: bytes.Repeat([]byte("pochi-runner"), 1024)}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler(s, w, r) }))
	t.Cleanup(s.srv.Close)
	t.Cleanup(func() { close(s.release) }) // 後に登録したものから動くので、Close より先に handler を放す
	return s
}

// wait は d だけ待つ。その間に後始末が始まるか、取得した側が諦めたら false を返す。
func (s *slowServer) wait(r *http.Request, d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-s.release:
	case <-r.Context().Done():
	}
	return false
}

func (s *slowServer) rel() Release {
	return Release{
		Version: testVersion, AssetName: testAsset, URL: s.srv.URL + "/download",
		SHA256: sha256Hex(s.data), Size: int64(len(s.data)),
	}
}

// startFetch は fetch を別の goroutine で走らせ、結果を待つ関数を返す。
// 待つ関数は、limit のうちに戻らなければ失敗にする (止まった取得でテストがハングしないように)。
func startFetch(t *testing.T, ctx context.Context, m *Manager, rel Release) func(limit time.Duration) (string, error) {
	t.Helper()
	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		path, err := m.fetch(ctx, rel)
		done <- result{path, err}
	}()
	return func(limit time.Duration) (string, error) {
		t.Helper()
		select {
		case r := <-done:
			return r.path, r.err
		case <-time.After(limit):
			t.Fatalf("fetch が %s のうちに戻らない", limit)
			return "", nil
		}
	}
}

func mustEmptyCache(t *testing.T, m *Manager) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(m.Layout.RunnersDir, cacheDirName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("置き場に %d 個残っている: %v", len(entries), entries)
	}
}

// fakeClock は、取得の無通信の期限 (Manager.afterFunc) をテストが進める時計。
// 実時間で期限を測ると、テストのプロセスが期限より長く止まったときに、送る側より先に期限が動いて落ちる (#336)。
type fakeClock struct {
	mu     sync.Mutex
	now    time.Duration
	timers []*fakeTimer
	armed  int // 期限を置いた (作った・延ばした) 回数
	fired  int // 期限が来て f を呼んだ回数
}

type fakeTimer struct {
	c      *fakeClock
	when   time.Duration
	f      func()
	active bool
}

// use は、m の無通信の期限をこの時計で測らせる。
func (c *fakeClock) use(m *Manager) {
	m.afterFunc = func(d time.Duration, f func()) idleTimer {
		c.mu.Lock()
		defer c.mu.Unlock()
		tm := &fakeTimer{c: c, when: c.now + d, f: f, active: true}
		c.timers = append(c.timers, tm)
		c.armed++
		return tm
	}
}

func (tm *fakeTimer) Reset(d time.Duration) bool {
	tm.c.mu.Lock()
	defer tm.c.mu.Unlock()
	was := tm.active
	tm.when, tm.active = tm.c.now+d, true
	tm.c.armed++
	return was
}

func (tm *fakeTimer) Stop() bool {
	tm.c.mu.Lock()
	defer tm.c.mu.Unlock()
	was := tm.active
	tm.active = false
	return was
}

// advance は時計を d だけ進め、期限の来たものの f を呼ぶ。
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	var due []func()
	for _, tm := range c.timers {
		if tm.active && tm.when <= c.now {
			tm.active = false
			c.fired++
			due = append(due, tm.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

func (c *fakeClock) counts() (armed, fired int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.armed, c.fired
}

// waitArmed は、期限を置いた回数が n を超えるまで待つ。超えなければ、why を添えて失敗にする。
func (c *fakeClock) waitArmed(t *testing.T, n int, why string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if armed, _ := c.counts(); armed > n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("期限が置かれない (%s)", why)
		}
		time.Sleep(time.Millisecond)
	}
}

// 転送が途中で止まったら、DownloadIdleTimeout で打ち切り、不完全な配布物を残さない (#147)。
// 時計はテストが進めるので、期限のちょうど手前では打ち切らないことも確かめられる。
func TestFetchAbortsStalledDownload(t *testing.T) {
	tests := []struct {
		name    string
		handler func(s *slowServer, w http.ResponseWriter, r *http.Request)
		armed   int    // 時計を進める前に待つ、期限を置く回数 (作る 1 回と、本文を受け取って延ばす回数)
		why     string // 待っても置かれないときの説明
	}{
		{"本文の途中で止まる", func(s *slowServer, w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(s.data)))
			w.Write(s.data[:len(s.data)/2])
			w.(http.Flusher).Flush()
			s.wait(r, time.Hour)
		}, 2, "本文を受け取っても期限が延びない"},
		{"応答ヘッダーが来ない", func(s *slowServer, w http.ResponseWriter, r *http.Request) {
			s.wait(r, time.Hour)
		}, 1, "取得を始めていない"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _, _ := newTestManager(t)
			s := newSlowServer(t, tt.handler)
			m.HTTPClient = s.srv.Client()
			m.DownloadIdleTimeout = 50 * time.Millisecond
			var clock fakeClock
			clock.use(m)

			wait := startFetch(t, context.Background(), m, s.rel())
			clock.waitArmed(t, tt.armed-1, tt.why)
			clock.advance(m.DownloadIdleTimeout - time.Millisecond)
			if _, fired := clock.counts(); fired != 0 {
				t.Fatal("期限の前に打ち切った")
			}
			clock.advance(time.Millisecond)

			_, err := wait(5 * time.Second)
			if !errors.Is(err, ErrDownloadStalled) {
				t.Fatalf("fetch のエラーが ErrDownloadStalled でない: %v", err)
			}
			// 打ち切った理由がそのまま読める (http の誤り "context canceled" や Get "..." に埋もれない)
			if !strings.HasPrefix(err.Error(), ErrDownloadStalled.Error()+": ") {
				t.Errorf("誤りの文が打ち切りの理由で始まらない: %v", err)
			}
			mustContain(t, err, "50ms", s.srv.URL)
			mustEmptyCache(t, m)
		})
	}
}

// 時計を差し替えなければ、実時間で打ち切る (startIdleTimer の既定の配線)。
// 止まった転送は待つほど打ち切りに近づくだけなので、テストのプロセスが止まっても結果は変わらない。
func TestFetchAbortsStalledDownloadRealClock(t *testing.T) {
	m, _, _ := newTestManager(t)
	s := newSlowServer(t, func(s *slowServer, w http.ResponseWriter, r *http.Request) {
		s.wait(r, time.Hour)
	})
	m.HTTPClient = s.srv.Client()
	m.DownloadIdleTimeout = 50 * time.Millisecond

	_, err := startFetch(t, context.Background(), m, s.rel())(5 * time.Second)
	if !errors.Is(err, ErrDownloadStalled) {
		t.Fatalf("fetch のエラーが ErrDownloadStalled でない: %v", err)
	}
	mustEmptyCache(t, m)
}

// 止まった取得も、呼んだ側の ctx を取り消せば戻る。誤りは打ち切りと見分けられる。
func TestFetchStalledDownloadCancelled(t *testing.T) {
	m, _, _ := newTestManager(t)
	s := newSlowServer(t, func(s *slowServer, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(s.data)))
		w.Write(s.data[:10])
		w.(http.Flusher).Flush()
		s.wait(r, time.Hour)
	})
	m.HTTPClient = s.srv.Client()
	m.DownloadIdleTimeout = 50 * time.Millisecond
	var clock fakeClock // 進めないので、期限では打ち切らない
	clock.use(m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wait := startFetch(t, ctx, m, s.rel())
	clock.waitArmed(t, 1, "本文を受け取っていない")
	cancel()

	_, err := wait(5 * time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fetch のエラーが context.Canceled でない: %v", err)
	}
	if errors.Is(err, ErrDownloadStalled) {
		t.Errorf("取り消しを打ち切りと取り違えた: %v", err)
	}
	mustEmptyCache(t, m)
}

// 少しずつでも届いていれば、全体で DownloadIdleTimeout を超えても打ち切らない (遅い回線)。
// 本文を受け取るたびに期限が延びることを、時計を期限の手前まで進めては次を送る形で確かめる。
func TestFetchSlowDownloadSucceeds(t *testing.T) {
	m, _, _ := newTestManager(t)
	const chunks = 10
	next := make(chan struct{})
	s := newSlowServer(t, func(s *slowServer, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(s.data)))
		step := (len(s.data) + chunks - 1) / chunks
		for i := 0; i < len(s.data); i += step {
			select {
			case <-next:
			case <-s.release:
				return
			case <-r.Context().Done():
				return
			}
			w.Write(s.data[i:min(i+step, len(s.data))])
			w.(http.Flusher).Flush()
		}
	})
	m.HTTPClient = s.srv.Client()
	m.DownloadIdleTimeout = 200 * time.Millisecond
	var clock fakeClock
	clock.use(m)
	gap := m.DownloadIdleTimeout * 3 / 4 // 1 回の間隔は期限より短く、全体 (gap × chunks) は期限より長い

	wait := startFetch(t, context.Background(), m, s.rel())
	clock.waitArmed(t, 0, "取得を始めていない")
	for i := range chunks {
		clock.advance(gap)
		armed, _ := clock.counts()
		next <- struct{}{}
		clock.waitArmed(t, armed, "本文を受け取っても期限が延びない。"+strconv.Itoa(i+1)+" 回目")
	}

	path, err := wait(10 * time.Second)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, fired := clock.counts(); fired != 0 {
		t.Errorf("期限が %d 回来た", fired)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, s.data) {
		t.Error("保存した中身が配布物と違う")
	}
}

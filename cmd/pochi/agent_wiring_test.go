package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// wiredToken は fakeAgentGitHub が配るインストールトークン (明らかなダミー)。ログにも snapshot にも出てはいけない。
const wiredToken = "ghs_dummy_installation_token"

// clockScale は scaledClock が実時間の何倍で進むか。
const clockScale = 200

// scaledClock は、実時間の clockScale 倍で進む時計。部品の周期 (60 秒ごとの確認など) を、テストでは 1 秒足らずで回す。
// 部品が 4 つ別々のゴルーチンで待つので、手で進める時計ではなく、全体が同じ速さで早送りされる時計にしてある。
//
// 長い猶予 (登録が消えたとみなす 10 分など) を待つテストは、Advance でさらに先へ飛ばせる。飛ばした先までに来るタイマーは
// その場で鳴らす。飛ばさなくても時計は clockScale 倍で進み続けるので、飛ばし方が部品と噛み合わなくても、遅くなるだけで止まらない。
type scaledClock struct {
	start, base time.Time

	mu sync.Mutex
	// offset は Advance で飛ばした長さの合計。
	offset time.Duration
	// timers は、まだ鳴っていないタイマー。Advance が、飛ばした先までに来るものを鳴らす。
	timers map[*clockTimer]struct{}
}

// clockTimer は scaledClock のタイマー 1 つ。実時間のタイマーと Advance の、先に来たほうで 1 度だけ鳴る。
type clockTimer struct {
	at    time.Time
	c     chan time.Time
	real  *time.Timer
	fired sync.Once
}

func newScaledClock() *scaledClock {
	now := time.Now()
	return &scaledClock{start: now, base: now.Truncate(time.Second), timers: map[*clockTimer]struct{}{}}
}

func (c *scaledClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nowLocked()
}

func (c *scaledClock) nowLocked() time.Time {
	return c.base.Add(time.Since(c.start)*clockScale + c.offset)
}

func (c *scaledClock) After(d time.Duration) <-chan time.Time {
	ch, _ := c.newTimer(func(now time.Time) time.Time { return now.Add(d) })
	return ch
}

func (c *scaledClock) NewTimer(at time.Time) (<-chan time.Time, func()) {
	return c.newTimer(func(time.Time) time.Time { return at })
}

// newTimer は、いまの時刻から deadline が決める時刻に鳴るタイマーを作る。時刻を読むのと登録するのを 1 度に行い、
// その間に Advance が割り込んで、飛ばした先より前の時刻のタイマーが鳴らずに残ることがないようにする。
func (c *scaledClock) newTimer(deadline func(now time.Time) time.Time) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &clockTimer{at: deadline(c.nowLocked()), c: make(chan time.Time, 1)}
	c.timers[t] = struct{}{}
	t.real = time.AfterFunc(t.at.Sub(c.nowLocked())/clockScale, func() { c.fire(t) })
	return t.c, func() {
		t.real.Stop()
		c.mu.Lock()
		delete(c.timers, t)
		c.mu.Unlock()
	}
}

// fire は t を鳴らす。2 度目からは何もしない (チャネルは 1 つ分の余裕があるので、受け手がいなくても止まらない)。
func (c *scaledClock) fire(t *clockTimer) {
	c.mu.Lock()
	delete(c.timers, t)
	now := c.nowLocked()
	c.mu.Unlock()
	t.fired.Do(func() { t.c <- now })
}

// Advance は時計を d だけ先へ飛ばし、飛ばした先までに来るタイマーを鳴らす。
func (c *scaledClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.offset += d
	now := c.nowLocked()
	var due []*clockTimer
	for t := range c.timers {
		if !t.at.After(now) {
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.real.Stop()
		c.fire(t)
	}
}

// fakeAgentGitHub は、エージェントが呼ぶ GitHub API の代わり: App のインストールとトークン・設定リポジトリ・
// ランナーの一覧・workflow jobs。
type fakeAgentGitHub struct {
	srv *httptest.Server

	mu sync.Mutex
	// installed は、App が mylab に入っているか。
	installed bool
	// installation は、いまのインストール ID (0 なら 777)。App を入れ直すと替わり、古い ID のトークンは失効する。
	installation int64
	// badKey が true の間は、App の JWT を受け付けない (鍵が App のものでない)。
	badKey bool
	// down が true の間は、どのリクエストにも 503 を返す。
	down bool
	// head は設定リポジトリの先頭のコミット。空なら、リポジトリが無いもの (404) として返す。
	head     string
	tarballs map[string][]byte
	// runners は organization のランナーの一覧。fakeMachineRunners が登録・解除のたびに足し引きする (実物と同じく、
	// 登録したランナーはすぐ一覧に載る)。テストが set で書き換えてもよい。
	runners []map[string]any
	// jobs は "owner/repo/runID/attempt" → その試行のジョブ。
	jobs     map[string][]map[string]any
	requests []string
}

func newFakeAgentGitHub(t *testing.T) *fakeAgentGitHub {
	t.Helper()
	g := &fakeAgentGitHub{installed: true, tarballs: map[string][]byte{}, jobs: map[string][]map[string]any{}}
	authorized := func(w http.ResponseWriter, r *http.Request) bool {
		g.mu.Lock()
		token := g.tokenLocked()
		g.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return false
		}
		return true
	}
	list := func(w http.ResponseWriter, field string, items []map[string]any) {
		if items == nil {
			items = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(items), field: items})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /orgs/mylab/installation", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		installed, id, badKey := g.installed, g.installationLocked(), g.badKey
		g.mu.Unlock()
		// App の JWT で呼ばれる (インストールトークンではない)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") || badKey {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		if !installed {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"id":%d,"app_id":123456,"account":{"login":"mylab"}}`, id)
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		current, token, badKey := g.installationLocked(), g.tokenLocked(), g.badKey
		g.mu.Unlock()
		if badKey {
			http.Error(w, `{"message":"A JSON web token could not be decoded"}`, http.StatusUnauthorized)
			return
		}
		if r.PathValue("id") != strconv.FormatInt(current, 10) {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
		// ghauth は実時間で期限を見る
		fmt.Fprintf(w, `{"token":%q,"expires_at":%q}`, token, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	})
	mux.HandleFunc("GET /repos/mylab/pochi-config-mac-mini-1/commits/heads/main", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		g.mu.Lock()
		head := g.head
		g.mu.Unlock()
		if head == "" {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		etag := `"` + head + `"`
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		fmt.Fprint(w, head)
	})
	mux.HandleFunc("GET /repos/mylab/pochi-config-mac-mini-1/tarball/{sha}", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		http.Redirect(w, r, "/dl/"+r.PathValue("sha"), http.StatusFound)
	})
	mux.HandleFunc("GET /dl/{sha}", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		data, ok := g.tarballs[r.PathValue("sha")]
		g.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	})
	mux.HandleFunc("GET /orgs/mylab/actions/runners", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		g.mu.Lock()
		runners := slices.Clone(g.runners)
		g.mu.Unlock()
		list(w, "runners", runners)
	})
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/runs/{run}/attempts/{attempt}/jobs", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		key := r.PathValue("owner") + "/" + r.PathValue("repo") + "/" + r.PathValue("run") + "/" + r.PathValue("attempt")
		g.mu.Lock()
		jobs, ok := g.jobs[key]
		g.mu.Unlock()
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		list(w, "jobs", jobs)
	})

	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.requests = append(g.requests, r.Method+" "+r.URL.Path)
		down := g.down
		g.mu.Unlock()
		if down {
			http.Error(w, `{"message":"Service Unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(g.srv.Close)
	return g
}

// installationLocked は、いまのインストール ID を返す。mu を持って呼ぶ。
func (g *fakeAgentGitHub) installationLocked() int64 {
	if g.installation == 0 {
		return 777
	}
	return g.installation
}

// tokenLocked は、いまのインストールのトークンを返す。入れ直すと替わる。mu を持って呼ぶ。
func (g *fakeAgentGitHub) tokenLocked() string {
	if id := g.installationLocked(); id != 777 {
		return fmt.Sprintf("%s_%d", wiredToken, id)
	}
	return wiredToken
}

func (g *fakeAgentGitHub) set(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

func (g *fakeAgentGitHub) requestCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

// push は、files (相対パス → 内容) を中身とするコミット commit を、設定リポジトリの先頭にする。
func (g *fakeAgentGitHub) push(t *testing.T, commit string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	// GitHub の tarball は、先頭に 1 階層 (owner-repo-sha) を持つ
	const top = "mylab-pochi-config-mac-mini-1-abc1234/"
	if err := tw.WriteHeader(&tar.Header{Name: top, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: top + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	g.set(func() {
		g.tarballs[commit] = buf.Bytes()
		g.head = commit
	})
}

// commitSHA は 1 文字を 40 桁に伸ばした、コミットの SHA の代わり。
func commitSHA(c string) string { return strings.Repeat(c, 40) }

const wiredDisplayJSON = `{"version":1,"character":"shiba"}` + "\n"

// wiredConfig は、マシン mac-mini-1 の設定リポジトリの中身を返す。runners は pochi.yaml の runners の値 (YAML)。
// 取りに行く間隔は書ける下限にして、変更を早く拾わせる。
func wiredConfig(runners string) map[string]string {
	return wiredConfigEvery("10s", runners)
}

// wiredConfigEvery は、取りに行く間隔が interval の wiredConfig。
func wiredConfigEvery(interval, runners string) map[string]string {
	return map[string]string{
		"pochi.yaml":           "version: 1\nid: mac-mini-1\ndisplay_name: ぽち 1 号\nsync:\n  interval: " + interval + "\ngithub:\n  app_id: 123456\nrunners:" + runners + "\n",
		"display/display.json": wiredDisplayJSON,
	}
}

// mylabRunners は、mylab に count 個のランナーを置く runners の値。
func mylabRunners(count int) string {
	return fmt.Sprintf("\n  - scope: org:mylab\n    count: %d\n    labels: [latex]", count)
}

// register は、name のランナーを organization の一覧に (idle で) 載せる。既に載っていれば、テストが置いたものをそのまま使う。
func (g *fakeAgentGitHub) register(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if slices.ContainsFunc(g.runners, func(r map[string]any) bool { return r["name"] == name }) {
		return
	}
	g.runners = append(g.runners, map[string]any{"id": len(g.runners) + 100, "name": name, "os": "macOS", "status": "online", "busy": false})
}

// unregister は、name のランナーを organization の一覧から外す。
func (g *fakeAgentGitHub) unregister(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.runners = slices.DeleteFunc(g.runners, func(r map[string]any) bool { return r["name"] == name })
}

// setBusy は、一覧に載っている name のランナーの busy を変える。本物の GitHub も、ジョブを割り当てている間は busy にする。
func (g *fakeAgentGitHub) setBusy(t *testing.T, name string, busy bool) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.IndexFunc(g.runners, func(r map[string]any) bool { return r["name"] == name })
	if i < 0 {
		t.Fatalf("一覧に %s が無い", name)
	}
	// 読み手 (一覧の口) が前の値を持っていてもよいように、写してから変える
	r := maps.Clone(g.runners[i])
	r["busy"] = busy
	g.runners[i] = r
}

// fakeMachineRunners は reconcile.Runners の代わり。メモリの中にランナーを持ち、呼ばれた操作を覚える。
// gh があれば、登録・解除を organization の一覧にも映す。
type fakeMachineRunners struct {
	layout service.Layout
	gh     *fakeAgentGitHub

	mu        sync.Mutex
	list      []runner.Instance
	added     []runner.Spec
	removed   []string
	forgotten []string
}

func (f *fakeMachineRunners) List() ([]runner.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.list), nil
}

func (f *fakeMachineRunners) Add(_ context.Context, spec runner.Spec) (runner.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, spec)
	// 空いている最小の連番
	name := ""
	for i := 1; name == ""; i++ {
		candidate := fmt.Sprintf("%s-%d", spec.MachineID, i)
		if !slices.ContainsFunc(f.list, func(inst runner.Instance) bool { return inst.Name == candidate }) {
			name = candidate
		}
	}
	inst := runner.Instance{
		Name: name, MachineID: spec.MachineID, Scope: spec.Scope, Group: spec.Group, Labels: spec.Labels,
		Registered: true, Dir: f.layout.RunnerDir(name),
	}
	f.list = append(f.list, inst)
	slices.SortFunc(f.list, func(a, b runner.Instance) int { return strings.Compare(a.Name, b.Name) })
	if f.gh != nil {
		f.gh.register(name)
	}
	return inst, nil
}

func (f *fakeMachineRunners) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, name)
	f.list = slices.DeleteFunc(f.list, func(inst runner.Instance) bool { return inst.Name == name })
	if f.gh != nil {
		f.gh.unregister(name)
	}
	return nil
}

func (f *fakeMachineRunners) Forget(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgotten = append(f.forgotten, name)
	f.list = slices.DeleteFunc(f.list, func(inst runner.Instance) bool { return inst.Name == name })
	return nil
}

func (f *fakeMachineRunners) addedSpecs() []runner.Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.added)
}

func (f *fakeMachineRunners) removedNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.removed)
}

// fakeAgentServices は reconcile.Services の代わり。
type fakeAgentServices struct {
	mu        sync.Mutex
	installed map[string]bool
	installs  []string
	// uninstalls は、Uninstall で外したランナーの名前 (外した順)。
	uninstalls []string
	// err は、nil でなければ Install と Uninstall が返す。
	err error
}

func (f *fakeAgentServices) State(_ context.Context, name string) (reconcile.ServiceState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.installed[name] {
		return reconcile.ServiceLoaded, nil
	}
	return reconcile.ServiceNotInstalled, nil
}

func (f *fakeAgentServices) Install(_ context.Context, name, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.installs = append(f.installs, name)
	f.installed[name] = true
	return nil
}

func (f *fakeAgentServices) Uninstall(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	delete(f.installed, name)
	f.uninstalls = append(f.uninstalls, name)
	return nil
}

func (f *fakeAgentServices) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeAgentServices) installedNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.installs)
}

func (f *fakeAgentServices) uninstalledNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.uninstalls)
}

// wiredFixture は、マシン側の設定と秘密鍵がある (pochi init が済んだ) マシンの代わり。
// 置き場は一時ディレクトリ、GitHub は httptest、ランナーと LaunchDaemon は偽物なので、実機には触れない。
type wiredFixture struct {
	t        *testing.T
	layout   service.Layout
	machine  machine.Machine
	gh       *fakeAgentGitHub
	clock    *scaledClock
	runners  *fakeMachineRunners
	services *fakeAgentServices
	// stateOptions は、start の前に書き換えると状態モデルの既定を差し替える。
	stateOptions state.Options
	// pollInterval は、start の前に書き換えると、受け口と負荷を見る間隔を差し替える。
	pollInterval time.Duration
	// doctor は、start の前に入れると、設定の抜けの検査になる。
	doctor func(context.Context) []doctor.Result
	// listenLAN は、別の端末から見せるための待ち受けの代わり (実際には LAN へ公開しない)。
	listenLAN func(address string) (net.Listener, error)
	// roomFile は、start の前に入れると、研究室の成長の記録になる。
	roomFile string
}

func newWiredFixture(t *testing.T) *wiredFixture {
	t.Helper()
	data := filepath.Join(t.TempDir(), "pochi")
	layout := service.Layout{
		User: "_pochi", Group: "_pochi",
		DataDir:    data,
		RunnersDir: filepath.Join(data, "runners"),
		SecretsDir: filepath.Join(data, "secrets"),
		// データの根の外に置き、配線が DataDir からでなく ConfigDir から置き場を取ることを確かめられるようにする
		ConfigDir:   filepath.Join(t.TempDir(), "config"),
		MachineFile: filepath.Join(data, "machine.json"),
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	gh := newFakeAgentGitHub(t)
	f := &wiredFixture{
		t:      t,
		layout: layout,
		machine: machine.Machine{
			ID: "mac-mini-1", Org: "mylab", AppID: testApp.ID, AppSlug: testApp.Slug,
			ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-mini-1"),
		},
		gh:           gh,
		clock:        newScaledClock(),
		pollInterval: 5 * time.Millisecond,
		runners:      &fakeMachineRunners{layout: layout, gh: gh},
		services:     &fakeAgentServices{installed: map[string]bool{}},
	}
	if err := machine.Save(layout.MachineFile, f.machine); err != nil {
		t.Fatal(err)
	}
	f.saveKey()
	return f
}

func (f *wiredFixture) keyPath() string {
	return filepath.Join(f.layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
}

func (f *wiredFixture) saveKey() {
	f.t.Helper()
	if err := ghauth.SavePrivateKey(f.keyPath(), []byte(testPEM())); err != nil {
		f.t.Fatal(err)
	}
}

func (f *wiredFixture) deps() agentDeps {
	return agentDeps{
		pollInterval:   f.pollInterval,
		samplerOptions: []host.Option{host.WithReader(fakeLoad()), host.WithInterval(5 * time.Millisecond)},
		layout:         f.layout,
		apiBaseURL:     f.gh.srv.URL,
		clock:          agentClock{Now: f.clock.Now, After: f.clock.After, NewTimer: f.clock.NewTimer},
		stateOptions:   f.stateOptions,
		runners:        func(ghauth.TokenSource) reconcile.Runners { return f.runners },
		services:       f.services,
		doctor:         f.doctor,
		listenLAN:      f.listenLAN,
		roomFile:       f.roomFile,
	}
}

// start は、この fixture のマシンで `pochi agent` を動かし、待ち受けを始めるまで待つ。テストが終わると止める。
func (f *wiredFixture) start(extra ...string) *testAgent {
	f.t.Helper()
	a := &testAgent{t: f.t, inbox: filepath.Join(f.layout.DataDir, "hooks", "inbox"), stderr: &lockedBuffer{}, code: make(chan int, 1)}
	args := append([]string{"--listen", "127.0.0.1:0", "--hook-inbox", a.inbox}, extra...)
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	stdoutR, stdoutW := io.Pipe()
	deps := f.deps()
	go func() {
		a.code <- agentMain(ctx, deps, args, stdoutW, a.stderr)
		stdoutW.Close()
	}()
	f.t.Cleanup(func() {
		stop()
		_, _ = io.Copy(io.Discard, stdoutR)
	})
	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil {
		f.t.Fatalf("待ち受けを始めなかった: %v (stderr: %s)", err, a.stderr.String())
	}
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[2], "http://127.0.0.1:") {
		f.t.Fatalf("待ち受けの表示を読めない: %q", line)
	}
	a.url = fields[2]
	return a
}

// getState は GET /v1/state を読む。スキーマに合うことも確かめる。
func (a *testAgent) getState(s *eventStream) (protocol.Snapshot, string) {
	a.t.Helper()
	resp, err := http.Get(a.url + "/v1/state")
	if err != nil {
		a.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if problems := s.schema.ValidateStrict(body); resp.StatusCode != http.StatusOK || len(problems) > 0 {
		a.t.Fatalf("GET /v1/state = %d %s: %v", resp.StatusCode, body, problems)
	}
	var snap protocol.Snapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		a.t.Fatal(err)
	}
	return snap, string(body)
}

// getDisplay は GET /v1/display/display.json の状態と本文を返す。
func (a *testAgent) getDisplay() (int, string) {
	a.t.Helper()
	resp, err := http.Get(a.url + "/v1/display/display.json")
	if err != nil {
		a.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(body)
}

// stopped は、エージェントを止めて正常に終わることを確かめる。
func (a *testAgent) stopped() {
	a.t.Helper()
	a.stop()
	select {
	case code := <-a.code:
		if code != exitOK {
			a.t.Errorf("終了コード = %d (stderr: %s)", code, a.stderr.String())
		}
	case <-time.After(10 * time.Second):
		a.t.Fatalf("止めても戻らない (stderr: %s)", a.stderr.String())
	}
}

func synced(revision string, runners int) func(protocol.Snapshot) bool {
	return func(snap protocol.Snapshot) bool {
		return snap.Sync.Status == protocol.SyncOK && snap.Sync.Revision != nil && *snap.Sync.Revision == revision && len(snap.Runners) == runners
	}
}

// マシン側の設定があると、設定リポジトリを取り込み、マシンの名前・sync・runners が snapshot に載り、
// 設定どおりにランナーを登録する。count を増やした設定が入ると、足りない分を登録する。
func TestAgentWiredSyncsConfigAndReconciles(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()

	first := s.until("同期して構成が揃う", synced(commitSHA("a"), 1))
	if first.Machine != (protocol.Machine{ID: "mac-mini-1", DisplayName: "ぽち 1 号"}) {
		t.Errorf("machine = %+v", first.Machine)
	}
	if first.Sync.CheckedAt == nil {
		t.Error("sync.checkedAt が null")
	}
	// マシン側の設定があれば API でランナーを見るので、runnerList を載せる (#251)
	if first.RunnerList == nil {
		t.Error("runnerList が null")
	}
	// last-known-good は、pochi init が用意した置き場 (service.Layout.ConfigDir) に書く (#98)
	if _, err := os.Stat(filepath.Join(f.layout.ConfigDir, "current")); err != nil {
		t.Errorf("last-known-good が設定の置き場に無い: %v", err)
	}
	// GitHub の一覧にはまだ載っていないので、接続は確かめていない (unknown)。確かめた空き (idle) には見せない (#251)
	if r := first.Runners[0]; r.Name != "mac-mini-1-1" || r.Scope != "org:mylab" || r.Status != protocol.RunnerUnknown {
		t.Errorf("runners = %+v", first.Runners)
	}
	added := f.runners.addedSpecs()
	if len(added) != 1 || added[0].MachineID != "mac-mini-1" || added[0].Scope != "org:mylab" || !slices.Equal(added[0].Labels, []string{"latex"}) {
		t.Errorf("登録したランナー = %+v", added)
	}
	if got := f.services.installedNames(); !slices.Equal(got, []string{"mac-mini-1-1"}) {
		t.Errorf("LaunchDaemon に登録したランナー = %q", got)
	}
	// 取り込んだリビジョンの display/ を配る
	if code, body := a.getDisplay(); code != http.StatusOK || body != wiredDisplayJSON {
		t.Errorf("GET /v1/display/display.json = %d %q", code, body)
	}

	// 設定が変わらなくても (304)、確かめた時刻は進む。合図は中身が変わったときにしか届かないので、周期ごとの読み直しが写す
	s.until("sync.checkedAt が進む", func(snap protocol.Snapshot) bool {
		return snap.Sync.CheckedAt != nil && snap.Sync.CheckedAt.After(*first.Sync.CheckedAt)
	})

	// API で見たランナーの状態が載る (hook が無くても offline が分かる)
	f.gh.set(func() {
		f.gh.runners = []map[string]any{{"id": 1, "name": "mac-mini-1-1", "os": "macOS", "status": "offline", "busy": false}}
	})
	offline := s.until("offline", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerOffline
	})
	if offline.State != protocol.Offline {
		t.Errorf("state = %q", offline.State)
	}

	// count を増やす
	f.gh.push(t, commitSHA("b"), wiredConfig(mylabRunners(2)))
	second := s.until("新しい設定で構成が揃う", synced(commitSHA("b"), 2))
	if second.Runners[1].Name != "mac-mini-1-2" {
		t.Errorf("runners = %+v", second.Runners)
	}
	if got := f.services.installedNames(); !slices.Equal(got, []string{"mac-mini-1-1", "mac-mini-1-2"}) {
		t.Errorf("LaunchDaemon に登録したランナー = %q", got)
	}
	if got := len(f.runners.addedSpecs()); got != 2 {
		t.Errorf("登録した回数 = %d", got)
	}

	// 秘密は、ログにも snapshot にも出ない
	_, body := a.getState(s)
	for name, text := range map[string]string{"ログ": a.stderr.String(), "snapshot": body} {
		if strings.Contains(text, wiredToken) || strings.Contains(text, "PRIVATE KEY") {
			t.Errorf("%s に秘密が出ている: %s", name, text)
		}
	}
	check(t, "stderr", a.stderr.String(), "設定リポジトリ mylab/pochi-config-mac-mini-1 の main と同期します")
	a.stopped()
}

// 部品の合図だけで (周期ごとの読み直しが無くても)、設定の変更が snapshot とランナーの構成まで届く。
func TestAgentWiredFollowsSignals(t *testing.T) {
	f := newWiredFixture(t)
	// 受け口を見る周期 (と、そこでの読み直し) は、起動直後の 1 回きりにする
	f.pollInterval = time.Hour
	a := f.start()
	s := a.events()
	if _, err := s.next(); err != nil {
		t.Fatal(err)
	}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	s.until("同期して構成が揃う", synced(commitSHA("a"), 1))
	f.gh.push(t, commitSHA("b"), wiredConfig(mylabRunners(2)))
	s.until("新しい設定で構成が揃う", synced(commitSHA("b"), 2))
	f.gh.set(func() {
		f.gh.runners = []map[string]any{
			{"id": 1, "name": "mac-mini-1-1", "os": "macOS", "status": "online", "busy": false},
			{"id": 2, "name": "mac-mini-1-2", "os": "macOS", "status": "offline", "busy": false},
		}
	})
	s.until("offline", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 2 && snap.Runners[0].Status == protocol.RunnerIdle && snap.Runners[1].Status == protocol.RunnerOffline
	})
	a.stopped()
}

// clearListedRunner は、登録した1台が一覧に載り、消したあとの一覧も届いてから、消した時刻を返す。
// synced だけでは登録前の空の一覧が残り得る (#380)。消す前の idle も、作り直した結果と取り違えないよう読み切る。
func (f *wiredFixture) clearListedRunner(s *eventStream) time.Time {
	f.t.Helper()
	f.clock.Advance(time.Minute)
	s.until("登録したランナーが一覧に載る", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerIdle
	})
	cleared := f.clock.Now()
	f.gh.set(func() { f.gh.runners = nil })
	f.clock.Advance(time.Minute)
	s.until("ランナーが一覧から消えて猶予に入る", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerUnknown &&
			snap.RunnerList != nil && snap.RunnerList.CheckedAt != nil && snap.RunnerList.CheckedAt.After(cleared)
	})
	return cleared
}

// GitHub の一覧から消えたランナー (14 日つながらなかった、など) は、猶予のあと、登録を解除せずに片付けて
// 同じ名前で登録し直す (docs/decisions/0035)。
func TestAgentWiredRecreatesRunnerMissingFromGitHub(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	s.until("同期して構成が揃う", synced(commitSHA("a"), 1))

	cleared := f.clearListedRunner(s)
	// 猶予 (10 分) は、時計を飛ばして過ぎる
	stop := f.fastForward(a)
	recreated := s.until("作り直して一覧に戻る", func(snap protocol.Snapshot) bool {
		return synced(commitSHA("a"), 1)(snap) && len(f.runners.addedSpecs()) == 2 && snap.Runners[0].Status == protocol.RunnerIdle
	})
	stop()
	checkWaitedMissingAfter(t, recreated, cleared)
	f.runners.mu.Lock()
	forgotten, removed := slices.Clone(f.runners.forgotten), slices.Clone(f.runners.removed)
	f.runners.mu.Unlock()
	if !slices.Equal(forgotten, []string{"mac-mini-1-1"}) || len(removed) != 0 {
		t.Errorf("手元だけ片付けたランナー = %q、登録を解除したランナー = %q", forgotten, removed)
	}
	check(t, "stderr", a.stderr.String(), "ランナー mac-mini-1-1 を削除しました (missing)")
	a.stopped()
}

// 作り直せない間 (ここでは LaunchDaemon を外すのに管理者が要る)、消えたランナーは offline に見せ、
// ジョブ待ち (idle) には見せない。
func TestAgentWiredShowsMissingRunnerOffline(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	s.until("同期して構成が揃う", synced(commitSHA("a"), 1))

	f.services.setErr(fmt.Errorf("sudo が許していない: %w", reconcile.ErrNeedsAdmin))
	cleared := f.clearListedRunner(s)
	// 猶予 (10 分) は、時計を飛ばして過ぎる
	stop := f.fastForward(a)
	snap := s.until("消えたランナーが offline になる", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerOffline
	})
	stop()
	checkWaitedMissingAfter(t, snap, cleared)
	if snap.Sync.Status != protocol.SyncError {
		t.Errorf("sync.status = %q", snap.Sync.Status)
	}
	if got := len(f.runners.addedSpecs()); got != 1 {
		t.Errorf("登録した回数 = %d", got)
	}
	a.stopped()
}

// 合図が届かなくても (ランナーの一覧の中身も、設定も変わらない間)、API で見たランナーの状態は周期ごとに写し直す。
// 写し直さないと、状態モデルは古くなった一覧を使わなくなり、offline のランナーが idle に戻ってしまう。
func TestAgentWiredKeepsRunnerStatusFresh(t *testing.T) {
	f := newWiredFixture(t)
	const staleAfter = 3 * time.Minute
	f.stateOptions = state.Options{RunnerStaleAfter: staleAfter}
	// 設定の同期は最初の 1 回きりにして、合図が続かないようにする
	f.gh.push(t, commitSHA("a"), wiredConfigEvery("24h", mylabRunners(1)))
	f.gh.set(func() {
		f.gh.runners = []map[string]any{{"id": 1, "name": "mac-mini-1-1", "os": "macOS", "status": "offline", "busy": false}}
	})
	a := f.start()
	s := a.events()
	isOffline := func(snap protocol.Snapshot) bool {
		return synced(commitSHA("a"), 1)(snap) && snap.Runners[0].Status == protocol.RunnerOffline
	}
	s.until("offline", isOffline)

	// 一覧を使わなくなる長さより長く待つ (早送りの時計で 5 分。実時間では 1.5 秒)
	time.Sleep((staleAfter + 2*time.Minute) / clockScale)
	for deadline := time.Now().Add(5 * time.Second); ; {
		snap, _ := a.getState(s)
		if isOffline(snap) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("offline のままでない: %+v", snap.Runners)
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.stopped()
}

// hook の開始・終了を API で補い、ジョブ名・URL と結果が snapshot に載る。結果が分かると、一瞬の状態が出る。
func TestAgentWiredCompletesJobsFromAPI(t *testing.T) {
	f := newWiredFixture(t)
	// 一瞬の状態を、テストが読むまで出したままにする
	f.stateOptions = state.Options{ResultFor: 24 * time.Hour, ConclusionWait: 24 * time.Hour}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	// 登録したランナーは GitHub の一覧に載る。一覧を読む時機は通信の速さで変わるので、空きを確かめるまで待ってから始める (#307)
	s.until("同期して構成が揃い、一覧で空きを確かめる", func(snap protocol.Snapshot) bool {
		return synced(commitSHA("a"), 1)(snap) && snap.Runners[0].Status == protocol.RunnerIdle
	})

	const jobURL = "https://github.example/mylab/paper/actions/runs/1/job/11"
	started := f.clock.Now()
	job := map[string]any{
		"id": 11, "run_id": 1, "name": "latex (a4)", "html_url": jobURL, "status": "in_progress", "conclusion": nil,
		"started_at": started.UTC().Format(time.RFC3339), "completed_at": nil, "runner_name": "mac-mini-1-1",
	}
	f.gh.set(func() { f.gh.jobs["mylab/paper/1/1"] = []map[string]any{job} })
	f.gh.setBusy(t, "mac-mini-1-1", true)
	a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, started))

	running := s.until("ジョブ名が載る", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Job != nil && snap.Runners[0].Job.Job != nil
	})
	r := running.Runners[0]
	if r.Status != protocol.RunnerBusy || *r.Job.Job != "latex (a4)" || r.Job.URL == nil || *r.Job.URL != jobURL || r.Job.Actor != "alice" {
		t.Errorf("runners[0] = %+v (job %+v)", r, r.Job)
	}

	completed := f.clock.Now()
	done := map[string]any{}
	for k, v := range job {
		done[k] = v
	}
	done["status"], done["conclusion"], done["completed_at"] = "completed", "success", completed.UTC().Format(time.RFC3339)
	f.gh.set(func() { f.gh.jobs["mylab/paper/1/1"] = []map[string]any{done} })
	f.gh.setBusy(t, "mac-mini-1-1", false)
	a.appendHook("mac-mini-1-1", hookLine("completed", "mac-mini-1-1", 1, completed))

	success := s.until("結果が載る", func(snap protocol.Snapshot) bool {
		return len(snap.Recent) == 1 && snap.Recent[0].Conclusion != nil
	})
	if *success.Recent[0].Conclusion != protocol.ConclusionSuccess || success.Recent[0].Actor != "alice" {
		t.Errorf("recent = %+v", success.Recent)
	}
	if success.State != protocol.Success {
		t.Errorf("結果が分かった直後は success のはず: %q", success.State)
	}
	// 終わったので busy ではない。一覧で空きを確かめてある
	if success.Runners[0].Status != protocol.RunnerIdle {
		t.Errorf("runners = %+v", success.Runners)
	}
	a.stopped()
}

// 使えない設定では、error を出して動き続ける。直れば ok に戻る。
func TestAgentWiredReportsUnusableConfig(t *testing.T) {
	isError := func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError }

	t.Run("設定が壊れている", func(t *testing.T) {
		f := newWiredFixture(t)
		f.gh.push(t, commitSHA("a"), map[string]string{"pochi.yaml": "version: 1\nid: mac-mini-1\n"})
		a := f.start()
		s := a.events()
		broken := s.until("error", isError)
		if broken.State != protocol.Error || broken.Sync.Revision != nil || broken.Machine.ID != "mac-mini-1" {
			t.Errorf("snapshot = %+v", broken)
		}
		// hook の状態は配り続ける
		a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, f.clock.Now()))
		s.until("busy", func(snap protocol.Snapshot) bool {
			return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerBusy
		})
		check(t, "stderr", a.stderr.String(), "設定を同期できません: ")
		// 直したコミットが入ると復帰する
		f.gh.push(t, commitSHA("b"), wiredConfig(" []"))
		s.until("ok", func(snap protocol.Snapshot) bool {
			return snap.Sync.Status == protocol.SyncOK && snap.Machine.DisplayName == "ぽち 1 号"
		})
		// ログだけを見る人にも、戻ったことが分かる (#100)
		check(t, "stderr", a.stderr.String(), "設定を同期できるようになりました")
		a.stopped()
	})

	t.Run("別のマシンの設定", func(t *testing.T) {
		f := newWiredFixture(t)
		other := wiredConfig(mylabRunners(1))
		other["pochi.yaml"] = strings.Replace(other["pochi.yaml"], "id: mac-mini-1", "id: mac-mini-2", 1)
		f.gh.push(t, commitSHA("a"), other)
		a := f.start()
		s := a.events()
		// 取得はできている (checkedAt が入る) のに、使わない
		rejected := s.until("error", func(snap protocol.Snapshot) bool { return isError(snap) && snap.Sync.CheckedAt != nil })
		if rejected.Sync.Revision != nil {
			t.Errorf("使っていない設定のリビジョンが載っている: %q", *rejected.Sync.Revision)
		}
		if rejected.Machine != (protocol.Machine{ID: "mac-mini-1", DisplayName: "mac-mini-1"}) {
			t.Errorf("machine = %+v", rejected.Machine)
		}
		if code, _ := a.getDisplay(); code != http.StatusNotFound {
			t.Errorf("別のマシンの display/ を配っている: %d", code)
		}
		check(t, "stderr", a.stderr.String(), `設定を同期できません: configsync: このマシンでは使えない設定: machine: 設定リポジトリの設定がこのマシンのものでない: pochi.yaml の id が "mac-mini-2"`)

		// このマシンの設定に直ると、そこから構成を揃える。それまでは 1 つも登録していない
		f.gh.push(t, commitSHA("b"), wiredConfig(mylabRunners(1)))
		s.until("ok", synced(commitSHA("b"), 1))
		if got := f.runners.addedSpecs(); len(got) != 1 || got[0].MachineID != "mac-mini-1" {
			t.Errorf("登録したランナー = %+v", got)
		}
		a.stopped()
	})

	// このマシンの設定で動いているところへ別のマシンの設定が来ても、直前の設定のまま構成を保つ (#55)
	t.Run("このマシンの設定のあとに別のマシンの設定", func(t *testing.T) {
		f := newWiredFixture(t)
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		s.until("ok", synced(commitSHA("a"), 1))

		other := wiredConfig(mylabRunners(2))
		other["pochi.yaml"] = strings.Replace(other["pochi.yaml"], "id: mac-mini-1", "id: mac-mini-2", 1)
		f.gh.push(t, commitSHA("b"), other)
		kept := s.until("error で、a のまま", func(snap protocol.Snapshot) bool {
			return isError(snap) && snap.Sync.Revision != nil && *snap.Sync.Revision == commitSHA("a")
		})
		if kept.Machine.DisplayName != "ぽち 1 号" || len(kept.Runners) != 1 {
			t.Errorf("snapshot = %+v", kept)
		}
		if code, _ := a.getDisplay(); code != http.StatusOK {
			t.Errorf("直前の設定の display/ を配っていない: %d", code)
		}
		if got := f.services.installedNames(); len(got) != 1 {
			t.Errorf("別のマシンの設定で構成を変えた: %q", got)
		}

		// このマシンの設定に直ると、そこから揃える
		f.gh.push(t, commitSHA("c"), wiredConfig(mylabRunners(2)))
		s.until("ok", synced(commitSHA("c"), 2))
		a.stopped()
	})

	t.Run("別の organization を指す項目", func(t *testing.T) {
		f := newWiredFixture(t)
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)+"\n  - scope: org:elsewhere\n    count: 2"))
		a := f.start()
		s := a.events()
		// mylab の項目だけを反映し、反映できない項目があることを error で知らせる
		partial := s.until("error で、mylab の分は揃う", func(snap protocol.Snapshot) bool {
			return isError(snap) && len(snap.Runners) == 1 && len(f.services.installedNames()) == 1
		})
		if partial.Sync.Revision == nil || *partial.Sync.Revision != commitSHA("a") || partial.Runners[0].Scope != "org:mylab" {
			t.Errorf("snapshot = %+v", partial)
		}
		check(t, "stderr", a.stderr.String(), "runners[1].scope (org:elsewhere)")

		f.gh.push(t, commitSHA("b"), wiredConfig(mylabRunners(1)))
		s.until("ok", synced(commitSHA("b"), 1))
		for _, spec := range f.runners.addedSpecs() {
			if spec.Scope != "org:mylab" {
				t.Errorf("別の organization へ登録しようとした: %+v", spec)
			}
		}
		if got := len(f.runners.addedSpecs()); got != 1 {
			t.Errorf("登録した回数 = %d", got)
		}
		a.stopped()
	})

	t.Run("LaunchDaemon を操作できない", func(t *testing.T) {
		f := newWiredFixture(t)
		f.services.setErr(fmt.Errorf("%w: sudoers が無い", reconcile.ErrNeedsAdmin))
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		// 設定の同期は済んでいる (リビジョンが載る) が、構成を揃えられないので error
		stuck := s.until("error", func(snap protocol.Snapshot) bool { return isError(snap) && snap.Sync.Revision != nil })
		if stuck.State != protocol.Error {
			t.Errorf("state = %q", stuck.State)
		}
		f.services.setErr(nil)
		s.until("ok", synced(commitSHA("a"), 1))
		a.stopped()
	})
}

// #149: 設定に別の organization を指す項目がある間は、ランナーを減らす操作 (削除・作り直し) を保留する。
// scope の書き間違い 1 つで、動いているランナーを全台消さない。誤記を直したリビジョンが届けば、そのまま反映を再開する。
func TestAgentWiredHoldsRemovalsOnScopeMismatch(t *testing.T) {
	isError := func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError }
	const holdLog = "ランナー mac-mini-1-1 は消さずに残します"
	// settled は、b のリビジョンで error になり、保留を記録した (か、保留せずに消してしまった) ことを確かめる
	settled := func(f *wiredFixture, a *testAgent, added int) func(protocol.Snapshot) bool {
		return func(snap protocol.Snapshot) bool {
			return isError(snap) && snap.Sync.Revision != nil && *snap.Sync.Revision == commitSHA("b") &&
				len(f.runners.addedSpecs()) >= added &&
				(strings.Contains(a.stderr.String(), holdLog) || len(f.runners.removedNames()) > 0)
		}
	}
	noRemovals := func(t *testing.T, f *wiredFixture) {
		t.Helper()
		if got := f.runners.removedNames(); len(got) != 0 {
			t.Errorf("ランナーを消した: %q", got)
		}
		if got := f.services.uninstalledNames(); len(got) != 0 {
			t.Errorf("LaunchDaemon を外した: %q", got)
		}
	}

	t.Run("唯一の scope を書き間違える", func(t *testing.T) {
		f := newWiredFixture(t)
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		s.until("ok", synced(commitSHA("a"), 1))

		f.gh.push(t, commitSHA("b"), wiredConfig("\n  - scope: org:mylba\n    count: 1\n    labels: [latex]"))
		held := s.until("error で、保留する", settled(f, a, 1))
		noRemovals(t, f)
		if len(held.Runners) != 1 || held.Runners[0].Name != "mac-mini-1-1" {
			t.Errorf("runners = %+v", held.Runners)
		}
		check(t, "stderr", a.stderr.String(), "runners[0].scope (org:mylba)")
		// 周期を重ねても消さない (保留の記録は 1 回だけ)
		time.Sleep(3 * reconcile.DefaultInterval / clockScale)
		noRemovals(t, f)
		if n := strings.Count(a.stderr.String(), holdLog); n != 1 {
			t.Errorf("保留の記録 = %d 回", n)
		}

		// 直したリビジョンが届けば、そのまま ok に戻る。ランナーは作り直さない
		f.gh.push(t, commitSHA("c"), wiredConfig(mylabRunners(1)))
		s.until("ok", synced(commitSHA("c"), 1))
		noRemovals(t, f)
		if got := len(f.runners.addedSpecs()); got != 1 {
			t.Errorf("登録した回数 = %d", got)
		}
		a.stopped()
	})

	t.Run("正しい項目と書き間違えた項目が混ざる", func(t *testing.T) {
		f := newWiredFixture(t)
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		s.until("ok", synced(commitSHA("a"), 1))

		// mylab の項目は形を変えて 2 台に増やす。latex のランナーは書き間違えた項目のものなので、残す
		f.gh.push(t, commitSHA("b"), wiredConfig("\n  - scope: org:mylab\n    count: 2\n    labels: [gpu]\n  - scope: org:mylba\n    count: 1\n    labels: [latex]"))
		s.until("error で、mylab の空いた枠だけ埋まる", func(snap protocol.Snapshot) bool {
			return settled(f, a, 2)(snap) && len(snap.Runners) == 2
		})
		noRemovals(t, f)
		added := f.runners.addedSpecs()
		if len(added) != 2 || added[1].Scope != "org:mylab" || !slices.Equal(added[1].Labels, []string{"gpu"}) {
			t.Errorf("登録したランナー = %+v", added)
		}
		if got := f.services.installedNames(); !slices.Equal(got, []string{"mac-mini-1-1", "mac-mini-1-2"}) {
			t.Errorf("LaunchDaemon に登録したランナー = %q", got)
		}
		a.stopped()
	})

	t.Run("明示的に runners: [] にする", func(t *testing.T) {
		f := newWiredFixture(t)
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		s.until("ok", synced(commitSHA("a"), 1))

		// 反映できない項目は無いので、これまでどおりすべて外す
		f.gh.push(t, commitSHA("b"), wiredConfig(" []"))
		s.until("ok で、ランナーが無い (か、保留した)", func(snap protocol.Snapshot) bool {
			return synced(commitSHA("b"), 0)(snap) || strings.Contains(a.stderr.String(), "消さずに残します")
		})
		if got := f.runners.removedNames(); !slices.Equal(got, []string{"mac-mini-1-1"}) {
			t.Errorf("消したランナー = %q", got)
		}
		if strings.Contains(a.stderr.String(), "消さずに残します") {
			t.Errorf("保留した: %s", a.stderr.String())
		}
		a.stopped()
	})
}

// マシン側の設定が無ければ、GitHub へは行かず、hook と負荷だけを配る (従来どおり)。
func TestAgentWithoutMachineFile(t *testing.T) {
	f := newWiredFixture(t)
	if err := os.Remove(f.layout.MachineFile); err != nil {
		t.Fatal(err)
	}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	first, err := s.next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Machine.ID != "" || first.Sync.Status != protocol.SyncSyncing || first.State != protocol.Syncing {
		t.Errorf("最初の snapshot = %+v", first)
	}
	a.appendHook("r1", hookLine("started", "r1", 1, f.clock.Now()))
	s.until("busy", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerBusy
	})
	check(t, "stderr", a.stderr.String(), "マシン側の設定がありません (pochi init が済んでいません)。job hook と負荷だけを配ります")
	a.stopped()
	if got := f.gh.requestCount(); got != 0 {
		t.Errorf("GitHub へ %d 回問い合わせた", got)
	}
	if got := len(f.runners.addedSpecs()); got != 0 {
		t.Errorf("ランナーを %d 回登録した", got)
	}
}

// マシン側の設定が壊れていても落ちずに、error を出して hook と負荷を配る。
func TestAgentWithBrokenMachineFile(t *testing.T) {
	f := newWiredFixture(t)
	if err := os.WriteFile(f.layout.MachineFile, []byte(`{"version":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := f.start()
	s := a.events()
	first, err := s.next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Sync.Status != protocol.SyncError || first.State != protocol.Error {
		t.Errorf("最初の snapshot = %+v", first)
	}
	check(t, "stderr", a.stderr.String(), "マシン側の設定を読めません")
	a.stopped()
	if got := f.gh.requestCount(); got != 0 {
		t.Errorf("GitHub へ %d 回問い合わせた", got)
	}
}

// requestsTo は、GitHub へ request (「GET /orgs/mylab/installation」の形) を送った回数を返す。
func (g *fakeAgentGitHub) requestsTo(request string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, r := range g.requests {
		if r == request {
			n++
		}
	}
	return n
}

// retryCycles は、マシン側の設定の読み直しが何周期か回るのを待つ (読み直しの 30 秒は、scaledClock では 0.15 秒)。
func retryCycles(n int) {
	time.Sleep(time.Duration(n) * machineRetryInterval / clockScale)
}

// 起動時に読めなかったマシン側の設定は、30 秒ごとに読み直し、直ったら同期を始める (#148)。
// 失敗している間も hook と負荷を配り、同じ失敗は 1 回だけ記録し、配線は 1 度しか起こさない。
func TestAgentRetriesUnreadableMachineFile(t *testing.T) {
	t.Run("壊れた machine.json を直す", func(t *testing.T) {
		f := newWiredFixture(t)
		if err := os.WriteFile(f.layout.MachineFile, []byte(`{"version":99}`), 0o644); err != nil {
			t.Fatal(err)
		}
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		s.until("error", func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError })
		// 読み直している間も、hook は配る
		a.appendHook("r1", hookLine("started", "r1", 1, f.clock.Now()))
		s.until("busy", func(snap protocol.Snapshot) bool {
			return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerBusy
		})
		retryCycles(4)
		if got := f.gh.requestCount(); got != 0 {
			t.Errorf("直す前に GitHub へ %d 回問い合わせた", got)
		}
		if got := strings.Count(a.stderr.String(), "マシン側の設定を読めません"); got != 1 {
			t.Errorf("読めないことを %d 回記録した (stderr: %s)", got, a.stderr.String())
		}

		// 直すときに、別の端末から見せるポートも書く。待ち受けは起動時にしか開かないので、案内だけを出す
		f.machine.LANPort = 27700
		if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
			t.Fatal(err)
		}
		s.until("ok", func(snap protocol.Snapshot) bool {
			return snap.Sync.Status == protocol.SyncOK && snap.Sync.Revision != nil && *snap.Sync.Revision == commitSHA("a")
		})
		if code, body := a.getDisplay(); code != http.StatusOK || body != wiredDisplayJSON {
			t.Errorf("display.json = %d %q", code, body)
		}
		retryCycles(4)
		stderr := a.stderr.String()
		if got := strings.Count(stderr, "として、設定リポジトリ mylab/pochi-config-mac-mini-1 の main と同期します"); got != 1 {
			t.Errorf("同期を %d 回始めた (stderr: %s)", got, stderr)
		}
		if got := f.gh.requestsTo("GET /orgs/mylab/installation"); got != 1 {
			t.Errorf("インストール ID を %d 回引いた (配線を作り直している)", got)
		}
		check(t, "stderr", stderr, "マシン側の設定を読み直し、設定の同期を始めます")
		check(t, "stderr", stderr, "別の端末からの閲覧 (ポート 27700) は、エージェントを起こし直すと有効になります")
		a.stopped()
	})

	t.Run("同期を始められない", func(t *testing.T) {
		f := newWiredFixture(t)
		// 設定の置き場を作れないので、配線を作れない
		if err := os.WriteFile(f.layout.ConfigDir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		s := a.events()
		s.until("error", func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError })
		retryCycles(4)
		if got := strings.Count(a.stderr.String(), "設定の同期を始められません"); got != 1 {
			t.Errorf("同期を始められないことを %d 回記録した (stderr: %s)", got, a.stderr.String())
		}
		if err := os.Remove(f.layout.ConfigDir); err != nil {
			t.Fatal(err)
		}
		s.until("ok", synced(commitSHA("a"), 1))
		a.stopped()
	})
}

// 読み直すのは、読めなかったときだけ。--config-dir を付けたときと、machine.json が無い (pochi init の前) ときは、
// あとで machine.json が置かれても読み直さず、GitHub へは行かない (docs/decisions/0026)。
func TestAgentDoesNotRetryMachineFile(t *testing.T) {
	t.Run("--config-dir", func(t *testing.T) {
		f := newWiredFixture(t)
		if err := os.WriteFile(f.layout.MachineFile, []byte(`{"version":99}`), 0o644); err != nil {
			t.Fatal(err)
		}
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		configDir := filepath.Join(t.TempDir(), "config")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		local := "version: 1\nid: dev-mac\ngithub:\n  app_id: 1\nrunners: []\n"
		if err := os.WriteFile(filepath.Join(configDir, config.FileName), []byte(local), 0o600); err != nil {
			t.Fatal(err)
		}
		a := f.start("--config-dir", configDir)
		retryCycles(2)
		if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
			t.Fatal(err)
		}
		retryCycles(4)
		a.stopped()
		if got := f.gh.requestCount(); got != 0 {
			t.Errorf("GitHub へ %d 回問い合わせた", got)
		}
	})

	t.Run("machine.json が無い", func(t *testing.T) {
		f := newWiredFixture(t)
		if err := os.Remove(f.layout.MachineFile); err != nil {
			t.Fatal(err)
		}
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
		a := f.start()
		retryCycles(2)
		if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
			t.Fatal(err)
		}
		retryCycles(4)
		a.stopped()
		if got := f.gh.requestCount(); got != 0 {
			t.Errorf("GitHub へ %d 回問い合わせた", got)
		}
		if stderr := a.stderr.String(); strings.Contains(stderr, "と同期します") {
			t.Errorf("同期を始めた (stderr: %s)", stderr)
		}
	})
}

// --config-dir を渡すと、マシン側の設定があっても GitHub とは同期しない。
func TestAgentConfigDirWinsOverMachineFile(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	configDir := filepath.Join(t.TempDir(), "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	local := "version: 1\nid: dev-mac\ngithub:\n  app_id: 1\nrunners: []\n"
	if err := os.WriteFile(filepath.Join(configDir, config.FileName), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	a := f.start("--config-dir", configDir)
	s := a.events()
	first, err := s.next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Machine.ID != "dev-mac" || first.Sync.Status != protocol.SyncOK || first.Sync.Revision != nil {
		t.Errorf("最初の snapshot = %+v", first)
	}
	check(t, "stderr", a.stderr.String(), "--config-dir の設定を使います")
	a.stopped()
	if got := f.gh.requestCount(); got != 0 {
		t.Errorf("GitHub へ %d 回問い合わせた", got)
	}
}

// 秘密鍵が無くても落ちない。error を出して hook を配り続け、鍵が置かれると同期を始める。
func TestAgentWiredWithoutKey(t *testing.T) {
	f := newWiredFixture(t)
	if err := os.Remove(f.keyPath()); err != nil {
		t.Fatal(err)
	}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	blocked := s.until("error", func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError })
	if blocked.Machine.ID != "mac-mini-1" || blocked.Sync.Revision != nil || blocked.Sync.CheckedAt != nil {
		t.Errorf("snapshot = %+v", blocked)
	}
	// 構成をまだ読めていない間も、hook で見えたランナーは出す
	a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, f.clock.Now()))
	s.until("busy", func(snap protocol.Snapshot) bool {
		return len(snap.Runners) == 1 && snap.Runners[0].Status == protocol.RunnerBusy
	})
	check(t, "stderr", a.stderr.String(), "GitHub のトークンを取れません: ")
	if got := f.gh.requestCount(); got != 0 {
		t.Errorf("鍵が無いのに GitHub へ %d 回問い合わせた", got)
	}

	f.saveKey()
	s.until("ok", synced(commitSHA("a"), 1))
	check(t, "stderr", a.stderr.String(), "GitHub のトークンを取れるようになりました")
	a.stopped()
}

// GitHub に届かない間は、error にはせず (待てば直る) 動き続け、届くようになると同期する。
func TestAgentWiredWhileGitHubIsDown(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.set(func() { f.gh.down = true })
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	// 何度か失敗するまで待つ
	for deadline := time.Now().Add(10 * time.Second); f.gh.requestCount() < 3; {
		if time.Now().After(deadline) {
			t.Fatalf("GitHub へ問い合わせていない (stderr: %s)", a.stderr.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	snap, _ := a.getState(s)
	if snap.Sync.Status != protocol.SyncSyncing || snap.Sync.CheckedAt != nil || snap.Machine.ID != "mac-mini-1" {
		t.Errorf("snapshot = %+v", snap)
	}
	f.gh.set(func() { f.gh.down = false })
	s.until("ok", synced(commitSHA("a"), 1))
	a.stopped()
}

// App が organization に入っていないのは、待っても直らないので error にする。
func TestAgentWiredAppNotInstalled(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.set(func() { f.gh.installed = false })
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	s.until("error", func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError })
	f.gh.set(func() { f.gh.installed = true })
	s.until("ok", synced(commitSHA("a"), 1))
	a.stopped()
}

// App を入れ直すと、インストール ID が替わり、手元のトークンは失効する。起こし直さずに、引き直した ID で同期を続ける (#62)。
func TestAgentWiredAppReinstalled(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	s.until("ok", synced(commitSHA("a"), 1))

	f.gh.set(func() { f.gh.installation = 778 })
	f.gh.push(t, commitSHA("b"), wiredConfig(mylabRunners(2)))
	s.until("入れ直したあとの設定", synced(commitSHA("b"), 2))
	a.stopped()
}

// 鍵が App のものでない (GitHub が JWT を受け付けない) のは、待っても直らないので error にする (#62)。
func TestAgentWiredKeyRejected(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.set(func() { f.gh.badKey = true })
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	s.until("error", func(snap protocol.Snapshot) bool { return snap.Sync.Status == protocol.SyncError })
	check(t, "stderr", a.stderr.String(), "GitHub が App の JWT を受け付けない")
	f.gh.set(func() { f.gh.badKey = false })
	s.until("ok", synced(commitSHA("a"), 1))
	a.stopped()
}

func TestMachineAuth(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	var opens int
	var openErr, keyErr error
	var reported []string
	auth := newMachineAuth(
		func(context.Context) (ghauth.TokenSource, error) {
			opens++
			if openErr != nil {
				return nil, openErr
			}
			return ghauth.StaticToken("dummy"), nil
		},
		func() error { return keyErr },
		func() time.Time { return now },
		func(err error) {
			if err == nil {
				reported = append(reported, "")
				return
			}
			reported = append(reported, err.Error())
		},
	)
	signaled := func() bool {
		select {
		case <-auth.changed:
			return true
		default:
			return false
		}
	}
	ctx := context.Background()

	// GitHub に届かない: 誤りは返すが、待てば直るので blocked にはしない
	openErr = errors.New("connection refused")
	if _, err := auth.Token(ctx); err == nil || auth.Blocked() || signaled() {
		t.Fatalf("届かないとき: err = %v, blocked = %v", err, auth.Blocked())
	}
	// 間隔を空けるまでは、作り直さずに同じ誤りを返す
	now = now.Add(authRetryInterval - time.Second)
	if _, err := auth.Token(ctx); err == nil || opens != 1 {
		t.Fatalf("間隔の中: err = %v, opens = %d", err, opens)
	}
	// 間隔が過ぎたら作り直す。App が入っていないのは、待っても直らない
	now = now.Add(time.Second)
	openErr = fmt.Errorf("%w: mylab", ghauth.ErrNotInstalled)
	if _, err := auth.Token(ctx); !errors.Is(err, ghauth.ErrNotInstalled) || opens != 2 || !auth.Blocked() || !signaled() {
		t.Fatalf("入っていないとき: err = %v, opens = %d, blocked = %v", err, opens, auth.Blocked())
	}
	// 終わる途中で打ち切られた失敗は覚えない (次に呼ばれたら、間隔を待たずに作り直す)
	now = now.Add(authRetryInterval)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	openErr = context.Canceled
	if _, err := auth.Token(canceled); err == nil || opens != 3 {
		t.Fatalf("打ち切り: err = %v, opens = %d", err, opens)
	}
	// 鍵を読めないのも、待っても直らない
	openErr, keyErr = errors.New("ghauth: 秘密鍵を読めない"), errors.New("no such file")
	if _, err := auth.Token(ctx); err == nil || opens != 4 || !auth.Blocked() || signaled() {
		t.Fatalf("鍵が無いとき: err = %v, opens = %d, blocked = %v", err, opens, auth.Blocked())
	}
	// 作れたら、以後は作り直さない
	now = now.Add(authRetryInterval)
	openErr, keyErr = nil, nil
	for range 2 {
		if token, err := auth.Token(ctx); err != nil || token != "dummy" {
			t.Fatalf("Token = %q, %v", token, err)
		}
	}
	if opens != 5 || auth.Blocked() || !signaled() {
		t.Errorf("作れたあと: opens = %d, blocked = %v", opens, auth.Blocked())
	}
	want := []string{"connection refused", "ghauth: App が organization にインストールされていない: mylab", "ghauth: 秘密鍵を読めない", ""}
	if !slices.Equal(reported, want) {
		t.Errorf("記録 = %q, want %q", reported, want)
	}
}

// fakeTokens は、決まった誤りかトークンを返す ghauth.TokenSource。
type fakeTokens struct {
	token string
	err   error
}

func (f *fakeTokens) Token(context.Context) (string, error) { return f.token, f.err }

// 取得元が作り直さないと直らない誤りを返したときの扱い (#62)
func TestMachineAuthRebuildsSource(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	gone := fmt.Errorf("%w: インストール ID 1", ghauth.ErrInstallationNotFound)
	badKey := fmt.Errorf("%w: 401 Bad credentials", ghauth.ErrUnauthorized)

	type world struct {
		auth     *machineAuth
		opened   []*fakeTokens
		next     func() (*fakeTokens, error)
		reported []error
	}
	setup := func(next func() (*fakeTokens, error)) *world {
		w := &world{next: next}
		w.auth = newMachineAuth(
			func(context.Context) (ghauth.TokenSource, error) {
				src, err := w.next()
				if err != nil {
					return nil, err
				}
				w.opened = append(w.opened, src)
				return src, nil
			},
			func() error { return nil }, // 鍵ファイルは読める
			func() time.Time { return now },
			func(err error) { w.reported = append(w.reported, err) },
		)
		return w
	}
	ctx := context.Background()

	t.Run("App を入れ直した", func(t *testing.T) {
		// 1 つ目の取得元 (古いインストール ID) はインストールが無いと返す。引き直した 2 つ目は取れる
		old, renewed := &fakeTokens{token: "old"}, &fakeTokens{token: "new"}
		queue := []*fakeTokens{old, renewed}
		w := setup(func() (*fakeTokens, error) {
			src := queue[0]
			queue = queue[1:]
			return src, nil
		})
		if token, err := w.auth.Token(ctx); err != nil || token != "old" {
			t.Fatalf("Token = %q, %v", token, err)
		}
		old.err = gone
		// 起こし直さずに、同じ呼び出しの中で引き直したトークンを返す
		if token, err := w.auth.Token(ctx); err != nil || token != "new" {
			t.Fatalf("入れ直したあとの Token = %q, %v", token, err)
		}
		if len(w.opened) != 2 || w.auth.Blocked() {
			t.Errorf("作った取得元 = %d 個, blocked = %v", len(w.opened), w.auth.Blocked())
		}
		if len(w.reported) != 3 || !errors.Is(w.reported[1], ghauth.ErrInstallationNotFound) || w.reported[2] != nil {
			t.Errorf("記録 = %v", w.reported)
		}
	})

	t.Run("App を外した", func(t *testing.T) {
		src := &fakeTokens{token: "old"}
		opens := 0
		w := setup(func() (*fakeTokens, error) {
			opens++
			if opens == 1 {
				return src, nil
			}
			return nil, fmt.Errorf("%w: mylab", ghauth.ErrNotInstalled)
		})
		w.auth.Token(ctx)
		src.err = gone
		// 引き直すと、入っていないと分かる。待っても直らない
		if _, err := w.auth.Token(ctx); !errors.Is(err, ghauth.ErrNotInstalled) || !w.auth.Blocked() || opens != 2 {
			t.Fatalf("err = %v, blocked = %v, opens = %d", err, w.auth.Blocked(), opens)
		}
	})

	t.Run("引き直してもインストールが無い", func(t *testing.T) {
		w := setup(func() (*fakeTokens, error) { return &fakeTokens{err: gone}, nil })
		if _, err := w.auth.Token(ctx); !errors.Is(err, ghauth.ErrInstallationNotFound) {
			t.Fatalf("err = %v", err)
		}
		// 作り直すのは 1 度だけ。間隔の中は問い合わせない
		if _, err := w.auth.Token(ctx); err == nil || len(w.opened) != 2 {
			t.Fatalf("間隔の中: err = %v, 作った取得元 = %d 個", err, len(w.opened))
		}
		if w.auth.Blocked() {
			t.Error("入っているかは引き直しで確かめているので、blocked にしない")
		}
	})

	t.Run("鍵が App のものでない", func(t *testing.T) {
		src := &fakeTokens{token: "t", err: badKey}
		w := setup(func() (*fakeTokens, error) { return src, nil })
		if _, err := w.auth.Token(ctx); !errors.Is(err, ghauth.ErrUnauthorized) || !w.auth.Blocked() {
			t.Fatalf("err = %v, blocked = %v", err, w.auth.Blocked())
		}
		select {
		case <-w.auth.changed:
		default:
			t.Error("blocked になったのに知らせが無い")
		}
		// その場では作り直さず、間隔を空ける
		if _, err := w.auth.Token(ctx); err == nil || len(w.opened) != 1 {
			t.Fatalf("間隔の中: err = %v, 作った取得元 = %d 個", err, len(w.opened))
		}
		// 鍵が直れば戻る
		now = now.Add(authRetryInterval)
		src.err = nil
		if token, err := w.auth.Token(ctx); err != nil || token != "t" || w.auth.Blocked() {
			t.Fatalf("直ったあと: Token = %q, %v, blocked = %v", token, err, w.auth.Blocked())
		}
	})

	t.Run("インストール ID を引く段で鍵が通らない", func(t *testing.T) {
		w := setup(func() (*fakeTokens, error) { return nil, badKey })
		// 鍵ファイルは読めても、GitHub が受け付けなければ待っても直らない
		if _, err := w.auth.Token(ctx); !errors.Is(err, ghauth.ErrUnauthorized) || !w.auth.Blocked() {
			t.Fatalf("err = %v, blocked = %v", err, w.auth.Blocked())
		}
	})

	t.Run("一時的な誤りでは作り直さない", func(t *testing.T) {
		src := &fakeTokens{token: "t", err: errors.New("ghauth: インストールトークンを取得できない: 502 Bad Gateway")}
		w := setup(func() (*fakeTokens, error) { return src, nil })
		for range 2 {
			if _, err := w.auth.Token(ctx); err == nil {
				t.Fatal("誤りが返らない")
			}
		}
		if len(w.opened) != 1 || w.auth.Blocked() {
			t.Errorf("作った取得元 = %d 個, blocked = %v", len(w.opened), w.auth.Blocked())
		}
	})
}

func TestOwnRunners(t *testing.T) {
	cfg := &config.Config{ID: "mac-mini-1", Runners: []config.Runner{
		{Scope: "org:mylab", Count: 1},
		{Scope: "org:elsewhere", Count: 2},
		{Scope: "org:MyLab", Count: 3},
	}}
	own, foreign := ownRunners(cfg, "mylab")
	if own == cfg || len(own.Runners) != 2 || own.Runners[0].Count != 1 || own.Runners[1].Count != 3 || own.ID != "mac-mini-1" {
		t.Errorf("own = %+v", own)
	}
	if !slices.Equal(foreign, []string{"runners[1].scope (org:elsewhere)"}) {
		t.Errorf("foreign = %q", foreign)
	}
	if len(cfg.Runners) != 3 {
		t.Errorf("元の設定を書き換えた: %+v", cfg.Runners)
	}
	// 除くものが無ければ、同じポインタを返す (リコンサイルは、設定が替わったことをポインタで見分ける)
	cfg.Runners = cfg.Runners[:1]
	if own, foreign := ownRunners(cfg, "MYLAB"); own != cfg || foreign != nil {
		t.Errorf("own = %p (元は %p), foreign = %q", own, cfg, foreign)
	}
}

// ジョブを実行中かどうかは、snapshot で busy なら Busy、API の一覧を確かめられている間だけ Idle、それ以外は Unknown。
func TestWiringActivity(t *testing.T) {
	f := newWiredFixture(t)
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	deps := f.deps()
	deps.clock = agentClock{Now: clock}
	model := state.New(state.Options{Now: clock})
	w, err := newWiring(deps, f.machine, model, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	const name = "mac-mini-1-1"

	// API の一覧をまだ読めていない: snapshot は idle と出すが、止めてよい根拠にはならない
	model.ApplyHookEvents([]jobhook.Event{
		{Kind: jobhook.Started, At: now.Add(-time.Hour), Runner: name, Repo: "mylab/paper", RunID: 1, RunAttempt: 1},
		{Kind: jobhook.Completed, At: now.Add(-time.Hour + time.Minute), Runner: name, Repo: "mylab/paper", RunID: 1, RunAttempt: 1},
	})
	if snap := model.Snapshot(); len(snap.Runners) != 1 || snap.Runners[0].Status != protocol.RunnerIdle {
		t.Fatalf("runners = %+v", snap.Runners)
	}
	if got := w.activity(name); got != reconcile.ActivityUnknown {
		t.Errorf("一覧を読む前 = %v", got)
	}

	// 一覧を読めた (このランナーは一覧に無くてもよい。登録されていないランナーは、ジョブを受け取らない)
	w.tracker.Poll(context.Background())
	if _, checkedAt := w.tracker.Runners(); checkedAt.IsZero() {
		t.Fatal("ランナーの一覧を読めていない")
	}
	if got := w.activity(name); got != reconcile.ActivityIdle {
		t.Errorf("一覧を読んだあと = %v", got)
	}

	// 境界: ちょうど activityFreshFor までは使い、過ぎたら使わない
	now = now.Add(activityFreshFor)
	if got := w.activity(name); got != reconcile.ActivityIdle {
		t.Errorf("ちょうど %v 後 = %v", activityFreshFor, got)
	}
	now = now.Add(time.Second)
	if got := w.activity(name); got != reconcile.ActivityUnknown {
		t.Errorf("一覧が古くなったあと = %v", got)
	}

	// hook で開始を受けたランナーは、一覧が古くても Busy
	model.ApplyHookEvents([]jobhook.Event{{Kind: jobhook.Started, At: now, Runner: name, Repo: "mylab/paper", RunID: 2, RunAttempt: 1}})
	if got := w.activity(name); got != reconcile.ActivityBusy {
		t.Errorf("実行中 = %v", got)
	}
	if got := w.activity("mac-mini-1-2"); got != reconcile.ActivityUnknown {
		t.Errorf("ほかのランナー = %v", got)
	}
}

// 終了の hook の直後に確かめた一覧が busy なら、状態モデルが hook を信じて idle と出している間も Busy を返す (#151)。
// 終了の hook のあとに、同じランナーが次のジョブを受け取ったときにあたる。表示 (snapshot) は変えない。
// 前のジョブの busy が遅れて残っているだけなら、次に一覧を確かめて idle になるまで (最長で 1 周期) 待つだけで済む。
func TestWiringActivityBusyFromFreshList(t *testing.T) {
	f := newWiredFixture(t)
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	deps := f.deps()
	deps.clock = agentClock{Now: clock}
	model := state.New(state.Options{Now: clock})
	w, err := newWiring(deps, f.machine, model, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	const name = "mac-mini-1-1"
	listed := func(runners ...map[string]any) {
		f.gh.set(func() { f.gh.runners = runners })
	}
	online := func(name string, busy bool) map[string]any {
		return map[string]any{"id": 1, "name": name, "os": "macOS", "status": "online", "busy": busy}
	}
	hook := func(runID int64) {
		model.ApplyHookEvents([]jobhook.Event{
			{Kind: jobhook.Started, At: now.Add(-10 * time.Minute), Runner: name, Repo: "mylab/paper", RunID: runID, RunAttempt: 1},
			{Kind: jobhook.Completed, At: now, Runner: name, Repo: "mylab/paper", RunID: runID, RunAttempt: 1},
		})
	}
	// poll は一覧を確かめ、状態モデルへも写す。一覧を確かめる間隔 (busy を追う間は 15 秒) が過ぎてから呼ぶ
	poll := func() {
		w.tracker.Poll(context.Background())
		w.refresh()
	}
	shown := func() protocol.RunnerStatus {
		for _, r := range model.Snapshot().Runners {
			if r.Name == name {
				return r.Status
			}
		}
		return ""
	}

	// reloads は、この配線をエージェントと同じ形で配り、pochi setup (init の 6 の段) と同じ問い合わせで name を入れ直すかを決める (#248)
	var wire atomic.Pointer[wiring]
	wire.Store(w)
	reloads := func() []string {
		t.Helper()
		return reloadsVia(t, model, wiredActivity(&wire), name)
	}

	// 終了の hook の 25 秒後に確かめた一覧が busy
	hook(1)
	now = now.Add(25 * time.Second)
	listed(online(name, true))
	poll()
	if got := shown(); got != protocol.RunnerIdle {
		t.Errorf("表示 = %q (hook の猶予の間は、hook を信じて idle と出す)", got)
	}
	if got := w.activity(name); got != reconcile.ActivityBusy {
		t.Errorf("終了の hook の直後に一覧が busy = %v", got)
	}
	// #248: 表示は idle でも、pochi setup はこのランナーを入れ直さない
	if got := reloads(); len(got) != 0 {
		t.Errorf("終了の hook の直後に一覧が busy のランナーを入れ直す: %q", got)
	}
	// hook の猶予 (60 秒) を過ぎても、次に確かめるまでは同じ一覧を使う
	now = now.Add(40 * time.Second)
	if got := w.activity(name); got != reconcile.ActivityBusy {
		t.Errorf("hook の猶予を過ぎたあと = %v", got)
	}

	// 一覧が idle に戻ったら Idle
	now = now.Add(time.Minute)
	listed(online(name, false))
	poll()
	if got := w.activity(name); got != reconcile.ActivityIdle {
		t.Errorf("一覧が idle に戻ったあと = %v", got)
	}
	if got := reloads(); !slices.Equal(got, []string{name}) {
		t.Errorf("一覧が idle に戻ったあとに入れ直すもの = %q", got)
	}

	// 境界: busy の一覧は、確かめてからちょうど activityFreshFor までは使い、過ぎたら使わない (従来どおり Unknown)
	now = now.Add(time.Minute)
	hook(2)
	now = now.Add(25 * time.Second)
	listed(online(name, true))
	poll()
	now = now.Add(activityFreshFor)
	if got := shown(); got != protocol.RunnerIdle {
		t.Errorf("表示 = %q", got)
	}
	if got := w.activity(name); got != reconcile.ActivityBusy {
		t.Errorf("busy の一覧を確かめてからちょうど %v 後 = %v", activityFreshFor, got)
	}
	now = now.Add(time.Second)
	if got := w.activity(name); got != reconcile.ActivityUnknown {
		t.Errorf("busy の一覧が古くなったあと = %v", got)
	}
	if got := reloads(); len(got) != 0 {
		t.Errorf("一覧が古く、実行中かが分からないランナーを入れ直す: %q", got)
	}

	// 一覧に無い (登録が消えた) ランナーには効かない。ほかのランナーが busy でも Idle のまま
	listed(online("mac-mini-1-2", true))
	poll()
	if got := w.activity(name); got != reconcile.ActivityIdle {
		t.Errorf("一覧に無いランナー = %v", got)
	}
}

// 作り直しの対象になったランナーでも、終了の hook のあとに API が busy と返している間は、LaunchDaemon を外さずに待ち、
// idle に戻ったら作り直す (#151)。
func TestAgentWiredWaitsForBusyRunnerAfterHook(t *testing.T) {
	f := newWiredFixture(t)
	// 状態モデルが hook を信じて API の busy を隠す間 (既定は 60 秒。早送りの時計では一瞬) を、テストの間じゅう続ける
	f.stateOptions = state.Options{HookGrace: 24 * time.Hour}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	a := f.start()
	s := a.events()
	s.until("同期して構成が揃う", synced(commitSHA("a"), 1))
	const name = "mac-mini-1-1"

	// ジョブを 1 つ終えたあと、API の一覧では busy (次のジョブを受け取った)
	at := f.clock.Now()
	a.appendHook(name, hookLine("started", name, 1, at))
	a.appendHook(name, hookLine("completed", name, 1, at))
	s.until("終了の hook が届く", func(snap protocol.Snapshot) bool { return len(snap.Recent) == 1 })
	listRequests := func() int {
		f.gh.mu.Lock()
		defer f.gh.mu.Unlock()
		n := 0
		for _, r := range f.gh.requests {
			if r == "GET /orgs/mylab/actions/runners" {
				n++
			}
		}
		return n
	}
	f.gh.set(func() {
		f.gh.runners = []map[string]any{{"id": 1, "name": name, "os": "macOS", "status": "online", "busy": true}}
	})
	// 書き換えたあとの一覧を、少なくとも 1 度読み終える
	for before, deadline := listRequests(), time.Now().Add(5*time.Second); listRequests() < before+2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("ランナーの一覧を確かめ直さない")
		}
	}
	snap, _ := a.getState(s)
	if len(snap.Runners) != 1 || snap.Runners[0].Status != protocol.RunnerIdle {
		t.Fatalf("表示は hook を信じて idle のはず: %+v", snap.Runners)
	}

	// labels を変え、作り直しの対象にする
	labeled := "\n  - scope: org:mylab\n    count: 1\n    labels: [latex, tex]"
	f.gh.push(t, commitSHA("b"), wiredConfig(labeled))
	s.until("新しい設定を取り込む", func(snap protocol.Snapshot) bool {
		return snap.Sync.Revision != nil && *snap.Sync.Revision == commitSHA("b")
	})
	// リコンサイルが何周か回るのを待つ (早送りの時計で 1 分)
	time.Sleep(time.Minute / clockScale)
	f.runners.mu.Lock()
	removed, added := slices.Clone(f.runners.removed), len(f.runners.added)
	f.runners.mu.Unlock()
	if len(removed) != 0 || added != 1 {
		t.Fatalf("API が busy の間に作り直した: 削除 %q、登録 %d 回", removed, added)
	}
	if state, _ := f.services.State(context.Background(), name); state != reconcile.ServiceLoaded {
		t.Fatalf("API が busy の間に LaunchDaemon を外した: %v", state)
	}

	// idle に戻ると作り直す
	f.gh.set(func() {
		f.gh.runners = []map[string]any{{"id": 1, "name": name, "os": "macOS", "status": "online", "busy": false}}
	})
	s.until("作り直して揃う", func(snap protocol.Snapshot) bool {
		return synced(commitSHA("b"), 1)(snap) && len(f.runners.addedSpecs()) == 2
	})
	if added := f.runners.addedSpecs(); !slices.Equal(added[1].Labels, []string{"latex", "tex"}) {
		t.Errorf("作り直したランナー = %+v", added[1])
	}
	check(t, "stderr", a.stderr.String(), "ランナー mac-mini-1-1 を削除しました (unlisted)")
	a.stopped()
}

// reloadsVia は、activity を本物のサーバー (この Mac の中の待ち受け) で配り、init の 6 の段と同じ問い合わせ (agentRunnerActivityAt) で
// name を入れ直すかを決め、入れ直すランナーの名前を返す。分からないときに問い合わせ直す間は待たない。
func reloadsVia(t *testing.T, model *state.Model, activity func(string) string, name string) []string {
	t.Helper()
	srv, err := server.New(server.Options{Source: model, Activity: activity})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	c := initCmd{stdout: io.Discard, deps: initDeps{
		runnerActivity: agentRunnerActivityAt("http://" + ln.Addr().String() + server.ActivityPath),
		after: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			ch <- time.Time{}
			return ch
		},
	}}
	plan := servicePlan{runners: []runnerServicePlan{{name: name, reload: true}}}
	c.holdBusyRunners(ctx, &plan)
	return plan.reloads()
}

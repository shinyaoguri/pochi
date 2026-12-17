package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/server"
)

// fakeReleases は、GitHub Releases の偽物。起こしたことを f.calls に残す。
type fakeReleases struct {
	f *setupFixture
	// latest は最新の版。tags は --version で求められる版。
	latest string
	tags   []string
	old    []string
	// listErr はリリースを調べるときの誤り、fetchErr は取得の誤り。
	listErr  error
	fetchErr error
}

func (r *fakeReleases) Latest(context.Context) (dist.Release, error) {
	r.f.calls = append(r.f.calls, "latest")
	if r.listErr != nil {
		return dist.Release{}, r.listErr
	}
	return r.release(r.latest), nil
}

// release は、版 v の偽のリリースを返す。old にある版は、配布物の名前が arm64 になる前の古いリリース。
func (r *fakeReleases) release(v string) dist.Release {
	if slices.Contains(r.old, v) {
		return dist.Release{Version: v}
	}
	return dist.Release{Version: v, ArchiveURL: "https://example.invalid/a", ArchiveSize: 10, SumsURL: "https://example.invalid/s", SigURL: "https://example.invalid/sig"}
}

func (r *fakeReleases) Tag(_ context.Context, v string) (dist.Release, error) {
	r.f.calls = append(r.f.calls, "tag "+v)
	if r.listErr != nil {
		return dist.Release{}, r.listErr
	}
	if !slices.Contains(r.tags, v) && v != r.latest {
		return dist.Release{}, fmt.Errorf("dist: v%s のリリース: %w", v, dist.ErrNotFound)
	}
	return r.release(v), nil
}

func (r *fakeReleases) Fetch(_ context.Context, rel dist.Release, dir string) (string, error) {
	r.f.calls = append(r.f.calls, "fetch "+rel.Version+" "+dir)
	if r.fetchErr != nil {
		return "", r.fetchErr
	}
	return dir + "/pochi", nil
}

// fetchFixture は、取得の段の偽のマシン。
type fetchFixture struct {
	*setupFixture
	rel *fakeReleases
	// busy・busyErr は、エージェントの状態で読めるジョブ中のランナー。
	busy    []string
	busyErr error
	// fetchedVersion は、取り出した pochi が名乗る版 (空なら求めた版)。noSetup は、取り出した pochi に setup が無い。
	fetchedVersion string
	noSetup        bool
	startErr       error
	// handoffErr は、引き継いだ setup の結果。
	handoffErr error
	// compatOut と compatErr は、取り出した版の update compat の結果 (docs/decisions/0061)。既定は何も名乗らない版
	compatOut string
	compatErr error
}

func newFetchFixture(current string) *fetchFixture {
	ff := &fetchFixture{setupFixture: newSetupFixture()}
	f := ff.setupFixture
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	ff.rel = &fakeReleases{f: f, latest: "0.4.0", tags: []string{"0.2.1", "0.3.0", "0.4.0"}}
	f.deps.fetch = setupFetchDeps{
		version:  current,
		releases: ff.rel,
		busyRunners: func(context.Context) ([]string, error) {
			f.calls = append(f.calls, "busy")
			return ff.busy, ff.busyErr
		},
		compat:    selfCompat(),
		mkdirTemp: func() (string, error) { return "/tmp/pochi-setup-1", nil },
		removeAll: func(path string) error {
			f.calls = append(f.calls, "rm "+path)
			return nil
		},
		output: func(_ context.Context, argv []string) (string, error) {
			f.calls = append(f.calls, "output "+strings.Join(argv[1:], " "))
			switch {
			case ff.startErr != nil:
				return "", ff.startErr
			case argv[1] == "--version":
				v := ff.fetchedVersion
				if v == "" {
					v = strings.TrimPrefix(strings.Fields(f.calls[len(f.calls)-2])[1], "v")
				}
				return "pochi " + v + "\n", nil
			case argv[1] == "update" && argv[2] == "compat":
				return ff.compatOut, ff.compatErr
			case ff.noSetup:
				return "", errors.New("exit status 2")
			}
			return "usage", nil
		},
		runBinary: func(_ context.Context, argv []string, _, _ io.Writer) error {
			f.calls = append(f.calls, "handoff "+strings.Join(argv, " "))
			return ff.handoffErr
		},
	}
	return ff
}

// 正常な更新: 最新を調べ、取って確かめ、その版の setup に引き継ぐ。いまの版の段 (install・init) は起こさない。
func TestSetupUpdatesToLatest(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	code, stdout, stderr := ff.setup("--verify-timeout", "2m")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{
		"latest",
		"fetch 0.4.0 /tmp/pochi-setup-1",
		"output --version",
		"output setup --help",
		"output update compat",
		"busy",
		"handoff /tmp/pochi-setup-1/pochi setup --verify-timeout=2m0s --version=v0.4.0",
		"rm /tmp/pochi-setup-1",
	}
	if !slices.Equal(ff.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", ff.calls, want)
	}
	check(t, "stdout", stdout, "いまの版は v0.3.0、適用する版は v0.4.0 です")
}

// 同じ版の再実行: 取得せず、いまの版で 1/3 からを行う。--version にいまの版を渡せば GitHub に問い合わせもしない。
func TestSetupSameVersionDoesNotFetch(t *testing.T) {
	t.Run("最新と同じ", func(t *testing.T) {
		ff := newFetchFixture("0.4.0")
		code, stdout, stderr := ff.setup()
		if code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
		}
		if ff.calls[0] != "latest" || ff.calls[1] != "install" || slices.ContainsFunc(ff.calls, isFetchCall) {
			t.Errorf("段が違う: %q", ff.calls)
		}
		check(t, "stdout", stdout, "いまの版 v0.4.0 が最新です")
	})
	t.Run("--version にいまの版", func(t *testing.T) {
		ff := newFetchFixture("0.4.0")
		ff.rel.listErr = fmt.Errorf("dist: %w", dist.ErrUnavailable) // 問い合わせれば失敗する
		code, _, stderr := ff.setup("--version", "v0.4.0")
		if code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
		}
		if ff.calls[0] != "install" {
			t.Errorf("段が違う: %q", ff.calls)
		}
	})
}

func isFetchCall(c string) bool {
	return strings.HasPrefix(c, "fetch ") || strings.HasPrefix(c, "handoff ")
}

// 版の固定: --version の版を調べて引き継ぐ (先頭の v は省ける)。
func TestSetupPinnedVersion(t *testing.T) {
	ff := newFetchFixture("0.2.1")
	code, _, stderr := ff.setup("--version", "0.3.0", "--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if ff.calls[0] != "tag 0.3.0" || !slices.Contains(ff.calls, "handoff /tmp/pochi-setup-1/pochi setup --org=mylab --version=v0.3.0") {
		t.Errorf("段が違う: %q", ff.calls)
	}
}

// 古い版へ下げる操作: --allow-downgrade が無ければ、取らずに止まる。付ければ引き継ぐ (フラグも渡す)。
func TestSetupDowngrade(t *testing.T) {
	ff := newFetchFixture("0.4.0")
	ff.rel.old = []string{"0.3.0"} // 配布物のそろわない古いリリースでも、先に下げる確認で止まる
	code, _, stderr := ff.setup("--version", "v0.3.0")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	check(t, "stderr", stderr, "v0.3.0 はいまの版 v0.4.0 より古いので止めました")
	if !slices.Equal(ff.calls, []string{"tag 0.3.0"}) {
		t.Errorf("止まる前に何かを起こした: %q", ff.calls)
	}

	ff = newFetchFixture("0.4.0")
	if code, _, stderr := ff.setup("--version", "v0.3.0", "--allow-downgrade"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if !slices.Contains(ff.calls, "handoff /tmp/pochi-setup-1/pochi setup --allow-downgrade=true --version=v0.3.0") {
		t.Errorf("段が違う: %q", ff.calls)
	}
}

// 取得・検証の失敗: いまの版の段を起こさず、GitHub の障害・版が無い・配布物が合わないを見分けて伝える。
func TestSetupFetchFailures(t *testing.T) {
	tests := []struct {
		name   string
		prep   func(ff *fetchFixture)
		args   []string
		stderr []string
	}{
		{"GitHub に届かない", func(ff *fetchFixture) {
			ff.rel.listErr = fmt.Errorf("dist: 最新のリリース: %w", dist.ErrUnavailable)
		}, nil, []string{"一時的に応答しません", "--version v0.3.0 を付けてください"}},
		{"無い版", nil, []string{"--version", "v9.9.9"}, []string{"求めた版のリリースか配布物がありません"}},
		{"チェックサム不一致", func(ff *fetchFixture) {
			ff.rel.fetchErr = fmt.Errorf("dist: SHA-256 が合わない: %w", dist.ErrBroken)
		}, nil, []string{"取得した配布物を確かめられません", "SHA-256 が合わない"}},
		{"配布物の取得中に途切れた", func(ff *fetchFixture) {
			ff.rel.fetchErr = fmt.Errorf("dist: %w: reset", dist.ErrUnavailable)
		}, nil, []string{"一時的に応答しません"}},
		{"取り出した pochi が起動できない", func(ff *fetchFixture) {
			ff.startErr = errors.New("exec format error")
		}, nil, []string{"この Mac で起動できません"}},
		{"取り出した pochi の版が違う", func(ff *fetchFixture) { ff.fetchedVersion = "0.3.9" }, nil, []string{`版が "pochi 0.3.9" で、v0.4.0 ではありません`}},
		{"setup の無い版", func(ff *fetchFixture) { ff.noSetup = true }, []string{"--version", "v0.2.1", "--allow-downgrade"}, []string{"v0.2.1 の pochi には setup が無い"}},
		{"配布物の無い古いリリース", func(ff *fetchFixture) { ff.rel.old = []string{"0.2.1"} }, []string{"--version", "v0.2.1", "--allow-downgrade"}, []string{"古いリリースには、この Mac 向けの pochi-macos-arm64.tar.gz がありません"}},
		{"ジョブ中のランナー", func(ff *fetchFixture) { ff.busy = []string{"mac-1-2"} }, nil, []string{"ジョブを実行中のランナーがあるので", "mac-1-2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ff := newFetchFixture("0.3.0")
			if tt.prep != nil {
				tt.prep(ff)
			}
			code, _, stderr := ff.setup(tt.args...)
			if code != exitError {
				t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
			}
			for _, s := range append(tt.stderr, "何も変えていません") {
				check(t, "stderr", stderr, s)
			}
			for _, c := range ff.calls {
				if c == "install" || strings.HasPrefix(c, "run ") || strings.HasPrefix(c, "handoff ") {
					t.Errorf("止まるはずが %q を起こした (段: %q)", c, ff.calls)
				}
			}
			// 一時ディレクトリを作ったなら消す
			if slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "fetch ") }) &&
				ff.calls[len(ff.calls)-1] != "rm /tmp/pochi-setup-1" {
				t.Errorf("一時ディレクトリを消していない: %q", ff.calls)
			}
		})
	}
}

// エージェントの状態を読めないときは、確かめられなかったと伝えて進む (壊れたエージェントを直す更新を妨げない)。
func TestSetupUpdateWithoutAgentState(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	ff.busyErr = errors.New("connection refused")
	code, stdout, stderr := ff.setup()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	check(t, "stdout", stdout, "ジョブを実行中のランナーがあるかは確かめていません")
	if !slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "handoff ") }) {
		t.Errorf("引き継いでいない: %q", ff.calls)
	}
}

// 取得の間にジョブが始まった: 取得の段の確認では idle でも、引き継いだ版の init が、ランナーを入れ直す直前に
// busy と分かれば置き直さない (#152)。引き継いだ版の終了コード (1) をそのまま返す。
func TestSetupJobStartsDuringFetch(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	inf := newInstalledFixture(t, 1, "mac-mini-1")
	inf.activity = []map[string]string{{"mac-mini-1": "busy"}} // 取得の段 (ff.busy) では、まだ実行中のランナーが無い
	ff.deps.fetch.runBinary = func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
		ff.calls = append(ff.calls, "handoff "+strings.Join(argv, " "))
		// 引き継いだ版の setup は、置いたあとで init を起こす。ここでは、その init の段だけを動かす
		if code := initMain(ctx, inf.deps, []string{"--org", "mylab"}, stdout, stderr); code != exitOK {
			return exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
		}
		return nil
	}
	code, _, stderr := ff.setup()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if !slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "handoff ") }) {
		t.Fatalf("取得の段で止まった: %q", ff.calls)
	}
	if inf.activityCalls != 1 || inf.hasCall("launchctl bootout system/"+runnerLabelOf("mac-mini-1")) {
		t.Errorf("エージェントに %d 回問い合わせた / ジョブを実行中のランナーを bootout した: %q", inf.activityCalls, inf.cmd.mutations())
	}
	check(t, "stderr", stderr, "(mac-mini-1)")
}

// #152 の再現: 新しい CLI に自分と同じ版を --version で渡すと、取得の段は busy を確かめずに 1/3 へ進む。
// それでも init の 6 の段が、ジョブを実行中のランナーを入れ直さない。
func TestSetupSameVersionKeepsBusyRunner(t *testing.T) {
	ff := newFetchFixture("0.4.0")
	ff.busy = []string{"mac-mini-1"}
	inf := newInstalledFixture(t, 1, "mac-mini-1")
	inf.activity = []map[string]string{{"mac-mini-1": "busy"}}
	ff.deps.runBinary = func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
		ff.calls = append(ff.calls, "run "+strings.Join(argv, " "))
		if code := initMain(ctx, inf.deps, argv[2:], stdout, stderr); code != exitOK {
			return fmt.Errorf("exit status %d", code)
		}
		return nil
	}
	code, _, stderr := ff.setup("--version", "v0.4.0")
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{"install", "run /usr/local/bin/pochi init --org mylab"}
	if !slices.Equal(ff.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", ff.calls, want)
	}
	if inf.hasCall("launchctl bootout system/" + runnerLabelOf("mac-mini-1")) {
		t.Errorf("ジョブを実行中のランナーを bootout した: %q", inf.cmd.mutations())
	}
	check(t, "stderr", stderr, "(mac-mini-1)")
	check(t, "stderr", stderr, "初期設定の段で止まりました")
}

// 引き継いだ setup の終了コードを、そのまま返す。
func TestSetupHandoffExitCode(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	ff.handoffErr = exec.Command("sh", "-c", "exit 2").Run()
	if code, _, _ := ff.setup(); code != 2 {
		t.Errorf("終了コード = %d (期待は 2)", code)
	}
}

// 手元でビルドした pochi: --version が無ければ取りに行かず、その pochi を置く。--version があれば取る。
func TestSetupLocalBuild(t *testing.T) {
	for _, v := range []string{"0.0.0", "0.2.2-0.20261213000000-abcdef"} {
		ff := newFetchFixture(v)
		code, stdout, stderr := ff.setup()
		if code != exitOK {
			t.Fatalf("%s: 終了コード = %d (stderr: %s)", v, code, stderr)
		}
		if ff.calls[0] != "install" {
			t.Errorf("%s: 段が違う: %q", v, ff.calls)
		}
		check(t, "stdout", stdout, "手元でビルドした版")
	}
	ff := newFetchFixture("0.0.0")
	if code, _, stderr := ff.setup("--version", "v0.2.1"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if !slices.Contains(ff.calls, "handoff /tmp/pochi-setup-1/pochi setup --version=v0.2.1") {
		t.Errorf("段が違う: %q", ff.calls)
	}
}

// --dry-run と sudo なし: 版を調べて計画を見せるだけで、取得もしない。
func TestSetupUpdatePlanOnly(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	code, stdout, _ := ff.setup("--dry-run")
	if code != exitOK || !slices.Equal(ff.calls, []string{"latest"}) {
		t.Errorf("終了コード = %d、段 = %q", code, ff.calls)
	}
	check(t, "stdout", stdout, "その版の pochi setup に引き継ぎます")

	ff = newFetchFixture("0.3.0")
	ff.deps.euid = 501
	code, _, stderr := ff.setup()
	if code != exitError || !slices.Equal(ff.calls, []string{"latest"}) {
		t.Errorf("終了コード = %d、段 = %q", code, ff.calls)
	}
	check(t, "stderr", stderr, "sudo を付けて実行し直してください")
}

// --version の書き方が違えば、使い方の誤り。
func TestSetupBadVersionFlag(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	if code, _, stderr := ff.setup("--version", "latest"); code != exitUsage || !strings.Contains(stderr, "--version") {
		t.Errorf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if len(ff.calls) != 0 {
		t.Errorf("何かを起こした: %q", ff.calls)
	}
}

// stateServer は、エージェントの状態の配信 (/v1/state) とランナーの判定 (server.ActivityPath) の偽物。本文は途中で差し替えられる。
// activity が空なら判定は 404 (判定を返さない古い版)。requests は受けた回数、asked は最後に判定を問い合わせた名前。
type stateServer struct {
	*httptest.Server
	mu       sync.Mutex
	body     string
	activity string
	requests int
	asked    []string
}

func newStateServer(t *testing.T, body string) *stateServer {
	t.Helper()
	s := &stateServer{body: body}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests++
		body := s.body
		switch r.URL.Path {
		case "/v1/state":
		case server.ActivityPath:
			s.asked = r.URL.Query()["runner"]
			body = s.activity
		default:
			body = ""
		}
		if body == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stateServer) set(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = body
}

func (s *stateServer) setActivity(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activity = body
}

func (s *stateServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// runnerActivity は、この偽の配信に問い合わせる実物 (agentRunnerActivityAt)。
func (s *stateServer) runnerActivity() func(context.Context, []string) (map[string]string, error) {
	return agentRunnerActivityAt(s.URL + server.ActivityPath)
}

// activityWith は、server.ActivityPath の本文。pairs は名前と判定を交互に並べる。
func activityWith(pairs ...string) string {
	var runners []string
	for i := 0; i+1 < len(pairs); i += 2 {
		runners = append(runners, fmt.Sprintf(`{"name":%q,"activity":%q}`, pairs[i], pairs[i+1]))
	}
	return `{"runners":[` + strings.Join(runners, ",") + `]}`
}

// busyRunners は、この偽の配信を読む実物の確認 (agentBusyRunnersAt)。
func (s *stateServer) busyRunners() func(context.Context) ([]string, error) {
	return agentBusyRunnersAt(s.URL + "/v1/state")
}

// stateWith は、runners を並べた /v1/state の本文 (schema/v1/examples の形)。
func stateWith(runners ...string) string {
	return `{"type":"snapshot","v":1,"machine":{"id":"mac-mini","displayName":"mac-mini"},"state":"idle",
"runners":[` + strings.Join(runners, ",") + `],"recent":[],
"host":{"cpu":0.1,"mem":0.2,"thermal":"nominal"},
"sync":{"status":"ok","revision":"9b8e7d6","checkedAt":"2026-12-02T12:35:00Z"},
"doctor":{"warnings":[]},"agent":{"version":"0.3.0","startedAt":"2026-12-02T09:00:00Z"}}`
}

func runnerJSON(name, status string, withJob bool) string {
	job := "null"
	if withJob {
		job = `{"repo":"mylab/paper","workflow":"build","job":"latex","actor":"alice","event":"push","ref":"main",
"startedAt":"2026-12-02T12:34:56Z","url":"https://github.com/mylab/paper/actions/runs/1/job/2"}`
	}
	return fmt.Sprintf(`{"name":%q,"scope":"org:mylab","status":%q,"job":%s}`, name, status, job)
}

// 状態の応答をデコードし、ジョブを実行しているランナー (busy) の名前だけを返す。
// job がまだ分からない busy (hook より先に API の状態が届いたとき) も busy として数える (#173)。
func TestAgentBusyRunnersFromState(t *testing.T) {
	srv := newStateServer(t, stateWith(
		runnerJSON("mac-mini-1", "busy", true),
		runnerJSON("mac-mini-2", "idle", false),
		runnerJSON("mac-mini-3", "busy", false),
		runnerJSON("mac-mini-4", "offline", false),
	))
	got, err := srv.busyRunners()(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"mac-mini-1", "mac-mini-3"}; !slices.Equal(got, want) {
		t.Errorf("busy のランナー = %q、want %q", got, want)
	}

	srv.set(stateWith(runnerJSON("mac-mini-1", "idle", false), runnerJSON("mac-mini-2", "offline", false)))
	if got, err := srv.busyRunners()(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("busy が無いのに %q (err %v)", got, err)
	}

	// 読めない応答は「busy が無い」にせず、誤りにする (呼ぶ側が、確かめられなかったと扱う)
	srv.set(`{"type":"snapshot","runners":[`)
	if got, err := srv.busyRunners()(context.Background()); err == nil {
		t.Errorf("壊れた応答で誤りにならない: %q", got)
	}
	notFound := agentBusyRunnersAt(srv.URL + "/v1/other")
	if got, err := notFound(context.Background()); err == nil {
		t.Errorf("200 でない応答で誤りにならない: %q", got)
	}
}

// 引き継ぐ前の確認: ジョブの実行中に入れてよいと名乗らない版で、状態の応答で busy のランナーがあれば、引き継がずに止まる
// (#152・#173・docs/decisions/0061)。入れてよいかは取り出してみないと分からないので、確認は取得のあと。
func TestSetupStopsUpdateOnBusyState(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	srv := newStateServer(t, stateWith(runnerJSON("mac-mini-1", "idle", false), runnerJSON("mac-mini-2", "busy", false)))
	ff.deps.fetch.busyRunners = srv.busyRunners()
	code, _, stderr := ff.setup()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{"latest", "fetch 0.4.0 /tmp/pochi-setup-1", "output --version", "output setup --help", "output update compat", "rm /tmp/pochi-setup-1"}
	if !slices.Equal(ff.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", ff.calls, want)
	}
	check(t, "stderr", stderr, "ジョブを実行中のランナーがあるので、更新を止めました (mac-mini-2)")
}

// ジョブの実行中に入れてよい版 (docs/decisions/0061) は、ジョブを実行中のランナーがあっても引き継ぐ。
// ランナーの入れ直しは、引き継いだ版の init の 6 の段が、ジョブを実行中のものだけ見送る (TestSetupHoldsRunnerBusyAfterFetchState)。
func TestSetupUpdatesDuringJobs(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	ff.busy = []string{"mac-1-2"}
	ff.compatOut = selfCompat().String() + "\n"
	code, stdout, stderr := ff.setup()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if slices.Contains(ff.calls, "busy") {
		t.Errorf("入れてよい版なのに、ランナーが空いているかを確かめた: %q", ff.calls)
	}
	if !slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "handoff ") }) {
		t.Errorf("引き継いでいない: %q", ff.calls)
	}
	check(t, "stdout", stdout, "v0.4.0 は、ジョブの実行中でも止めずに入れられる版です")
}

// ジョブの実行中に入れてよいと名乗らない版は、ジョブを実行中のランナーがあれば、引き継がずに止まる。
func TestSetupWaitsForVersionsUnsafeDuringJobs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		compatOut string
		compatErr error
		why       string
	}{
		{"update compat を持たない版", "", errors.New("exit status 2"), "名乗らない版"},
		{"hook の呼び出しの形が合わない", `{"jobClean":[2]}`, nil, "形が合わない版"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ff := newFetchFixture("0.3.0")
			ff.busy = []string{"mac-1-2"}
			ff.compatOut, ff.compatErr = tc.compatOut, tc.compatErr
			code, _, stderr := ff.setup()
			if code != exitError {
				t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
			}
			if slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "handoff ") }) {
				t.Errorf("引き継いだ: %q", ff.calls)
			}
			check(t, "stderr", stderr, tc.why)
			check(t, "stderr", stderr, "何も変えていません")
		})
	}
}

// 取得の間にジョブが始まった: 取得の前の応答では idle でも、入れ直す直前の応答で busy なら、
// 引き継いだ版の init はそのランナーの LaunchDaemon に bootout を出さない (#152・#173)。
func TestSetupHoldsRunnerBusyAfterFetchState(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	srv := newStateServer(t, stateWith(runnerJSON("mac-mini-1", "idle", false)))
	srv.setActivity(activityWith("mac-mini-1", "idle"))
	ff.deps.fetch.busyRunners = srv.busyRunners()
	inf := newInstalledFixture(t, 1, "mac-mini-1")
	inf.deps.runnerActivity = srv.runnerActivity()
	ff.deps.fetch.runBinary = func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
		ff.calls = append(ff.calls, "handoff "+strings.Join(argv, " "))
		srv.set(stateWith(runnerJSON("mac-mini-1", "busy", true)))
		srv.setActivity(activityWith("mac-mini-1", "busy"))
		if code := initMain(ctx, inf.deps, []string{"--org", "mylab"}, stdout, stderr); code != exitOK {
			return exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
		}
		return nil
	}
	code, _, stderr := ff.setup()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if !slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "fetch ") }) {
		t.Fatalf("取得の前の確認で止まった: %q", ff.calls)
	}
	if srv.count() != 2 {
		t.Errorf("エージェントに問い合わせた回数 = %d (取得の前の状態と、入れ直す直前の判定の 2 回のはず)", srv.count())
	}
	if inf.hasCall("launchctl bootout system/" + runnerLabelOf("mac-mini-1")) {
		t.Errorf("ジョブを実行中のランナーを bootout した: %q", inf.cmd.mutations())
	}
	check(t, "stderr", stderr, "(mac-mini-1)")
}

// エージェントに届かないとき (docs/decisions/0039): 取得の前の確認は、確かめていないと伝えて更新を進め、
// 入れ直す直前の確認は、実行中かが分からないランナーを入れ直さずに保留する (#173)。
func TestSetupUnreachableStateDistinguishesChecks(t *testing.T) {
	ff := newFetchFixture("0.3.0")
	srv := newStateServer(t, stateWith())
	srv.Close() // 届かない
	ff.deps.fetch.busyRunners = srv.busyRunners()
	inf := newInstalledFixture(t, 1, "mac-mini-1")
	inf.deps.runnerActivity = srv.runnerActivity()
	ff.deps.fetch.runBinary = func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
		ff.calls = append(ff.calls, "handoff "+strings.Join(argv, " "))
		if code := initMain(ctx, inf.deps, []string{"--org", "mylab"}, stdout, stderr); code != exitOK {
			return exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
		}
		return nil
	}
	code, stdout, stderr := ff.setup()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	check(t, "stdout", stdout, "ジョブを実行中のランナーがあるかは確かめていません")
	if !slices.ContainsFunc(ff.calls, func(c string) bool { return strings.HasPrefix(c, "handoff ") }) {
		t.Fatalf("取得の前の確認で止まった: %q", ff.calls)
	}
	if inf.hasCall("launchctl bootout system/" + runnerLabelOf("mac-mini-1")) {
		t.Errorf("実行中かが分からないランナーを bootout した: %q", inf.cmd.mutations())
	}
	check(t, "stderr", stderr, "(mac-mini-1)")
}

// 入れ直す直前の問い合わせ (#248): 名前を並べて判定を読み、判定を返さない版 (404) と読めない応答は誤りにする。
func TestAgentRunnerActivityAt(t *testing.T) {
	srv := newStateServer(t, stateWith())
	srv.setActivity(activityWith("mac-mini-1", "busy", "mac-mini-2", "idle"))
	got, err := srv.runnerActivity()(context.Background(), []string{"mac-mini-1", "mac-mini-2"})
	if err != nil {
		t.Fatal(err)
	}
	if got["mac-mini-1"] != "busy" || got["mac-mini-2"] != "idle" || len(got) != 2 {
		t.Errorf("判定 = %v", got)
	}
	if !slices.Equal(srv.asked, []string{"mac-mini-1", "mac-mini-2"}) {
		t.Errorf("問い合わせた名前 = %q", srv.asked)
	}

	// 判定を返さない版は、errActivityUnsupported で見分けられる
	srv.setActivity("")
	if got, err := srv.runnerActivity()(context.Background(), []string{"mac-mini-1"}); !errors.Is(err, errActivityUnsupported) {
		t.Errorf("404 = %v (err %v)", got, err)
	}
	// 読めない応答・ほかの失敗は誤り (呼ぶ側が、確かめられなかったと扱う)
	srv.setActivity(`{"runners":[`)
	if got, err := srv.runnerActivity()(context.Background(), []string{"mac-mini-1"}); err == nil || errors.Is(err, errActivityUnsupported) {
		t.Errorf("壊れた応答 = %v (err %v)", got, err)
	}
	srv.Close()
	if got, err := srv.runnerActivity()(context.Background(), []string{"mac-mini-1"}); err == nil || errors.Is(err, errActivityUnsupported) {
		t.Errorf("届かない = %v (err %v)", got, err)
	}
}

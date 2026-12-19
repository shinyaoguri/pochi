package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configsync"
	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/envsetup"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// setupFixture は、`pochi setup` の段を記録する偽のマシン。
type setupFixture struct {
	deps setupDeps
	// calls は、起こした段を順に残す ("install [args]"・"run <argv>"・"as <user> <argv>")。
	calls []string
	// saved は、マシン側の設定の読み取りの結果。
	saved    machine.Machine
	savedErr error
	legacy   bool
	// installCode・runErr・asErr は、各段の結果。
	installCode int
	runErr      error
	asErr       error
	// envErr は標準環境の段の結果。lockErr は鍵の結果。
	envErr  error
	lockErr error
	// released は鍵を外したか。
	released bool
	// envReqs は標準環境の段への指示。trace なら、鍵・標準環境・保存も calls に残す (段の並びを見るテスト用)。
	envReqs []envRequest
	trace   bool
	// runnerNames は置いてあるランナー。probeErr は、ジョブのユーザーとしての確認の結果。
	runnerNames []string
	probeErr    error
}

func (f *setupFixture) record(call string) {
	if f.trace {
		f.calls = append(f.calls, call)
	}
}

func newSetupFixture() *setupFixture {
	f := &setupFixture{savedErr: fmt.Errorf("%w: machine.json", machine.ErrNotInitialized)}
	layout := service.Layout{
		User:          "_pochi",
		RunnerUser:    "_pochirunner",
		BinPath:       "/usr/local/bin/pochi",
		MachineFile:   "/var/pochi/machine.json",
		SetupLockFile: "/var/run/pochi-setup.lock",
		LogDir:        "/Library/Logs/pochi",
		ConfigDir:     "/var/pochi/config",
	}
	f.deps = setupDeps{
		goos: "darwin", goarch: "arm64", hostSupported: true, euid: 0,
		username:      func() (string, error) { return "root", nil },
		hostname:      func() (string, error) { return "mac-mini.local", nil },
		executable:    func() (string, error) { return "/tmp/x/pochi", nil },
		layout:        layout,
		legacyRunners: func() (bool, error) { return f.legacy, nil },
		loadMachine: func(string) (machine.Machine, error) {
			return f.saved, f.savedErr
		},
		saveMachine: func(_ string, m machine.Machine) error {
			f.record("save tools=" + strings.Join(m.Tools, ","))
			f.saved = m
			return nil
		},
		lock: func(path string) (func(), error) {
			if f.lockErr != nil {
				return nil, f.lockErr
			}
			f.record("lock " + path)
			return func() { f.released = true }, nil
		},
		environ: func(_ context.Context, req envRequest, _ io.Writer) error {
			var ids []string
			for _, id := range req.tools {
				ids = append(ids, string(id))
			}
			f.envReqs = append(f.envReqs, req)
			f.record(fmt.Sprintf("env plan=%v tools=%s", req.plan, strings.Join(ids, ",")))
			return f.envErr
		},
		install: func(_ context.Context, args []string, stdout, _ io.Writer) int {
			f.calls = append(f.calls, strings.TrimSpace("install "+strings.Join(args, " ")))
			return f.installCode
		},
		runBinary: func(_ context.Context, argv []string, _, _ io.Writer) error {
			f.calls = append(f.calls, "run "+strings.Join(argv, " "))
			return f.runErr
		},
		runAs: func(_ context.Context, user string, argv []string, _, _ io.Writer) error {
			f.calls = append(f.calls, "as "+user+" "+strings.Join(argv, " "))
			if user == layout.RunnerUser {
				return f.probeErr
			}
			return f.asErr
		},
		diagnose: func(context.Context) []doctor.Result {
			f.record("diagnose")
			return []doctor.Result{
				{Status: doctor.Warning, Title: "本体の自動スリープ", Detail: "15 分", Hint: "電源設定を確認"},
				{Status: doctor.Unknown, Title: "停電後の自動起動", Detail: "設定値が無い"},
				{Status: doctor.OK, Title: "作業先の空き", Detail: "余裕あり"},
			}
		},
		runners: func() ([]string, error) { return f.runnerNames, nil },
	}
	return f
}

func (f *setupFixture) setup(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = setupMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// 初めての Mac: 置く → 置いた pochi で init (渡したフラグを付けて) → _pochi として確かめる、の順に進む。
func TestSetupFresh(t *testing.T) {
	f := newSetupFixture()
	code, stdout, stderr := f.setup("--org", "mylab", "--id", "mac-1", "--allow-existing-runners", "--verify-timeout", "2m")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{
		"install",
		"run /usr/local/bin/pochi init --org mylab --allow-existing-runners=true --id=mac-1",
		"as _pochi /usr/local/bin/pochi setup --verify-timeout 2m0s",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", f.calls, want)
	}
	checkAll(t, "stdout", stdout, "セットアップが終わりました", "ランナーの環境診断", "警告 1 件、未確認 1 件")
}

// 導入済みの Mac: --org を省くと、マシン側の設定の organization で init を起こす。
func TestSetupInstalledUsesSavedOrg(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "MyLab", ConfigRepo: machine.DefaultConfigRepo("MyLab", "mac-1")}, nil
	code, _, stderr := f.setup()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if len(f.calls) < 2 || f.calls[1] != "run /usr/local/bin/pochi init --org MyLab" {
		t.Errorf("init の起こし方が違う: %q", f.calls)
	}
	// 大文字と小文字だけの違いは同じ organization
	f.calls = nil
	if code, _, stderr := f.setup("--org", "mylab"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
}

// 何かを変える前に止まる場合: どの段も起こさない。
func TestSetupStopsBeforeChanging(t *testing.T) {
	tests := []struct {
		name   string
		prep   func(f *setupFixture)
		args   []string
		code   int
		stderr string
	}{
		{"違う organization", func(f *setupFixture) {
			f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
		}, []string{"--org", "other"}, exitError, "organization mylab で初期設定されています (指定は other)"},
		{"初めてなのに --org が無い", nil, nil, exitUsage, "初めての Mac では --org が要ります"},
		{"旧構成", func(f *setupFixture) { f.legacy = true }, []string{"--org", "mylab"}, exitError, "sudo pochi uninstall"},
		{"マシン側の設定が壊れている", func(f *setupFixture) { f.savedErr = errors.New("machine: 知らないキー") }, []string{"--org", "mylab"}, exitError, "知らないキー"},
		{"Intel の Mac", func(f *setupFixture) { f.deps.goarch = "amd64" }, []string{"--org", "mylab"}, exitError, "Apple シリコン"},
		{"負荷を取れないビルド", func(f *setupFixture) { f.deps.hostSupported = false }, []string{"--org", "mylab"}, exitError, "負荷を取れないビルド"},
		{"macOS 以外", func(f *setupFixture) { f.deps.goos = "linux" }, []string{"--org", "mylab"}, exitError, "macOS でだけ"},
		{"余分な引数", nil, []string{"--org", "mylab", "extra"}, exitUsage, "余分な引数"},
		{"期限が 0", nil, []string{"--org", "mylab", "--verify-timeout", "0s"}, exitUsage, "--verify-timeout"},
		{"sudo なしで読めず --org も無い", func(f *setupFixture) {
			f.deps.euid = 501
			f.savedErr = fs.ErrPermission
		}, nil, exitError, "sudo を付けるか、--org を渡してください"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSetupFixture()
			if tt.prep != nil {
				tt.prep(f)
			}
			code, _, stderr := f.setup(tt.args...)
			if code != tt.code {
				t.Errorf("終了コード = %d。want %d (stderr: %s)", code, tt.code, stderr)
			}
			check(t, "stderr", stderr, tt.stderr)
			if len(f.calls) > 0 {
				t.Errorf("段を起こした: %q", f.calls)
			}
		})
	}
}

// 段が失敗したら、そこで止まり、後ろの段へ進まない。
func TestSetupStopsAtFailedStage(t *testing.T) {
	t.Run("置く段", func(t *testing.T) {
		f := newSetupFixture()
		f.installCode = exitError
		code, _, stderr := f.setup("--org", "mylab")
		if code != exitError || !slices.Equal(f.calls, []string{"install"}) {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
		check(t, "stderr", stderr, "置く段で止まりました")
	})
	t.Run("初期設定の段", func(t *testing.T) {
		f := newSetupFixture()
		f.runErr = errors.New("exit status 1")
		code, _, stderr := f.setup("--org", "mylab")
		if code != exitError || len(f.calls) != 2 {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
		check(t, "stderr", stderr, "初期設定の段で止まりました")
	})
	t.Run("確かめる段", func(t *testing.T) {
		f := newSetupFixture()
		f.asErr = errors.New("exit status 1")
		code, stdout, stderr := f.setup("--org", "mylab")
		if code != exitError || len(f.calls) != 3 {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
		check(t, "stderr", stderr, "動作を確かめられませんでした")
		if strings.Contains(stdout, "セットアップが終わりました") {
			t.Error("確かめられないのに、終わったと表示した")
		}
	})
}

// --dry-run と sudo なしの実行は、install と init の計画だけを見せる。展開しただけの pochi からは、init の計画を表示させない
// (init は、自分が root の所有の置き場に無いと計画の表示でも止まる)。
func TestSetupPlanOnly(t *testing.T) {
	want := []string{"install --dry-run"}
	t.Run("置き場の pochi から", func(t *testing.T) {
		f := newSetupFixture()
		f.deps.executable = func() (string, error) { return "/usr/local/bin/pochi", nil }
		code, _, stderr := f.setup("--org", "mylab", "--dry-run")
		wantRun := []string{"install --dry-run", "run /usr/local/bin/pochi init --org mylab --dry-run"}
		if code != exitOK || !slices.Equal(f.calls, wantRun) {
			t.Errorf("終了コード = %d (stderr: %s)、段 = %q", code, stderr, f.calls)
		}
	})
	t.Run("--dry-run", func(t *testing.T) {
		f := newSetupFixture()
		code, stdout, stderr := f.setup("--org", "mylab", "--dry-run")
		if code != exitOK || !slices.Equal(f.calls, want) {
			t.Errorf("終了コード = %d (stderr: %s)、段 = %q", code, stderr, f.calls)
		}
		check(t, "stdout", stdout, "置いた /usr/local/bin/pochi で init --org mylab を行います")
	})
	t.Run("sudo なし", func(t *testing.T) {
		f := newSetupFixture()
		f.deps.euid = 501
		code, _, stderr := f.setup("--org", "mylab")
		if code != exitError || !slices.Equal(f.calls, want) {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
		check(t, "stderr", stderr, "sudo を付けて実行し直してください")
	})
	t.Run("隠しユーザーでも --dry-run なら確かめない", func(t *testing.T) {
		f := newSetupFixture()
		f.deps.username = func() (string, error) { return "_pochi", nil }
		f.deps.euid = 200
		if code, _, _ := f.setup("--org", "mylab", "--dry-run"); code != exitOK || !slices.Equal(f.calls, want) {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
	})
}

// #180: GitHub に問い合わせずに分かる init の引数の誤りは、計画でも本実行でも、取得・置く・標準環境を揃える・
// 初期設定 (App の作成) のどれより前に、init と同じ文言と使い方を出して終了 2 で止まる。
func TestSetupRejectsInvalidInitArgsBeforeChanges(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--org", "invalid/org"}, `organization 名 "invalid/org"`},
		{[]string{"--org", "example", "--timeout", "0"}, "--timeout は正の時間にしてください"},
		{[]string{"--org", "example", "--app-id", "abc"}, "-app-id"},
		{[]string{"--org", "example", "--app-id", "-1"}, "--app-id は正の整数にしてください"},
		{[]string{"--org", "example", "--template", "nope"}, "--template \"nope\" は <owner>/<repo> の形"},
		{[]string{"--org", "example", "--id", "Bad_ID"}, "--id:"},
		{[]string{"--org", "example", "--config-branch", "a..b"}, "ブランチ名"},
		{[]string{"--org", "example", "--app-name", "other-app"}, "マシン ID"},
	}
	modes := []struct {
		name  string
		euid  int
		extra []string
	}{
		{"--dry-run", 0, []string{"--dry-run"}},
		{"sudo なし", 501, nil},
		{"本実行", 0, nil},
	}
	for _, tc := range cases {
		for _, m := range modes {
			t.Run(strings.Join(tc.args, " ")+"/"+m.name, func(t *testing.T) {
				// リリースの版で、取得の段 (GitHub への問い合わせ) より前に止まることも見る
				ff := newFetchFixture("0.3.0")
				ff.saved, ff.savedErr = machine.Machine{}, fmt.Errorf("%w: machine.json", machine.ErrNotInitialized)
				ff.trace = true
				ff.deps.euid = m.euid
				code, stdout, stderr := ff.setup(append(slices.Clone(tc.args), m.extra...)...)
				if code != exitUsage {
					t.Fatalf("終了コード = %d、want %d (stderr: %s)", code, exitUsage, stderr)
				}
				checkAll(t, "stderr", stderr, tc.want, "使い方:")
				if len(ff.calls) > 0 {
					t.Errorf("取得・置く・標準環境・初期設定のどれかを起こした: %q", ff.calls)
				}
				if stdout != "" {
					t.Errorf("段の表示を出した:\n%s", stdout)
				}
			})
		}
	}
}

// まだ置いていないこと自体は誤りにしない。初めての Mac の計画は、確かめた引数 (マシン ID・設定リポジトリ・App の名前) と、
// 置いたあとの初期設定でしか確かめられないもの (GitHub 側) を分けて見せる (#180)。
func TestSetupFreshPlanShowsCheckedInitArgs(t *testing.T) {
	f := newSetupFixture()
	code, stdout, stderr := f.setup("--org", "mylab", "--config-branch", "prod", "--dry-run")
	if code != exitOK || !slices.Equal(f.calls, []string{"install --dry-run"}) {
		t.Fatalf("終了コード = %d (stderr: %s)、段 = %q", code, stderr, f.calls)
	}
	checkAll(t, "stdout", stdout,
		"マシン ID:          mac-mini",
		"設定リポジトリ:     mylab/pochi-config-mac-mini (prod)",
		"GitHub App の名前:  pochi-mylab-mac-mini",
		"置いたあとの初期設定で確かめるもの: organization が GitHub にあるか",
		"同じ引数に --dry-run を付けて sudo pochi setup を実行する")
}

// 導入済みなら、マシン ID と設定リポジトリは保存済みの設定から決める (init と同じ)。ホスト名からは作らない。
func TestSetupInstalledChecksInitArgsWithSavedMachine(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.Repo{Owner: "mylab", Name: "infra", Branch: "prod"}}, nil
	f.deps.hostname = func() (string, error) { return "", errors.New("no hostname") }
	f.deps.executable = func() (string, error) { return "/usr/local/bin/pochi", nil }
	if code, _, stderr := f.setup("--dry-run"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	// 保存済みのマシン ID を含まない App の名前は、置く前に止める
	f = newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	code, _, stderr := f.setup("--app-name", "pochi-mylab-mac-mini")
	if code != exitUsage || len(f.calls) > 0 {
		t.Errorf("終了コード = %d、段 = %q (stderr: %s)", code, f.calls, stderr)
	}
	check(t, "stderr", stderr, `マシン ID "mac-1" が入っていない`)
}

// checkFixture は、確かめる段の偽の入力。
type checkFixture struct {
	snap      *protocol.Snapshot
	snapErr   error
	rev       configsync.Revision
	revOK     bool
	local     []runner.Instance
	regs      []runner.Registration
	regsErr   error
	regsCalls int
	clock     time.Time
	// onSleep は、待つたびに呼ぶ (待っている間に状態が変わる形を作る)。
	onSleep func()
}

const testSHA = "0123456789abcdef0123456789abcdef01234567"

// newCheckFixture は、すべてがそろった状態 (2 台の設定で、2 台とも online) を作る。
func newCheckFixture() *checkFixture {
	sha := testSHA
	snap := protocol.NewSnapshot()
	snap.Agent = &protocol.Agent{Version: version}
	snap.Sync = protocol.Sync{Status: protocol.SyncOK, Revision: &sha}
	return &checkFixture{
		snap:  &snap,
		rev:   configsync.Revision{SHA: sha, Config: &config.Config{Runners: []config.Runner{{Scope: "org:mylab", Count: 2}, {Scope: "org:other", Count: 1}}}},
		revOK: true,
		local: []runner.Instance{
			{Name: "mac-1-1", MachineID: "mac-1", Scope: "org:mylab", Registered: true},
			{Name: "mac-1-2", MachineID: "mac-1", Scope: "org:mylab", Registered: true},
		},
		regs: []runner.Registration{
			{Name: "mac-1-1", Status: "online"},
			{Name: "mac-1-2", Status: "online", Busy: true},
			{Name: "other-1", Status: "offline"},
		},
		clock: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
	}
}

func (c *checkFixture) run(t *testing.T, timeout time.Duration) (code int, stdout, stderr string) {
	t.Helper()
	d := setupCheckDeps{
		fetchSnapshot: func(context.Context) (*protocol.Snapshot, error) { return c.snap, c.snapErr },
		loadConfig:    func() (configsync.Revision, bool) { return c.rev, c.revOK },
		local:         func() ([]runner.Instance, error) { return c.local, nil },
		registered: func(context.Context, machine.Machine) ([]runner.Registration, error) {
			c.regsCalls++
			return c.regs, c.regsErr
		},
		now: func() time.Time { return c.clock },
		sleep: func(d time.Duration) {
			c.clock = c.clock.Add(d)
			if c.onSleep != nil {
				c.onSleep()
			}
		},
	}
	load := func(string) (machine.Machine, error) {
		return machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	}
	var out, errOut bytes.Buffer
	code = setupCheck(context.Background(), d, load, service.Layout{LogDir: "/Library/Logs/pochi"}, timeout, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestSetupCheckAllGood(t *testing.T) {
	c := newCheckFixture()
	code, stdout, stderr := c.run(t, time.Minute)
	if code != exitOK {
		t.Fatalf("終了コード = %d (stdout: %s, stderr: %s)", code, stdout, stderr)
	}
	for _, want := range []string{"✓ エージェント", "✓ 設定の同期: リビジョン 0123456", "✓ ランナーの台数: 設定どおり 2 台", "✓ GitHub への接続: 2/2 台が online"} {
		check(t, "stdout", stdout, want)
	}
}

// ランナー 0 台の設定: GitHub には問い合わせずに、そろったとする。
func TestSetupCheckZeroRunners(t *testing.T) {
	c := newCheckFixture()
	c.rev.Config = &config.Config{}
	c.local = nil
	code, stdout, _ := c.run(t, time.Minute)
	if code != exitOK || c.regsCalls != 0 {
		t.Errorf("終了コード = %d、GitHub への問い合わせ %d 回 (stdout: %s)", code, c.regsCalls, stdout)
	}
	check(t, "stdout", stdout, "ランナーは 0 台の設定")
}

// 待っている間にそろえば、そこで成功する。
func TestSetupCheckWaitsUntilOnline(t *testing.T) {
	c := newCheckFixture()
	c.regs[1].Status = "offline"
	c.onSleep = func() {
		if c.clock.Sub(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)) >= 20*time.Second {
			c.regs[1].Status = "online"
		}
	}
	if code, stdout, stderr := c.run(t, time.Minute); code != exitOK {
		t.Fatalf("終了コード = %d (stdout: %s, stderr: %s)", code, stdout, stderr)
	}
	if c.regsCalls != 5 {
		t.Errorf("GitHub への問い合わせ %d 回。want 5 回 (5 秒ごと)", c.regsCalls)
	}
}

// 期限までにそろわなければ、未確認の項目と再開の方法を示して失敗する。
func TestSetupCheckTimesOut(t *testing.T) {
	tests := []struct {
		name   string
		prep   func(c *checkFixture)
		stdout []string
		// noGitHub は、GitHub に問い合わせないはずか (前の項目がそろわない)。
		noGitHub bool
	}{
		{"エージェントが応答しない", func(c *checkFixture) { c.snapErr = errors.New("connection refused") },
			[]string{"× エージェント: 応答しない (connection refused)", "× 設定の同期: エージェントの応答を待っています"}, true},
		{"版が違う", func(c *checkFixture) { c.snap.Agent.Version = "9.9.9" },
			[]string{"× エージェント: 動いている版が 9.9.9"}, true},
		{"版を名乗らない", func(c *checkFixture) { c.snap.Agent = nil },
			[]string{"× エージェント: 応答したが版を名乗らない"}, true},
		{"同期の誤り", func(c *checkFixture) { c.snap.Sync.Status = protocol.SyncError },
			[]string{"✓ エージェント", "× 設定の同期: 同期の状態が error"}, true},
		{"まだ取得していない", func(c *checkFixture) { c.snap.Sync.Revision = nil },
			[]string{"× 設定の同期: エージェントがまだ設定を取得していない"}, true},
		{"置き場を読めない", func(c *checkFixture) { c.revOK = false },
			[]string{"× 設定の同期: 設定の置き場 (last-known-good) を読めない"}, true},
		{"古いリビジョン", func(c *checkFixture) {
			old := strings.Repeat("f", 40)
			c.snap.Sync.Revision = &old
		}, []string{"× 設定の同期: エージェントのリビジョン fffffff が、置き場の 0123456 と違う", "× ランナーの台数: 設定の同期を待っています"}, true},
		{"台数が足りない", func(c *checkFixture) { c.local = c.local[:1] },
			[]string{"× ランナーの台数: 設定は 2 台、この Mac に登録済みは 1 台"}, true},
		{"作りかけと別のマシンのものは数えない", func(c *checkFixture) {
			c.local[1].Registered = false
			c.local = append(c.local, runner.Instance{Name: "mac-2-1", MachineID: "mac-2", Scope: "org:mylab", Registered: true})
		}, []string{"× ランナーの台数: 設定は 2 台、この Mac に登録済みは 1 台"}, true},
		{"接続していない", func(c *checkFixture) { c.regs[0].Status = "offline" },
			[]string{"✓ ランナーの台数", "× GitHub への接続: 1/2 台 (接続していない: mac-1-1)"}, false},
		{"GitHub に無い", func(c *checkFixture) { c.regs = c.regs[1:] },
			[]string{"× GitHub への接続: 1/2 台 (GitHub に無い: mac-1-1)"}, false},
		{"GitHub を読めない", func(c *checkFixture) { c.regsErr = errors.New("403 Forbidden") },
			[]string{"× GitHub への接続: GitHub のランナーの一覧を読めない (403 Forbidden)"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCheckFixture()
			tt.prep(c)
			code, stdout, stderr := c.run(t, 30*time.Second)
			if code != exitError {
				t.Fatalf("終了コード = %d。want %d (stdout: %s)", code, exitError, stdout)
			}
			for _, want := range tt.stdout {
				check(t, "stdout", stdout, want)
			}
			check(t, "stderr", stderr, "30s 待っても、確かめられない項目があります")
			check(t, "stderr", stderr, "sudo pochi setup")
			check(t, "stderr", stderr, "https://github.com/organizations/mylab/settings/actions/runners")
			if tt.noGitHub && c.regsCalls != 0 {
				t.Errorf("前の項目がそろわないのに GitHub に %d 回問い合わせた", c.regsCalls)
			}
		})
	}
}

// マシン側の設定が無ければ (初期設定が済んでいない)、待たずに止まる。
func TestSetupCheckWithoutMachine(t *testing.T) {
	var out, errOut bytes.Buffer
	load := func(string) (machine.Machine, error) { return machine.Machine{}, machine.ErrNotInitialized }
	code := setupCheck(context.Background(), setupCheckDeps{}, load, service.Layout{}, time.Minute, &out, &errOut)
	if code != exitError {
		t.Errorf("終了コード = %d", code)
	}
	check(t, "stderr", errOut.String(), "初期設定が済んでいない")
}

// 隠しユーザーとして起こされた setup は、確かめる段だけを行う。
func TestSetupAsAgentUserOnlyChecks(t *testing.T) {
	f := newSetupFixture()
	f.deps.username = func() (string, error) { return "_pochi", nil }
	f.deps.euid = 200
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	c := newCheckFixture()
	f.deps.check = setupCheckDeps{
		fetchSnapshot: func(context.Context) (*protocol.Snapshot, error) { return c.snap, nil },
		loadConfig:    func() (configsync.Revision, bool) { return c.rev, true },
		local:         func() ([]runner.Instance, error) { return c.local, nil },
		registered: func(context.Context, machine.Machine) ([]runner.Registration, error) {
			return c.regs, nil
		},
		now:   time.Now,
		sleep: func(time.Duration) {},
	}
	code, stdout, stderr := f.setup("--verify-timeout", "1m")
	if code != exitOK || len(f.calls) != 0 {
		t.Errorf("終了コード = %d、段 = %q (stderr: %s)", code, f.calls, stderr)
	}
	check(t, "stdout", stdout, "✓ GitHub への接続")
}

// 段の並び: 鍵 → 置く → 標準環境 → 初期設定 → 選んだ道具を残す → 確かめる。鍵は最後に外す。
func TestSetupEnvStageOrder(t *testing.T) {
	f := newSetupFixture()
	f.trace = true
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	code, stdout, stderr := f.setup("--tools", "ffmpeg,tex")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{
		"lock /var/run/pochi-setup.lock",
		"install",
		"env plan=false tools=ffmpeg,tex",
		"run /usr/local/bin/pochi init --org mylab",
		"save tools=ffmpeg,tex",
		"diagnose",
		"as _pochi /usr/local/bin/pochi setup --verify-timeout 5m0s",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", f.calls, want)
	}
	if !f.released {
		t.Error("鍵を外していない")
	}
	check(t, "stdout", stdout, "== setup 2/4. ランナーの標準環境を揃える")
	if f.envReqs[0].cltTimeout != envsetup.DefaultCLTTimeout {
		t.Errorf("CLT の期限 = %s", f.envReqs[0].cltTimeout)
	}
}

// 選んだ道具: 省けば保存済みのものを使い、同じなら書かない。--tools= で外す。
func TestSetupToolsSelection(t *testing.T) {
	t.Run("省けば保存済みのもの", func(t *testing.T) {
		f := newSetupFixture()
		f.trace = true
		f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"), Tools: []string{"google-chrome"}}, nil
		if code, _, stderr := f.setup("--clt-timeout", "1h"); code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
		}
		if got := f.envReqs[0]; len(got.tools) != 1 || got.tools[0] != "google-chrome" || got.cltTimeout != time.Hour {
			t.Errorf("標準環境の段への指示 = %+v", got)
		}
		for _, c := range f.calls {
			if strings.HasPrefix(c, "save") {
				t.Errorf("--tools を渡していないのに書いた: %q", c)
			}
		}
	})
	t.Run("同じなら書かない", func(t *testing.T) {
		f := newSetupFixture()
		f.trace = true
		f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"), Tools: []string{"ffmpeg"}}, nil
		f.setup("--tools", "ffmpeg")
		for _, c := range f.calls {
			if strings.HasPrefix(c, "save") {
				t.Errorf("同じなのに書いた: %q", c)
			}
		}
	})
	t.Run("空で外す", func(t *testing.T) {
		f := newSetupFixture()
		f.trace = true
		f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"), Tools: []string{"ffmpeg"}}, nil
		if code, _, stderr := f.setup("--tools="); code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
		}
		if !slices.Contains(f.calls, "save tools=") || len(f.envReqs[0].tools) != 0 {
			t.Errorf("外していない: %q", f.calls)
		}
	})
	t.Run("選べない道具", func(t *testing.T) {
		f := newSetupFixture()
		code, _, stderr := f.setup("--org", "mylab", "--tools", "gh")
		if code != exitUsage || len(f.calls) != 0 || len(f.envReqs) != 0 {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
		check(t, "stderr", stderr, `--tools: 道具 "gh" は選べない`)
	})
	t.Run("保存済みのものが選べなくなった", func(t *testing.T) {
		f := newSetupFixture()
		f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"), Tools: []string{"retired"}}, nil
		code, _, stderr := f.setup()
		if code != exitError || len(f.calls) != 0 {
			t.Errorf("終了コード = %d、段 = %q", code, f.calls)
		}
		check(t, "stderr", stderr, "--tools で選び直してください")
	})
	t.Run("CLT の期限が 0", func(t *testing.T) {
		f := newSetupFixture()
		if code, _, _ := f.setup("--org", "mylab", "--clt-timeout", "0s"); code != exitUsage {
			t.Errorf("終了コード = %d", code)
		}
	})
}

// 標準環境が揃わなければ、初期設定 (ランナーの登録) に進まない。
func TestSetupStopsWhenEnvIncomplete(t *testing.T) {
	f := newSetupFixture()
	f.envErr = &envsetup.Incomplete{Reason: "Command Line Tools が入っていません", Next: []string{"GUI でログインする"}}
	code, stdout, stderr := f.setup("--org", "mylab")
	if code != exitError || !slices.Equal(f.calls, []string{"install"}) {
		t.Errorf("終了コード = %d、段 = %q", code, f.calls)
	}
	check(t, "stderr", stderr, "Command Line Tools が入っていません")
	check(t, "stderr", stderr, "  - GUI でログインする")
	check(t, "stderr", stderr, "初期設定 (ランナーの登録) に進みません")
	if strings.Contains(stdout, "3/4") || !f.released {
		t.Errorf("初期設定に進んだか、鍵を外していない (released=%v)", f.released)
	}
	// 理由の分からない誤りも、同じく止まる
	f = newSetupFixture()
	f.envErr = errors.New("xcode-select を実行できない")
	if code, _, stderr := f.setup("--org", "mylab"); code != exitError || len(f.calls) != 1 {
		t.Errorf("終了コード = %d、段 = %q", code, f.calls)
	} else {
		check(t, "stderr", stderr, "揃えられませんでした (xcode-select を実行できない)")
	}
}

// 二重実行: ほかの setup が鍵を持っていれば、何もせずに止まる。
func TestSetupBusy(t *testing.T) {
	f := newSetupFixture()
	f.lockErr = errInitBusy
	code, _, stderr := f.setup("--org", "mylab")
	if code != exitError || len(f.calls) != 0 || len(f.envReqs) != 0 {
		t.Errorf("終了コード = %d、段 = %q", code, f.calls)
	}
	check(t, "stderr", stderr, "ほかの pochi setup が動いています")
}

// 計画だけ: 標準環境も調べて見せるが、揃えない。鍵も取らない。
func TestSetupPlanShowsEnv(t *testing.T) {
	f := newSetupFixture()
	f.trace = true
	code, stdout, _ := f.setup("--org", "mylab", "--dry-run", "--tools", "tex")
	want := []string{"install --dry-run", "env plan=true tools=tex"}
	if code != exitOK || !slices.Equal(f.calls, want) {
		t.Errorf("終了コード = %d、段 = %q", code, f.calls)
	}
	check(t, "stdout", stdout, "== setup 2/4. ランナーの標準環境を揃える (計画)")
}

// 確かめる段: 置いてあるランナーごとに、ジョブのユーザーとして選んだ道具まで確かめてから、_pochi として確かめる。
func TestSetupProbesRunners(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"), Tools: []string{"ffmpeg"}}, nil
	f.runnerNames = []string{"mac-1-1", "mac-1-2"}
	code, stdout, stderr := f.setup()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{
		"install",
		"run /usr/local/bin/pochi init --org mylab",
		"as _pochirunner /usr/local/bin/pochi runner-user probe mac-1-1 ffmpeg",
		"as _pochirunner /usr/local/bin/pochi runner-user probe mac-1-2 ffmpeg",
		"as _pochi /usr/local/bin/pochi setup --verify-timeout 5m0s",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", f.calls, want)
	}
	checkAll(t, "stdout", stdout, "ランナー mac-1-2 の環境 (_pochirunner として)", "[警告] 本体の自動スリープ", "15 分", "電源設定を確認", "[調べられない] 停電後の自動起動", "警告 1 件、未確認 1 件")
	if strings.Count(stdout, "本体の自動スリープ") != 1 || strings.Index(stdout, "本体の自動スリープ") > strings.Index(stdout, "ランナー mac-1-1 の環境") {
		t.Fatalf("環境診断は probe の前に一度だけ行う: %s", stdout)
	}
}

// ジョブのユーザーとしての確認に通らなければ、完了にしない (_pochi の確認にも進まない)。全部のランナーを見てから止まる。
func TestSetupStopsWhenProbeFails(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	f.runnerNames = []string{"mac-1-1", "mac-1-2"}
	f.probeErr = errors.New("exit status 1")
	code, stdout, stderr := f.setup()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "as _pochi ") {
			t.Errorf("確認に通らないのに先へ進んだ: %q", c)
		}
	}
	if n := len(f.calls); n < 2 || !strings.Contains(f.calls[n-1], "probe mac-1-2") {
		t.Errorf("全部のランナーを見ていない: %q", f.calls)
	}
	checkAll(t, "stderr", stderr, "通らなかったランナー: mac-1-1, mac-1-2", "権限とセキュリティ製品の記録")
	if strings.Contains(stdout, "セットアップが終わりました") {
		t.Error("完了と表示した")
	}
}

// ランナーの置き場を読めなければ、確かめられないので完了にしない。
func TestSetupStopsWhenRunnersUnreadable(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}, nil
	f.deps.runners = func() ([]string, error) { return nil, errors.New("runner: ランナーの置き場を読めない") }
	code, _, stderr := f.setup()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	check(t, "stderr", stderr, "ランナーの置き場を読めない")
}

// 表示専用ユーザーを使っている Mac では、初期設定のあとで display-user on を起こし直す。使っていなければ起こさない。
func TestSetupRepairsDisplayUser(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"), DisplayUser: true}, nil
	code, stdout, stderr := f.setup()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := []string{
		"install",
		"run /usr/local/bin/pochi init --org mylab",
		"run /usr/local/bin/pochi display-user on",
		"as _pochi /usr/local/bin/pochi setup --verify-timeout 5m0s",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("段が違う:\n got %q\nwant %q", f.calls, want)
	}
	check(t, "stdout", stdout, "表示専用ユーザーを確かめる")

	f.saved.DisplayUser = false
	f.calls = nil
	if code, _, stderr := f.setup(); code != exitOK || slices.Contains(f.calls, "run /usr/local/bin/pochi display-user on") {
		t.Errorf("使っていないのに起こした: %d %q %s", code, f.calls, stderr)
	}

	// 止まったら、確かめる段へ進まない
	f.saved.DisplayUser = true
	f.calls = nil
	run := f.deps.runBinary
	f.deps.runBinary = func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
		if slices.Contains(argv, "display-user") {
			f.calls = append(f.calls, "run "+strings.Join(argv, " "))
			return errors.New("exit status 1")
		}
		return run(ctx, argv, stdout, stderr)
	}
	code, _, stderr = f.setup()
	if code != exitError || !strings.Contains(stderr, "表示専用ユーザーの段で止まりました") {
		t.Errorf("止まらない: %d %s", code, stderr)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "as _pochi") }) {
		t.Errorf("止まったのに確かめる段へ進んだ: %q", f.calls)
	}
}

func TestSetupCancelledDuringDiagnosis(t *testing.T) {
	f := newSetupFixture()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.deps.diagnose = func(context.Context) []doctor.Result {
		cancel()
		return []doctor.Result{{Status: doctor.Unknown}}
	}
	var out, stderr bytes.Buffer
	code := setupMain(ctx, f.deps, []string{"--org", "mylab"}, &out, &stderr)
	if code != exitError || len(f.calls) != 2 || strings.Contains(out.String(), "セットアップが終わりました") {
		t.Fatalf("中断後に続行: %d %q %s", code, f.calls, out.String())
	}
	check(t, "stderr", stderr.String(), "中断")
}

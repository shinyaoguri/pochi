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
}

func newSetupFixture() *setupFixture {
	f := &setupFixture{savedErr: fmt.Errorf("%w: machine.json", machine.ErrNotInitialized)}
	layout := service.Layout{
		User:        "_pochi",
		BinPath:     "/usr/local/bin/pochi",
		MachineFile: "/var/pochi/machine.json",
		LogDir:      "/Library/Logs/pochi",
		ConfigDir:   "/var/pochi/config",
	}
	f.deps = setupDeps{
		goos: "darwin", goarch: "arm64", hostSupported: true, euid: 0,
		username:      func() (string, error) { return "root", nil },
		executable:    func() (string, error) { return "/tmp/x/pochi", nil },
		layout:        layout,
		legacyRunners: func() (bool, error) { return f.legacy, nil },
		loadMachine: func(string) (machine.Machine, error) {
			return f.saved, f.savedErr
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
			return f.asErr
		},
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
	check(t, "stdout", stdout, "セットアップが終わりました")
}

// 導入済みの Mac: --org を省くと、マシン側の設定の organization で init を起こす。
func TestSetupInstalledUsesSavedOrg(t *testing.T) {
	f := newSetupFixture()
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "MyLab"}, nil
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
			f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab"}, nil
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
	load := func(string) (machine.Machine, error) { return machine.Machine{ID: "mac-1", Org: "mylab"}, nil }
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
	f.saved, f.savedErr = machine.Machine{ID: "mac-1", Org: "mylab"}, nil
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

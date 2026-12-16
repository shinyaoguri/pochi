package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/maintenance"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

const pausedRecord = `{"version":1,"started_at":"2026-12-17T03:00:00Z","group_id":9,"runners":[` +
	`{"name":"mac-mini-1-1","group_id":1,"group_name":"Default"}]}`

// oneGroupGitHub は、ランナー mac-mini-1-1 が 1 台いる organization の代わり。
type oneGroupGitHub struct {
	in   int64
	busy bool
	// repos は休止用の group に選ばれているリポジトリの件数。
	repos   int
	moveErr error
}

func (g *oneGroupGitHub) Groups(context.Context, string) ([]runner.Group, error) {
	return []runner.Group{
		{ID: 1, Name: "Default", Visibility: runner.VisibilityAll, Repositories: -1},
		{ID: 9, Name: maintenance.GroupName, Visibility: runner.VisibilitySelected, Repositories: -1},
	}, nil
}

func (g *oneGroupGitHub) GroupRepositoryCount(context.Context, string, int64) (int, error) {
	return g.repos, nil
}

func (g *oneGroupGitHub) GroupRunners(_ context.Context, _ string, id int64) ([]runner.Registration, error) {
	if id != g.in {
		return nil, nil
	}
	return []runner.Registration{{ID: 42, Name: "mac-mini-1-1", Status: "online", Busy: g.busy}}, nil
}

func (g *oneGroupGitHub) CreateEmptyGroup(context.Context, string, string) (runner.Group, error) {
	return runner.Group{}, errors.New("group はもうある")
}

func (g *oneGroupGitHub) MoveToGroup(_ context.Context, _ string, groupID, _ int64) error {
	if g.moveErr != nil {
		return g.moveErr
	}
	g.in = groupID
	return nil
}

// workerCommander は、pgrep に working のとおり答え、ほかは recordingCommander に任せる。
type workerCommander struct {
	*recordingCommander
	working  func() bool
	pgrepErr error
}

func (c *workerCommander) Run(ctx context.Context, argv []string) ([]byte, error) {
	if argv[0] != pgrepPath {
		return c.recordingCommander.Run(ctx, argv)
	}
	if want := "/usr/bin/pgrep -u _pochirunner -x Runner.Worker"; service.Quote(argv) != want {
		return nil, fmt.Errorf("pgrep の引数が %q", argv)
	}
	switch {
	case c.pgrepErr != nil:
		return nil, c.pgrepErr
	case c.working():
		return []byte("123\n"), nil
	}
	return nil, &service.ExitError{Argv: argv, Code: 1}
}

// maintenanceFixture は、登録の済んだランナー mac-mini-1-1 とエージェントが動いている Mac。
type maintenanceFixture struct {
	layout  service.Layout
	cmd     *workerCommander
	gh      *oneGroupGitHub
	deps    maintenanceDeps
	now     time.Time
	working bool
	// locked は root の鍵、stageLocked は隠しユーザーの段の鍵を取れないときの誤り。
	locked, stageLocked error
	// ranAs は、隠しユーザーとして起こしたコマンド。loaded は、そのとき (段が始まる前) にランナーの LaunchDaemon が読み込まれていたか。
	ranAs  []string
	loaded []bool
}

const maintenanceRunnerLabel = service.LabelPrefix + "runner.mac-mini-1-1"

func newMaintenanceFixture(t *testing.T) *maintenanceFixture {
	t.Helper()
	base := newInstallFixture(t)
	base.initialized(t)
	f := &maintenanceFixture{layout: base.layout, gh: &oneGroupGitHub{in: 1}, now: time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)}
	f.layout.InitLockFile, f.layout.InitStageLockFile = "root.lock", "stage.lock"
	f.cmd = &workerCommander{recordingCommander: base.cmd, working: func() bool { return f.working }}
	if _, ok := base.cmd.loaded[maintenanceRunnerLabel]; !ok {
		t.Fatalf("土台のランナーが読み込まれていない: %v", base.cmd.loaded)
	}
	f.deps = maintenanceDeps{
		goos: "darwin", euid: 0,
		username:   func() (string, error) { return "root", nil },
		executable: func() (string, error) { return "/usr/local/bin/pochi", nil },
		service:    &service.Manager{Layout: f.layout, Cmd: f.cmd, Sleep: func(time.Duration) {}},
		local:      (&runner.Manager{Layout: f.layout}).List,
		lock: func(path string) (func(), error) {
			switch path {
			case "root.lock":
				return func() {}, f.locked
			case "stage.lock":
				return func() {}, f.stageLocked
			}
			return nil, fmt.Errorf("知らない鍵 %q", path)
		},
		github: func(context.Context, machine.Machine) (maintenance.GitHub, error) { return f.gh, nil },
		now:    func() time.Time { return f.now },
		sleep: func(ctx context.Context, d time.Duration) error {
			f.now = f.now.Add(d)
			return ctx.Err()
		},
	}
	f.deps.runAs = func(ctx context.Context, user string, argv []string, stdout, stderr io.Writer) error {
		_, loaded := f.cmd.loaded[maintenanceRunnerLabel]
		f.ranAs, f.loaded = append(f.ranAs, user+" "+strings.Join(argv, " ")), append(f.loaded, loaded)
		child := f.deps
		child.euid = 250
		child.username = func() (string, error) { return user, nil }
		if code := maintenanceMain(ctx, child, argv[2:], stdout, stderr); code != exitOK {
			return fmt.Errorf("exit status %d", code)
		}
		return nil
	}
	return f
}

func (f *maintenanceFixture) run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	f.cmd.calls, f.ranAs, f.loaded = nil, nil, nil
	code = maintenanceMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func (f *maintenanceFixture) runnerLoaded() bool {
	_, ok := f.cmd.loaded[maintenanceRunnerLabel]
	return ok
}

const safeText = "保守してよい"

func TestMaintenanceOnAndOff(t *testing.T) {
	f := newMaintenanceFixture(t)
	code, stdout, stderr := f.run("on", "--timeout", "2h")
	if code != exitOK || !strings.Contains(stdout, safeText) {
		t.Fatalf("終了コード = %d\n%s%s", code, stdout, stderr)
	}
	if want := []string{"_pochi /usr/local/bin/pochi maintenance on --timeout 2h0m0s"}; !slices.Equal(f.ranAs, want) {
		t.Errorf("隠しユーザーとして起こしたもの: %q。want %q", f.ranAs, want)
	}
	// 空いたと確かめる段が終わるまで、ランナーは動いたまま
	if !f.loaded[0] || f.runnerLoaded() || !f.cmd.disabled[maintenanceRunnerLabel] {
		t.Errorf("止める前 = %v、止めたあと loaded = %v disabled = %v", f.loaded, f.runnerLoaded(), f.cmd.disabled)
	}
	if !slices.Contains(f.cmd.calls, lanRestartLine) {
		t.Error("エージェントを起こし直していない")
	}
	if f.gh.in != 9 {
		t.Errorf("ランナーの group が %d", f.gh.in)
	}

	if code, stdout, _ := f.run("status"); code != exitOK || !strings.Contains(stdout, "から休止しています") || !strings.Contains(stdout, "mac-mini-1-1\tstopped\t(戻す先: Default)") {
		t.Errorf("status: %d\n%s", code, stdout)
	}

	code, stdout, stderr = f.run("off")
	if code != exitOK {
		t.Fatalf("終了コード = %d\n%s%s", code, stdout, stderr)
	}
	// 起こしてから戻す
	if len(f.loaded) != 1 || f.cmd.disabled[maintenanceRunnerLabel] {
		t.Errorf("ranAs = %q loaded = %v disabled = %v", f.ranAs, f.loaded, f.cmd.disabled)
	}
	boot := slices.IndexFunc(f.cmd.calls, func(c string) bool { return strings.HasPrefix(c, "/bin/launchctl bootstrap system") })
	if boot < 0 {
		t.Errorf("ランナーを起こしていない: %q", f.cmd.calls)
	}
	if f.gh.in != 1 {
		t.Errorf("ランナーの group が %d", f.gh.in)
	}
	if code, stdout, _ := f.run("status"); code != exitOK || !strings.Contains(stdout, "休止していません") {
		t.Errorf("status: %d\n%s", code, stdout)
	}
}

// 空いたと言えないときは、ランナーを止めず、保守してよいとも言わない。
func TestMaintenanceOnNotSafe(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(f *maintenanceFixture)
		// paused は、受付を止めたまま終わるか。
		paused bool
		want   string
	}{
		{"ジョブが終わらない", func(f *maintenanceFixture) { f.gh.busy = true }, true, "確かめられていません"},
		{"プロセスを確かめられない", func(f *maintenanceFixture) { f.cmd.pgrepErr = &service.ExitError{Code: 2} }, true, "確かめられていません"},
		{"止める直前にジョブのプロセスがある", func(f *maintenanceFixture) {
			runAs := f.deps.runAs
			f.deps.runAs = func(ctx context.Context, user string, argv []string, stdout, stderr io.Writer) error {
				err := runAs(ctx, user, argv, stdout, stderr)
				f.working = true
				return err
			}
		}, true, "Runner.Worker"},
		{"移せない", func(f *maintenanceFixture) { f.gh.moveErr = runner.ErrGroupsForbidden }, true, "確かめられていません"},
		{"休止用の group が使える", func(f *maintenanceFixture) { f.gh.repos = 1 }, false, "休止を始められませんでした"},
		{"前の段が残っている", func(f *maintenanceFixture) { f.stageLocked = errInitBusy }, false, "まだ動いています"},
		{"止め切れない", func(f *maintenanceFixture) { f.cmd.failOn = "launchctl bootout" }, true, "止め切れませんでした"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newMaintenanceFixture(t)
			tt.setup(f)
			code, stdout, stderr := f.run("on")
			if code != exitError || strings.Contains(stdout, safeText) || !strings.Contains(stderr, tt.want) {
				t.Errorf("終了コード = %d\n%s%s", code, stdout, stderr)
			}
			if !f.runnerLoaded() {
				t.Error("ランナーを止めた")
			}
			// 止まっていないのに、休止できていると読める表示をしない
			if _, stdout, _ := f.run("status"); strings.Contains(stdout, "から休止しています") {
				t.Errorf("status:\n%s", stdout)
			}
			active, _ := maintenance.Active(f.layout.MaintenanceFile)
			if active != tt.paused || strings.Contains(stderr, "止めたままにしてあります") != tt.paused {
				t.Errorf("active = %v。want %v\n%s", active, tt.paused, stderr)
			}
		})
	}
}

// 休止の前から止めてあったランナーは、再開しても起こさない。
func TestMaintenanceKeepsStoppedRunner(t *testing.T) {
	f := newMaintenanceFixture(t)
	delete(f.cmd.loaded, maintenanceRunnerLabel)
	f.cmd.disabled = map[string]bool{maintenanceRunnerLabel: true}
	if code, stdout, stderr := f.run("on"); code != exitOK {
		t.Fatalf("on: %d\n%s%s", code, stdout, stderr)
	}
	code, stdout, stderr := f.run("off")
	if code != exitOK || !strings.Contains(stdout, "前から止まっていた") {
		t.Fatalf("off: %d\n%s%s", code, stdout, stderr)
	}
	if !f.cmd.disabled[maintenanceRunnerLabel] || f.gh.in != 1 {
		t.Errorf("disabled = %v、group = %d", f.cmd.disabled, f.gh.in)
	}
}

func TestMaintenanceOffKeepsPausedWhenItFails(t *testing.T) {
	f := newMaintenanceFixture(t)
	if code, _, stderr := f.run("on"); code != exitOK {
		t.Fatal(stderr)
	}
	f.gh.moveErr = errors.New("つながらない")
	if code, _, stderr := f.run("off"); code != exitError || !strings.Contains(stderr, "もう一度") {
		t.Errorf("off: %d\n%s", code, stderr)
	}
	if active, _ := maintenance.Active(f.layout.MaintenanceFile); !active {
		t.Error("戻せていないのに、記録を消した")
	}
	f.gh.moveErr = nil
	if code, _, stderr := f.run("off"); code != exitOK || f.gh.in != 1 {
		t.Errorf("やり直した off: %d、group = %d\n%s", code, f.gh.in, stderr)
	}
}

// 起こせないランナーがあっても、group は戻して休止を終える。起こせなかったことは 0 以外で知らせる。
func TestMaintenanceOffWhenRunnerDoesNotStart(t *testing.T) {
	f := newMaintenanceFixture(t)
	if code, _, stderr := f.run("on"); code != exitOK {
		t.Fatal(stderr)
	}
	f.cmd.failOn = "launchctl bootstrap"
	code, _, stderr := f.run("off")
	if code != exitError || !strings.Contains(stderr, "起こせなかったランナーがあります (mac-mini-1-1)") {
		t.Errorf("off: %d\n%s", code, stderr)
	}
	if active, _ := maintenance.Active(f.layout.MaintenanceFile); active || f.gh.in != 1 {
		t.Errorf("active = %v、group = %d", active, f.gh.in)
	}
}

// 計画を見せるだけのときと、断るときは、何も変えない。
func TestMaintenanceChangesNothing(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(f *maintenanceFixture)
		args  []string
		code  int
		want  string
	}{
		{"on --dry-run", nil, []string{"on", "--dry-run"}, exitOK, "pochi-maintenance"},
		{"off --dry-run", nil, []string{"off", "--dry-run"}, exitOK, "元の runner group"},
		{"sudo なし", func(f *maintenanceFixture) { f.deps.euid = 501 }, []string{"on"}, exitError, "sudo"},
		{"macOS でない", func(f *maintenanceFixture) { f.deps.goos = "linux" }, []string{"on"}, exitError, "macOS"},
		{"ほかの操作が動いている", func(f *maintenanceFixture) { f.locked = errInitBusy }, []string{"on"}, exitError, "動いています"},
		{"初期設定の前", func(f *maintenanceFixture) { os.Remove(f.layout.MachineFile) }, []string{"on"}, exitError, "初期設定"},
		{"短すぎる期限", nil, []string{"on", "--timeout", "30s"}, exitUsage, "--timeout"},
		{"知らない操作", nil, []string{"pause"}, exitUsage, "未知の操作"},
		{"余分な引数", nil, []string{"off", "mac-mini-1-1"}, exitUsage, "余分な引数"},
		{"引数なし", nil, nil, exitUsage, "使い方"},
		{"使い方", nil, []string{"--help"}, exitOK, "使い方"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newMaintenanceFixture(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			code, stdout, stderr := f.run(tt.args...)
			if code != tt.code || !strings.Contains(stdout+stderr, tt.want) {
				t.Errorf("終了コード = %d\n%s%s", code, stdout, stderr)
			}
			if len(f.ranAs) != 0 || len(f.cmd.calls) != 0 || f.gh.in != 1 {
				t.Errorf("ranAs = %q calls = %q group = %d", f.ranAs, f.cmd.calls, f.gh.in)
			}
		})
	}
}

// 読めない記録では、off は何も動かさず、直し方を示す。
func TestMaintenanceBrokenRecord(t *testing.T) {
	f := newMaintenanceFixture(t)
	if err := os.WriteFile(f.layout.MaintenanceFile, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := f.run("off")
	if code != exitError || !strings.Contains(stderr, f.layout.MaintenanceFile) || len(f.ranAs) != 0 {
		t.Errorf("off: %d ranAs = %q\n%s", code, f.ranAs, stderr)
	}
	if code, stdout, _ := f.run("status"); code != exitError || strings.Contains(stdout, "休止していません") {
		t.Errorf("status: %d\n%s", code, stdout)
	}
}

// 休止中は、setup と init がランナーを足したり入れ直したりしない。計画を見せるだけなら止めない。
func TestSetupAndInitRefuseDuringMaintenance(t *testing.T) {
	for name, body := range map[string]string{"休止中": pausedRecord, "読めない記録": "{"} {
		t.Run(name, func(t *testing.T) {
			s := newSetupFixture()
			s.deps.layout.MaintenanceFile = t.TempDir() + "/maintenance.json"
			i := newInitFixture(t)
			for _, path := range []string{s.deps.layout.MaintenanceFile, i.layout.MaintenanceFile} {
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if code, _, stderr := s.setup("--org", "mylab"); code != exitError || !strings.Contains(stderr, "休止") || len(s.calls) != 0 {
				t.Errorf("setup: %d calls = %q\n%s", code, s.calls, stderr)
			}
			if code, _, stderr := s.setup("--org", "mylab", "--dry-run"); code != exitOK {
				t.Errorf("setup --dry-run: %d\n%s", code, stderr)
			}
			if code, _, stderr := i.run("--org", "mylab", "--id", "mac-mini-1"); code != exitError || !strings.Contains(stderr, "休止") || len(i.ranAs) != 0 {
				t.Errorf("init: %d ranAs = %q\n%s", code, i.ranAs, stderr)
			}
		})
	}
}

// エージェントは、記録があるか読めない間を休止中として扱い、読めないことは 1 度だけ記録する。
func TestPausedBy(t *testing.T) {
	path := t.TempDir() + "/maintenance.json"
	var logs bytes.Buffer
	paused := pausedBy(path, newRepeated(log.New(&logs, "", 0), "", "読めるようになりました"))
	if paused() {
		t.Error("記録が無いのに休止中")
	}
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !paused() || !paused() {
		t.Error("読めない記録を、休止していないとみなした")
	}
	if n := strings.Count(logs.String(), "休止中として扱い"); n != 1 {
		t.Errorf("記録が %d 回: %s", n, logs.String())
	}
	if err := os.WriteFile(path, []byte(pausedRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	if !paused() {
		t.Error("記録があるのに休止していない")
	}
}

// 休止中のエージェントは、設定が求めるランナーを登録しない。再開したら登録する。
func TestWiredAgentPausesDuringMaintenance(t *testing.T) {
	f := newWiredFixture(t)
	f.layout.MaintenanceFile = f.layout.DataDir + "/maintenance.json"
	if err := os.WriteFile(f.layout.MaintenanceFile, []byte(pausedRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	w, err := newWiring(f.deps(), f.machine, state.New(state.Options{}), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.syncer.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.rec.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.runners.List(); len(list) != 0 {
		t.Fatalf("休止中に登録した: %+v", list)
	}
	if err := os.Remove(f.layout.MaintenanceFile); err != nil {
		t.Fatal(err)
	}
	if err := w.rec.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.runners.List(); len(list) == 0 {
		t.Fatal("再開しても登録しない")
	}
}

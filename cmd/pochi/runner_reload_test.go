package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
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

const (
	reloadHomeGroup   = 1
	reloadParkedGroup = 9
)

// reloadFixture は、count 台のランナーが動いている Mac と organization を、1 つの時計の上で模したもの。
// 受け付けているランナーにはジョブが届き、launchd から外れたランナーは GitHub からも消える。
type reloadFixture struct {
	*initFixture
	names []string
	clock time.Time
	group map[string]int64
	// jobs は、実行中のジョブが終わる時刻。
	jobs map[string]time.Time
	// queue が 0 でなければ、受け付けている空いたランナーに、すぐ次のジョブ (この長さ) が届く。
	queue time.Duration
	// killed は、ジョブの実行中に launchd から外したランナー (起きてはいけない)。maxDown は、同時に受け付けていなかった枠の最大。
	killed  []string
	maxDown int
	// onSleep は、待つたびに呼ぶ。
	onSleep func()
	// dead は、入れ直しても GitHub につながらないランナー。lingering は、GitHub では空いていても残るジョブのプロセス。
	dead, lingering map[string]bool
	noGroup         bool
	moveErr         error
}

func newReloadFixture(t *testing.T, count int) *reloadFixture {
	t.Helper()
	f := &reloadFixture{clock: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC), group: map[string]int64{},
		jobs: map[string]time.Time{}, dead: map[string]bool{}, lingering: map[string]bool{}}
	for i := 1; i <= count; i++ {
		f.names = append(f.names, fmt.Sprintf("mac-mini-%d", i))
	}
	f.initFixture = newInstalledFixture(t, count, f.names...)
	for _, name := range f.names {
		f.group[name] = reloadHomeGroup
	}
	f.deps.service = &service.Manager{Layout: f.layout, Cmd: reloadCommander{f}, Sleep: func(time.Duration) {},
		CheckBinary: func(string) error { return nil }}
	f.deps.now = func() time.Time { return f.clock }
	f.reload = func(ctx context.Context, user string, args []string, stdout, stderr io.Writer) error {
		deps := maintenanceDeps{
			username: func() (string, error) { return user, nil },
			service:  f.deps.service, local: f.deps.local.List, lock: lockFile,
			github: func(context.Context, machine.Machine) (maintenance.GitHub, error) { return f, nil },
			now:    f.deps.now,
			sleep: func(ctx context.Context, d time.Duration) error {
				f.clock = f.clock.Add(d)
				f.tick()
				if f.onSleep != nil {
					f.onSleep()
				}
				return ctx.Err()
			},
		}
		if code := runnerReloadMain(ctx, deps, args, stdout, stderr); code != exitOK {
			return fmt.Errorf("exit status %d", code)
		}
		return nil
	}
	return f
}

func (f *reloadFixture) running(name string) bool { return f.clock.Before(f.jobs[name]) }

func (f *reloadFixture) loaded(name string) bool {
	_, ok := f.cmd.loaded[runnerLabelOf(name)]
	return ok
}

// tick は、受け付けている空いた枠にジョブを届け、受け付けていない枠を数える。
func (f *reloadFixture) tick() {
	down := 0
	for _, name := range f.names {
		accepting := f.loaded(name) && f.group[name] == reloadHomeGroup
		if !accepting {
			down++
		} else if f.queue > 0 && !f.running(name) {
			f.jobs[name] = f.clock.Add(f.queue)
		}
	}
	f.maxDown = max(f.maxDown, down)
}

func (f *reloadFixture) stale(name string) bool {
	f.t.Helper()
	data, err := os.ReadFile(f.layout.PlistPath(runnerLabelOf(name)))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data) == "前の版の plist"
}

// settled は、どのランナーも受け付けていて、記録が残っていないことを確かめる。
func (f *reloadFixture) settled() {
	f.t.Helper()
	for _, name := range f.names {
		if f.group[name] != reloadHomeGroup || !f.loaded(name) {
			f.t.Errorf("%s が受け付けていない (group %d、読み込み済み %v)", name, f.group[name], f.loaded(name))
		}
	}
	if active, err := maintenance.Active(f.layout.ReloadFile); active || err != nil {
		f.t.Errorf("記録が残っている (%v)", err)
	}
	if len(f.killed) > 0 {
		f.t.Errorf("ジョブの実行中に止めた: %q", f.killed)
	}
}

func (f *reloadFixture) reloadCalls() []string {
	var calls []string
	for _, argv := range f.ranAs {
		if argv[1] == runnerReloadCommand {
			calls = append(calls, strings.Join(argv[2:], " "))
		}
	}
	return calls
}

func (f *reloadFixture) Groups(ctx context.Context, _ string) ([]runner.Group, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err() // 実物の問い合わせと同じ
	}
	groups := []runner.Group{{ID: reloadHomeGroup, Name: "Default", Visibility: runner.VisibilityAll, Repositories: -1}}
	if !f.noGroup {
		groups = append(groups, runner.Group{ID: reloadParkedGroup, Name: maintenance.GroupName, Visibility: runner.VisibilitySelected})
	}
	return groups, nil
}

func (f *reloadFixture) GroupRepositoryCount(context.Context, string, int64) (int, error) {
	return 0, nil
}

func (f *reloadFixture) GroupRunners(_ context.Context, _ string, id int64) ([]runner.Registration, error) {
	var regs []runner.Registration
	for i, name := range f.names {
		if f.group[name] == id {
			status := "offline"
			if f.loaded(name) && (!f.dead[name] || f.stale(name)) {
				status = "online"
			}
			regs = append(regs, runner.Registration{ID: int64(i), Name: name, Status: status, Busy: f.running(name)})
		}
	}
	return regs, nil
}

func (f *reloadFixture) CreateEmptyGroup(context.Context, string, string) (runner.Group, error) {
	return runner.Group{}, errors.New("403 Forbidden")
}

func (f *reloadFixture) MoveToGroup(ctx context.Context, _ string, groupID, runnerID int64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if f.moveErr != nil && groupID == reloadHomeGroup {
		return f.moveErr
	}
	f.group[f.names[runnerID]] = groupID
	f.tick()
	return nil
}

// reloadCommander は、launchd の登録とジョブのプロセスを模す。
type reloadCommander struct{ f *reloadFixture }

func (c reloadCommander) Run(ctx context.Context, argv []string) ([]byte, error) {
	f := c.f
	line := service.Quote(argv)
	var workers []string
	for _, name := range f.names {
		if f.loaded(name) && (f.running(name) || f.lingering[name]) {
			workers = append(workers, name)
		}
	}
	switch argv[0] {
	case pgrepPath:
		if len(workers) == 0 {
			return nil, &service.ExitError{Argv: argv, Code: 1}
		}
		return []byte("123\n"), nil
	case psPath:
		out := "bash             /bin/bash ./run.sh\n"
		for _, name := range workers {
			out += "Runner.Worker    " + f.layout.RunnerDir(name) + "/bin/Runner.Worker spawnclient 120 123\n"
		}
		return []byte(out), nil
	}
	for _, name := range f.names {
		if line == "/bin/launchctl bootout system/"+runnerLabelOf(name) && f.running(name) {
			f.killed = append(f.killed, name)
		}
	}
	out, err := f.cmd.Run(ctx, argv)
	if err == nil && len(argv) == 4 && argv[1] == "bootstrap" {
		f.cmd.loaded[strings.TrimSuffix(filepath.Base(argv[3]), ".plist")] = "\tstate = running\n"
	}
	return out, err
}

func TestMaxReloading(t *testing.T) {
	tests := []struct{ total, down, want int }{
		{1, 0, 1}, {2, 0, 1}, {3, 0, 1}, {4, 0, 2}, {5, 0, 2}, {8, 0, 4},
		// すでに動いていない枠も、受け付けない半数に数える
		{4, 1, 1}, {8, 1, 3}, {8, 4, 1}, {2, 1, 1},
	}
	for _, tt := range tests {
		if got := maxReloading(tt.total, tt.down); got != tt.want {
			t.Errorf("maxReloading(%d, %d) = %d、want %d", tt.total, tt.down, got, tt.want)
		}
	}
}

// ジョブが絶えない Mac でも、ジョブを止めず、受け付ける枠を半数残したまま、全部を入れ直して終わる。
func TestInitRollsRunnersUnderLoad(t *testing.T) {
	for count := 1; count <= 5; count++ {
		t.Run(fmt.Sprintf("%d 枠", count), func(t *testing.T) {
			f := newReloadFixture(t, count)
			f.queue = 17 * time.Minute
			f.tick()
			code, out, errOut := f.run("--org", "mylab")
			if code != exitOK {
				t.Fatalf("終了コード = %d\n%s%s", code, out, errOut)
			}
			f.settled()
			for _, name := range f.names {
				if f.stale(name) {
					t.Errorf("%s が古い定義のまま", name)
				}
			}
			if limit := max(1, count/2); f.maxDown != limit {
				t.Errorf("同時に受け付けなかった枠 = %d、want %d", f.maxDown, limit)
			}
			check(t, "stdout", out, "初期設定が終わりました")
			// 起動時の検査が「古い定義のまま」と見た後なので、エージェントを起こし直す
			if last := f.cmd.mutations(); !strings.Contains(last[len(last)-1], agentLabel) {
				t.Errorf("最後にエージェントを起こし直していない: %q", last)
			}
		})
	}
}

// エージェントが空いていると答えたランナーを、先の組に入れる。問い合わせられなくても進める。
func TestInitRollsIdleRunnersFirst(t *testing.T) {
	f := newReloadFixture(t, 2)
	f.activity = []map[string]string{{"mac-mini-1": "busy", "mac-mini-2": "idle"}}
	f.jobs["mac-mini-1"] = f.clock.Add(10 * time.Minute)
	if code, out, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("終了コード = %d\n%s%s", code, out, errOut)
	}
	f.settled()
	calls := f.reloadCalls()
	want := []string{"prepare mac-mini-1 mac-mini-2", "drain --timeout 6h0m0s mac-mini-2", "resume"}
	if len(calls) != 5 || !slices.Equal(calls[:3], want) || !strings.HasSuffix(calls[3], " mac-mini-1") || calls[4] != "resume" {
		t.Errorf("runner-reload の呼び出し = %q", calls)
	}

	f = newReloadFixture(t, 2)
	f.activityErr = errors.New("connection refused")
	if code, out, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("エージェントに届かないとき: 終了コード = %d\n%s%s", code, out, errOut)
	}
	f.settled()
}

// 期限: 終わらないジョブは止めず、受付を戻し、残りを示して終わる。ジョブが終わってからやり直すと、残りだけを入れ直す。
func TestInitReloadTimeout(t *testing.T) {
	f := newReloadFixture(t, 2)
	f.activity = []map[string]string{{"mac-mini-1": "busy", "mac-mini-2": "idle"}}
	f.jobs["mac-mini-1"] = f.clock.Add(24 * time.Hour)
	code, out, errOut := f.run("--org", "mylab", "--wait", "10m")
	if code != exitError || strings.Contains(out, "初期設定が終わりました") {
		t.Fatalf("終了コード = %d\n%s%s", code, out, errOut)
	}
	f.settled()
	if !f.stale("mac-mini-1") || f.stale("mac-mini-2") {
		t.Errorf("古い定義のまま: 1 = %v、2 = %v", f.stale("mac-mini-1"), f.stale("mac-mini-2"))
	}
	checkAll(t, "stderr", errOut, "確かめられていないランナー: mac-mini-1\n", "実行中のジョブは止めていません", "sudo pochi setup")

	f.clock, f.ranAs = f.clock.Add(24*time.Hour), nil
	if code, out, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("やり直し: 終了コード = %d\n%s%s", code, out, errOut)
	}
	f.settled()
	if calls := f.reloadCalls(); f.stale("mac-mini-1") || calls[0] != "prepare mac-mini-1" {
		t.Errorf("やり直し: 古い定義のまま = %v、呼び出し = %q", f.stale("mac-mini-1"), calls)
	}
}

// Ctrl-C: 待っている間に止められたら、入れ直さずに受付を戻す。
func TestInitReloadInterrupted(t *testing.T) {
	f := newReloadFixture(t, 2)
	f.jobs["mac-mini-1"] = f.clock.Add(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onSleep = func() {
		if f.group["mac-mini-1"] == reloadParkedGroup {
			cancel()
		}
	}
	var out, errOut bytes.Buffer
	if code := initMain(ctx, f.deps, []string{"--org", "mylab"}, &out, &errOut); code != exitError {
		t.Fatalf("終了コード = %d\n%s%s", code, &out, &errOut)
	}
	f.settled()
	if !f.stale("mac-mini-1") || !f.stale("mac-mini-2") {
		t.Error("止められたのに入れ直した")
	}
}

// 受付を戻す前に止まった (戻せなかった) ら、記録が残り、次の setup が最初に戻す。
func TestInitRestoresLeftoverReload(t *testing.T) {
	f := newReloadFixture(t, 2)
	f.jobs["mac-mini-1"] = f.clock.Add(time.Hour)
	f.moveErr = errors.New("502 Bad Gateway")
	code, _, errOut := f.run("--org", "mylab", "--wait", "5m")
	if active, _ := maintenance.Active(f.layout.ReloadFile); code != exitError || !active {
		t.Fatalf("終了コード = %d、記録 = %v", code, active)
	}
	check(t, "stderr", errOut, "受付を止めたままのランナーがあります")

	// GitHub に届かないままなら、ほかの段へ進まない
	f.cmd.calls = nil
	if code, _, errOut := f.run("--org", "mylab"); code != exitError || len(f.cmd.mutations()) != 0 {
		t.Errorf("戻せないのに進んだ: %d %q\n%s", code, f.cmd.mutations(), errOut)
	}

	f.moveErr, f.ranAs = nil, nil
	if code, out, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("終了コード = %d\n%s%s", code, out, errOut)
	}
	f.settled()
	if calls := f.reloadCalls(); calls[0] != "restore" {
		t.Errorf("呼び出し = %q", calls)
	}
}

// 読めない記録は、直し方を示して止まる。
func TestInitBrokenReloadRecord(t *testing.T) {
	f := newReloadFixture(t, 1)
	f.ranAs = nil
	if err := os.WriteFile(f.layout.ReloadFile, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || len(f.cmd.mutations()) != 0 || len(f.ranAs) != 0 {
		t.Errorf("終了コード = %d、操作 = %q、%q", code, f.cmd.mutations(), f.ranAs)
	}
	checkAll(t, "stderr", errOut, "sudo rm "+f.layout.ReloadFile, "sudo pochi maintenance off")
}

// runner group を足せない organization では、空いているランナーだけを入れ直し、残りは見送る。
func TestInitReloadWithoutGroup(t *testing.T) {
	f := newReloadFixture(t, 2)
	f.noGroup = true
	f.activity = []map[string]string{{"mac-mini-1": "busy", "mac-mini-2": "idle"}}
	f.jobs["mac-mini-1"] = f.clock.Add(time.Hour)
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d\n%s", code, errOut)
	}
	f.settled()
	if !f.stale("mac-mini-1") || f.stale("mac-mini-2") {
		t.Errorf("古い定義のまま: 1 = %v、2 = %v", f.stale("mac-mini-1"), f.stale("mac-mini-2"))
	}
	checkAll(t, "stderr", errOut, "403 Forbidden", "受付を止められない", "ジョブを実行中なので")
}

// 入れ直したランナーがつながらなければ、受付は戻し、残りの枠には触らずに終わる。
func TestInitReloadNotOnline(t *testing.T) {
	f := newReloadFixture(t, 2)
	f.dead["mac-mini-1"] = true
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d\n%s", code, errOut)
	}
	f.settled()
	if !f.stale("mac-mini-2") {
		t.Error("つながらないのに、次の組へ進んだ")
	}
	check(t, "stderr", errOut, "確かめられていないランナー: mac-mini-1, mac-mini-2")
}

// resume の段は、つながらなくても、待っている間に止められても、自分で受付を戻す (root が先に終わっていても残さない)。
func TestRunnerReloadResumeAlwaysRestores(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		f := newReloadFixture(t, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := f.reload(ctx, f.layout.User, []string{"drain", "mac-mini-1"}, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		delete(f.cmd.loaded, runnerLabelOf("mac-mini-1")) // つながらない
		if interrupted {
			f.onSleep = cancel
		}
		if err := f.reload(ctx, f.layout.User, []string{"resume"}, io.Discard, io.Discard); err == nil {
			t.Error("つながらないのに成功した")
		}
		if active, _ := maintenance.Active(f.layout.ReloadFile); active || f.group["mac-mini-1"] != reloadHomeGroup {
			t.Errorf("止められた = %v: 受付を戻していない (group %d、記録 %v)", interrupted, f.group["mac-mini-1"], active)
		}
	}
}

// GitHub が空いていると答えても、ジョブのプロセスが残っている間は入れ直さない。止める直前に現れたときも同じ。
func TestInitReloadSeesWorkerProcess(t *testing.T) {
	t.Run("待っている間ずっと", func(t *testing.T) {
		f := newReloadFixture(t, 1)
		f.lingering["mac-mini-1"] = true
		if code, _, errOut := f.run("--org", "mylab", "--wait", "5m"); code != exitError || !f.stale("mac-mini-1") {
			t.Errorf("終了コード = %d\n%s", code, errOut)
		}
		f.settled()
	})
	t.Run("止める直前", func(t *testing.T) {
		f := newReloadFixture(t, 1)
		stage := f.reload
		f.reload = func(ctx context.Context, user string, args []string, stdout, stderr io.Writer) error {
			err := stage(ctx, user, args, stdout, stderr)
			if args[0] == "drain" {
				f.lingering["mac-mini-1"] = true
			}
			return err
		}
		code, _, errOut := f.run("--org", "mylab")
		if code != exitError || !f.stale("mac-mini-1") {
			t.Errorf("終了コード = %d\n%s", code, errOut)
		}
		f.settled()
		check(t, "stderr", errOut, "Runner.Worker")
	})
}

// --wait 0 は受付を止めず、空いているランナーだけを入れ直す。短すぎる値は使い方の誤り。
func TestInitWaitFlag(t *testing.T) {
	f := newReloadFixture(t, 1)
	f.activity = []map[string]string{{"mac-mini-1": "busy"}}
	if code, _, errOut := f.run("--org", "mylab", "--wait", "0"); code != exitError || !strings.Contains(errOut, "ジョブを実行中なので") {
		t.Errorf("--wait 0: %d\n%s", code, errOut)
	}
	if calls := f.reloadCalls(); len(calls) != 0 {
		t.Errorf("--wait 0 で受付を止めようとした: %q", calls)
	}
	for _, wait := range []string{"10s", "-1h"} {
		if code, _, errOut := f.run("--org", "mylab", "--wait", wait); code != exitUsage || !strings.Contains(errOut, "--wait") {
			t.Errorf("--wait %s: %d\n%s", wait, code, errOut)
		}
	}
}

// 隠しサブコマンドは、エージェントのユーザーとしてだけ動き、名前の渡し方の誤りで「全部」を対象にしない。
func TestRunnerReloadArguments(t *testing.T) {
	f := newReloadFixture(t, 2)
	tests := []struct {
		user string
		args []string
		want int
	}{
		{"root", []string{"drain", "mac-mini-1"}, exitError},
		{f.layout.RunnerUser, []string{"restore"}, exitError},
		{f.layout.User, nil, exitUsage},
		{f.layout.User, []string{"drain"}, exitUsage},
		{f.layout.User, []string{"prepare"}, exitUsage},
		{f.layout.User, []string{"restore", "mac-mini-1"}, exitUsage},
		{f.layout.User, []string{"stop", "mac-mini-1"}, exitUsage},
	}
	for _, tt := range tests {
		deps := maintenanceDeps{username: func() (string, error) { return tt.user, nil }, service: f.deps.service,
			local: f.deps.local.List, lock: lockFile, now: f.deps.now,
			github: func(context.Context, machine.Machine) (maintenance.GitHub, error) {
				t.Errorf("%s %q: GitHub に触った", tt.user, tt.args)
				return f, nil
			}}
		if got := runnerReloadMain(context.Background(), deps, tt.args, io.Discard, io.Discard); got != tt.want {
			t.Errorf("%s %q = %d、want %d", tt.user, tt.args, got, tt.want)
		}
	}
}

// psFunc は、pgrep には「動いている」、ps には out を返す。
type psFunc struct {
	out string
	err error
}

func (c psFunc) Run(_ context.Context, argv []string) ([]byte, error) {
	if argv[0] == pgrepPath {
		return []byte("123\n"), nil
	}
	if want := []string{"/bin/ps", "-ww", "-U", "_pochirunner", "-o", "ucomm=,args="}; !slices.Equal(argv, want) {
		return nil, fmt.Errorf("ps の引数が %q", argv)
	}
	return []byte(c.out), c.err
}

// 対象でないランナーのものだと分かったプロセスだけを除く。分からないものは「動いている」とみなす。
func TestRunnerJobProcess(t *testing.T) {
	all := []runner.Instance{{Name: "mac-1", Dir: "/var/pochi/runners/mac-1"}, {Name: "mac-10", Dir: "/var/pochi/runners/mac-10"}}
	tests := []struct {
		name, out string
		want      bool
	}{
		{"対象のもの", "Runner.Worker    /var/pochi/runners/mac-1/bin/Runner.Worker spawnclient 1 2\n", true},
		{"ほかのランナーのもの", "Runner.Worker    /var/pochi/runners/mac-10/bin/Runner.Worker spawnclient 1 2\n", false},
		{"リンクを解いた場所", "Runner.Worker    /private/var/pochi/runners/mac-10/bin.2.340.0/Runner.Worker spawnclient 1 2\n", false},
		{"両方", "Runner.Worker    /var/pochi/runners/mac-10/bin/Runner.Worker\nRunner.Worker    /var/pochi/runners/mac-1/bin/Runner.Worker\n", true},
		{"場所が分からない", "Runner.Worker    Runner.Worker spawnclient 1 2\n", true},
		{"引数を読めない", "Runner.Worker    (Runner.Worker)\n", true},
		{"pochi の外のランナー", "Runner.Worker    /Users/x/actions-runner/bin/Runner.Worker\n", true},
		{"調べる間に終わった", "bash             /bin/bash /var/pochi/runners/mac-1/run.sh\n", false},
	}
	for _, tt := range tests {
		got, err := runnerJobProcess(context.Background(), psFunc{out: tt.out}, "_pochirunner", all, []string{"mac-1"})
		if err != nil || got != tt.want {
			t.Errorf("%s = %v %v、want %v", tt.name, got, err, tt.want)
		}
	}
	if _, err := runnerJobProcess(context.Background(), psFunc{err: errors.New("boom")}, "_pochirunner", all, []string{"mac-1"}); err == nil {
		t.Error("ps の失敗を、動いていないとみなした")
	}
}

// 入れ直しの記録が残っていれば、maintenance on は始めず、setup を案内する。
func TestMaintenanceOnRefusesDuringReload(t *testing.T) {
	for name, record := range map[string]string{"記録": pausedRecord, "読めない記録": "{"} {
		f := newMaintenanceFixture(t)
		if err := os.WriteFile(f.layout.ReloadFile, []byte(record), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := f.run("on"); code != exitError || !strings.Contains(stderr, "sudo pochi setup") || len(f.ranAs) != 0 {
			t.Errorf("%s: %d %q\n%s", name, code, f.ranAs, stderr)
		}
	}
}

// 入れ直している間、エージェントはランナーの構成を変えない。
func TestWiredAgentPausesDuringReload(t *testing.T) {
	f := newWiredFixture(t)
	f.layout.MaintenanceFile = f.layout.DataDir + "/maintenance.json"
	f.layout.ReloadFile = f.layout.DataDir + "/reload.json"
	if err := os.WriteFile(f.layout.ReloadFile, []byte(pausedRecord), 0o644); err != nil {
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
	for _, want := range []int{0, 1} {
		if err := w.rec.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if list, _ := f.runners.List(); len(list) != want {
			t.Fatalf("ランナー = %d 台、want %d", len(list), want)
		}
		os.Remove(f.layout.ReloadFile)
	}
}

// Ctrl-C で setup が止められても、init の段が受付を戻し終えるのを待つ (すぐに SIGKILL しない)。
func TestRunInteractiveLetsChildCleanUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := filepath.Join(t.TempDir(), "done")
	script := `sleep 10 & trap 'kill $!; sleep 0.2; : > "$1"; exit 1' TERM; echo ready; wait`
	// 子が用意できたら (最初の出力で) 止める
	if err := runInteractive(ctx, []string{"/bin/sh", "-c", script, "sh", done}, writerFunc(cancel), io.Discard); err == nil {
		t.Error("誤りが無い")
	}
	if _, err := os.Stat(done); err != nil {
		t.Errorf("片付けを待たずに止めた: %v", err)
	}
}

// writerFunc は、書かれるたびに自分を呼ぶ。
type writerFunc func()

func (f writerFunc) Write(p []byte) (int, error) {
	f()
	return len(p), nil
}

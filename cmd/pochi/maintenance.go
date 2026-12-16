package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/maintenance"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// defaultMaintenanceTimeout は、ジョブの完走を待つ長さの既定。GitHub のジョブの時間切れの既定 (360 分) に合わせる。
const defaultMaintenanceTimeout = 6 * time.Hour

// maintenanceDeps は `pochi maintenance` がマシンと GitHub に触るところ。テストで差し替える。
type maintenanceDeps struct {
	goos       string
	euid       int
	username   func() (string, error)
	executable func() (string, error)
	service    *service.Manager
	local      func() ([]runner.Instance, error)
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAs)。
	runAs func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error
	// lock は pochi init と同じ鍵を取る (lockFile。隠しユーザーの段は、段の鍵)。休止と、ランナーを足す・入れ直す操作を重ねない。
	lock func(path string) (release func(), err error)
	// github は、この Mac の GitHub App のトークンで runner group を扱う口を開く。秘密鍵を読むので、隠しユーザーとして呼ぶ。
	github func(ctx context.Context, m machine.Machine) (maintenance.GitHub, error)
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error
}

// runMaintenance は `pochi maintenance` の入口。
func runMaintenance(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := maintenanceDeps{
		goos: runtime.GOOS,
		euid: os.Geteuid(),
		username: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		executable: os.Executable,
		service:    &service.Manager{Layout: layout, Cmd: service.ExecCommander{}},
		local:      (&runner.Manager{Layout: layout}).List,
		runAs:      execAs(layout),
		lock:       lockFile,
		github: func(ctx context.Context, m machine.Machine) (maintenance.GitHub, error) {
			keyPath := filepath.Join(layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
			tokens, _, err := machineTokens(ctx, m, keyPath, "")
			if err != nil {
				return nil, err
			}
			return &runner.Manager{Layout: layout, Tokens: tokens}, nil
		},
		now: time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return maintenanceMain(ctx, deps, args, stdout, stderr)
}

const maintenanceUsage = `pochi maintenance — 再起動や道具の更新の前に、実行中のジョブを完走させてからランナーを止める

使い方:
  sudo pochi maintenance on [--timeout <時間>] [--dry-run]   新しいジョブの受付を止め、完走を待ち、ランナーを止める
  sudo pochi maintenance off [--dry-run]                     ランナーを起こし、受付を元に戻す
  pochi maintenance status                                   いまの様子を表示する

対象は、この Mac のランナーすべて。on が「保守してよい」と表示して終わるまでは、再起動や更新をしない。
受付は、どのリポジトリからも使えない runner group (pochi-maintenance。無ければ organization に作る) へランナーを移して止める。
ほかの Mac と、group の利用範囲は変えない。

待つのは --timeout まで (既定は 6h)。期限が来たときと Ctrl-C で止めたときは、受付を止めたままにする。
もう一度 on で続きから待ち、off で元に戻す。休止は、再起動しても off を打つまで続く。
休止している間、設定の変更はランナーに反映されず、pochi setup も止まる。
`

func maintenanceMain(ctx context.Context, deps maintenanceDeps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, maintenanceUsage)
		return exitUsage
	}
	verb := args[0]
	flags := flag.NewFlagSet("pochi maintenance "+verb, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	timeout, dryRun := defaultMaintenanceTimeout, false
	switch verb {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, maintenanceUsage)
		return exitOK
	case "on":
		flags.DurationVar(&timeout, "timeout", timeout, "")
		flags.BoolVar(&dryRun, "dry-run", false, "")
	case "off":
		flags.BoolVar(&dryRun, "dry-run", false, "")
	case "status":
	default:
		fmt.Fprintf(stderr, "pochi maintenance: 未知の操作 %q\n\n%s", verb, maintenanceUsage)
		return exitUsage
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, maintenanceUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+maintenanceUsage)
		return exitUsage
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi maintenance %s: 余分な引数 %q\n\n%s", verb, flags.Args(), maintenanceUsage)
		return exitUsage
	}
	if least := maintenance.Quiet + 2*maintenance.PollInterval; timeout < least {
		fmt.Fprintf(stderr, "pochi maintenance on: --timeout は %s 以上にしてください (空いたことを %s 続けて確かめるため)\n", least, maintenance.Quiet)
		return exitUsage
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi maintenance: macOS でだけ使えます")
		return exitError
	}

	c := &maintenanceCmd{deps: deps, verb: verb, layout: deps.service.Layout, stdout: stdout, stderr: stderr}
	if verb == "status" {
		return c.status(ctx)
	}
	who, err := deps.username()
	if err != nil {
		return c.fail(err)
	}
	if who == c.layout.User && !dryRun {
		// root が隠しユーザーとして起こした段。GitHub と記録に触るのは、ここだけ
		return c.userStage(ctx, timeout)
	}

	fmt.Fprintf(stdout, "次の操作を実行します (管理者権限が要る):\n  %s\n", strings.Join(maintenancePlan(c.layout, verb, timeout), "\n  "))
	if dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		fmt.Fprintf(stderr, "\npochi maintenance %s: 管理者権限が要るので何も実行していません。sudo を付けて実行し直してください\n", verb)
		return exitError
	}
	if _, err := machine.Load(c.layout.MachineFile); err != nil {
		if errors.Is(err, machine.ErrNotInitialized) {
			return c.fail(errors.New("この Mac はまだ初期設定されていません (止めるランナーがありません)"))
		}
		return c.fail(err)
	}
	if c.bin, err = deps.executable(); err != nil {
		return c.fail(fmt.Errorf("pochi 自身の場所が分からない: %w", err))
	}
	release, err := deps.lock(c.layout.InitLockFile)
	if errors.Is(err, errInitBusy) {
		return c.fail(errors.New("この Mac で、ほかの pochi setup・init・maintenance が動いています。終わってからやり直してください"))
	}
	if err != nil {
		return c.fail(err)
	}
	defer release()
	if verb == "on" {
		return c.on(ctx, timeout)
	}
	return c.off(ctx)
}

// maintenancePlan は、行う操作を実行の前に見せる文。
func maintenancePlan(l service.Layout, verb string, timeout time.Duration) []string {
	user := "[" + l.User + "] "
	if verb == "on" {
		return []string{
			user + "どのリポジトリからも使えない runner group " + maintenance.GroupName + " を用意する (無ければ organization に作る)",
			user + "元の runner group を " + l.MaintenanceFile + " に記録して、この Mac のランナーを移す (新しいジョブを受け取らなくなる)",
			user + fmt.Sprintf("実行中のジョブが終わり、%s を超えて空いたままなのを確かめる (最長 %s)", maintenance.Quiet, timeout),
			"[root] ランナーの LaunchDaemon を止める (再起動しても動かない)",
			"[root] エージェントを起こし直す (休止していることを画面に出す)",
		}
	}
	return []string{
		"[root] 休止で止めたランナーの LaunchDaemon を起こす",
		user + "ランナーを元の runner group に戻し、" + l.MaintenanceFile + " を消す",
		"[root] エージェントを起こし直す",
	}
}

// maintenanceCmd は、1 回の実行。
type maintenanceCmd struct {
	deps           maintenanceDeps
	verb, bin      string
	layout         service.Layout
	stdout, stderr io.Writer
}

func (c *maintenanceCmd) fail(err error) int {
	fmt.Fprintf(c.stderr, "pochi maintenance %s: %v\n", c.verb, err)
	return exitError
}

// asUser は、同じコマンドを隠しユーザーとして起こす。
func (c *maintenanceCmd) asUser(ctx context.Context, args ...string) error {
	return c.deps.runAs(ctx, c.layout.User, append([]string{c.bin, "maintenance"}, args...), c.stdout, c.stderr)
}

// userStage は、隠しユーザーとして行う段。
func (c *maintenanceCmd) userStage(ctx context.Context, timeout time.Duration) int {
	// 親の root だけが強制終了されると、待っている段が残る。それが off のあとで休止し直さないように、段の鍵でも重ねない
	release, err := c.deps.lock(c.layout.InitStageLockFile)
	if errors.Is(err, errInitBusy) {
		return c.fail(fmt.Errorf("前に始めた pochi maintenance か init の段が、%s としてまだ動いています。終わるのを待つか、止めてからやり直してください", c.layout.User))
	}
	if err != nil {
		return c.fail(err)
	}
	defer release()
	m, err := machine.Load(c.layout.MachineFile)
	if err != nil {
		return c.fail(err)
	}
	gh, err := c.deps.github(ctx, m)
	if err != nil {
		return c.fail(fmt.Errorf("GitHub に問い合わせられない: %w", err))
	}
	s := &maintenance.Session{
		Path: c.layout.MaintenanceFile, Org: m.Org, GitHub: gh, Local: c.deps.local,
		Stopped: func(ctx context.Context, name string) (bool, error) {
			st, err := c.serviceState(ctx, name)
			return st == service.StateStopped, err
		},
		Working: func(ctx context.Context) (bool, error) {
			return jobProcess(ctx, c.deps.service.Cmd, c.layout.RunnerUser)
		},
		Now: c.deps.now, Sleep: c.deps.sleep,
		Printf: func(format string, args ...any) {
			fmt.Fprintf(c.stdout, "%s  %s\n", c.deps.now().Local().Format("15:04:05"), fmt.Sprintf(format, args...))
		},
	}
	if c.verb == "on" {
		err = s.Drain(ctx, timeout)
	} else {
		err = s.Restore(ctx)
	}
	if err != nil {
		return c.fail(err)
	}
	return exitOK
}

// on は、受付を止めて空になるのを待ち (隠しユーザーの段)、確かめられたときだけランナーを止める。
func (c *maintenanceCmd) on(ctx context.Context, timeout time.Duration) int {
	if err := c.asUser(ctx, "on", "--timeout", timeout.String()); err != nil {
		if active, _ := maintenance.Active(c.layout.MaintenanceFile); !active {
			return c.fail(fmt.Errorf("休止を始められませんでした (%w)。ランナーは変えていません", err))
		}
		return c.notSafe(fmt.Errorf("ランナーが空いたと確かめられていません (%w)", err))
	}
	// 止める直前に、ジョブのプロセスが無いことをもう一度見る
	working, err := jobProcess(ctx, c.deps.service.Cmd, c.layout.RunnerUser)
	if err != nil {
		return c.notSafe(err)
	}
	if working {
		return c.notSafe(errors.New("ジョブのプロセス (Runner.Worker) が動いています"))
	}
	list, err := c.deps.local()
	if err != nil {
		return c.notSafe(err)
	}
	var steps []service.Step
	for _, inst := range list {
		if !inst.Registered {
			continue // 登録の途中で止まった作りかけ。記録に無く、off が起こせないので触らない
		}
		st, err := c.serviceState(ctx, inst.Name)
		if err != nil {
			return c.notSafe(err)
		}
		if st == service.StateNotInstalled || st == service.StateStopped {
			continue
		}
		label, err := service.RunnerLabel(inst.Name)
		if err != nil {
			return c.notSafe(err)
		}
		stop, err := c.deps.service.PlanStop(ctx, label)
		if err != nil {
			return c.notSafe(err)
		}
		steps = append(steps, stop...)
	}
	if err := c.deps.service.Apply(ctx, steps, c.stdout); err != nil {
		return c.notSafe(fmt.Errorf("ランナーを止め切れませんでした: %w", err))
	}
	c.restartAgent(ctx)
	fmt.Fprint(c.stdout, `
保守してよい状態です。ランナーはジョブを持っておらず、新しいジョブも受け取りません。
再起動しても休止したままです。終わったら、必ず元に戻してください:
  sudo pochi maintenance off
`)
	return exitOK
}

// notSafe は、受付を止めたあとで、保守してよいと言えなくなったとき。受付は止めたままにして、続け方と戻し方を示す。
func (c *maintenanceCmd) notSafe(err error) int {
	fmt.Fprintf(c.stderr, `
pochi maintenance on: %v
まだ保守を始めないでください。受付を止めたランナーは、止めたままにしてあります。
  続きから待つ:  sudo pochi maintenance on
  元に戻す:      sudo pochi maintenance off
`, err)
	return exitError
}

// off は、休止で止めたランナーを起こしてから、元の group へ戻す (隠しユーザーの段)。
// 起こすのを先にするので、戻せなくても、受付が止まったまま空いたランナーが並ぶだけで済む。
func (c *maintenanceCmd) off(ctx context.Context) int {
	rec, err := maintenance.Load(c.layout.MaintenanceFile)
	switch {
	case errors.Is(err, maintenance.ErrNotPaused):
		fmt.Fprintf(c.stdout, "休止の記録はありません。%s に残っているランナーがいないかだけを確かめます\n", maintenance.GroupName)
	case err != nil:
		return c.fail(fmt.Errorf("%w。\n直せなければ sudo rm %s で消してから、もう一度実行してください (登録したときの runner group に戻します。"+
			"止まっているランナーは sudo pochi service start runner/<名前> で起こします)", err, c.layout.MaintenanceFile))
	}
	// 1 台を起こせなくても、ほかのランナーの再開は続ける
	var failed []string
	for _, r := range rec.Runners {
		label, err := service.RunnerLabel(r.Name)
		if err != nil {
			return c.fail(err)
		}
		if r.WasStopped {
			fmt.Fprintf(c.stdout, "%s は休止の前から止まっていたので、起こしません\n", r.Name)
			continue
		}
		start, err := c.deps.service.PlanStart(ctx, label)
		if errors.Is(err, service.ErrNotInstalled) {
			fmt.Fprintf(c.stdout, "%s の LaunchDaemon はありません。起こさずに進みます\n", r.Name)
			continue
		}
		if err == nil {
			err = c.deps.service.Apply(ctx, start, c.stdout)
		}
		if ctx.Err() != nil {
			return c.fail(fmt.Errorf("途中で止めました (%w)。もう一度実行してください", ctx.Err()))
		}
		if err != nil {
			failed = append(failed, r.Name)
			fmt.Fprintf(c.stderr, "%s を起こせませんでした: %v\n", r.Name, err)
		}
	}
	if err := c.asUser(ctx, "off"); err != nil {
		return c.fail(fmt.Errorf("受付を元に戻し切れませんでした (%w)。上の表示に従って直してから、もう一度実行してください", err))
	}
	c.restartAgent(ctx)
	if len(failed) > 0 {
		return c.fail(fmt.Errorf("休止は終わりましたが、起こせなかったランナーがあります (%s)。pochi service status で様子を見て、sudo pochi service start runner/<名前> で起こしてください",
			strings.Join(failed, ", ")))
	}
	fmt.Fprintln(c.stdout, "\n休止を終わりました。ランナーは GitHub につながりしだい、ジョブを受け取ります")
	return exitOK
}

// restartAgent は、エージェントを起こし直す。起動時の検査 (pochi doctor と同じもの) が、休止していることを画面に出す・引っ込める。
// 表示のためだけなので、できなくても休止・再開の結果は変えない。
func (c *maintenanceCmd) restartAgent(ctx context.Context) {
	steps, err := c.deps.service.PlanRestart(ctx, service.AgentLabel())
	if err == nil {
		err = c.deps.service.Apply(ctx, steps, c.stdout)
	}
	if err != nil {
		fmt.Fprintf(c.stderr, "注意: エージェントを起こし直せませんでした。画面の警告は、次の検査 (1 日 1 回) まで変わりません: %v\n", err)
	}
}

// status は、ランナーの LaunchDaemon の様子と、戻す先の group を表示する。GitHub には問い合わせない。
// 止まっているかは、記録ではなく、置いてある LaunchDaemon の全部で見る (途中で失敗した on・off では、記録に無いランナーが動いている)。
func (c *maintenanceCmd) status(ctx context.Context) int {
	rec, err := maintenance.Load(c.layout.MaintenanceFile)
	if errors.Is(err, maintenance.ErrNotPaused) {
		fmt.Fprintln(c.stdout, "休止していません")
		return exitOK
	}
	if err != nil {
		return c.fail(err)
	}
	labels, err := c.deps.service.Labels()
	if err != nil {
		return c.fail(err)
	}
	recorded := map[string]maintenance.Runner{}
	for _, r := range rec.Runners {
		recorded[r.Name] = r
	}
	var lines []string
	stopped := true
	for _, label := range labels {
		name, ok := strings.CutPrefix(service.Target(label), "runner/")
		if !ok {
			continue
		}
		st, err := c.deps.service.Status(ctx, label)
		if err != nil {
			return c.fail(err)
		}
		stopped = stopped && st.State == service.StateStopped
		note := "記録に無い"
		if r, ok := recorded[name]; ok {
			note = "戻す先: " + r.GroupName
			if r.WasStopped {
				note += "。休止の前から止まっていた"
			}
		}
		lines = append(lines, fmt.Sprintf("  %s\t%s\t(%s)", name, st.State, note))
	}
	since := rec.StartedAt.Local().Format("2006-01-02 15:04")
	if stopped {
		fmt.Fprintf(c.stdout, "%s から休止しています。ランナーはすべて止まっています\n", since)
	} else {
		fmt.Fprintf(c.stdout, "休止の途中です (%s に開始)。止まっていないランナーがあるので、まだ保守を始めないでください\n", since)
	}
	for _, line := range lines {
		fmt.Fprintln(c.stdout, line)
	}
	if !stopped {
		fmt.Fprintln(c.stdout, "続きから待つ: sudo pochi maintenance on")
	}
	fmt.Fprintln(c.stdout, "元に戻す: sudo pochi maintenance off")
	return exitOK
}

func (c *maintenanceCmd) serviceState(ctx context.Context, name string) (service.State, error) {
	label, err := service.RunnerLabel(name)
	if err != nil {
		return "", err
	}
	st, err := c.deps.service.Status(ctx, label)
	return st.State, err
}

// pgrepPath は、ジョブのプロセスを探すコマンド。
const pgrepPath = "/usr/bin/pgrep"

// jobProcess は、ランナーのユーザー username で、ジョブを動かすプロセス (actions/runner の Runner.Worker) が動いているかを返す。
// pgrep は、見つかれば 0、無ければ 1、それ以外の誤りは 2 以上で終わる。誤りを「無い」とは読まない。
func jobProcess(ctx context.Context, cmd service.Commander, username string) (bool, error) {
	_, err := cmd.Run(ctx, []string{pgrepPath, "-u", username, "-x", "Runner.Worker"})
	var exit *service.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.Code == 1:
		return false, nil
	}
	return false, fmt.Errorf("ジョブのプロセスを確かめられない: %w", err)
}

// refuseDuringMaintenance は、休止中なら、ランナーを足す・入れ直す操作 (pochi setup・pochi init) を断る誤りを返す。
// 記録を読めないときも断る (休止していないと取り違えて、保守の最中にランナーを動かさない)。
func refuseDuringMaintenance(l service.Layout) error {
	active, err := maintenance.Active(l.MaintenanceFile)
	switch {
	case err != nil:
		return fmt.Errorf("保守のために休止しているかを確かめられないので、何も変えていません: %w", err)
	case active:
		return errors.New("保守のために休止しています (pochi maintenance)。何も変えていません。先に sudo pochi maintenance off で元に戻してください")
	}
	return nil
}

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/shinyaoguri/pochi/internal/service"
)

// serviceDeps は `pochi service` がマシンに触るところ。テストで差し替える。
type serviceDeps struct {
	goos string
	euid int
	// executable は、エージェントとして登録する pochi 自身の場所を返す。
	executable func() (string, error)
	manager    *service.Manager
}

// runService は `pochi service` の入口。
func runService(args []string, stdout, stderr io.Writer) int {
	deps := serviceDeps{
		goos:       runtime.GOOS,
		euid:       os.Geteuid(),
		executable: os.Executable,
		manager:    &service.Manager{Layout: service.DefaultLayout(), Cmd: service.ExecCommander{}},
	}
	return serviceMain(context.Background(), deps, args, stdout, stderr)
}

const serviceUsage = `pochi service — ランナーとエージェントを _pochi ユーザーの LaunchDaemon として動かす

使い方:
  pochi service install   [--dry-run] [--bin <パス>] agent
  pochi service install   [--dry-run] [--dir <パス>] runner/<名前>
  pochi service uninstall [--dry-run] <対象>...
  pochi service start     [--dry-run] <対象>...
  pochi service stop      [--dry-run] <対象>...
  pochi service status    [<対象>...]

対象は agent か runner/<名前>。status は対象を省くと、登録済みのものをすべて表示する。

install・uninstall・start・stop は管理者権限が要る。実行する操作を先に表示するので、
--dry-run で確かめてから sudo を付けて実行する。stop は再起動しても止まったままにし、start で戻す。
uninstall は登録を外すだけで、_pochi ユーザーとデータ・ログは残す。
`

func serviceMain(ctx context.Context, deps serviceDeps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, serviceUsage)
		return exitUsage
	}
	verb, rest := args[0], args[1:]
	if verb == "-h" || verb == "--help" || verb == "help" {
		fmt.Fprint(stdout, serviceUsage)
		return exitOK
	}

	fs := flag.NewFlagSet("pochi service "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	var dryRun *bool
	var bin, dir *string
	switch verb {
	case "install":
		dryRun = fs.Bool("dry-run", false, "")
		bin = fs.String("bin", "", "")
		dir = fs.String("dir", "", "")
	case "uninstall", "start", "stop":
		dryRun = fs.Bool("dry-run", false, "")
	case "status":
	default:
		fmt.Fprintf(stderr, "pochi service: 未知の操作 %q\n\n%s", verb, serviceUsage)
		return exitUsage
	}
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, serviceUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+serviceUsage)
		return exitUsage
	}
	targets := fs.Args()

	usageError := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "pochi service %s: %s\n\n%s", verb, fmt.Sprintf(format, a...), serviceUsage)
		return exitUsage
	}
	// 使い方の誤りは OS を問わず先に返す。そのあとで、launchd の無い OS では何もせずに断る
	labels := make([]string, len(targets))
	for i, target := range targets {
		label, err := service.ParseTarget(target)
		if err != nil {
			return usageError("%v", err)
		}
		labels[i] = label
	}
	switch {
	case verb == "install" && len(targets) != 1:
		return usageError("対象を 1 つ指定する")
	case verb != "install" && verb != "status" && len(targets) == 0:
		return usageError("対象を 1 つ以上指定する")
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi service: macOS でだけ使えます (launchd が要る)")
		return exitError
	}

	if verb == "status" {
		return serviceStatus(ctx, deps, labels, stdout, stderr)
	}

	var steps []service.Step
	var err error
	if verb == "install" {
		steps, err = planInstall(ctx, deps, targets[0], *bin, *dir)
		var ue usageErr
		if errors.As(err, &ue) {
			return usageError("%v", err)
		}
	} else {
		plan := map[string]func(context.Context, string) ([]service.Step, error){
			"uninstall": deps.manager.PlanUninstall,
			"start":     deps.manager.PlanStart,
			"stop":      deps.manager.PlanStop,
		}[verb]
		for _, label := range labels {
			var more []service.Step
			if more, err = plan(ctx, label); err != nil {
				break
			}
			steps = append(steps, more...)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "pochi service %s: %v\n", verb, err)
		return exitError
	}

	if len(steps) == 0 {
		fmt.Fprintln(stdout, "変更はありません")
		return exitOK
	}
	printPlan(stdout, steps)
	if *dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		fmt.Fprintf(stderr, "\npochi service %s: 管理者権限が要るので何も実行していません。上の操作でよければ sudo を付けて実行し直してください\n", verb)
		return exitError
	}
	fmt.Fprintln(stdout, "\n実行します")
	if err := deps.manager.Apply(ctx, steps, stdout); err != nil {
		fmt.Fprintf(stderr, "pochi service %s: %v\n", verb, err)
		return exitError
	}
	fmt.Fprintln(stdout, "完了しました")
	return exitOK
}

// usageErr は、引数の組み合わせの誤り。終了コードを使い方の誤りにするために区別する。
type usageErr struct{ error }

// planInstall は install の操作を組み立てる: 隠しユーザーとディレクトリ → (ランナーなら) 所有者と権限 → LaunchDaemon。
func planInstall(ctx context.Context, deps serviceDeps, target, bin, dir string) ([]service.Step, error) {
	m := deps.manager
	var job service.Job
	var secure []service.Step
	if name, ok := strings.CutPrefix(target, "runner/"); ok {
		if bin != "" {
			return nil, usageErr{errors.New("--bin は agent にだけ使える")}
		}
		if dir == "" {
			dir = m.Layout.RunnerDir(name)
		}
		var err error
		if job, err = m.Layout.RunnerJob(name, dir); err != nil {
			return nil, usageErr{err}
		}
		if secure, err = service.SecureSteps(m.Layout, dir); err != nil {
			return nil, usageErr{err}
		}
	} else {
		if dir != "" {
			return nil, usageErr{errors.New("--dir は runner/<名前> にだけ使える")}
		}
		if bin == "" {
			// シンボリックリンクは解決しない。Homebrew の版ごとのパスに固定すると、更新のたびに登録が壊れる
			var err error
			if bin, err = deps.executable(); err != nil {
				return nil, fmt.Errorf("pochi 自身の場所が分からない (--bin で指定する): %w", err)
			}
		}
		if !filepath.IsAbs(bin) {
			return nil, usageErr{fmt.Errorf("--bin %q は絶対パスにする", bin)}
		}
		job = m.Layout.AgentJob(bin)
	}

	steps, err := m.PlanSetup(ctx)
	if err != nil {
		return nil, err
	}
	steps = append(steps, secure...)
	install, err := m.PlanInstall(ctx, job)
	if err != nil {
		return nil, err
	}
	if len(install) == 0 {
		// サービスが入っていて変わりが無ければ、ディレクトリの権限の当て直しだけのために sudo を求めない
		return nil, nil
	}
	return append(steps, install...), nil
}

// printPlan は実行する操作を、実行する前にそのまま見せる。
func printPlan(w io.Writer, steps []service.Step) {
	fmt.Fprintln(w, "次の操作を実行します (管理者権限が要る):")
	for i, step := range steps {
		fmt.Fprintf(w, "%3d. %s\n       %s\n", i+1, step.Desc, step)
		if step.Kind == service.StepWriteFile {
			for _, line := range strings.Split(strings.TrimRight(string(step.Data), "\n"), "\n") {
				fmt.Fprintf(w, "       | %s\n", line)
			}
		}
	}
}

func serviceStatus(ctx context.Context, deps serviceDeps, labels []string, stdout, stderr io.Writer) int {
	if len(labels) == 0 {
		var err error
		if labels, err = deps.manager.Labels(); err != nil {
			fmt.Fprintf(stderr, "pochi service status: %v\n", err)
			return exitError
		}
		if len(labels) == 0 {
			fmt.Fprintln(stdout, "登録されているサービスはありません")
			return exitOK
		}
	}
	for _, label := range labels {
		st, err := deps.manager.Status(ctx, label)
		if err != nil {
			fmt.Fprintf(stderr, "pochi service status: %v\n", err)
			return exitError
		}
		line := fmt.Sprintf("%s\t%s", service.Target(label), st.State)
		if st.PID != 0 {
			line += fmt.Sprintf("\tpid %d", st.PID)
		}
		if st.LastExit != "" {
			line += "\t前回の終了: " + st.LastExit
		}
		fmt.Fprintln(stdout, line)
	}
	return exitOK
}

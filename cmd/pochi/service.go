package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/shinyaoguri/pochi/internal/service"
)

// serviceDeps は `pochi service` がマシンに触るところ。テストで差し替える。
type serviceDeps struct {
	goos string
	euid int
	// sudoUser は、sudo 越しに実行されたときの元のユーザー (SUDO_USER)。sudo が入れる値で、呼んだ側は偽れない。
	sudoUser string
	// executable は、エージェントとして登録する pochi 自身の場所を返す。
	executable func() (string, error)
	manager    *service.Manager
	// insideUpdateJob は、pochi 本体の更新ジョブの中で動いているか (環境変数 service.UpdateEnvironment)。
	// そのときは、更新ジョブ自身の LaunchDaemon を入れ直さない (docs/decisions/0045)。
	insideUpdateJob bool
}

// insideUpdateJob は、この pochi が更新ジョブの中で (その子として) 動いているかを返す。
func insideUpdateJob() bool {
	return os.Getenv(service.UpdateEnvironment) == "1"
}

// runService は `pochi service` の入口。
func runService(args []string, stdout, stderr io.Writer) int {
	deps := serviceDeps{
		goos:       runtime.GOOS,
		euid:       os.Geteuid(),
		sudoUser:   os.Getenv("SUDO_USER"),
		executable: os.Executable,
		manager:    &service.Manager{Layout: service.DefaultLayout(), Cmd: service.ExecCommander{}},
		// 更新ジョブの中の install は planInstall を直接呼ぶので、ここは人が打った pochi service のとき
		insideUpdateJob: insideUpdateJob(),
	}
	return serviceMain(context.Background(), deps, args, stdout, stderr)
}

const serviceUsage = `pochi service — エージェントとランナーを LaunchDaemon として動かす (エージェントは _pochi、ランナーは _pochirunner のユーザーで)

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
uninstall は登録を外すだけで、_pochi と _pochirunner のユーザーとデータ・ログは残す。

install runner/<名前> は、ランナーのディレクトリ (既定は pochi runner add が作ったもの) が _pochirunner の持ち物で、
ほかの人が入れないことを確かめる。揃っていなくても当て直さずに止まる (ジョブの置いたものを root が辿らないため)。

install agent は、エージェント (_pochi) が設定の変更に合わせてランナーの LaunchDaemon を登録・解除できるよう、
/etc/sudoers.d/pochi も置く。_pochi に許すのは pochi service install|uninstall runner/<マシン ID>-<連番> だけで、
pochi のバイナリが root の所有で書き換えられない場所にあるときに限る。uninstall agent で消す。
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

	// エージェント (隠しユーザー) が sudoers の規則 (service.SudoersContent) で呼んだとき。規則は正規表現で引数を
	// 縛っているが、それに頼り切らず、ここでも同じ範囲に絞る (docs/decisions/0025)
	restricted := deps.euid == 0 && deps.sudoUser == deps.manager.Layout.User
	if restricted {
		if err := checkRestricted(verb, targets, bin, dir); err != nil {
			fmt.Fprintf(stderr, "pochi service %s: %s から sudo で実行できるのは `pochi service install|uninstall runner/<マシン ID>-<連番>` だけです: %v\n",
				verb, deps.sudoUser, err)
			return exitError
		}
	}

	var steps []service.Step
	var err error
	if verb == "install" {
		steps, err = planInstall(ctx, deps, targets[0], *bin, *dir, restricted, stderr)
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
			// エージェントを外したら、エージェントのための sudo の許可も要らない
			if verb == "uninstall" && label == service.AgentLabel() {
				steps = append(steps, deps.manager.PlanRemoveSudoers()...)
			}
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

// checkRestricted は、隠しユーザーが sudo で呼んだときに受け付ける形かを確かめる:
// install か uninstall で、対象は pochi が付ける名前のランナー 1 つだけ、置き場を変えるフラグは無し。
func checkRestricted(verb string, targets []string, bin, dir *string) error {
	if verb != "install" && verb != "uninstall" {
		return fmt.Errorf("操作 %q は許していない", verb)
	}
	if len(targets) != 1 {
		return errors.New("対象は 1 つだけ")
	}
	name, ok := strings.CutPrefix(targets[0], "runner/")
	if !ok || !service.ManagedRunnerName(name) {
		return fmt.Errorf("対象 %q は pochi が付ける名前のランナーでない", targets[0])
	}
	if (bin != nil && *bin != "") || (dir != nil && *dir != "") {
		return errors.New("--bin と --dir は使えない")
	}
	return nil
}

// planInstall は install の操作を組み立てる: 隠しユーザーとディレクトリ → LaunchDaemon。
// ランナーなら、ディレクトリがランナーのユーザーの持ち物であることを先に確かめる (当て直しはしない)。
// エージェントでは、エージェントがランナーの LaunchDaemon を登録・解除するための sudoers も置く。
//
// restricted (隠しユーザーが sudo で呼んだ) のときは、LaunchDaemon の登録だけを行う。ランナーのディレクトリは
// 隠しユーザーが自分で作ったもので、所有者も権限もそろっている。隠しユーザーが中身を自由に置ける木を
// root が再帰的に chown すると、ハードリンクを通じて木の外のファイルの所有者まで変えられてしまう。
func planInstall(ctx context.Context, deps serviceDeps, target, bin, dir string, restricted bool, stderr io.Writer) ([]service.Step, error) {
	m := deps.manager
	if restricted {
		name := strings.TrimPrefix(target, "runner/")
		job, err := m.Layout.RunnerJob(name, m.Layout.RunnerDir(name))
		if err != nil {
			return nil, usageErr{err}
		}
		return m.PlanInstall(ctx, job)
	}
	// 置き場を当て直す前に、古い置き方のマシンでないことを確かめる (install・init と同じ)
	if legacy, err := legacyRunnersDir(m.Layout); err != nil {
		return nil, err
	} else if legacy {
		return nil, legacyLayoutError(m.Layout)
	}
	var job service.Job
	var sudoers, area, update []service.Step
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
		// HOME と TMPDIR (ランナーごとの作業領域) が無いまま起動させない。無いものだけ、ジョブのユーザーとして作る (docs/decisions/0040)
		if area, err = m.Layout.JobAreaSteps(name); err != nil {
			return nil, usageErr{err}
		}
		// 揃えるのではなく確かめるだけ。root がジョブの書ける木を辿ると、ハードリンクの先まで変えてしまう (#90)
		if err = m.CheckRunnerDir(ctx, dir); err != nil {
			if deps.euid != 0 && errors.Is(err, fs.ErrPermission) {
				// ランナーの置き場は _pochirunner の 0750 で、管理者からは覗けない。計画は見せ、確かめるのは sudo で実行したときにする
				fmt.Fprintf(stderr, "注意: %s の持ち主と権限は、sudo を付けて実行したときに確かめます\n", dir)
			} else {
				return nil, err
			}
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
		sudoers = planSudoers(ctx, m, bin, stderr)
		// 更新ジョブはエージェントと一緒に置く (同じバイナリを指す。docs/decisions/0045)
		var err error
		if update, err = planUpdateJob(ctx, m, bin, deps.insideUpdateJob, stderr); err != nil {
			return nil, err
		}
	}

	steps, err := m.PlanSetup(ctx)
	if err != nil {
		return nil, err
	}
	install, err := m.PlanInstall(ctx, job)
	if err != nil {
		return nil, err
	}
	if len(install) == 0 {
		// サービスが入っていて変わりが無ければ、置き場の当て直しだけのために sudo を求めない
		return append(sudoers, update...), nil
	}
	return slices.Concat(steps, sudoers, area, install, update), nil
}

// planUpdateJob は、pochi 本体の更新ジョブの LaunchDaemon を置く操作を返す (docs/decisions/0045)。
// 更新ジョブの中から呼ばれ (inside)、読み込み済みの定義を入れ直すことになるなら、何もしない:
// 入れ直すと launchd が動いている更新ジョブ (= 自分を起こした親) を止めるため。定義が変わった版では、次の sudo pochi setup が入れ直す。
func planUpdateJob(ctx context.Context, m *service.Manager, bin string, inside bool, stderr io.Writer) ([]service.Step, error) {
	steps, err := m.PlanInstall(ctx, m.Layout.UpdateJob(bin))
	if err != nil {
		return nil, err
	}
	if inside && service.Reloads(steps) {
		fmt.Fprintf(stderr, "注意: 更新ジョブ (%s) の定義が変わっていますが、更新ジョブの中なので入れ直しません。次に sudo pochi setup を実行したときに入れ直します\n", service.UpdateLabel())
		return nil, nil
	}
	return steps, nil
}

// planSudoers は、エージェントのための sudoers を置く操作を返す。bin が書き換えられる場所にあるなど、
// 置けないときは理由を w に出して、置かずに進む (エージェントは動くが、ランナーの LaunchDaemon を自分では登録できない)。
func planSudoers(ctx context.Context, m *service.Manager, bin string, w io.Writer) []service.Step {
	steps, err := m.PlanSudoers(ctx, bin)
	if err != nil {
		// 直し方は init と同じに、原因 (sudo の版・置き場の上のディレクトリ・それ以外) で分ける (#191)
		fmt.Fprintf(w, `警告: %s に sudo の許可 (%s) を置きません: %v
  エージェントは、設定の変更に合わせてランナーの LaunchDaemon を自分では登録・解除できません
  (そのたびに sudo pochi service install runner/<名前> を手で実行することになります)。
%s
`, m.Layout.User, m.Layout.SudoersFile, err, sudoersHelp(m.Layout, bin, err))
		return nil
	}
	return steps
}

// printPlan は実行する操作を、実行する前にそのまま見せる。
func printPlan(w io.Writer, steps []service.Step) {
	fmt.Fprintln(w, "次の操作を実行します (管理者権限が要る):")
	for i, step := range steps {
		fmt.Fprintf(w, "%3d. %s\n       %s\n", i+1, step.Desc, step)
		if step.Kind == service.StepWriteFile || step.Kind == service.StepInstallSudoers {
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
		if note := logNote(deps.manager.Layout, st); note != "" {
			fmt.Fprintln(stdout, "  "+note)
		}
	}
	return exitOK
}

// logNote は、ログファイルが使えないサービスに添える 1 行を返す。使えれば空。
// launchd はログを LaunchDaemon の UserName として開き、root の所有の置き場には作り直せないので、
// ログファイルが無いとジョブは EX_CONFIG で起動しない (#97)。動いている間は開いたままのファイルに書くが、
// 次に起動し直すときに失敗する。
func logNote(layout service.Layout, st service.Status) string {
	if st.Log == service.LogFileOK {
		return ""
	}
	when := "起動できない"
	if st.State == service.StateRunning {
		when = "次に起動し直すときに失敗する"
	}
	return fmt.Sprintf("注意: ログファイル %s が%s。launchd は作り直さないので%s。%s",
		layout.LogPath(st.Label), st.Log, when, st.Log.Fix(service.Target(st.Label)))
}

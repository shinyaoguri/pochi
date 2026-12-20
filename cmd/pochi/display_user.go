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
	"runtime"

	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/service"
)

// displayUserDeps は `pochi display-user` がマシンに触るところ。テストで差し替える。
type displayUserDeps struct {
	goos       string
	euid       int
	username   func() (string, error)
	executable func() (string, error)
	service    *service.Manager
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAs)。マシン側の設定は隠しユーザーとして書く。
	runAs       func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error
	loadMachine func(path string) (machine.Machine, error)
	saveMachine func(path string, m machine.Machine) error
}

// runDisplayUser は `pochi display-user` の入口。
func runDisplayUser(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := displayUserDeps{
		goos: runtime.GOOS,
		euid: os.Geteuid(),
		username: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		executable:  os.Executable,
		service:     &service.Manager{Layout: layout, Cmd: service.ExecCommander{}},
		runAs:       execAs(layout),
		loadMachine: machine.Load,
		saveMachine: machine.Save,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return displayUserMain(ctx, deps, args, stdout, stderr)
}

const displayUserUsage = `pochi display-user — 旧版が管理していた表示アプリの確認と撤去

使い方:
  pochi display-user status
  sudo pochi display-user off [--dry-run]

表示はこの Mac のブラウザで http://127.0.0.1:27624/ を開きます。
off は旧 LaunchAgent と管理対象の表示アプリを外します。先に専用ユーザーからログアウトしてください。
アカウント、ホームと手動で置いたアプリは残します。--dry-run なら計画だけを表示します。
`

func displayUserMain(ctx context.Context, deps displayUserDeps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, displayUserUsage)
		return exitUsage
	}
	verb := args[0]
	flags := flag.NewFlagSet("pochi display-user "+verb, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	dryRun := new(bool)
	switch verb {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, displayUserUsage)
		return exitOK
	case "off":
		dryRun = flags.Bool("dry-run", false, "")
	case "status", "refresh":
	default:
		fmt.Fprintf(stderr, "pochi display-user: 未知の操作 %q\n\n%s", verb, displayUserUsage)
		return exitUsage
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, displayUserUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+displayUserUsage)
		return exitUsage
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi display-user %s: 余分な引数 %q\n\n%s", verb, flags.Args(), displayUserUsage)
		return exitUsage
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi display-user: macOS でだけ使えます")
		return exitError
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi display-user %s: %v\n", verb, err)
		return exitError
	}

	// 旧版の更新ジョブが置き換え後のバイナリを呼ぶ。ログイン中の表示も設定も変えない。
	if verb == "refresh" {
		return exitOK
	}
	m := deps.service
	l := m.Layout
	who, err := deps.username()
	if err != nil {
		return fail(err)
	}
	if who == l.User && verb == "off" && !*dryRun {
		// root が隠しユーザーとして起こした段。マシン側の設定にだけ触る
		if err := clearDisplayUser(deps); err != nil {
			return fail(err)
		}
		return exitOK
	}
	state, err := m.ReadDisplayUser(ctx)
	if err != nil {
		return fail(err)
	}
	if verb == "status" {
		printDisplayUserStatus(stdout, deps, state)
		return exitOK
	}

	steps := service.PlanDisplayAgentRemoval(l, state)
	fmt.Fprintln(stdout, "次の操作を実行します (管理者権限が要る):")
	n := 0
	show := func(desc, detail string) {
		n++
		fmt.Fprintf(stdout, "%3d. %s\n       %s\n", n, desc, detail)
	}
	show("マシン側の設定から、表示専用ユーザーを使う設定を消す ("+l.User+" として)", l.MachineFile)
	for _, step := range steps {
		show(step.Desc, step.String())
	}
	if *dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		fmt.Fprintf(stderr, "\npochi display-user %s: 管理者権限が要るので何も実行していません。sudo を付けて実行し直してください\n", verb)
		return exitError
	}
	if _, err := deps.loadMachine(l.MachineFile); err != nil {
		if errors.Is(err, machine.ErrNotInitialized) {
			return fail(errors.New("この Mac はまだ初期設定されていません。先に sudo pochi setup --org <org> を実行してください"))
		}
		return fail(err)
	}
	bin, err := deps.executable()
	if err != nil {
		return fail(fmt.Errorf("pochi 自身の場所が分からない: %w", err))
	}
	// 置き場は隠しユーザーが書けるので、root としては中のファイルに触らない。同じコマンドを隠しユーザーとして起こす
	if err := deps.runAs(ctx, l.User, []string{bin, "display-user", "off"}, stdout, stderr); err != nil {
		return fail(fmt.Errorf("%s として行う段が終わりませんでした: %w", l.User, err))
	}
	if err := m.Apply(ctx, steps, stdout); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "\n表示専用ユーザーのセッションで、表示アプリを起こすのをやめました。\n")
	if state.Exists() && state.Ours() {
		printKeptDisplayUser(stdout)
	}
	return exitOK
}

// printKeptDisplayUser は、残したアカウントの消し方を示す (off と uninstall が使う)。
func printKeptDisplayUser(w io.Writer) {
	fmt.Fprintf(w, `アカウント %s は残しています (ホームごと消すことになり、戻せないため)。要らなければ、次で消します:
  sudo %s -deleteUser %s
`, service.DisplayUserName, "/usr/sbin/sysadminctl", service.DisplayUserName)
}

// clearDisplayUser は、隠しユーザーとして行う段。マシン側の設定だけに触る。
func clearDisplayUser(deps displayUserDeps) error {
	path := deps.service.Layout.MachineFile
	m, err := deps.loadMachine(path)
	if err != nil {
		return err
	}
	if !m.DisplayUser {
		return nil
	}
	m.DisplayUser = false
	return deps.saveMachine(path, m)
}

func printDisplayUserStatus(w io.Writer, deps displayUserDeps, s service.DisplayUserState) {
	l := deps.service.Layout
	account := "無い"
	switch {
	case s.Exists() && !s.Ours():
		account = "ある (pochi が作っていない。pochi は触らない)"
	case s.Exists():
		account = "ある (pochi が作った)"
	}
	agent, app := "無い", "無い"
	if s.Agent != nil {
		agent = "残っている"
	}
	if s.AppDir {
		app = "残っている"
	}
	setting := "使わない"
	switch m, err := deps.loadMachine(l.MachineFile); {
	case errors.Is(err, machine.ErrNotInitialized):
		setting = "使わない (この Mac はまだ初期設定されていない)"
	case err != nil:
		setting = fmt.Sprintf("読めない (%v)", err)
	case m.DisplayUser:
		setting = "旧設定あり。専用ユーザーからログアウト後、sudo pochi display-user off で撤去"
	}
	running := "いいえ"
	if s.Loaded {
		running = "はい"
	}
	fmt.Fprintf(w, `マシン側の設定:          %s
アカウント %s:   %s
LaunchAgent:             %s (%s)
管理対象の置き場:        %s (%s)
ログイン中のセッション:  %s
`, setting, service.DisplayUserName, account, agent, l.DisplayAgentPath(), app, l.DisplayAppDir(), running)
}

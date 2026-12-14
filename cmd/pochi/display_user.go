package main

import (
	"bytes"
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
		service:     &service.Manager{Layout: layout, Cmd: service.ExecCommander{}, Interactive: runOnTerminal},
		runAs:       execAs(layout),
		loadMachine: machine.Load,
		saveMachine: machine.Save,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return displayUserMain(ctx, deps, args, stdout, stderr)
}

// runOnTerminal は argv を、この端末の入出力につないで実行する (sysadminctl がパスワードを聞くため)。
func runOnTerminal(ctx context.Context, argv []string) error {
	return runInteractive(ctx, argv, os.Stdout, os.Stderr)
}

const displayUserUsage = `pochi display-user — 表示専用ユーザー pochi-display のセッションで、キャラクターを閉じられない全画面で出す (既定では使わない)

使い方:
  sudo pochi display-user on [--dry-run]    使う。アカウントを作り (パスワードを聞く)、ログインのたびに表示アプリを起こす
  sudo pochi display-user off [--dry-run]   使うのをやめる。表示アプリを起こすのをやめる (アカウントは消さない)
  pochi display-user status                 いまの様子を表示する

表示アプリ (/Applications/pochi.app) は先に置いておく (docs/guide/display-app.md)。
アカウントは管理者にしない。パスワードは sysadminctl が聞き、pochi は受け取らない。自動ログインと FileVault の設定は変えない。
専用ユーザーのセッションでは、Esc で管理者の認証を求め、通ればログアウトする (docs/decisions/0046)。
sudo を付けずに実行するか --dry-run を付けると、行う操作を表示するだけで何も変えない。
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
	case "on", "off":
		dryRun = flags.Bool("dry-run", false, "")
	case "status":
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

	m := deps.service
	l := m.Layout
	who, err := deps.username()
	if err != nil {
		return fail(err)
	}
	if who == l.User && verb != "status" && !*dryRun {
		// root が隠しユーザーとして起こした段。マシン側の設定にだけ触る
		if err := saveDisplayUser(deps, verb == "on"); err != nil {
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

	setting := service.Step{Desc: "マシン側の設定に、表示専用ユーザーを使うことを書く (" + l.User + " として)", Path: l.MachineFile}
	var steps []service.Step
	if verb == "on" {
		if steps, err = service.PlanDisplayUserOn(l, state); err != nil {
			return fail(err)
		}
	} else {
		setting.Desc = "マシン側の設定から、表示専用ユーザーを使う設定を消す (" + l.User + " として)"
		steps = service.PlanDisplayAgentRemoval(l, state)
	}
	fmt.Fprintln(stdout, "次の操作を実行します (管理者権限が要る):")
	n := 0
	show := func(desc, detail string) {
		n++
		fmt.Fprintf(stdout, "%3d. %s\n       %s\n", n, desc, detail)
	}
	if verb == "off" {
		// 設定を先に戻す。途中で止まっても、setup が LaunchAgent を置き直さない
		show(setting.Desc, setting.Path)
	}
	for _, step := range steps {
		show(step.Desc, step.String())
	}
	if len(steps) == 0 {
		fmt.Fprintln(stdout, "     (アカウントと LaunchAgent は、いまのままでよい)")
	}
	if verb == "on" {
		show(setting.Desc, setting.Path)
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
	asUser := func() error {
		if err := deps.runAs(ctx, l.User, []string{bin, "display-user", verb}, stdout, stderr); err != nil {
			return fmt.Errorf("%s として行う段が終わりませんでした: %w", l.User, err)
		}
		return nil
	}

	fmt.Fprintln(stdout, "\n実行します")
	if verb == "off" {
		if err := asUser(); err != nil {
			return fail(err)
		}
	}
	if err := m.Apply(ctx, steps, stdout); err != nil {
		return fail(err)
	}
	if verb == "on" {
		if err := asUser(); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, `
表示専用ユーザー %s を使います。
  次に %s でログインすると、表示アプリが閉じられない全画面で始まります (いまログインしていれば、ログインし直したときから)。
  保守のときは Esc を押し、管理者の名前とパスワードを入れるとログアウトします。
  誰を自動ログインにするかは変えていません。変えるならシステム設定の「ユーザとグループ」で行います。
`, service.DisplayUserName, service.DisplayUserName)
		return exitOK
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

// saveDisplayUser は、隠しユーザーとして行う段。マシン側の設定だけに触る。
func saveDisplayUser(deps displayUserDeps, on bool) error {
	path := deps.service.Layout.MachineFile
	m, err := deps.loadMachine(path)
	if err != nil {
		return err
	}
	if m.DisplayUser == on {
		return nil
	}
	m.DisplayUser = on
	return deps.saveMachine(path, m)
}

func printDisplayUserStatus(w io.Writer, deps displayUserDeps, s service.DisplayUserState) {
	l := deps.service.Layout
	account := "無い"
	switch {
	case s.Exists() && !s.Ours():
		account = "ある (pochi が作っていない。pochi は触らない)"
	case s.Exists() && s.Admin:
		account = "ある (pochi が作った。管理者のグループに入っているので、使えない)"
	case s.Exists():
		account = "ある (pochi が作った)"
	}
	agent := "無い"
	switch {
	case s.Agent != nil && bytes.Equal(s.Agent, l.DisplayAgentPlist()):
		agent = "置いてある"
	case s.Agent != nil:
		agent = "置いてあるが、この版の pochi が置くものと違う (sudo pochi display-user on で置き直す)"
	}
	app := map[service.DisplayApp]string{
		service.DisplayAppMissing: "無い",
		service.DisplayAppTooOld:  "あるが、表示専用ユーザーに対応していない版",
		service.DisplayAppReady:   "ある",
	}[s.App]
	setting := "使わない"
	switch m, err := deps.loadMachine(l.MachineFile); {
	case errors.Is(err, machine.ErrNotInitialized):
		setting = "使わない (この Mac はまだ初期設定されていない)"
	case err != nil:
		setting = fmt.Sprintf("読めない (%v)", err)
	case m.DisplayUser:
		setting = "使う"
	}
	running := "いいえ"
	if s.Loaded {
		running = "はい"
	}
	fmt.Fprintf(w, `マシン側の設定:          %s
アカウント %s:   %s
LaunchAgent:             %s (%s)
表示アプリ:              %s (%s)
ログイン中のセッション:  %s
`, setting, service.DisplayUserName, account, agent, l.DisplayAgentPath(), app, l.DisplayApp, running)
}

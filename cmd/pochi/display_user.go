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
	"path/filepath"
	"runtime"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/service"
)

// displayReleases は、`pochi display-user` が表示アプリの配布物を調べて取るところ (dist.Client)。テストで差し替える。
type displayReleases interface {
	Tag(ctx context.Context, version string) (dist.Release, error)
	FetchApp(ctx context.Context, rel dist.Release, dir string) (string, error)
}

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
	// version は、いま動いている pochi の版 (main.version)。表示アプリはこの版のリリースから取る (docs/decisions/0047)。
	version  string
	releases displayReleases
	// stage は、表示アプリを取得する一時ディレクトリを作る (service.Manager.StageDisplayApp)。removeAll で消す。
	stage     func() (string, error)
	removeAll func(path string) error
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
		version:     version,
		releases:    &dist.Client{},
		removeAll:   os.RemoveAll,
	}
	deps.stage = deps.service.StageDisplayApp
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

表示アプリは、この pochi と同じ版のリリースから取り、署名と SHA256SUMS で確かめて /Library/Application Support/pochi/pochi.app に置く
(人が /Applications に置いたものには触らない。docs/decisions/0047)。手元でビルドした pochi は取りに行かない。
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

	m := deps.service
	l := m.Layout
	who, err := deps.username()
	if err != nil {
		return fail(err)
	}
	if who == l.User && (verb == "on" || verb == "off") && !*dryRun {
		// root が隠しユーザーとして起こした段。マシン側の設定にだけ触る
		if err := saveDisplayUser(deps, verb == "on"); err != nil {
			return fail(err)
		}
		return exitOK
	}
	if verb == "refresh" {
		return displayUserRefresh(ctx, deps, stdout, stderr)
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
	needApp := false
	if verb == "on" {
		if needApp, err = service.DisplayAppNeed(l, state, deps.version, dist.IsRelease(deps.version)); err != nil {
			return fail(err)
		}
		// 計画を見せる段では取得しない。取得したものの場所は、仮の名前で見せる
		staged := ""
		if needApp {
			staged = filepath.Join(l.DisplayAppDir(), ".staging-*", dist.AppBundleName)
		}
		if steps, err = service.PlanDisplayUserOn(l, state, staged); err != nil {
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
	if needApp {
		show("表示アプリ v"+deps.version+" を GitHub Releases から取得し、署名と "+dist.SumsName+"・codesign・Info.plist で確かめる",
			"https://github.com/"+dist.Repo+"/releases/tag/v"+deps.version+" の "+dist.AppArchiveName)
	}
	for _, step := range steps {
		show(step.Desc, step.String())
	}
	if len(steps) == 0 {
		fmt.Fprintln(stdout, "     (アカウント・表示アプリ・LaunchAgent は、いまのままでよい)")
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
	if needApp {
		// アカウントを作る前に取得して確かめる。取れなければ何も変えずに止まる
		staged, cleanup, err := fetchDisplayApp(ctx, deps, stdout)
		if err != nil {
			return fail(err)
		}
		defer cleanup()
		if steps, err = service.PlanDisplayUserOn(l, state, staged); err != nil {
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

// fetchDisplayApp は、この pochi と同じ版の表示アプリを、置き場と同じディレクトリの一時ディレクトリへ取得して確かめる (docs/decisions/0047)。
// 返す cleanup で一時ディレクトリを消す。誤りなら何も置いていない。
func fetchDisplayApp(ctx context.Context, deps displayUserDeps, stdout io.Writer) (staged string, cleanup func(), err error) {
	fmt.Fprintf(stdout, "表示アプリ v%s を取得し、署名と %s で確かめます\n", deps.version, dist.SumsName)
	dir, err := deps.stage()
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = deps.removeAll(dir) }
	fail := func(err error) (string, func(), error) {
		cleanup()
		return "", nil, err
	}
	rel, err := deps.releases.Tag(ctx, deps.version)
	if err == nil {
		staged, err = deps.releases.FetchApp(ctx, rel, dir)
	}
	if err != nil {
		return fail(fmt.Errorf("表示アプリ v%s を取得できません。何も変えていません: %w", deps.version, err))
	}
	if err := deps.service.VerifyDisplayApp(ctx, staged, deps.version); err != nil {
		return fail(fmt.Errorf("取得した表示アプリを確かめられません。何も変えていません: %w", err))
	}
	return staged, cleanup, nil
}

// displayUserRefresh は隠しサブコマンド `pochi display-user refresh` (docs/decisions/0047)。
// 自動更新の更新ジョブが、本体を置いたあとに置いた版の pochi で起こす。root でだけ動き、対話せず、アカウントを作らない。
// 表示専用ユーザーを使っていて、pochi が作った管理者でないアカウントがあるときだけ、表示アプリと LaunchAgent をこの版に揃える。
func displayUserRefresh(ctx context.Context, deps displayUserDeps, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi display-user refresh: %v\n", err)
		return exitError
	}
	if deps.euid != 0 {
		return fail(errors.New("root でだけ動きます (自動更新の更新ジョブが起こすもの。人は sudo pochi setup を使う)"))
	}
	m := deps.service
	l := m.Layout
	switch saved, err := deps.loadMachine(l.MachineFile); {
	case errors.Is(err, machine.ErrNotInitialized):
		fmt.Fprintln(stdout, "表示専用ユーザーを使っていないので、表示アプリには触りません (初期設定の前)")
		return exitOK
	case err != nil:
		return fail(err)
	case !saved.DisplayUser:
		fmt.Fprintln(stdout, "表示専用ユーザーを使っていないので、表示アプリには触りません")
		return exitOK
	}
	state, err := m.ReadDisplayUser(ctx)
	if err != nil {
		return fail(err)
	}
	if !state.Exists() || !state.Ours() || state.Admin {
		// アカウントを作る・直すのはパスワードを聞く人の操作 (sudo pochi setup) に任せる
		fmt.Fprintf(stdout, "表示専用ユーザー %s のアカウントが使える状態でないので、表示アプリには触りません。sudo pochi setup で直してください\n", service.DisplayUserName)
		return exitOK
	}
	needApp, err := service.DisplayAppNeed(l, state, deps.version, dist.IsRelease(deps.version))
	if err != nil {
		return fail(err)
	}
	staged := ""
	if needApp {
		var cleanup func()
		if staged, cleanup, err = fetchDisplayApp(ctx, deps, stdout); err != nil {
			return fail(err)
		}
		defer cleanup()
	}
	steps, err := service.PlanDisplayUserOn(l, state, staged)
	if err != nil {
		return fail(err)
	}
	for _, step := range steps {
		if step.Kind == service.StepRunInteractive {
			return fail(errors.New("対話の要る操作があるので、何も変えていません。sudo pochi setup で直してください"))
		}
	}
	if len(steps) == 0 {
		fmt.Fprintf(stdout, "表示アプリ (v%s) と LaunchAgent は、いまのままでよい\n", state.AppVersion)
		return exitOK
	}
	if err := m.Apply(ctx, steps, stdout); err != nil {
		return fail(err)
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
	if s.App != service.DisplayAppMissing {
		app += fmt.Sprintf(" (v%s。pochi は v%s", s.AppVersion, deps.version)
		if dist.IsRelease(deps.version) && s.AppVersion != deps.version {
			app += "。版が違うので sudo pochi setup で揃える"
		}
		app += ")"
	}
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

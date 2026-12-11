package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"os/user"
	"runtime"
	"strconv"
	"strings"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
)

// lanDeps は `pochi lan` がマシンに触るところ。テストで差し替える。
type lanDeps struct {
	goos       string
	euid       int
	username   func() (string, error)
	executable func() (string, error)
	service    *service.Manager
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAs)。
	runAs func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error
	// names と addrs は、リンクに使うこの Mac の名前と、LAN のアドレス。
	names func() []string
	addrs func() ([]net.Addr, error)
}

// runLAN は `pochi lan` の入口。
func runLAN(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := lanDeps{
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
		runAs:      execAs(layout),
		names:      lookupLocalNames,
		addrs:      net.InterfaceAddrs,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return lanMain(ctx, deps, args, stdout, stderr)
}

const lanUsage = `pochi lan — 同じネットワークの別の端末のブラウザから、この Mac の画面を見られるようにする (既定では見せない)

使い方:
  sudo pochi lan on [--port <番号>] [--dry-run]   見せる。閲覧のトークンを作り、開くリンクを表示する
  sudo pochi lan link                             開くリンクをもう一度表示する
  sudo pochi lan renew [--dry-run]                トークンを作り直す。前のリンクと、見ている端末はすぐに使えなくなる
  sudo pochi lan off [--dry-run]                  見せるのをやめ、トークンを消す

見られるのは状態 (ジョブ・リポジトリ名・実行した人・負荷) と表示だけで、操作はできない。
リンクを知っている人は誰でも見られる。通信は暗号化しないので、信頼できるネットワークでだけ使う。

on と off は、エージェントを起こし直す (ランナーとジョブには影響しない)。ポートの既定は %d。
sudo を付けずに実行するか --dry-run を付けると、行う操作を表示するだけで何も変えない。
`

func lanMain(ctx context.Context, deps lanDeps, args []string, stdout, stderr io.Writer) int {
	usage := fmt.Sprintf(lanUsage, defaultLANPort)
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	verb := args[0]
	flags := flag.NewFlagSet("pochi lan "+verb, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	port, dryRun := new(int), new(bool)
	switch verb {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "on":
		port = flags.Int("port", 0, "")
		dryRun = flags.Bool("dry-run", false, "")
	case "off", "renew":
		dryRun = flags.Bool("dry-run", false, "")
	case "link":
	default:
		fmt.Fprintf(stderr, "pochi lan: 未知の操作 %q\n\n%s", verb, usage)
		return exitUsage
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+usage)
		return exitUsage
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi lan %s: 余分な引数 %q\n\n%s", verb, flags.Args(), usage)
		return exitUsage
	}
	portSet := false
	flags.Visit(func(f *flag.Flag) { portSet = portSet || f.Name == "port" })
	if portSet {
		if err := checkLANPort(*port); err != nil {
			fmt.Fprintf(stderr, "pochi lan on: --port: %v\n", err)
			return exitUsage
		}
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi lan: macOS でだけ使えます")
		return exitError
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi lan %s: %v\n", verb, err)
		return exitError
	}

	l := deps.service.Layout
	who, err := deps.username()
	if err != nil {
		return fail(err)
	}
	if who == l.User && !*dryRun {
		// root が隠しユーザーとして起こした段。置き場のファイルに触るのは、ここだけ
		if err := lanApply(deps, verb, *port, stdout); err != nil {
			return fail(err)
		}
		return exitOK
	}

	if verb != "link" {
		fmt.Fprintf(stdout, "次の操作を実行します (管理者権限が要る):\n  %s\n", strings.Join(lanPlan(l, verb), "\n  "))
	}
	if *dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		fmt.Fprintf(stderr, "\npochi lan %s: 管理者権限が要るので何も実行していません。sudo を付けて実行し直してください\n", verb)
		return exitError
	}
	if _, err := machine.Load(l.MachineFile); err != nil {
		if errors.Is(err, machine.ErrNotInitialized) {
			return fail(errors.New("この Mac はまだ初期設定されていません。先に sudo pochi init --org <org> を実行してください"))
		}
		return fail(err)
	}
	bin, err := deps.executable()
	if err != nil {
		return fail(fmt.Errorf("pochi 自身の場所が分からない: %w", err))
	}
	// 置き場は隠しユーザーが書けるので、root としては中のファイルに触らない。同じコマンドを隠しユーザーとして起こす
	asUser := func(args ...string) error {
		if err := deps.runAs(ctx, l.User, append([]string{bin, "lan"}, args...), stdout, stderr); err != nil {
			return fmt.Errorf("%s として行う段が終わりませんでした: %w", l.User, err)
		}
		return nil
	}
	if err := asUser(args...); err != nil {
		return fail(err)
	}
	if verb == "on" || verb == "off" {
		if err := lanRestart(ctx, deps.service, stdout); err != nil {
			return fail(err)
		}
	}
	if verb == "on" || verb == "renew" {
		if err := asUser("link"); err != nil {
			return fail(err)
		}
	}
	return exitOK
}

// checkLANPort は、別の端末からの閲覧に使うポートかを確かめる。この Mac の中だけの待ち受けと同じ番号は、
// macOS では両方で待ち受けられてしまい、どちらにつながったのかが分からなくなるので断る。
func checkLANPort(port int) error {
	if _, local, err := net.SplitHostPort(defaultListen); err == nil && strconv.Itoa(port) == local {
		return fmt.Errorf("%d は、この Mac の中への配信に使っています", port)
	}
	return machine.CheckLANPort(port)
}

// lanPlan は、行う操作を実行の前に見せる文。
func lanPlan(l service.Layout, verb string) []string {
	restart := "[root] エージェントを起こし直す"
	user := "[" + l.User + "] "
	switch verb {
	case "on":
		return []string{
			user + "閲覧のトークンを " + lanTokenPath(l) + " に用意する (あれば、そのまま使う)",
			user + l.MachineFile + " に、別の端末から見せることを書く",
			restart, "開くリンクを表示する"}
	case "renew":
		return []string{user + "閲覧のトークン (" + lanTokenPath(l) + ") を作り直す", "開くリンクを表示する"}
	default:
		return []string{user + "閲覧のトークン (" + lanTokenPath(l) + ") を消す", user + l.MachineFile + " から、別の端末から見せる設定を消す", restart}
	}
}

// lanRestart は、動いているエージェントに、公開する・しないを読み直させる。
func lanRestart(ctx context.Context, m *service.Manager, stdout io.Writer) error {
	steps, err := m.PlanRestart(ctx, service.AgentLabel())
	if err != nil {
		return err
	}
	if len(steps) == 0 {
		fmt.Fprintln(stdout, "エージェントは LaunchDaemon として動いていません。次に起動したときから効きます")
		return nil
	}
	return m.Apply(ctx, steps, stdout)
}

// errLANOff は、見せていないのにリンクを求められたとき。
var errLANOff = errors.New("別の端末には見せていません。見せるには sudo pochi lan on を実行してください")

// lanApply は、隠しユーザーとして行う段。マシン側の設定と、閲覧のトークンだけに触る。
func lanApply(deps lanDeps, verb string, port int, stdout io.Writer) error {
	l := deps.service.Layout
	tokenFile := lanTokenPath(l)
	m, err := machine.Load(l.MachineFile)
	if err != nil {
		return err
	}
	if m.LANPort == 0 && (verb == "link" || verb == "renew") {
		return errLANOff
	}

	switch verb {
	case "on":
		switch _, err := lantoken.Load(tokenFile); {
		case err == nil:
			fmt.Fprintln(stdout, "閲覧のトークンは、前に作ったものを使います (作り直すには sudo pochi lan renew)")
		default:
			if !errors.Is(err, lantoken.ErrNotFound) {
				fmt.Fprintf(stdout, "閲覧のトークンを読めないので、作り直します: %v\n", err)
			}
			if err := lantoken.Save(tokenFile, lantoken.New()); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "閲覧のトークンを作りました")
		}
		// 設定はトークンのあとに書く。途中で止まっても、「見せるのにトークンが無い」状態を残さない
		switch {
		case port != 0:
			m.LANPort = port
		case m.LANPort == 0:
			m.LANPort = defaultLANPort
		}
		return machine.Save(l.MachineFile, m)

	case "renew":
		if err := lantoken.Save(tokenFile, lantoken.New()); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "閲覧のトークンを作り直しました。前のリンクは使えません")
		return nil

	case "off":
		// トークンを先に消す。エージェントを起こし直す前から、誰も通さなくなる
		if err := lantoken.Remove(tokenFile); err != nil {
			return err
		}
		m.LANPort = 0
		if err := machine.Save(l.MachineFile, m); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "別の端末に見せるのをやめます。渡したリンクは、もう使えません")
		return nil

	default: // link
		token, err := lantoken.Load(tokenFile)
		if err != nil {
			return fmt.Errorf("%w (sudo pochi lan on をやり直してください)", err)
		}
		printLANLinks(stdout, deps, m.LANPort, token)
		return nil
	}
}

// printLANLinks は、別の端末で開くリンクを表示する。トークンはフラグメントに付け、サーバーのログや Referer に残らないようにする。
func printLANLinks(w io.Writer, deps lanDeps, port int, token string) {
	link := func(host string) string {
		return "  http://" + net.JoinHostPort(host, strconv.Itoa(port)) + server.LANPagePath + "#" + token + "\n"
	}
	fmt.Fprintln(w, "\n同じネットワークの別の端末のブラウザで、次のリンクを開いてください:")
	names := deps.names()
	for _, name := range names {
		fmt.Fprint(w, link(name))
	}
	// 名前を引けない端末 (Bonjour に対応していない・別のサブネット) 向け。番号は DHCP で変わることがある
	var addrs []netip.Addr
	if list, err := deps.addrs(); err == nil {
		for _, a := range list {
			prefix, err := netip.ParsePrefix(a.String())
			if err == nil && prefix.Addr().Is4() && prefix.Addr().IsGlobalUnicast() {
				addrs = append(addrs, prefix.Addr())
			}
		}
	}
	if len(names) > 0 && len(addrs) > 0 {
		fmt.Fprintln(w, "名前で開けないときは:")
	}
	for _, addr := range addrs {
		fmt.Fprint(w, link(addr.String()))
	}
	fmt.Fprint(w, `
リンクを知っている人は誰でも、動いているジョブ (リポジトリ名・実行した人) を見られます。
通信は暗号化されないので、信頼できるネットワークでだけ使ってください。やめるには sudo pochi lan off。
`)
}

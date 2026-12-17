package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/peers"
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
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAsWithInput)。
	// stdin は子プロセスの標準入力 (仲間のリンクを、引数に載せずに渡す)。
	runAs func(ctx context.Context, username string, argv []string, stdin io.Reader, stdout, stderr io.Writer) error
	// names と addrs は、リンクに使うこの Mac の名前と、LAN のアドレス。
	names func() []string
	addrs func() ([]net.Addr, error)
	// stdin は `--join -` で仲間のリンクを読むところ。
	stdin io.Reader
	// probe は、仲間に token で入れるかを確かめ、仲間のマシン ID を返す (peers.Probe)。
	probe func(ctx context.Context, base, token string) (string, error)
	// now は時計。仲間の名簿に、最後につながった時刻として書く。
	now func() time.Time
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
		runAs:      execAsWithInput(layout),
		names:      lookupLocalNames,
		addrs:      net.InterfaceAddrs,
		stdin:      os.Stdin,
		probe: func(ctx context.Context, base, token string) (string, error) {
			return peers.Probe(ctx, nil, base, token)
		},
		now: time.Now,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return lanMain(ctx, deps, args, stdout, stderr)
}

const lanUsage = `pochi lan — 同じネットワークの別の端末のブラウザから、この Mac の画面を見られるようにする (既定では見せない)

使い方:
  sudo pochi lan on [--port <番号>] [--dry-run]   見せる。閲覧のトークンを作り、開くリンクを表示する
  sudo pochi lan on --join <仲間のリンク> [--port <番号>] [--dry-run]
                                                  仲間の Mac (sudo pochi lan link が表示したリンク) と同じトークンで見せ、仲間に入る。
                                                  リンクを - にすると、標準入力から読む
  sudo pochi lan link                             開くリンクをもう一度表示する
  sudo pochi lan renew [--dry-run]                トークンを作り直す。前のリンクと、見ている端末はすぐに使えなくなる。仲間からも外れる
  sudo pochi lan off [--dry-run]                  見せるのをやめ、トークンと仲間の名簿を消す

見られるのは状態 (ジョブ・リポジトリ名・実行した人・負荷) と表示だけで、操作はできない。
リンクを知っている人は誰でも見られる。仲間はトークンを共有するので、1 つのリンクで仲間の全員が見られる。
通信は暗号化しないので、信頼できるネットワークでだけ使う。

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
	port, dryRun, joinArg := new(int), new(bool), new(string)
	switch verb {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "on":
		port = flags.Int("port", 0, "")
		dryRun = flags.Bool("dry-run", false, "")
		joinArg = flags.String("join", "", "")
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
	var join joinLink
	if *joinArg != "" {
		raw := *joinArg
		if raw == "-" {
			if who != l.User {
				fmt.Fprint(stderr, "仲間のリンクを貼ってください: ")
			}
			if raw, err = readLine(deps.stdin); err != nil {
				return fail(fmt.Errorf("仲間のリンクを読めません: %w", err))
			}
		}
		// リンクにはトークンが入っているので、誤りに写さない
		if join, err = parseJoinLink(raw); err != nil {
			fmt.Fprintf(stderr, "pochi lan on: --join: %v\n", err)
			return exitUsage
		}
	}
	if who == l.User && !*dryRun {
		// root が隠しユーザーとして起こした段。置き場のファイルに触るのは、ここだけ
		if err := lanApply(ctx, deps, verb, *port, join, stdout); err != nil {
			return fail(err)
		}
		return exitOK
	}

	if verb != "link" {
		fmt.Fprintf(stdout, "次の操作を実行します (管理者権限が要る):\n  %s\n", strings.Join(lanPlan(l, verb, join.base), "\n  "))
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
	asUser := func(input io.Reader, args ...string) error {
		if err := deps.runAs(ctx, l.User, append([]string{bin, "lan"}, args...), input, stdout, stderr); err != nil {
			return fmt.Errorf("%s として行う段が終わりませんでした: %w", l.User, err)
		}
		return nil
	}
	childArgs, input := args, io.Reader(nil)
	if join.base != "" {
		// 仲間のリンク (トークン入り) は、ほかのユーザーからプロセスの一覧で見える引数に載せず、標準入力で渡す
		childArgs = []string{verb, "--join", "-"}
		if portSet {
			childArgs = append(childArgs, "--port", strconv.Itoa(*port))
		}
		input = strings.NewReader(join.link() + "\n")
	}
	if err := asUser(input, childArgs...); err != nil {
		return fail(err)
	}
	if verb == "on" || verb == "off" {
		if err := lanRestart(ctx, deps.service, stdout); err != nil {
			return fail(err)
		}
	}
	if verb == "on" || verb == "renew" {
		if err := asUser(nil, "link"); err != nil {
			return fail(err)
		}
	}
	return exitOK
}

// joinLink は、`--join` で受け取った仲間のリンク。
type joinLink struct {
	// base は仲間の別の端末向けの待ち受けの根 ("http://<ホスト>:<ポート>/")。トークンを含まないので、表示してよい。
	base  string
	token string
}

func (j joinLink) link() string {
	return j.base + strings.TrimPrefix(server.LANPagePath, "/") + "#" + j.token
}

// parseJoinLink は、仲間で `sudo pochi lan link` が表示したリンク (http://<ホスト>:<ポート>/login#<トークン>) を読む。
// 誤りにはリンクを写さない (トークンが入っている)。
func parseJoinLink(raw string) (joinLink, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" ||
		(u.Path != "" && u.Path != "/" && u.Path != server.LANPagePath) {
		return joinLink{}, errors.New("仲間のリンクは http://<名前>:<ポート>/login#<トークン> の形で渡してください (仲間の Mac で sudo pochi lan link を実行すると表示されます)")
	}
	token := strings.ToUpper(u.Fragment)
	if !lantoken.Valid(token) {
		return joinLink{}, errors.New("リンクの # のあとにトークンがありません (sudo pochi lan link が表示したリンクを、そのまま渡してください)")
	}
	base, err := peers.NormalizeURL((&url.URL{Scheme: "http", Host: u.Host, Path: "/"}).String())
	if err != nil {
		return joinLink{}, errors.New("仲間のリンクにポートがありません (sudo pochi lan link が表示したリンクを、そのまま渡してください)")
	}
	return joinLink{base: base, token: token}, nil
}

// readLine は r から 1 行 (4 KiB まで) を読む。
func readLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, 4<<10)).ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// checkLANPort は、別の端末からの閲覧に使うポートかを確かめる。この Mac の中だけの待ち受けと同じ番号は、
// macOS では両方で待ち受けられてしまい、どちらにつながったのかが分からなくなるので断る。
func checkLANPort(port int) error {
	if _, local, err := net.SplitHostPort(defaultListen); err == nil && strconv.Itoa(port) == local {
		return fmt.Errorf("%d は、この Mac の中への配信に使っています", port)
	}
	return machine.CheckLANPort(port)
}

// lanPlan は、行う操作を実行の前に見せる文。join は `--join` の仲間の根 (無ければ空)。トークンは見せない。
func lanPlan(l service.Layout, verb, join string) []string {
	restart := "[root] エージェントを起こし直す"
	user := "[" + l.User + "] "
	switch verb {
	case "on":
		if join != "" {
			return []string{
				user + join + " に、リンクのトークンで入れるかを確かめる",
				user + "閲覧のトークン (" + lanTokenPath(l) + ") を、仲間のものに置き換える (この Mac の前のリンクは使えなくなる)",
				user + "仲間の名簿 (" + lanPeersPath(l) + ") を、その 1 台にする",
				user + l.MachineFile + " に、別の端末から見せることを書く",
				restart, "開くリンクを表示する"}
		}
		return []string{
			user + "閲覧のトークンを " + lanTokenPath(l) + " に用意する (あれば、そのまま使う)",
			user + l.MachineFile + " に、別の端末から見せることを書く",
			restart, "開くリンクを表示する"}
	case "renew":
		return []string{user + "閲覧のトークン (" + lanTokenPath(l) + ") を作り直す",
			user + "仲間の名簿 (" + lanPeersPath(l) + ") を消す (仲間から外れる)", "開くリンクを表示する"}
	default:
		return []string{user + "閲覧のトークン (" + lanTokenPath(l) + ") を消す", user + "仲間の名簿 (" + lanPeersPath(l) + ") を消す",
			user + l.MachineFile + " から、別の端末から見せる設定を消す", restart}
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

// lanApply は、隠しユーザーとして行う段。マシン側の設定と、閲覧のトークンと、仲間の名簿だけに触る。
func lanApply(ctx context.Context, deps lanDeps, verb string, port int, join joinLink, stdout io.Writer) error {
	l := deps.service.Layout
	tokenFile, peersFile := lanTokenPath(l), lanPeersPath(l)
	m, err := machine.Load(l.MachineFile)
	if err != nil {
		return err
	}
	if m.LANPort == 0 && (verb == "link" || verb == "renew") {
		return errLANOff
	}

	switch verb {
	case "on":
		switch previous, err := lantoken.Load(tokenFile); {
		case join.base != "":
			// 確かめられなければ、何も変えない
			id, err := deps.probe(ctx, join.base, join.token)
			switch {
			case errors.Is(err, peers.ErrRejected):
				return fmt.Errorf("%s に入れません。リンクのトークンが違います (作り直されたなら、仲間の Mac で sudo pochi lan link を実行し直してください)", join.base)
			case err != nil:
				return fmt.Errorf("%s に入れるかを確かめられません (仲間の Mac が別の端末に見せているか、同じネットワークにいるかを確かめてください): %w", join.base, err)
			case id == m.ID:
				return errors.New("この Mac 自身のリンクです。仲間の Mac で表示したリンクを渡してください")
			}
			if err := lantoken.Save(tokenFile, join.token); err != nil {
				return err
			}
			if previous != "" && previous != join.token {
				fmt.Fprintln(stdout, "閲覧のトークンを仲間のものに置き換えました。この Mac の前のリンクは使えません")
			}
			if err := peers.Save(peersFile, []peers.Entry{{ID: id, URL: join.base, LastSeen: deps.now()}}); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "仲間 %s (%s) に入ります。名簿の交換で、ほかの仲間ともつながります\n", id, join.base)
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
		// トークンが仲間と違うので、もう入れない。動いているエージェントも、トークンが変わったのを見て名簿を空にする
		if entries, _ := peers.Load(peersFile); len(entries) > 0 {
			fmt.Fprintln(stdout, "仲間から外れました。戻るには、仲間の Mac のリンクで sudo pochi lan on --join を実行してください")
		}
		return peers.Remove(peersFile)

	case "off":
		// トークンを先に消す。エージェントを起こし直す前から、誰も通さなくなる
		if err := lantoken.Remove(tokenFile); err != nil {
			return err
		}
		if err := peers.Remove(peersFile); err != nil {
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
		if entries, _ := peers.Load(peersFile); len(entries) > 0 {
			ids := make([]string, len(entries))
			for i, e := range entries {
				ids[i] = e.ID
			}
			fmt.Fprintf(stdout, "仲間 (%d 台): %s。仲間は同じトークンを使います\n", len(entries), strings.Join(ids, "・"))
		}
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

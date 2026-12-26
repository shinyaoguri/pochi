package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi"
	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

const (
	// defaultListen は状態プロトコルを待ち受ける既定のアドレス。この Mac の中からだけ読める。
	// ポートは pochi が決めた値 (macOS の /etc/services に登録が無いことだけ確かめた)。
	defaultListen = "127.0.0.1:27624"
	// defaultPollInterval は、job hook の受け口を読み、負荷の最新の値を状態へ写す間隔。
	// hook の時刻が秒単位なので、これより細かくしても見え方は変わらない。
	defaultPollInterval = time.Second
)

// defaultHookInbox は job hook の受け口 (docs/decisions/0018) の既定の場所。データの根の下に置き、入れるのは
// エージェント (_pochi) と、グループで書く hook (_pochirunner) だけ (docs/decisions/0036)。
// ランナーに hook を配置する側 (jobhook.Install) にも同じ場所を渡す。
func defaultHookInbox() string {
	return filepath.Join(service.DefaultLayout().DataDir, "hooks", "inbox")
}

// agentDeps は `pochi agent` の、テストで差し替えるところ。
type agentDeps struct {
	// queue は通常のエージェントだけが研究室の待ち候補を読む。
	queue bool
	// pollInterval は受け口と負荷を見る間隔。
	pollInterval time.Duration
	// samplerOptions は負荷の sampler に渡すオプション。
	samplerOptions []host.Option
	// workPaths は空きを読むジョブの作業先 (docs/decisions/0051)。nil なら読まない
	// (テストがこの Mac の /var/pochi を statfs しないように、ゼロ値を「読まない」にしてある)。
	workPaths []string
	// bootTime は OS の起動時刻を返す (host.BootTime)。stateOptions.BootTime が空のときに、起動時に 1 度だけ読む。
	// nil なら読まない (テストが、動かしている Mac の起動時刻で状態を変えないように、ゼロ値を「読まない」にしてある)。
	bootTime func() (time.Time, error)

	// 以下は、設定の同期・API の補完・リコンサイルの配線 (agent_wiring.go) が使う。

	// layout はマシンに置くものの場所。MachineFile が空なら、マシン側の設定は読まない
	// (テストが実機の /var/pochi を読まないように、ゼロ値を「無い」にしてある)。
	layout service.Layout
	// apiBaseURL は GitHub API のベース URL。空なら GitHub。
	apiBaseURL string
	// executable は pochi 自身の場所を返す。sudo 越しに呼ぶコマンドのパスになる。
	executable func() (string, error)
	// clock は部品に渡す時計。ゼロ値なら実時間。
	clock agentClock
	// stateOptions は状態モデルの既定を差し替える。時計が空なら clock を使う。
	stateOptions state.Options
	// runners と services は、リコンサイルがランナーと LaunchDaemon を操作する境界。
	// nil なら実物 (*runner.Manager と *reconcile.SudoServices)。
	runners  func(tokens ghauth.TokenSource) reconcile.Runners
	services reconcile.Services

	// doctor は設定の抜けの検査 (agent_doctor.go)。nil なら調べない
	// (テストがこの Mac の設定を調べないように、ゼロ値を「調べない」にしてある)。
	doctor func(ctx context.Context) []doctor.Result
	// selfUpdate は pochi 本体の更新 (agent_update.go。docs/decisions/0045)。nil なら更新を扱わない (snapshot の agent.update は null)
	// (テストがこの Mac の pochi を更新しないように、ゼロ値を「扱わない」にしてある)。
	selfUpdate *selfUpdateDeps
	// statsDir は、ジョブと稼働の記録 (agent_stats.go。docs/decisions/0052) の置き場。空なら記録しない
	// (テストがこの Mac の /var/pochi に書かないように、ゼロ値を「記録しない」にしてある)。
	statsDir string
	// roomFile は、研究室の成長の記録 (agent_room.go。docs/decisions/0071)。空なら覚えず、snapshot の room も出さない。
	roomFile string

	// 以下は、別の端末からの閲覧 (agent_lan.go) が使う。

	// listenLAN は、この Mac の外から届くアドレスで待ち受ける。nil なら net.Listen。
	listenLAN func(address string) (net.Listener, error)
	// localNames は、この Mac を指す名前を返す。nil なら IP アドレスでだけ開ける。
	localNames func() []string
}

const agentUsage = `pochi agent — 常駐エージェントを起動する

ジョブの状態とマシンの負荷を集め、状態プロトコル (docs/design/state-protocol.md) で配る。
SIGINT か SIGTERM で終わる。ふつうは pochi service install agent で LaunchDaemon として動かす。

使い方:
  pochi agent [フラグ]

フラグ:
  --listen <アドレス>       待ち受けるアドレス (既定 %s)。この Mac の中だけ (127.0.0.1・localhost・[::1])
  --hook-inbox <ディレクトリ>  job hook の受け口 (既定 %s)
  --config-dir <ディレクトリ>  手元の設定リポジトリを読み、マシンの名前と display/ に使う (開発用)。
                           渡すと、マシン側の設定があっても GitHub とは同期せず、ランナーの構成にも触れない
  --allow-origin <オリジン>  同一オリジンのほかに CORS で読ませるオリジン (繰り返し指定できる)。例: http://localhost:5173
  --allow-host <ホスト>     --listen のアドレスのほかに受け付ける Host ヘッダー (繰り返し指定できる)
  --lan-listen <アドレス>   別の端末から見せるための待ち受けを足す (開発用。ふつうは sudo pochi lan on)。閲覧のトークンが無ければ起動しない
  --lan-token-file <ファイル>  --lan-listen の閲覧のトークン (既定 %s)
  --lan-peers-file <ファイル>  --lan-listen の仲間の名簿 (既定 %s)
`

// stringList は、繰り返し指定できるフラグの値。
type stringList []string

func (l *stringList) String() string { return fmt.Sprint([]string(*l)) }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// runAgent は `pochi agent` の入口。SIGINT・SIGTERM (launchd が止めるときに送る) で終わる。
func runAgent(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	layout := service.DefaultLayout()
	deps := agentDeps{
		queue:        true,
		pollInterval: defaultPollInterval, bootTime: host.BootTime, layout: layout, executable: os.Executable,
		workPaths:  agentWorkPaths(layout),
		localNames: localNames(lookupLocalNames, time.Now),
		doctor:     agentDoctor(runtime.GOOS, layout),
		selfUpdate: agentSelfUpdate(runtime.GOOS, version, layout),
		statsDir:   defaultStatsDir(layout),
		roomFile:   roomFilePath(layout),
	}
	return agentMain(ctx, deps, args, stdout, stderr)
}

// agentMain は、負荷の sampler・job hook の読み取り・状態モデル・HTTP サーバーをつなぎ、ctx が終わるまで動かす。
//
// マシン側の設定 (pochi init が書く machine.json) があれば、設定リポジトリとの同期・API による補完・リコンサイルもつなぐ
// (agent_wiring.go。docs/decisions/0026)。無ければ hook と負荷だけを配る (開発と、表示側の作業に使う)。
// あるのに読めない・配線を作れないときは、hook と負荷を配りながら 30 秒ごとに読み直し、直ったら同期を始める。
// `--config-dir` を渡したときは、マシン側の設定があっても読まず、手元のディレクトリだけを使う。
func agentMain(ctx context.Context, deps agentDeps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pochi agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	listen := fs.String("listen", defaultListen, "")
	inbox := fs.String("hook-inbox", defaultHookInbox(), "")
	configDir := fs.String("config-dir", "", "")
	var origins, hosts stringList
	lanListen := fs.String("lan-listen", "", "")
	lanTokenFile := fs.String("lan-token-file", lanTokenPath(deps.layout), "")
	lanPeersFile := fs.String("lan-peers-file", lanPeersPath(deps.layout), "")
	fs.Var(&origins, "allow-origin", "")
	fs.Var(&hosts, "allow-host", "")
	usage := fmt.Sprintf(agentUsage, defaultListen, defaultHookInbox(), lanTokenPath(service.DefaultLayout()),
		lanPeersPath(service.DefaultLayout()))
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return exitOK
		}
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi agent: 余計な引数 %q\n\n%s", fs.Arg(0), usage)
		return exitUsage
	}
	listenAddr, err := resolveLocal(*listen)
	if err != nil {
		fmt.Fprintf(stderr, "pochi agent: --listen %s: %v\n", *listen, err)
		return exitUsage
	}
	// LaunchDaemon ではこの出力がそのままログになるので、時刻を付ける
	logger := log.New(stderr, "pochi agent: ", log.LstdFlags|log.Lmsgprefix)

	stateOptions := deps.stateOptions
	if stateOptions.Now == nil {
		stateOptions.Now = deps.clock.Now
	}
	if stateOptions.NewTimer == nil {
		stateOptions.NewTimer = deps.clock.NewTimer
	}
	if stateOptions.Agent == nil {
		// pochi install が、起こし直した版が動いているかを確かめるのに使う (docs/decisions/0028)
		stateOptions.Agent = &protocol.Agent{Version: version, StartedAt: deps.clock.now()}
	}
	if stateOptions.BootTime.IsZero() {
		stateOptions.BootTime = agentBootTime(deps.bootTime, logger)
	}
	model := state.New(stateOptions)
	// wire は、設定の同期・API の補完・リコンサイルの配線。作れるまで nil。起動時に作れなかったときは、
	// 読み直しのゴルーチンがあとで 1 度だけ入れるので、読む側は毎回 Load する (#148)
	var wire atomic.Pointer[wiring]
	var localConfig *config.Config
	displayDir := func() string {
		if w := wire.Load(); w != nil {
			return w.displayDir()
		}
		return ""
	}
	// initialized は、pochi init が済んだマシンか。設定の抜けを調べるのはこのときだけ
	initialized := false
	lanPort := 0 // マシン側の設定が、別の端末から見せることにしているポート
	selfID := "" // 仲間に名乗るマシン ID (docs/decisions/0064)
	// retry は、マシン側の設定を読み直すか。起動時に読めなかった・配線を作れなかったときだけ読み直す
	// (machine.json が無いときは、pochi init がエージェントを起こし直す。docs/decisions/0026)
	retry := false
	wireProblems := newRepeated(logger, "", "マシン側の設定を読み直し、設定の同期を始めます")
	announce := func(m machine.Machine) {
		logger.Printf("マシン %s (organization %s) として、設定リポジトリ %s/%s の %s と同期します",
			m.ID, m.Org, m.ConfigRepo.Owner, m.ConfigRepo.Name, m.ConfigRepo.Branch)
	}
	switch {
	case *configDir != "":
		cfg, err := config.LoadDir(*configDir)
		if err != nil {
			fmt.Fprintf(stderr, "pochi agent: --config-dir の設定を読めません (pochi validate %s で確かめてください): %v\n", *configDir, err)
			return exitError
		}
		localConfig = cfg
		selfID = cfg.ID
		model.SetMachine(cfg.ID, cfg.DisplayName)
		// 手元のディレクトリなので、同期するものは無い。リビジョンも確かめた時刻も無いまま ok にする
		model.SetSync(protocol.Sync{Status: protocol.SyncOK})
		dir := filepath.Join(*configDir, config.DisplayDir)
		displayDir = func() string { return dir }
		logger.Printf("--config-dir の設定を使います。GitHub とは同期せず、ランナーの構成にも触れません")
	case deps.layout.MachineFile == "":
		// マシン側の設定の場所が渡されていない (テスト)。hook と負荷だけを配る
	default:
		w, m, err := loadWiring(deps, model, logger)
		initialized = !errors.Is(err, machine.ErrNotInitialized)
		lanPort, selfID = m.LANPort, m.ID
		switch {
		case errors.Is(err, machine.ErrNotInitialized):
			logger.Printf("マシン側の設定がありません (pochi init が済んでいません)。job hook と負荷だけを配ります")
		case err != nil:
			// 落ちると launchd が起こし直し続けるだけなので、状態に出して hook と負荷を配り続け、直るのを待つ
			wireProblems.report(err)
			model.SetSync(protocol.Sync{Status: protocol.SyncError})
			retry = true
		default:
			wire.Store(w)
			announce(m)
		}
	}

	stats := openStats(deps, stateOptions.BootTime, logger)
	options := server.Options{Source: model, DisplayDir: displayDir, Logf: logger.Printf}
	lanOptions := options
	var room *roomKeeper
	if deps.roomFile != "" {
		path := deps.roomFile
		if *configDir != "" {
			// 手元で試すエージェントは、この Mac で動いているエージェントの記録に触らない
			path = ""
		}
		room = openRoom(path, model, deps.clock, logger)
		// おやつは、閲覧のトークンで入った端末からだけ受け付ける。この Mac の中の待ち受けは、ジョブも書けてしまうので渡さない
		lanOptions.Treat = room.treat
	}
	options.LocalRenderer = pochi.Renderer()
	// ランナーを入れ直す前の pochi setup に、設定の同期と同じ判定を返す (#248)。別の端末には見せない
	options.Activity = wiredActivity(&wire)
	// ジョブと稼働の集計 (docs/decisions/0052)。これも別の端末には見せない
	options.Stats = stats.handler()
	options.AllowedOrigins = origins
	options.AllowedHosts = hosts

	// 別の端末から見せるための待ち受け。トークンが無ければ、決して開かない。
	// 仲間の名簿はここで作り、この Mac の中の待ち受け (ブラウザが読む) にも渡すので、先に開く (docs/decisions/0065)
	lanAddress, tokenFile, peersFile := *lanListen, *lanTokenFile, *lanPeersFile
	if lanAddress == "" && lanPort != 0 {
		// アドレスを選ばずに待ち受ける (DHCP で変わる)。何が書かれていても、誰に見せるかはトークンで決まる
		lanAddress, tokenFile, peersFile = fmt.Sprintf(":%d", lanPort), lanTokenPath(deps.layout), lanPeersPath(deps.layout)
	}
	var lan *lanView
	if lanAddress != "" {
		lan, err = openLAN(deps, lanAddress, tokenFile, peersFile, selfID, lanOptions, logger)
		switch {
		case err == nil:
			if lan.peers != nil {
				options.Peers = lan.peers
			}
		case *lanListen != "":
			fmt.Fprintf(stderr, "pochi agent: 別の端末からの閲覧を始められません: %v\n", err)
			return exitError
		default:
			// LaunchDaemon として動いている。落ちると launchd が起こし直し続け、ランナーの構成も揃わなくなるので、
			// 公開だけをやめて動き続ける (docs/decisions/0033)
			logger.Printf("別の端末からの閲覧を始められません。この Mac の中にだけ配ります (sudo pochi lan on をやり直してください): %v", err)
		}
	}
	// ここから先で止まるときは、開いた別の端末向けの待ち受けも閉じる
	closeLAN := func() {
		if lan != nil {
			lan.close()
		}
	}
	srv, err := server.New(options)
	if err != nil {
		closeLAN()
		fmt.Fprintf(stderr, "pochi agent: %v\n", err)
		return exitUsage
	}
	if err := jobhook.EnsureInbox(*inbox, inboxGroup(deps.layout, *inbox)); err != nil {
		closeLAN()
		fmt.Fprintf(stderr, "pochi agent: %v\n", err)
		return exitError
	}
	ln, err := net.ListenTCP("tcp", listenAddr)
	if err != nil {
		closeLAN()
		fmt.Fprintf(stderr, "pochi agent: %s で待ち受けられません: %v\n", *listen, err)
		return exitError
	}
	if lan != nil {
		logger.Printf("別の端末からの閲覧を %s で受け付けます (リンクは sudo pochi lan link)", lan.ln.Addr())
	}
	fmt.Fprintf(stdout, "pochi agent: http://%s で待ち受けています\n", ln.Addr())

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}

	failed := false
	run(func() {
		if err := srv.Serve(ctx, ln); err != nil {
			logger.Print(err)
			failed = true
			cancel()
		}
	})
	if lan != nil {
		lan.serve(ctx, run, logger)
	}
	run(func() { model.Run(ctx) })
	if room != nil {
		run(func() { room.run(ctx, options.Peers, roomInterval) })
	}
	if stats != nil {
		run(func() { stats.run(ctx, model, &wire) })
	}
	startWiring := func(w *wiring) {
		w.start(ctx, run)
		if deps.queue {
			run(func() { w.runQueue(ctx, options.Peers) })
		}
	}
	if w := wire.Load(); w != nil {
		startWiring(w)
	}
	if retry {
		run(func() {
			w, m, ok := retryWiring(ctx, deps.clock, func() (*wiring, machine.Machine, error) {
				return loadWiring(deps, model, logger)
			}, wireProblems)
			if !ok {
				return
			}
			// 部品を動かしてから見せる (動く前の部品へ、hook のイベントを渡さない)
			startWiring(w)
			wire.Store(w)
			announce(m)
			if m.LANPort != 0 && m.LANPort != lanPort {
				logger.Printf("別の端末からの閲覧 (ポート %d) は、エージェントを起こし直すと有効になります", m.LANPort)
			}
		})
	}
	if initialized && deps.doctor != nil {
		run(func() { watchDoctor(ctx, deps.doctor, deps.clock, model, logger) })
	}

	// 負荷。取れないビルド (darwin 以外か、cgo 無し) では値なしのまま (snapshot の host は null) 動き続ける
	hostErrors := newRepeated(logger, "負荷を取れません: ", "負荷を取れるようになりました")
	opts := agentHostOptions(logger, hostErrors, deps.workPaths)
	opts = append(opts, host.WithOnSample(observeAdmission(&wire, localConfig, deps.layout.MaintenanceFile, logger)))
	sampler := host.NewSampler(append(opts, deps.samplerOptions...)...)
	run(func() {
		if err := sampler.Run(ctx); errors.Is(err, host.ErrUnsupported) {
			logger.Print("このビルドでは負荷を取れません (darwin 以外か、cgo 無しでビルドした)。host は null のまま配ります")
		}
	})

	// job hook の受け口と負荷を定期的に見て、状態へ写す。sampler は更新を知らせないので、ここで拾う
	run(func() {
		reader := jobhook.NewReader(*inbox)
		hookErrors := newRepeated(logger, "job hook の受け口を読めません: ", "job hook の受け口を読めるようになりました")
		ticker := time.NewTicker(deps.pollInterval)
		defer ticker.Stop()
		for {
			events, err := reader.Poll()
			hookErrors.report(err)
			model.ApplyHookEvents(events)
			stats.hooks(events)
			if w := wire.Load(); w != nil {
				w.observe(events)
				// 部品は値が変わると合図を出す (確かめた時刻だけが進んだときも)。ここでの読み直しは、
				// 合図を出さない値が混じっても写し漏らさないための安全網 (docs/decisions/0026)
				w.refresh()
			}
			latest := sampler.Latest()
			if latest != nil {
				hostErrors.report(nil)
			}
			model.SetHost(latest)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})

	wg.Wait()
	if failed {
		return exitError
	}
	logger.Print("終了しました")
	return exitOK
}

// agentBootTime は、状態モデルに渡す OS の起動時刻を read で読む。read が nil か、読めなければゼロ値 (起動より前に始まった
// ジョブを片付けない。いままでどおり、API の idle が来るまで busy のまま) を返す (#146)。
// 取れないビルド (darwin 以外か、cgo 無し) では記録しない (負荷を取れないことを、sampler の側が 1 行記録する)。
func agentBootTime(read func() (time.Time, error), logger *log.Logger) time.Time {
	if read == nil {
		return time.Time{}
	}
	boot, err := read()
	switch {
	case errors.Is(err, host.ErrUnsupported):
		return time.Time{}
	case err != nil:
		logger.Printf("OS の起動時刻を取れません: %v。起動より前に始まったジョブを、終わったものとして片付けません", err)
		return time.Time{}
	}
	return boot
}

// repeated は、同じ失敗が続く間は最初の 1 回だけ記録する (ログは回していないので、周期ごとに書くと育ち続ける)。
// 失敗のあとに直ったら、そのことを 1 行記録する (ログだけを見る人に、壊れたままに見せない。#100)。
type repeated struct {
	logger    *log.Logger
	prefix    string
	recovered string

	mu   sync.Mutex
	last string
}

// newRepeated は repeated を作る。失敗は prefix に続けて記録し、失敗のあとに直ったら recovered を記録する。
func newRepeated(logger *log.Logger, prefix, recovered string) *repeated {
	return &repeated{logger: logger, prefix: prefix, recovered: recovered}
}

// report は err を記録する。直前と同じ内容なら記録しない。nil を渡すと、失敗が止んだものとして、
// 直前に失敗を記録していれば recovered を記録し、次の失敗をまた記録する。
func (r *repeated) report(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if msg == r.last {
		return
	}
	r.last = msg
	if msg == "" {
		r.logger.Print(r.recovered)
		return
	}
	r.logger.Print(r.prefix + msg)
}

// inboxGroup は、受け口 inbox に付けるグループの gid を返す。既定の受け口で、ランナーのグループがあれば、その gid
// (hook はランナーのユーザーとして書く。docs/decisions/0036)。それ以外 (手元で試すときの受け口など) は -1 で、グループを変えない。
func inboxGroup(l service.Layout, inbox string) int {
	if l.RunnerGroup == "" || filepath.Clean(inbox) != l.HookInboxDir {
		return -1
	}
	g, err := user.LookupGroup(l.RunnerGroup)
	if err != nil {
		return -1
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return -1
	}
	return gid
}

// wiredActivity は server.Options.Activity に渡す。設定の同期がランナーを外すときと同じ判定 (wiring.activity) を返し、
// 配線がまだ無ければ unknown (pochi setup は入れ直さない)。
func wiredActivity(wire *atomic.Pointer[wiring]) func(name string) string {
	return func(name string) string {
		if w := wire.Load(); w != nil {
			return w.activity(name).String()
		}
		return reconcile.ActivityUnknown.String()
	}
}

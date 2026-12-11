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
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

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
	// displayAppOrigin は表示アプリ (app/) の中のページのオリジン。いつも CORS で許可する (docs/decisions/0029)。
	// アプリの中だけのスキームなので、Web サイトからは名乗れない。app/ の RendererBundle.origin と一致させる。
	displayAppOrigin = "pochi://app"
	// defaultPollInterval は、job hook の受け口を読み、負荷の最新の値を状態へ写す間隔。
	// hook の時刻が秒単位なので、これより細かくしても見え方は変わらない。
	defaultPollInterval = time.Second
)

// defaultHookInbox は job hook の受け口 (docs/decisions/0018) の既定の場所。_pochi だけが入れるデータの根の下に置く。
// ランナーに hook を配置する側 (jobhook.Install) にも同じ場所を渡す。
func defaultHookInbox() string {
	return filepath.Join(service.DefaultLayout().DataDir, "hooks", "inbox")
}

// agentDeps は `pochi agent` の、テストで差し替えるところ。
type agentDeps struct {
	// pollInterval は受け口と負荷を見る間隔。
	pollInterval time.Duration
	// samplerOptions は負荷の sampler に渡すオプション。
	samplerOptions []host.Option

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
}

const agentUsage = `pochi agent — 常駐エージェントを起動する

ジョブの状態とマシンの負荷を集め、状態プロトコル (docs/design/state-protocol.md) で配る。
SIGINT か SIGTERM で終わる。ふつうは pochi service install agent で LaunchDaemon として動かす。

使い方:
  pochi agent [フラグ]

フラグ:
  --listen <アドレス>       待ち受けるアドレス (既定 %s)。この Mac の外へ広げると、LAN の誰でも状態を読める
  --hook-inbox <ディレクトリ>  job hook の受け口 (既定 %s)
  --config-dir <ディレクトリ>  手元の設定リポジトリを読み、マシンの名前と display/ に使う (開発用)。
                           渡すと、マシン側の設定があっても GitHub とは同期せず、ランナーの構成にも触れない
  --allow-origin <オリジン>  表示アプリ (%s) のほかに CORS で読ませるオリジン (繰り返し指定できる)。例: http://localhost:5173
  --allow-host <ホスト>     待ち受けるアドレスのほかに受け付ける Host ヘッダー (繰り返し指定できる)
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
		pollInterval: defaultPollInterval, layout: layout, executable: os.Executable,
		doctor: agentDoctor(runtime.GOOS, layout),
	}
	return agentMain(ctx, deps, args, stdout, stderr)
}

// agentMain は、負荷の sampler・job hook の読み取り・状態モデル・HTTP サーバーをつなぎ、ctx が終わるまで動かす。
//
// マシン側の設定 (pochi init が書く machine.json) があれば、設定リポジトリとの同期・API による補完・リコンサイルもつなぐ
// (agent_wiring.go。docs/decisions/0026)。無ければ hook と負荷だけを配る (開発と、表示側の作業に使う)。
// `--config-dir` を渡したときは、マシン側の設定があっても読まず、手元のディレクトリだけを使う。
func agentMain(ctx context.Context, deps agentDeps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pochi agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	listen := fs.String("listen", defaultListen, "")
	inbox := fs.String("hook-inbox", defaultHookInbox(), "")
	configDir := fs.String("config-dir", "", "")
	var origins, hosts stringList
	fs.Var(&origins, "allow-origin", "")
	fs.Var(&hosts, "allow-host", "")
	usage := fmt.Sprintf(agentUsage, defaultListen, defaultHookInbox(), displayAppOrigin)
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
	// LaunchDaemon ではこの出力がそのままログになるので、時刻を付ける
	logger := log.New(stderr, "pochi agent: ", log.LstdFlags|log.Lmsgprefix)

	stateOptions := deps.stateOptions
	if stateOptions.Now == nil {
		stateOptions.Now = deps.clock.Now
	}
	if stateOptions.NewTimer == nil {
		stateOptions.NewTimer = deps.clock.NewTimer
	}
	model := state.New(stateOptions)
	displayDir := func() string { return "" }
	var wire *wiring
	// initialized は、pochi init が済んだマシンか。設定の抜けを調べるのはこのときだけ
	initialized := false
	switch {
	case *configDir != "":
		cfg, err := config.LoadDir(*configDir)
		if err != nil {
			fmt.Fprintf(stderr, "pochi agent: --config-dir の設定を読めません (pochi validate %s で確かめてください): %v\n", *configDir, err)
			return exitError
		}
		model.SetMachine(cfg.ID, cfg.DisplayName)
		// 手元のディレクトリなので、同期するものは無い。リビジョンも確かめた時刻も無いまま ok にする
		model.SetSync(protocol.Sync{Status: protocol.SyncOK})
		dir := filepath.Join(*configDir, config.DisplayDir)
		displayDir = func() string { return dir }
		logger.Printf("--config-dir の設定を使います。GitHub とは同期せず、ランナーの構成にも触れません")
	case deps.layout.MachineFile == "":
		// マシン側の設定の場所が渡されていない (テスト)。hook と負荷だけを配る
	default:
		m, err := machine.Load(deps.layout.MachineFile)
		initialized = !errors.Is(err, machine.ErrNotInitialized)
		switch {
		case errors.Is(err, machine.ErrNotInitialized):
			logger.Printf("マシン側の設定がありません (pochi init が済んでいません)。job hook と負荷だけを配ります")
		case err != nil:
			// 落ちると launchd が起こし直し続けるだけなので、状態に出して hook と負荷を配り続ける
			logger.Printf("マシン側の設定を読めません。job hook と負荷だけを配ります: %v", err)
			model.SetSync(protocol.Sync{Status: protocol.SyncError})
		default:
			if wire, err = newWiring(deps, m, model, logger); err != nil {
				logger.Printf("設定の同期を始められません。job hook と負荷だけを配ります: %v", err)
				model.SetSync(protocol.Sync{Status: protocol.SyncError})
				wire = nil
			} else {
				displayDir = wire.displayDir
				logger.Printf("マシン %s (organization %s) として、設定リポジトリ %s/%s の %s と同期します",
					m.ID, m.Org, m.ConfigRepo.Owner, m.ConfigRepo.Name, m.ConfigRepo.Branch)
			}
		}
	}

	srv, err := server.New(server.Options{
		Source:         model,
		AllowedOrigins: append([]string{displayAppOrigin}, origins...),
		AllowedHosts:   hosts,
		DisplayDir:     displayDir,
		Logf:           logger.Printf,
	})
	if err != nil {
		fmt.Fprintf(stderr, "pochi agent: %v\n", err)
		return exitUsage
	}
	if err := jobhook.EnsureInbox(*inbox); err != nil {
		fmt.Fprintf(stderr, "pochi agent: %v\n", err)
		return exitError
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintf(stderr, "pochi agent: %s で待ち受けられません: %v\n", *listen, err)
		return exitError
	}
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok && !tcp.IP.IsLoopback() {
		logger.Printf("警告: %s はこの Mac の外からも届きます。状態を読むのに認証はありません", ln.Addr())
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
	run(func() { model.Run(ctx) })
	if wire != nil {
		wire.start(ctx, run)
	}
	if initialized && deps.doctor != nil {
		run(func() { watchDoctor(ctx, deps.doctor, deps.clock, model, logger) })
	}

	// 負荷。対応していない OS では値なしのまま (snapshot の host は null) 動き続ける
	hostErrors := &repeated{logger: logger, prefix: "負荷を取れません: "}
	sampler := host.NewSampler(append([]host.Option{host.WithOnError(hostErrors.report)}, deps.samplerOptions...)...)
	run(func() {
		if err := sampler.Run(ctx); errors.Is(err, host.ErrUnsupported) {
			logger.Print("この OS では負荷を取れません。host は null のまま配ります")
		}
	})

	// job hook の受け口と負荷を定期的に見て、状態へ写す。sampler は更新を知らせないので、ここで拾う
	run(func() {
		reader := jobhook.NewReader(*inbox)
		hookErrors := &repeated{logger: logger, prefix: "job hook の受け口を読めません: "}
		ticker := time.NewTicker(deps.pollInterval)
		defer ticker.Stop()
		for {
			events, err := reader.Poll()
			hookErrors.report(err)
			model.ApplyHookEvents(events)
			if wire != nil {
				wire.observe(events)
				// 部品は値が変わると合図を出す (確かめた時刻だけが進んだときも)。ここでの読み直しは、
				// 合図を出さない値が混じっても写し漏らさないための安全網 (docs/decisions/0026)
				wire.refresh()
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

// repeated は、同じ失敗が続く間は最初の 1 回だけ記録する (ログは回していないので、周期ごとに書くと育ち続ける)。
type repeated struct {
	logger *log.Logger
	prefix string

	mu   sync.Mutex
	last string
}

// report は err を記録する。直前と同じ内容なら記録しない。nil を渡すと、失敗が止んだものとして次の失敗をまた記録する。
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
	if msg != "" {
		r.logger.Print(r.prefix + msg)
	}
}

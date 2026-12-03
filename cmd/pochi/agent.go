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
	"sync"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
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
}

const agentUsage = `pochi agent — 常駐エージェントを起動する

ジョブの状態とマシンの負荷を集め、状態プロトコル (docs/design/state-protocol.md) で配る。
SIGINT か SIGTERM で終わる。ふつうは pochi service install agent で LaunchDaemon として動かす。

使い方:
  pochi agent [フラグ]

フラグ:
  --listen <アドレス>       待ち受けるアドレス (既定 %s)。この Mac の外へ広げると、LAN の誰でも状態を読める
  --hook-inbox <ディレクトリ>  job hook の受け口 (既定 %s)
  --config-dir <ディレクトリ>  手元の設定リポジトリを読み、マシンの名前と display/ に使う (開発用。
                           設定リポジトリとの同期をつなぐまでの入口)
  --allow-origin <オリジン>  CORS で読ませるオリジン (繰り返し指定できる。既定は無し)。例: http://localhost:5173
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
	return agentMain(ctx, agentDeps{pollInterval: defaultPollInterval}, args, stdout, stderr)
}

// agentMain は、負荷の sampler・job hook の読み取り・状態モデル・HTTP サーバーをつなぎ、ctx が終わるまで動かす。
//
// 設定リポジトリとの同期 (internal/configsync) と API による補完 (internal/jobinfo) は、まだつないでいない。
// どちらも、どの設定リポジトリを見るか・どのトークンを使うかというマシン側の持ち物 (#8) が決まらないと作れないため。
// つなぐ先は状態モデルの SetSync・SetMachine・SetRunners・ApplyJobInfo・ApplyRunners と、server.Options の DisplayDir
// (docs/decisions/0023 の「影響」)。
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
	usage := fmt.Sprintf(agentUsage, defaultListen, defaultHookInbox())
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

	model := state.New(state.Options{})
	displayDir := ""
	if *configDir != "" {
		cfg, err := config.LoadDir(*configDir)
		if err != nil {
			fmt.Fprintf(stderr, "pochi agent: --config-dir の設定を読めません (pochi validate %s で確かめてください): %v\n", *configDir, err)
			return exitError
		}
		model.SetMachine(cfg.ID, cfg.DisplayName)
		// 手元のディレクトリなので、同期するものは無い。リビジョンも確かめた時刻も無いまま ok にする
		model.SetSync(protocol.Sync{Status: protocol.SyncOK})
		displayDir = filepath.Join(*configDir, config.DisplayDir)
	}

	srv, err := server.New(server.Options{
		Source:         model,
		AllowedOrigins: origins,
		AllowedHosts:   hosts,
		DisplayDir:     func() string { return displayDir },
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

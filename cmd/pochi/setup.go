package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/envsetup"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/runnerenv"
	"github.com/shinyaoguri/pochi/internal/service"
)

// setupVerifyTimeout は、`pochi setup` が最後に動作を確かめるときの既定の期限 (docs/decisions/0039)。
const setupVerifyTimeout = 5 * time.Minute

// setupDeps は `pochi setup` がマシンに触るところ。テストで差し替える。
type setupDeps struct {
	app    *appSetup // 通常の CLI では nil
	goos   string
	goarch string
	// hostSupported は、この pochi が負荷を取れるビルドか (host.Supported)。
	hostSupported bool
	euid          int
	username      func() (string, error)
	// admin は、sudo を付けずに打たれたときの案内に使う、管理者グループへの所属 (sudo_hint.go)。
	admin adminCheck
	// hostname は、マシン ID の既定を作るホスト名を返す (init の同名のものと同じ)。
	hostname func() (string, error)
	// executable は、いま動いている pochi の場所を返す (計画だけを見せるときに、init をこれで起こす)。
	executable func() (string, error)
	layout     service.Layout
	// legacyRunners は、ランナーの置き場がユーザーを分ける前の置き方かを返す (init・install の同名のものと同じ)。
	legacyRunners func() (bool, error)
	loadMachine   func(path string) (machine.Machine, error)
	// saveMachine は、選んだ道具をマシン側の設定に残すときに使う (machine.Save)。
	saveMachine func(path string, m machine.Machine) error
	// lock は、setup が終わるまで持つ排他の鍵を取る (lockFile)。ほかが持っていれば errInitBusy。
	lock func(path string) (release func(), err error)
	// environ は、ランナーの標準環境を揃える段 (setup_env.go)。
	environ func(ctx context.Context, req envRequest, stdout io.Writer) error
	// install は `pochi install` を、setup の段として同じプロセスで行う。
	install func(ctx context.Context, args []string, stdout, stderr io.Writer) int
	// runBinary は argv を root のまま子プロセスとして実行し、出力をそのまま流す。init の段に使う。
	runBinary func(ctx context.Context, argv []string, stdout, stderr io.Writer) error
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAs)。確かめる段に使う。
	runAs func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error
	// diagnose は、動作確認の前にこの Mac の環境を調べる。警告や未確認では止めない。
	diagnose func(context.Context) []doctor.Result
	// runners は、この Mac に置いたランナーの名前を返す (runner.Manager.List)。確かめる段で、ジョブのユーザーとして確かめる。
	runners func() ([]string, error)
	// check は、隠しユーザーの段で動作を確かめるところ (setup_check.go)。
	check setupCheckDeps
	// fetch は、適用する版を決め、違う版なら取得して引き継ぐところ (setup_fetch.go)。
	fetch setupFetchDeps
}

// runSetup は `pochi setup` の入口。
func runSetup(args []string, stdout, stderr io.Writer) int {
	return setupEntry(args, stdout, stderr, false)
}

func setupEntry(args []string, stdout, stderr io.Writer, fromApp bool) int {
	layout := service.DefaultLayout()
	runAs := execAs(layout)
	checker := doctor.New(layout)
	enableJobChecks(checker, os.Geteuid(), runAs)
	deps := setupDeps{
		goos:          runtime.GOOS,
		goarch:        runtime.GOARCH,
		hostSupported: host.Supported,
		euid:          os.Geteuid(),
		admin:         currentAdmin,
		username: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		hostname:   os.Hostname,
		executable: os.Executable,
		layout:     layout,
		legacyRunners: func() (bool, error) {
			return legacyRunnersDir(layout)
		},
		loadMachine: machine.Load,
		saveMachine: machine.Save,
		lock:        lockFile,
		environ: func(ctx context.Context, req envRequest, stdout io.Writer) error {
			return setupEnv(ctx, newSetupEnvDeps(), req, stdout)
		},
		install: func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
			d := newInstallDeps()
			d.fromSetup = true
			return installMain(ctx, d, args, stdout, stderr)
		},
		diagnose:  checker.RunEnvironment,
		runBinary: runInteractive,
		runAs:     runAs,
		runners: func() ([]string, error) {
			list, err := (&runner.Manager{Layout: layout}).List()
			var names []string
			for _, inst := range list {
				names = append(names, inst.Name)
			}
			return names, err
		},
		check: newSetupCheckDeps(layout),
		fetch: newSetupFetchDeps(),
	}
	// init の段は、止められたときにランナーの受付を元に戻す。先に終わって、それを途中で打ち切らない (runInteractive)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if fromApp {
		return runAppSetup(ctx, deps, args, stdout)
	}
	return setupMain(ctx, deps, args, stdout, stderr)
}

const setupUsage = `pochi setup — この Mac を organization のランナーにする・更新する・直す (導入の入口)

使い方:
  sudo ./pochi setup --org <org> [フラグ]     初めての Mac (展開した配布物の pochi で)
  sudo pochi setup [フラグ]                  導入済みの Mac (更新する・直す・確かめる)

次の段を順に行う。どの段も済んでいれば何もしないので、途中で止まっても同じコマンドをやり直せば続きから進む。
  0. 版を確かめる: GitHub Releases の最新の版 (--version があればその版) が、この pochi の版と違えば、その版の配布物と
                 SHA256SUMS を取って照合し、その版の pochi setup に引き継ぐ (以降の段は引き継いだ版が行う)。
                 古い版へは --allow-downgrade が無ければ移らない。ジョブを実行中のランナーがあれば移らない。
                 手元でビルドした pochi は、--version が無ければ取りに行かず、その pochi を置く
  1. 置く:       pochi install と同じ。自分を /usr/local/bin/pochi に置く (同じ内容なら何もしない)
  2. 標準環境:   ジョブが当てにしてよい道具 (Command Line Tools・Homebrew・gh・git-lfs・GNU tar・jq) と、--tools で選んだ道具の
                 うち、ジョブの PATH に無いものだけを入れる。入っているものは版も設定も変えない。
                 Command Line Tools は、sudo した管理者の画面に Apple のインストール画面を出して待つ。Homebrew は公式の
                 署名付き pkg で入れ、ほかは Homebrew の持ち主 (sudo した管理者) として brew install する。
                 揃わなければ、要る操作を表示して止まる (初期設定には進まない)
  3. 初期設定:   置いた pochi で pochi init を行う (GitHub App・設定リポジトリ・隠しユーザー・ランナー・LaunchDaemon)。
                 定義の変わったランナーは、半数ずつ受付を止め、実行中のジョブの完走を待ってから入れ直す (--wait まで)
  4. 確かめる:   電源・作業先・管理外ランナー・バックアップや索引作成・仮想環境の負荷・macOS 更新の設定と、
                 ジョブ用ユーザーの GitHub 接続と権限を診断する (警告や未確認では止めない)。
                 置いたランナーごとに、ジョブのユーザー (_pochirunner) として実際の HOME・PATH で、作業領域とキャッシュに
                 書き込めること・Git で一時リポジトリの差分を取れること・選んだ道具が起動できることを確かめる。
                 そのあと、エージェントの応答・設定の同期・設定どおりのランナーが GitHub に接続したことを、期限まで待って確かめる。
                 必須の動作を確かめられなければ、未確認の項目を表示して失敗で終わる
sudo を付けずに実行するか --dry-run を付けると、行う操作を表示するだけで何も変えない (版を変えるときは、取得もしない)。

フラグ:
  --org <org>             ランナーを登録する organization。初めての Mac では必須。
                          導入済みなら省ける (マシン側の設定から読む。違う organization を渡すと何も変えずに止まる)
  --version <vX.Y.Z>      適用する版 (既定は GitHub Releases の最新)。いまの版を渡すと、GitHub から取らずに直す・確かめる
  --allow-downgrade       いまより古い版へ移ることを認める
  --tools <ID,...>        2 の段で揃える、管理者が選ぶ道具 (xcode・ffmpeg・google-chrome・tex)。マシン側の設定に残り、
                          次からは省ける。--tools= (空) で選んだものを外す (入れたものは消さない)。
                          xcode と tex は pochi が入れない (入るまで止まり、入れ方を表示する)
  --clt-timeout <時間>    Command Line Tools のインストール画面を出してから、入り終わるまで待つ時間 (既定は 30m)
  --verify-timeout <時間>  4 の段でエージェントと接続を待つ時間 (既定は 5m。環境診断は別に最長 15s)
  --dry-run               行う操作を表示するだけで、何も変えない

次のフラグは pochi init にそのまま渡す (意味は pochi init --help)。GitHub に問い合わせずに分かる誤り (書式・organization 名・
マシン ID・App の名前の長さなど) は、どの段より前に init と同じ規則で確かめて止まる:
  --id・--app-name・--config-repo・--config-branch・--template・--app-id・--key・--allow-existing-runners・--timeout・--wait
`

// setupInitFlags は、`pochi setup` が受け取って、そのまま `pochi init` に渡すフラグ。
var setupInitFlags = []string{"id", "app-name", "config-repo", "config-branch", "template", "app-id", "key", "allow-existing-runners", "timeout", "wait"}

func setupMain(ctx context.Context, deps setupDeps, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("pochi setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	org := flags.String("org", "", "")
	verifyTimeout := flags.Duration("verify-timeout", setupVerifyTimeout, "")
	dryRun := flags.Bool("dry-run", false, "")
	pin := flags.String("version", "", "")
	allowDowngrade := flags.Bool("allow-downgrade", false, "")
	toolsFlag := flags.String("tools", "", "")
	cltTimeout := flags.Duration("clt-timeout", envsetup.DefaultCLTTimeout, "")
	// init に渡すものは、ここでは文字列として受け、組み立てた init の引数を init と同じ関数で確かめる (checkInitArgs。確かめ方を 2 か所に持たない)
	for _, name := range setupInitFlags {
		if name == "allow-existing-runners" {
			flags.Bool(name, false, "")
			continue
		}
		flags.String(name, "", "")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, setupUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+setupUsage)
		return exitUsage
	}
	usageError := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "pochi setup: "+format+"\n\n%s", append(a, setupUsage)...)
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi setup: %v\n", err)
		return exitError
	}
	switch {
	case flags.NArg() > 0:
		return usageError("余分な引数 %q", flags.Args())
	case *verifyTimeout <= 0:
		return usageError("--verify-timeout は正の時間にしてください")
	case *cltTimeout <= 0:
		return usageError("--clt-timeout は正の時間にしてください")
	}
	toolsSet := false
	flags.Visit(func(f *flag.Flag) { toolsSet = toolsSet || f.Name == "tools" })
	var tools []runnerenv.ID
	if toolsSet {
		var err error
		if tools, err = envsetup.ParseTools(*toolsFlag); err != nil {
			return usageError("--tools: %v", err)
		}
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi setup: macOS でだけ使えます")
		return exitError
	}
	if err := checkAppleSilicon(deps.goarch); err != nil {
		return fail(err)
	}
	if err := checkHostSampling(deps.hostSupported); err != nil {
		return fail(err)
	}

	layout := deps.layout
	who, err := deps.username()
	if err != nil {
		return fail(err)
	}
	// root が隠しユーザーとして起こした確かめる段 (か、sudo -u _pochi で直接呼ばれたとき)
	if who == layout.User && !*dryRun {
		return setupCheck(ctx, deps.check, deps.loadMachine, layout, *verifyTimeout, stdout, stderr)
	}

	// 何かを変える前に、自動では移れない置き方を見つけて止まる (docs/decisions/0039)
	if legacy, err := deps.legacyRunners(); err != nil {
		return fail(err)
	} else if legacy {
		return fail(legacyLayoutError(layout))
	}
	if !*dryRun {
		if err := refuseDuringMaintenance(layout); err != nil {
			return fail(err)
		}
	}
	saved, err := deps.loadMachine(layout.MachineFile)
	initialized := err == nil
	var known *machine.Machine
	if initialized {
		known = &saved
	}
	switch {
	case err == nil:
		if !toolsSet {
			// 前に選んだ道具を使う。選べなくなった ID (pochi の版を変えたなど) は、黙って外さずに止まる
			if tools, err = envsetup.ParseTools(strings.Join(saved.Tools, ",")); err != nil {
				return fail(fmt.Errorf("マシン側の設定の選んだ道具 (%s): %v。--tools で選び直してください", strings.Join(saved.Tools, ","), err))
			}
		}
		if *org == "" {
			*org = saved.Org
		} else if !strings.EqualFold(*org, saved.Org) {
			deps.app.event("invalid")
			fmt.Fprintf(stderr, `pochi setup: このマシンは organization %s で初期設定されています (指定は %s)。何も変えていません。
直す・更新するなら --org を省いてください。別の organization に移すなら、先に sudo pochi uninstall で取り除いてください
`, saved.Org, *org)
			return exitError
		}
	case errors.Is(err, machine.ErrNotInitialized):
		if *org == "" {
			return usageError("初めての Mac では --org が要ります")
		}
	case errors.Is(err, fs.ErrPermission):
		// 置き場は管理者権限が無いと読めない。sudo を付けずに計画を見るだけなら、--org を渡してもらう
		if *org == "" {
			return fail(fmt.Errorf("マシン側の設定 (%s) を読めません。sudo を付けるか、--org を渡してください", layout.MachineFile))
		}
	default:
		return fail(err)
	}

	initArgs := []string{"init", "--org", *org}
	flags.Visit(func(f *flag.Flag) {
		for _, name := range setupInitFlags {
			if f.Name == name {
				initArgs = append(initArgs, "--"+f.Name+"="+f.Value.String())
			}
		}
	})
	// GitHub に問い合わせずに分かる init の引数の誤りは、取得・置く・標準環境を揃えるより前に止める (#180)
	target, appName, err := checkInitArgs(initArgs[1:], known, deps.hostname)
	if err != nil {
		return usageError("%v", err)
	}

	// 適用する版がいまの版と違えば、その版を取って引き継ぐ (docs/decisions/0039)
	if done, code := setupFetch(ctx, deps.fetch, setupFetchRequest{
		pin: *pin, allowDowngrade: *allowDowngrade, apply: !*dryRun && deps.euid == 0, dryRun: *dryRun,
		initialized: initialized, flags: flags, admin: deps.admin,
	}, stdout, stderr); done {
		return code
	}

	envReq := envRequest{tools: tools, cltTimeout: *cltTimeout, resume: resumeCommand(flags, initialized)}
	if *dryRun || deps.euid != 0 {
		envReq.plan = true
		return setupPlan(ctx, deps, setupPlanRequest{initArgs: initArgs, target: target, appName: appName, env: envReq, dryRun: *dryRun}, stdout, stderr)
	}

	// 同じ Mac の setup を重ねない (Homebrew の導入や brew install を二重に走らせない)。init は自分の鍵を持つので、別の鍵にする
	release, err := deps.lock(layout.SetupLockFile)
	if errors.Is(err, errInitBusy) {
		deps.app.event("busy")
		fmt.Fprintf(stderr, `pochi setup: この Mac で、ほかの pochi setup が動いています (%s の鍵を持っています)。何もせずに止めます。
先の setup が終わってから、同じコマンドをやり直してください (済んだ段は飛ばします)
`, layout.SetupLockFile)
		return exitError
	}
	if err != nil {
		return fail(err)
	}
	defer release()

	if deps.app != nil && !deps.app.compatible() {
		deps.app.event("conflict")
		return exitError
	}
	deps.app.event("install")

	fmt.Fprintf(stdout, "== setup 1/4. pochi を %s に置く\n", layout.BinPath)
	if code := deps.install(ctx, nil, stdout, stderr); code != exitOK {
		fmt.Fprintln(stderr, "\npochi setup: 置く段で止まりました。上の表示に従って直してから、同じコマンドをやり直してください")
		return code
	}

	deps.app.event("environment")
	fmt.Fprintln(stdout, "\n== setup 2/4. ランナーの標準環境を揃える")
	if err := deps.environ(ctx, envReq, stdout); err != nil {
		fmt.Fprint(stderr, envIncompleteMessage(err))
		return exitError
	}

	if deps.app != nil && !deps.app.authenticated(ctx) {
		deps.app.event("login")
		return exitError
	}
	deps.app.event("github")
	fmt.Fprintf(stdout, "\n== setup 3/4. 初期設定 (%s %s)\n", layout.BinPath, strings.Join(initArgs, " "))
	if err := deps.runBinary(ctx, append([]string{layout.BinPath}, initArgs...), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "\npochi setup: 初期設定の段で止まりました (%v)。上の表示に従って直してから、同じコマンドをやり直してください (済んだ段は飛ばします)\n", err)
		return exitError
	}
	// 選んだ道具は、マシン側の設定ができてから残す (初めての Mac では、初期設定の段で作られる)
	if toolsSet {
		if err := saveTools(deps, tools); err != nil {
			fmt.Fprintf(stderr, "\npochi setup: 選んだ道具をマシン側の設定に残せませんでした (%v)。同じコマンドをやり直してください\n", err)
			return exitError
		}
	}

	// 表示専用ユーザーを使っている Mac では、アカウントと LaunchAgent も確かめ直す (docs/decisions/0046)。
	// 使うかどうかは sudo pochi display-user on|off で選ぶので、setup は選ばない
	if saved, err := deps.loadMachine(layout.MachineFile); err == nil && saved.DisplayUser && deps.app == nil {
		fmt.Fprintln(stdout, "\n== 表示専用ユーザーを確かめる (sudo pochi display-user on で使うことにしている)")
		if err := deps.runBinary(ctx, []string{layout.BinPath, "display-user", "on"}, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "\npochi setup: 表示専用ユーザーの段で止まりました (%v)。上の表示に従って直してから、同じコマンドをやり直してください。"+
				"使うのをやめるなら sudo pochi display-user off\n", err)
			return exitError
		}
	}

	deps.app.event("verify")
	fmt.Fprintln(stdout, "\n== setup 4/4. 動作を確かめる\nランナーの環境診断")
	results := deps.diagnose(ctx)
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "pochi setup: 環境診断を中断しました")
		return exitError
	}
	count := printDoctorResults(stdout, results)
	fmt.Fprintln(stdout, "ランナーの動作確認")
	if err := probeRunners(ctx, deps, tools, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, `
pochi setup: ランナーがジョブを受け取れる環境か確かめられませんでした (%v)。
上の × と ? の項目を確認してください。アクセスや起動を拒否された場合は、権限とセキュリティ製品の記録も確認してください。
直してから、同じコマンドをやり直してください (道具が足りなければ、2 の段が揃えます)
`, err)
		return exitError
	}
	fmt.Fprintf(stdout, "エージェントと GitHub への接続の確認 (%s として。最長 %s)\n", layout.User, *verifyTimeout)
	checkArgs := []string{layout.BinPath, "setup", "--verify-timeout", verifyTimeout.String()}
	if err := deps.runAs(ctx, layout.User, checkArgs, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "\npochi setup: 動作を確かめられませんでした (%v)。上の表示に従って直してから、同じコマンドをやり直してください\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "\nセットアップが終わりました。環境診断は警告 %d 件、未確認 %d 件です。\n", count[doctor.Warning], count[doctor.Unknown])
	if count[doctor.Warning]+count[doctor.Unknown] > 0 {
		fmt.Fprintln(stdout, "  環境を調べ直す:  sudo pochi doctor")
	}
	fmt.Fprint(stdout, `  直す・確かめる:    sudo pochi setup
  これからの変更:    設定リポジトリの pochi.yaml を PR で直す
`)
	return exitOK
}

// resumeCommand は、標準環境の段で止まったときに案内する、やり直しのコマンドを返す (#179)。
// 初期設定の前は、organization も選んだもの (--tools・--id など) もまだどこにも残っていないので、受け取ったフラグを
// (--dry-run を除いて) そのまま付ける。導入済みなら、organization と init のフラグはマシン側の設定から読めるので落とし、
// まだ残っていない setup 自身のフラグ (--tools は初期設定の段のあとで残す) だけを付ける。
// 引数を見せるのは、この案内が要るときだけ (ほかの表示には出さない)。
func resumeCommand(flags *flag.FlagSet, initialized bool) string {
	parts := []string{"sudo pochi setup"}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "dry-run" || (initialized && (f.Name == "org" || slices.Contains(setupInitFlags, f.Name))) {
			return
		}
		parts = append(parts, shellQuote("--"+f.Name+"="+f.Value.String()))
	})
	return strings.Join(parts, " ")
}

// shellQuote は、s をシェルにそのまま貼れる形にする (安全な文字だけなら、そのまま)。
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_=.,/:@+") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// checkInitArgs は、init に渡す引数 (init の後ろ) を、init と同じ関数 (parseInitArgs・initTarget) で確かめ、
// 初期設定で使うマシン ID・設定リポジトリ・GitHub App の名前を返す (#180)。外へは問い合わせない。
// organization が GitHub にあるか・App や設定リポジトリを作れるかは、置いたあとの初期設定でしか分からない。
// saved は保存済みのマシン側の設定 (無いか読めなければ nil。init と同じく、マシン ID の既定はホスト名から作る)。
func checkInitArgs(args []string, saved *machine.Machine, hostname func() (string, error)) (machine.Machine, string, error) {
	o, err := parseInitArgs(args, io.Discard)
	var syntax *initSyntaxError
	switch {
	case errors.As(err, &syntax):
		return machine.Machine{}, "", fmt.Errorf("init に渡すフラグの書式: %v", err)
	case err != nil:
		return machine.Machine{}, "", err
	}
	return initTarget(o, saved, hostname)
}

// probeRunners は、置いてあるランナーごとに、ジョブのユーザーとして `pochi runner-user probe` を起こし、
// 実際の HOME・PATH・TMPDIR で書き込み・Git・道具の起動を確かめる (docs/decisions/0044)。
// 新しく作るランナーは AddLocal が登録の前に同じことを確かめるので、ここで見るのは前からあるランナーのため。
// 起こすのは root の setup だけで、sudoers には足さない (エージェントからは呼べない)。
func probeRunners(ctx context.Context, deps setupDeps, tools []runnerenv.ID, stdout, stderr io.Writer) error {
	names, err := deps.runners()
	if err != nil {
		return err
	}
	var failed []string
	for _, name := range names {
		fmt.Fprintf(stdout, "ランナー %s の環境 (%s として):\n", name, deps.layout.RunnerUser)
		argv := []string{deps.layout.BinPath, "runner-user", "probe", name}
		for _, id := range tools {
			argv = append(argv, string(id))
		}
		if err := deps.runAs(ctx, deps.layout.RunnerUser, argv, stdout, stderr); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("通らなかったランナー: %s", strings.Join(failed, ", "))
	}
	return nil
}

// saveTools は、選んだ道具をマシン側の設定に残す。同じなら書かない。
func saveTools(deps setupDeps, tools []runnerenv.ID) error {
	m, err := deps.loadMachine(deps.layout.MachineFile)
	if err != nil {
		return err
	}
	if sameTools(tools, m.Tools) {
		return nil
	}
	m.Tools = nil
	for _, id := range tools {
		m.Tools = append(m.Tools, string(id))
	}
	return deps.saveMachine(deps.layout.MachineFile, m)
}

// setupPlanRequest は、計画の表示が受け取るもの。
type setupPlanRequest struct {
	// initArgs は init に渡す引数。target・appName は、それを checkInitArgs で確かめた結果。
	initArgs []string
	target   machine.Machine
	appName  string
	env      envRequest
	dryRun   bool
}

// setupPlan は、1〜3 の段で行う操作を表示する (何も変えない)。
//
// init の計画は、置き場の pochi (/usr/local/bin/pochi) から実行しているときだけ、init 自身に表示させる。
// init は計画の表示でも、sudoers に書く自分自身が root の所有の置き場にあるかを確かめるので、展開しただけの ./pochi では
// 「置けない」で止まる (実際の実行では、1 の段で置いてから、置いた pochi で init を起こすので起きない)。
func setupPlan(ctx context.Context, deps setupDeps, req setupPlanRequest, stdout, stderr io.Writer) int {
	bin, err := deps.executable()
	if err != nil {
		fmt.Fprintf(stderr, "pochi setup: pochi 自身の場所が分からない: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "== setup 1/4. pochi を %s に置く (計画)\n", deps.layout.BinPath)
	if code := deps.install(ctx, []string{"--dry-run"}, stdout, stderr); code != exitOK {
		return code
	}
	fmt.Fprintln(stdout, "\n== setup 2/4. ランナーの標準環境を揃える (計画)")
	if err := deps.environ(ctx, req.env, stdout); err != nil {
		fmt.Fprintf(stderr, "pochi setup: ランナーの標準環境を調べられません (%v)\n", err)
		return exitError
	}
	fmt.Fprintln(stdout, "\n== setup 3/4. 初期設定 (計画)")
	if resolvePath(bin) != resolvePath(deps.layout.BinPath) {
		// まだ置いていないこと自体は誤りにしない。確かめられたものと、置いたあとでしか確かめられないものを分けて見せる
		fmt.Fprintf(stdout, `置いた %s で %s を行います (GitHub App・設定リポジトリ・%s ユーザー・ランナー・LaunchDaemon。済んでいるものは飛ばします)。
確かめた引数:
  マシン ID:          %s
  設定リポジトリ:     %s
  GitHub App の名前:  %s
置いたあとの初期設定で確かめるもの: organization が GitHub にあるか・App と設定リポジトリを作れるか・同じ名前のランナーが無いか。
初期設定の詳しい計画は、置いたあとの pochi で表示します (置いたあとで、同じ引数に --dry-run を付けて sudo pochi setup を実行する)
`, deps.layout.BinPath, strings.Join(req.initArgs, " "), deps.layout.User, req.target.ID, repoString(req.target.ConfigRepo), req.appName)
	} else if err := deps.runBinary(ctx, append(append([]string{deps.layout.BinPath}, req.initArgs...), "--dry-run"), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "pochi setup: 初期設定の計画を表示できません (%v)\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "\n== setup 4/4. 動作を確かめる\nこの Mac の電源設定・作業先・管理外ランナー・常駐アプリの負荷・macOS 更新の設定と、ジョブ用ユーザーの GitHub 接続と権限を診断します。\n%s として、置いたランナーごとに作業領域・キャッシュへの書き込み・Git・道具の起動を確かめ、\n%s として、エージェントの応答・設定の同期・ランナーが GitHub に接続したことを確かめます\n", deps.layout.RunnerUser, deps.layout.User)
	if req.dryRun {
		return exitOK
	}
	printNeedRoot(stderr, "pochi setup", "上の内容", deps.admin)
	return exitError
}

// runInteractive は argv を root のまま子プロセスとして実行し、入出力をそのままつなぐ。
func runInteractive(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	// 既定の SIGKILL では、init が受付を止めたランナーを元に戻せない (docs/decisions/0314)。終わるよう頼み、片付けを待つ
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = reloadResumeTimeout + time.Minute
	return cmd.Run()
}

// resolvePath は、リンクをたどった path を返す。たどれなければ path のまま。
func resolvePath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

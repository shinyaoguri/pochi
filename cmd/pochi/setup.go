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
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/service"
)

// setupVerifyTimeout は、`pochi setup` が最後に動作を確かめるときの既定の期限 (docs/decisions/0039)。
const setupVerifyTimeout = 5 * time.Minute

// setupDeps は `pochi setup` がマシンに触るところ。テストで差し替える。
type setupDeps struct {
	goos   string
	goarch string
	// hostSupported は、この pochi が負荷を取れるビルドか (host.Supported)。
	hostSupported bool
	euid          int
	username      func() (string, error)
	// executable は、いま動いている pochi の場所を返す (計画だけを見せるときに、init をこれで起こす)。
	executable func() (string, error)
	layout     service.Layout
	// legacyRunners は、ランナーの置き場がユーザーを分ける前の置き方かを返す (init・install の同名のものと同じ)。
	legacyRunners func() (bool, error)
	loadMachine   func(path string) (machine.Machine, error)
	// install は `pochi install` を、setup の段として同じプロセスで行う。
	install func(ctx context.Context, args []string, stdout, stderr io.Writer) int
	// runBinary は argv を root のまま子プロセスとして実行し、出力をそのまま流す。init の段に使う。
	runBinary func(ctx context.Context, argv []string, stdout, stderr io.Writer) error
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAs)。確かめる段に使う。
	runAs func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error
	// check は、隠しユーザーの段で動作を確かめるところ (setup_check.go)。
	check setupCheckDeps
	// fetch は、適用する版を決め、違う版なら取得して引き継ぐところ (setup_fetch.go)。
	fetch setupFetchDeps
}

// runSetup は `pochi setup` の入口。
func runSetup(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := setupDeps{
		goos:          runtime.GOOS,
		goarch:        runtime.GOARCH,
		hostSupported: host.Supported,
		euid:          os.Geteuid(),
		username: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		executable: os.Executable,
		layout:     layout,
		legacyRunners: func() (bool, error) {
			return legacyRunnersDir(layout)
		},
		loadMachine: machine.Load,
		install: func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
			d := newInstallDeps()
			d.fromSetup = true
			return installMain(ctx, d, args, stdout, stderr)
		},
		runBinary: runInteractive,
		runAs:     execAs(layout),
		check:     newSetupCheckDeps(layout),
		fetch:     newSetupFetchDeps(),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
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
  2. 初期設定:   置いた pochi で pochi init を行う (GitHub App・設定リポジトリ・隠しユーザー・ランナー・LaunchDaemon)
  3. 確かめる:   エージェントの応答・設定の同期・設定どおりのランナーが GitHub に接続したことを、期限まで待って確かめる。
                 確かめられなければ、未確認の項目を表示して失敗で終わる
sudo を付けずに実行するか --dry-run を付けると、行う操作を表示するだけで何も変えない (版を変えるときは、取得もしない)。

フラグ:
  --org <org>             ランナーを登録する organization。初めての Mac では必須。
                          導入済みなら省ける (マシン側の設定から読む。違う organization を渡すと何も変えずに止まる)
  --version <vX.Y.Z>      適用する版 (既定は GitHub Releases の最新)。いまの版を渡すと、GitHub から取らずに直す・確かめる
  --allow-downgrade       いまより古い版へ移ることを認める
  --verify-timeout <時間>  3 の段で待つ時間 (既定は 5m)
  --dry-run               行う操作を表示するだけで、何も変えない

次のフラグは pochi init にそのまま渡す (意味は pochi init --help):
  --id・--app-name・--config-repo・--config-branch・--template・--app-id・--key・--allow-existing-runners・--timeout
`

// setupInitFlags は、`pochi setup` が受け取って、そのまま `pochi init` に渡すフラグ。
var setupInitFlags = []string{"id", "app-name", "config-repo", "config-branch", "template", "app-id", "key", "allow-existing-runners", "timeout"}

func setupMain(ctx context.Context, deps setupDeps, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("pochi setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	org := flags.String("org", "", "")
	verifyTimeout := flags.Duration("verify-timeout", setupVerifyTimeout, "")
	dryRun := flags.Bool("dry-run", false, "")
	pin := flags.String("version", "", "")
	allowDowngrade := flags.Bool("allow-downgrade", false, "")
	// init に渡すものは、ここでは文字列として受けるだけで、確かめるのは init に任せる (確かめ方を 2 か所に持たない)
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
	saved, err := deps.loadMachine(layout.MachineFile)
	initialized := err == nil
	switch {
	case err == nil:
		if *org == "" {
			*org = saved.Org
		} else if !strings.EqualFold(*org, saved.Org) {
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

	// 適用する版がいまの版と違えば、その版を取って引き継ぐ (docs/decisions/0039)
	if done, code := setupFetch(ctx, deps.fetch, setupFetchRequest{
		pin: *pin, allowDowngrade: *allowDowngrade, apply: !*dryRun && deps.euid == 0, dryRun: *dryRun,
		initialized: initialized, flags: flags,
	}, stdout, stderr); done {
		return code
	}

	initArgs := []string{"init", "--org", *org}
	flags.Visit(func(f *flag.Flag) {
		for _, name := range setupInitFlags {
			if f.Name == name {
				initArgs = append(initArgs, "--"+f.Name+"="+f.Value.String())
			}
		}
	})

	if *dryRun || deps.euid != 0 {
		return setupPlan(ctx, deps, initArgs, *dryRun, stdout, stderr)
	}

	fmt.Fprintf(stdout, "== setup 1/3. pochi を %s に置く\n", layout.BinPath)
	if code := deps.install(ctx, nil, stdout, stderr); code != exitOK {
		fmt.Fprintln(stderr, "\npochi setup: 置く段で止まりました。上の表示に従って直してから、同じコマンドをやり直してください")
		return code
	}

	fmt.Fprintf(stdout, "\n== setup 2/3. 初期設定 (%s %s)\n", layout.BinPath, strings.Join(initArgs, " "))
	if err := deps.runBinary(ctx, append([]string{layout.BinPath}, initArgs...), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "\npochi setup: 初期設定の段で止まりました (%v)。上の表示に従って直してから、同じコマンドをやり直してください (済んだ段は飛ばします)\n", err)
		return exitError
	}

	fmt.Fprintf(stdout, "\n== setup 3/3. 動作を確かめる (%s として。最長 %s)\n", layout.User, *verifyTimeout)
	checkArgs := []string{layout.BinPath, "setup", "--verify-timeout", verifyTimeout.String()}
	if err := deps.runAs(ctx, layout.User, checkArgs, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "\npochi setup: 動作を確かめられませんでした (%v)。上の表示に従って直してから、同じコマンドをやり直してください\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, `
セットアップが終わりました。
  直す・確かめる:    sudo pochi setup
  これからの変更:    設定リポジトリの pochi.yaml を PR で直す
`)
	return exitOK
}

// setupPlan は、1 と 2 の段で行う操作を表示する (何も変えない)。
//
// init の計画は、置き場の pochi (/usr/local/bin/pochi) から実行しているときだけ、init 自身に表示させる。
// init は計画の表示でも、sudoers に書く自分自身が root の所有の置き場にあるかを確かめるので、展開しただけの ./pochi では
// 「置けない」で止まる (実際の実行では、1 の段で置いてから、置いた pochi で init を起こすので起きない)。
func setupPlan(ctx context.Context, deps setupDeps, initArgs []string, dryRun bool, stdout, stderr io.Writer) int {
	bin, err := deps.executable()
	if err != nil {
		fmt.Fprintf(stderr, "pochi setup: pochi 自身の場所が分からない: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "== setup 1/3. pochi を %s に置く (計画)\n", deps.layout.BinPath)
	if code := deps.install(ctx, []string{"--dry-run"}, stdout, stderr); code != exitOK {
		return code
	}
	fmt.Fprintln(stdout, "\n== setup 2/3. 初期設定 (計画)")
	if resolvePath(bin) != resolvePath(deps.layout.BinPath) {
		fmt.Fprintf(stdout, `置いた %s で %s を行います (GitHub App・設定リポジトリ・%s ユーザー・ランナー・LaunchDaemon。済んでいるものは飛ばします)。
初期設定の詳しい計画は、置いたあとの pochi で表示します (sudo pochi setup --dry-run)
`, deps.layout.BinPath, strings.Join(initArgs, " "), deps.layout.User)
	} else if err := deps.runBinary(ctx, append(append([]string{deps.layout.BinPath}, initArgs...), "--dry-run"), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "pochi setup: 初期設定の計画を表示できません (%v)\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "\n== setup 3/3. 動作を確かめる\n%s として、エージェントの応答・設定の同期・ランナーが GitHub に接続したことを確かめます\n", deps.layout.User)
	if dryRun {
		return exitOK
	}
	fmt.Fprintln(stderr, "\npochi setup: 管理者権限が要るので何も実行していません。上の内容でよければ sudo を付けて実行し直してください")
	return exitError
}

// runInteractive は argv を root のまま子プロセスとして実行し、入出力をそのままつなぐ。
func runInteractive(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	return cmd.Run()
}

// resolvePath は、リンクをたどった path を返す。たどれなければ path のまま。
func resolvePath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

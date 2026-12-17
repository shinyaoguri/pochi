package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// runnerOps は、GitHub の認証が要るランナーの操作。テストで差し替える。
type runnerOps interface {
	Add(ctx context.Context, spec runner.Spec) (runner.Instance, error)
	Remove(ctx context.Context, name string) error
}

// runnerAuth は、ランナーを登録・削除するための GitHub App の認証の材料。
type runnerAuth struct {
	appID   int64
	org     string
	keyPath string
}

// runnerDeps は `pochi runner` がマシンと GitHub に触るところ。テストで差し替える。
type runnerDeps struct {
	goos string
	euid int
	// username は、実行しているユーザーの名前を返す。
	username func() (string, error)
	// service は隠しユーザーと置き場の用意 (setup) と、LaunchDaemon の状態の確認に使う。
	service *service.Manager
	// local はマシンのディレクトリを読むだけの操作 (一覧・印の読み取り) と、認証の要らない片付けに使う。
	local *runner.Manager
	// open は、秘密鍵を読んで GitHub に問い合わせ、登録・削除ができる状態にする。
	open func(ctx context.Context, auth runnerAuth) (runnerOps, error)
}

// runRunner は `pochi runner` の入口。
func runRunner(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := runnerDeps{
		goos: runtime.GOOS,
		euid: os.Geteuid(),
		username: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		service: &service.Manager{Layout: layout, Cmd: service.ExecCommander{}},
		local:   &runner.Manager{Layout: layout},
		open:    openRunnerManager(layout),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runnerMain(ctx, deps, args, stdout, stderr)
}

// openRunnerManager は、実機で登録・削除を行う runner.Manager を作る関数を返す。
// インストール ID は保存していないので、App の JWT で引く (docs/decisions/0020)。
func openRunnerManager(layout service.Layout) func(context.Context, runnerAuth) (runnerOps, error) {
	return func(ctx context.Context, auth runnerAuth) (runnerOps, error) {
		key, err := ghauth.LoadPrivateKey(auth.keyPath)
		if err != nil {
			return nil, err
		}
		cfg := ghauth.AppConfig{AppID: auth.appID, Key: key}
		if cfg.InstallationID, err = ghauth.OrgInstallationID(ctx, cfg, auth.org); err != nil {
			return nil, err
		}
		tokens, err := ghauth.NewAppTokenSource(cfg)
		if err != nil {
			return nil, err
		}
		// ランナーのユーザーを分ける前の置き方 (ランナーが自分の持ち物) なら、切り替えずに自分で行う。
		// その置き方から入れ直すための pochi uninstall が、登録を解除できるように (docs/decisions/0036)
		// 選んだ道具は、新しいランナーを登録する前の確認で起動を確かめる (docs/decisions/0044)
		var tools []string
		if m, err := machine.Load(layout.MachineFile); err == nil {
			tools = m.Tools
		}
		if legacy, err := legacyRunnersDir(layout); err == nil && legacy {
			return &runner.Manager{Layout: layout, Tokens: tokens, Cmd: runner.ExecCommander{}, Probe: runner.LiveProbe, Tools: tools}, nil
		}
		// ランナーのディレクトリを触る操作は、ランナーのユーザーとして sudo で行う (docs/decisions/0036)。
		// sudoers の規則が許すのは pochi install が置いたバイナリなので、そのパスで呼ぶ
		return &runner.Manager{
			Layout: layout, Tokens: tokens,
			AsRunner: &reconcile.SudoRunnerUser{RunnerUser: layout.RunnerUser, Pochi: layout.BinPath},
			Tools:    tools,
		}, nil
	}
}

const runnerUsage = `pochi runner — 公式のランナー (actions/runner) を導入し、organization に登録・削除する

使い方:
  pochi runner setup  [--dry-run] [--key <秘密鍵>]
  pochi runner add    [--dry-run] --id <マシン ID> --app-id <App ID> --org <org>
                      [--group <runner group>] [--labels <a,b,...>] [--key <秘密鍵>]
  pochi runner remove [--dry-run] --app-id <App ID> [--key <秘密鍵>] <ランナー名>...
  pochi runner list

setup は _pochi と _pochirunner のユーザーと置き場 (/var/pochi) を用意する。--key を付けると、pochi app create が保存した
秘密鍵を _pochi だけが読める置き場へ写す。管理者権限が要るので、操作を表示してから実行する (sudo を付ける)。

add・remove・list は _pochi として実行する (sudo -u _pochi pochi runner ...)。管理者権限は使わない。
add・remove のうちランナーのディレクトリを触る部分は、sudoers の規則 (pochi init が置く) で _pochirunner に切り替えて行う
(ジョブは _pochirunner で動き、_pochi の秘密鍵を読めない)。
add は最新の actions/runner を取得して SHA-256 を確かめ、/var/pochi/runners/<マシン ID>-<連番>/ に展開して登録する。
同じマシンに何度でも足せる (連番は空いている最小の番号)。起動は pochi service install runner/<名前> で行う。
remove は GitHub の登録を解除してディレクトリを消す。先に pochi service uninstall runner/<名前> で止めておく。
pochi が作ったランナー (印のあるディレクトリ) だけを扱い、手で登録したランナーには触れない。

--key を省くと ` + ghauth.DefaultPrivateKeyPath + ` を読む (setup では省くと鍵を写さない)。
`

func runnerMain(ctx context.Context, deps runnerDeps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, runnerUsage)
		return exitUsage
	}
	verb, rest := args[0], args[1:]
	if verb == "-h" || verb == "--help" || verb == "help" {
		fmt.Fprint(stdout, runnerUsage)
		return exitOK
	}

	var o runnerOptions
	flags := flag.NewFlagSet("pochi runner "+verb, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	switch verb {
	case "setup":
		flags.BoolVar(&o.dryRun, "dry-run", false, "")
		flags.StringVar(&o.key, "key", "", "")
	case "add":
		flags.BoolVar(&o.dryRun, "dry-run", false, "")
		flags.StringVar(&o.id, "id", "", "")
		flags.Int64Var(&o.appID, "app-id", 0, "")
		flags.StringVar(&o.org, "org", "", "")
		flags.StringVar(&o.group, "group", "", "")
		flags.StringVar(&o.labels, "labels", "", "")
		flags.StringVar(&o.key, "key", ghauth.DefaultPrivateKeyPath, "")
	case "remove":
		flags.BoolVar(&o.dryRun, "dry-run", false, "")
		flags.Int64Var(&o.appID, "app-id", 0, "")
		flags.StringVar(&o.key, "key", ghauth.DefaultPrivateKeyPath, "")
	case "list":
	default:
		fmt.Fprintf(stderr, "pochi runner: 未知の操作 %q\n\n%s", verb, runnerUsage)
		return exitUsage
	}
	if err := flags.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, runnerUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+runnerUsage)
		return exitUsage
	}
	o.names = flags.Args()

	c := &runnerCmd{deps: deps, verb: verb, stdout: stdout, stderr: stderr}
	// 使い方の誤りは OS を問わず先に返す。そのあとで、macOS でなければ何もせずに断る
	var spec runner.Spec
	switch verb {
	case "add":
		if len(o.names) > 0 || o.id == "" || o.org == "" || o.appID <= 0 {
			return c.usageError("--id・--org・--app-id は必須です")
		}
		spec = runner.Spec{MachineID: o.id, Scope: config.Scope("org:" + o.org), Group: o.group, Labels: splitLabels(o.labels)}
		if err := spec.Validate(); err != nil {
			return c.usageError("%v", err)
		}
	case "remove":
		if len(o.names) == 0 || o.appID <= 0 {
			return c.usageError("--app-id と、ランナー名を 1 つ以上指定する")
		}
		for _, name := range o.names {
			if _, err := service.RunnerLabel(name); err != nil {
				return c.usageError("%v", err)
			}
		}
	default:
		if len(o.names) > 0 {
			return c.usageError("余分な引数 %q", o.names)
		}
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi runner: macOS でだけ使えます")
		return exitError
	}

	switch verb {
	case "setup":
		return c.setup(ctx, o)
	case "add":
		return c.add(ctx, o, spec)
	case "remove":
		return c.remove(ctx, o)
	default:
		return c.list()
	}
}

type runnerOptions struct {
	dryRun              bool
	id, org, group, key string
	labels              string
	appID               int64
	names               []string
}

// runnerCmd は `pochi runner <操作>` 1 回分の実行。
type runnerCmd struct {
	deps           runnerDeps
	verb           string
	stdout, stderr io.Writer
}

func (c *runnerCmd) usageError(format string, a ...any) int {
	fmt.Fprintf(c.stderr, "pochi runner %s: %s\n\n%s", c.verb, fmt.Sprintf(format, a...), runnerUsage)
	return exitUsage
}

func (c *runnerCmd) fail(err error) int {
	fmt.Fprintf(c.stderr, "pochi runner %s: %v\n", c.verb, err)
	return exitError
}

// splitLabels は `a,b,c` をラベルの列にする。空なら nil。
func splitLabels(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// setup は、隠しユーザーと置き場を用意し、--key があれば秘密鍵を置き場へ写す。
// 管理者権限が要るので、`pochi service` と同じく操作を表示してから実行する (docs/decisions/0017)。
func (c *runnerCmd) setup(ctx context.Context, o runnerOptions) int {
	m := c.deps.service
	steps, err := m.PlanSetup(ctx)
	if err != nil {
		return c.fail(err)
	}
	if o.key != "" {
		step, err := keyInstallStep(m.Layout, o.key)
		if err != nil {
			return c.fail(err)
		}
		steps = append(steps, step)
	}
	printPlan(c.stdout, steps)
	if o.key != "" {
		fmt.Fprintf(c.stdout, "\n写したあと、元の秘密鍵 (%s) は消してください。秘密鍵を置くのは _pochi の置き場だけにします\n", o.key)
	}
	if o.dryRun {
		return exitOK
	}
	if c.deps.euid != 0 {
		fmt.Fprintln(c.stderr, "\npochi runner setup: 管理者権限が要るので何も実行していません。上の操作でよければ sudo を付けて実行し直してください")
		return exitError
	}
	fmt.Fprintln(c.stdout, "\n実行します")
	if err := m.Apply(ctx, steps, c.stdout); err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.stdout, "完了しました")
	return exitOK
}

// keyInstallStep は、src の秘密鍵を置き場へ、隠しユーザーの所有・600 で写す操作を返す。
// 既に鍵があれば上書きしない (別の App の鍵で黙って置き換えない)。
func keyInstallStep(l service.Layout, src string) (service.Step, error) {
	src, err := filepath.Abs(src)
	if err != nil {
		return service.Step{}, err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return service.Step{}, fmt.Errorf("秘密鍵を読めない: %w", err)
	}
	if !info.Mode().IsRegular() {
		return service.Step{}, fmt.Errorf("秘密鍵 %s が通常のファイルでない", src)
	}
	dst := filepath.Join(l.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
	// 置き場は隠しユーザーしか入れないので、管理者権限が無いと確かめられない。そのときは実行の段で分かる
	if _, err := os.Lstat(dst); err == nil {
		return service.Step{}, fmt.Errorf("%s はすでにあります。上書きしません (入れ替えるなら、先に消す)", dst)
	}
	return service.Step{
		Kind: service.StepRun,
		Desc: "秘密鍵を " + l.User + " だけが読める置き場へ写す",
		Argv: []string{"/usr/bin/install", "-o", l.User, "-g", l.Group, "-m", "600", src, dst},
	}, nil
}

// asRunnerUser は、ランナーを動かすユーザーとして実行されているかを確かめる。違えば案内を出して false を返す。
//
// 登録と削除は `_pochi` として行う。秘密鍵は `_pochi` だけが読め、config.sh は root での実行を拒み、
// エージェントも同じ権限で同じ操作をする (docs/decisions/0020)。ランナーのディレクトリを触る部分だけは、
// sudoers の規則で `_pochirunner` に切り替える (docs/decisions/0036)。
func (c *runnerCmd) asRunnerUser() bool {
	want := c.deps.local.Layout.User
	name, err := c.deps.username()
	if err == nil && name == want {
		return true
	}
	fmt.Fprintf(c.stderr, "\npochi runner %s: %s として実行する必要があるので、何も実行していません。"+
		"同じコマンドを sudo -u %s を付けて実行し直してください (例: sudo -u %s pochi runner %s ...)\n",
		c.verb, want, want, want, c.verb)
	return false
}

func (c *runnerCmd) add(ctx context.Context, o runnerOptions, spec runner.Spec) int {
	layout := c.deps.local.Layout
	// 連番は置き場を読まないと決まらない (置き場は隠しユーザーしか読めない) ので、表示では N と書く
	name := spec.MachineID + "-N"
	if spec.Group == "" {
		spec.Group = config.DefaultRunnerGroup
	}
	cmd, err := c.deps.local.RegisterCommand(runner.Instance{
		Name: name, Scope: spec.Scope, Group: spec.Group, Labels: spec.Labels, Dir: layout.RunnerDir(name),
	}, "<登録トークン>")
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, `次の操作を行います (%s として実行する。N は空いている最小の連番):
  1. %s の登録トークンを取得する (GitHub App %d の秘密鍵 %s を使う)
  2. actions/runner の最新版を取得し、SHA-256 を確かめる
  3. %s/ に展開する
  4. 登録する:
       %s
`, layout.User, spec.Scope, o.appID, o.key, layout.RunnerDir(name), service.Quote(cmd.Argv))
	if o.dryRun {
		return exitOK
	}
	if !c.asRunnerUser() {
		return exitError
	}

	ops, err := c.deps.open(ctx, runnerAuth{appID: o.appID, org: o.org, keyPath: o.key})
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.stdout, "\n実行します (配布物の取得に時間がかかることがあります)")
	inst, err := ops.Add(ctx, spec)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, `ランナー %s を %s に登録しました (actions/runner %s)。
  ディレクトリ: %s

まだ起動していません。次のコマンドで LaunchDaemon として起動します:
  sudo pochi service install runner/%s
`, inst.Name, inst.Scope, inst.RunnerVersion, inst.Dir, inst.Name)
	return exitOK
}

func (c *runnerCmd) remove(ctx context.Context, o runnerOptions) int {
	layout := c.deps.local.Layout
	fmt.Fprintf(c.stdout, "次の操作を行います (%s として実行する):\n", layout.User)
	for _, name := range o.names {
		dir := layout.RunnerDir(name)
		fmt.Fprintf(c.stdout, `  %s:
    1. 登録解除のトークンを取得する (GitHub App %d の秘密鍵 %s を使う)
    2. 登録を解除する: %s
    3. %s/ を消す
`, name, o.appID, o.key, service.Quote([]string{filepath.Join(dir, "config.sh"), "remove", "--token", "<登録解除のトークン>"}), dir)
	}
	if o.dryRun {
		return exitOK
	}
	if !c.asRunnerUser() {
		return exitError
	}

	fmt.Fprintln(c.stdout, "\n実行します")
	for _, name := range o.names {
		if err := c.removeOne(ctx, o, name); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "ランナー %s の登録を解除し、ディレクトリを消しました\n", name)
	}
	return exitOK
}

func (c *runnerCmd) removeOne(ctx context.Context, o runnerOptions, name string) error {
	inst, err := c.deps.local.Get(name)
	if errors.Is(err, runner.ErrNotManaged) {
		return fmt.Errorf("%s は pochi が作ったランナーではないので、触れません (%s に印 %s が無い)",
			name, c.deps.local.Layout.RunnerDir(name), runner.MarkerName)
	}
	if err != nil {
		return err
	}
	// 動いたまま消すと、launchd が無くなったディレクトリの run.sh を起こし続ける
	label, err := service.RunnerLabel(name)
	if err != nil {
		return err
	}
	st, err := c.deps.service.Status(ctx, label)
	if err != nil {
		return err
	}
	if st.State != service.StateNotInstalled {
		return fmt.Errorf("%s は LaunchDaemon として登録されたままです (%s)。先に sudo pochi service uninstall runner/%s を実行してください",
			name, st.State, name)
	}
	if !inst.Registered {
		// 登録の途中で止まった作りかけ。解除するものが無いので、GitHub には問い合わせない
		return c.deps.local.Remove(ctx, name)
	}
	org, ok := inst.Scope.Org()
	if !ok {
		return fmt.Errorf("%s の印の scope %q を読めない", name, inst.Scope)
	}
	ops, err := c.deps.open(ctx, runnerAuth{appID: o.appID, org: org, keyPath: o.key})
	if err != nil {
		return err
	}
	return ops.Remove(ctx, name)
}

func (c *runnerCmd) list() int {
	list, err := c.deps.local.List()
	if errors.Is(err, fs.ErrPermission) {
		layout := c.deps.local.Layout
		fmt.Fprintf(c.stderr, "pochi runner list: %v\n置き場は %s だけが読めます。sudo -u %s を付けて実行してください\n", err, layout.User, layout.User)
		return exitError
	}
	if err != nil {
		return c.fail(err)
	}
	if len(list) == 0 {
		fmt.Fprintln(c.stdout, "pochi が作ったランナーはありません")
		return exitOK
	}
	for _, inst := range list {
		state := "registered"
		if !inst.Registered {
			// 登録の途中で止まった作りかけ。pochi runner remove で片付ける
			state = "incomplete"
		}
		labels := strings.Join(inst.Labels, ",")
		if labels == "" {
			labels = "-"
		}
		fmt.Fprintf(c.stdout, "%s\t%s\t%s\t%s\t%s\t%s\n", inst.Name, inst.Scope, inst.Group, labels, inst.RunnerVersion, state)
	}
	return exitOK
}

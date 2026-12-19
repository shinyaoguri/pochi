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
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configsync"
	"github.com/shinyaoguri/pochi/internal/ghapp"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// defaultConfigTemplate は、設定リポジトリの template の既定 (中身の正本は templates/config/。docs/decisions/0019)。
const defaultConfigTemplate = "shinyaoguri/pochi-config-template"

// configPollInterval は、設定リポジトリが用意されるのを待つ間に確かめ直す間隔。
const configPollInterval = 10 * time.Second

// initGitHub は、`pochi init` の隠しユーザーの段が GitHub とランナーに触るところ。テストで差し替える。
type initGitHub interface {
	// InstallationID は、App を organization に入れたときの ID (GitHub に確かめた値)。
	InstallationID() int64
	// RunnerNames は、organization に登録されているランナーの名前をすべて返す。
	RunnerNames(ctx context.Context) ([]string, error)
	// SyncConfig は、設定リポジトリを 1 回取りに行き、検査を通った設定を返す。
	// 失敗は *configsync.Failure (読めない・検査を通らない・一時的) で返す。
	SyncConfig(ctx context.Context) (*config.Config, error)
	// RunnerGroups は、refs の runner group を organization から引き当て、利用範囲を返す (docs/decisions/0050)。
	RunnerGroups(ctx context.Context, refs []runner.GroupRef) ([]runner.GroupUse, error)
	// AddRunner はランナーを 1 インスタンス導入して登録する。
	AddRunner(ctx context.Context, spec runner.Spec) (runner.Instance, error)
	// Close は、使った一時的なものを片付ける。
	Close()
}

// initDeps は `pochi init` がマシンと GitHub に触るところ。テストで差し替える。
type initDeps struct {
	goos   string
	goarch string
	// hostSupported は、この pochi が負荷を取れるビルドか (host.Supported)。
	hostSupported bool
	euid          int
	username      func() (string, error)
	hostname      func() (string, error)
	executable    func() (string, error)
	service       *service.Manager
	// local はランナーの置き場を読むだけに使う。
	local *runner.Manager
	// createApp は manifest フローで App を作る (ブラウザを使う)。
	createApp   func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error)
	openBrowser func(url string) error
	// runAs は、argv を user として実行し、出力をそのまま流す。root から隠しユーザーの段を起こすのに使う。
	runAs func(ctx context.Context, user string, argv []string, stdout, stderr io.Writer) error
	// github は、マシン側の設定と秘密鍵から、GitHub に触る口を開く (隠しユーザーとして呼ぶ)。
	github func(ctx context.Context, m machine.Machine) (initGitHub, error)
	// rootOwned は、path が root の所有で、ほかに名前 (ハードリンク) を持たない通常のファイルかを返す。
	rootOwned func(path string) bool
	// legacyRunners は、ランナーの置き場が、ランナーのユーザーを分ける前の置き方 (エージェントのユーザーの持ち物) かを返す。
	legacyRunners func() (bool, error)
	// after は d だけ待つためのチャネルを返す。
	after func(d time.Duration) <-chan time.Time
	// adminToken は、sudo した管理者の GitHub の認証 (gh auth token) を返す。使えなければ errNoAdminAuth を包んだ誤り。
	// nil なら使わない。root として呼び、トークンは 2 の段の中だけで使う (docs/decisions/0038)
	adminToken func(ctx context.Context) (string, error)
	// adminRepos は、管理者のトークンで設定リポジトリに触る口を作る。
	adminRepos func(token string) adminRepos
	// runnerActivity は、names のランナーがジョブを実行中かのエージェントの判定 ("busy"・"idle"・"unknown") を返す。
	// 応答に無い名前は map に入らない。問い合わせられなければ誤り。
	// 6 の段で、読み込み済みのランナーを入れ直す (動いているジョブが止まる) 前にだけ呼ぶ (#152・#248)
	runnerActivity func(ctx context.Context, names []string) (map[string]string, error)
	now            func() time.Time
}

// runInit は `pochi init` の入口。
func runInit(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := initDeps{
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
		hostname:    os.Hostname,
		executable:  os.Executable,
		service:     &service.Manager{Layout: layout, Cmd: service.ExecCommander{}},
		local:       &runner.Manager{Layout: layout},
		createApp:   appCreate,
		openBrowser: appOpenBrowser,
		runAs:       execAs(layout),
		rootOwned:   rootOwnedFile,
		legacyRunners: func() (bool, error) {
			return legacyRunnersDir(layout)
		},
		github:         openInitGitHub(layout, "", os.Executable),
		after:          time.After,
		adminToken:     newAdminTokenSource().token,
		adminRepos:     openAdminRepos(""),
		runnerActivity: agentRunnerActivity,
		now:            time.Now,
	}
	// 完走を長く待つ間に、端末が閉じることもある (SIGHUP)。受付を止めたランナーを戻してから終わる
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return initMain(ctx, deps, args, stdout, stderr)
}

const initUsage = `pochi init — この Mac を organization のセルフホストランナーにする (最初の 1 回の設定)

使い方:
  sudo pochi init --org <org> [--id <マシン ID>] [フラグ]

この Mac 専用の GitHub App と設定リポジトリを用意し、隠しユーザー (エージェントの _pochi・ジョブの _pochirunner)・
ランナー・LaunchDaemon までを続けて設定する。
どの段も「済んでいるか」を確かめてから進むので、途中で止まっても同じコマンドをやり直せば続きから進む。
sudo を付けずに実行するか --dry-run を付けると、行う操作を表示するだけで何も変えない。
同じ Mac で init が動いている間に重ねて実行すると、後の方は何もせずに止まる (先の init が終わってからやり直す)。
ふだんの導入は、pochi を置くことから動作の確認までを続けて行う sudo ./pochi setup を使う (pochi setup --help)。

GitHub App の作成とインストールは、この Mac のブラウザで行う (GitHub の画面を 2 回進める)。
設定リポジトリは、sudo した管理者の gh の認証 (gh auth token) で、App を作る前に organization に作り、
App ID が決まったら pochi.yaml を書いて、App のインストール先に入れる。認証は init の間だけ使い、どこにも保存しない。
gh が無い・ログインしていない・作れないときは、作り方と、作れる人に頼む内容を表示して、用意されるのを待つ (--timeout まで)。
管理者権限の要らない段 (GitHub への問い合わせ・ランナーの導入と登録) は、_pochi に切り替えて行う。
ランナーのディレクトリを触る部分は、さらに sudoers の規則で _pochirunner に切り替える。そのため pochi は、
root の所有で管理者以外が書き換えられない場所 (sudo ./pochi install で置く /usr/local/bin/pochi) から実行する。

フラグ:
  --org <org>             ランナーを登録する organization (必須)
  --id <マシン ID>         このマシンの ID (既定はホスト名から作る)。英小文字・数字・ハイフンで 24 文字まで。
                          organization の中で重ならないようにする (ランナー名 <ID>-<連番> と App の名前に使う)
  --app-name <名前>        GitHub App の名前 (既定は pochi-<org>-<マシン ID>。34 文字まで。マシン ID を含めること)
  --config-repo <名前>     設定リポジトリの名前 (既定は pochi-config-<マシン ID>。organization の下に置く)
  --config-branch <名前>   設定リポジトリの見るブランチ (既定は main)
  --template <owner/repo>  設定リポジトリを作るときの template (既定は ` + defaultConfigTemplate + `)。空にすると template を使わない
  --app-id <App ID>       既にある App を使う (pochi app create で作った・秘密鍵を発行し直した、など)。ブラウザでの作成を飛ばす
  --key <秘密鍵>           --app-id の App の秘密鍵 (PEM)。_pochi だけが読める置き場へ写す。置き場に既にあれば要らない
  --allow-existing-runners
                          organization に <マシン ID>-<連番> のランナーが登録済みでも進む
                          (このマシンの以前の登録の残りだと分かっているときだけ。同じ名前の登録は置き換わる)
  --timeout <時間>         ブラウザでの操作と、設定リポジトリが用意されるのを待つ時間 (既定は 15m)
  --wait <時間>            設定の変わったランナーを入れ直す前に、実行中のジョブの完走を待つ上限 (既定は 6h)。
                          新しいジョブの受付を半数ずつ止めて待ち、ジョブは止めない。0 なら待たず、空いているランナーだけを入れ直す
  --dry-run               行う操作を表示するだけで、何も変えない
`

type initOptions struct {
	org, id, appName     string
	configRepo, branch   string
	template             string
	appID                int64
	key                  string
	allowExistingRunners bool
	timeout              time.Duration
	// wait は、ランナーを入れ直す前に、実行中のジョブの完走を待つ上限。0 なら待たず、空いているランナーだけを入れ直す。
	wait   time.Duration
	dryRun bool
}

// initCmd は `pochi init` 1 回分の実行。
type initCmd struct {
	deps           initDeps
	o              initOptions
	args           []string
	stdout, stderr io.Writer
	layout         service.Layout

	// want は、フラグから決まるマシン側の設定 (App の ID と slug はまだ入っていない)。
	want    machine.Machine
	appName string
	// saved は、マシンに保存済みの設定。found が false なら、まだ無いか、読む権限が無い (unreadable)。
	saved             machine.Machine
	found, unreadable bool
}

var templateRE = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9._-]{1,100})$`)

// initSyntaxError は、フラグの書式の誤り (flag が誤りの文を、parseInitArgs の out に書いてある)。
type initSyntaxError struct{ err error }

func (e *initSyntaxError) Error() string { return e.err.Error() }

// parseInitArgs は、init の引数を解析し、外への問い合わせもマシンの状態も要らない誤りを返す。
// `pochi setup` も、何かを変える前に、init に渡す引数を同じ関数に通す (#180)。
// --help なら flag.ErrHelp、フラグの書式の誤りなら *initSyntaxError (flag の文は out に書く)、
// 値の誤りなら、そのまま利用者に見せる文の誤りを返す。
func parseInitArgs(args []string, out io.Writer) (initOptions, error) {
	var o initOptions
	flags := flag.NewFlagSet("pochi init", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() {}
	flags.StringVar(&o.org, "org", "", "")
	flags.StringVar(&o.id, "id", "", "")
	flags.StringVar(&o.appName, "app-name", "", "")
	flags.StringVar(&o.configRepo, "config-repo", "", "")
	flags.StringVar(&o.branch, "config-branch", "", "")
	flags.StringVar(&o.template, "template", defaultConfigTemplate, "")
	flags.Int64Var(&o.appID, "app-id", 0, "")
	flags.StringVar(&o.key, "key", "", "")
	flags.BoolVar(&o.allowExistingRunners, "allow-existing-runners", false, "")
	flags.DurationVar(&o.timeout, "timeout", 15*time.Minute, "")
	flags.DurationVar(&o.wait, "wait", defaultMaintenanceTimeout, "")
	flags.BoolVar(&o.dryRun, "dry-run", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return o, err
		}
		return o, &initSyntaxError{err}
	}
	switch {
	case flags.NArg() > 0:
		return o, fmt.Errorf("余分な引数 %q", flags.Args())
	case o.org == "":
		return o, errors.New("--org は必須です")
	case o.timeout <= 0:
		return o, errors.New("--timeout は正の時間にしてください")
	case o.wait != 0 && o.wait < minDrainTimeout:
		return o, fmt.Errorf("--wait は 0 か、%s 以上にしてください (空いたことを続けて確かめるため)", minDrainTimeout)
	case o.appID < 0:
		return o, errors.New("--app-id は正の整数にしてください")
	case o.template != "" && !templateRE.MatchString(o.template):
		return o, fmt.Errorf("--template %q は <owner>/<repo> の形にしてください", o.template)
	}
	return o, nil
}

// initTarget は、フラグと保存済みのマシン側の設定 (無ければ nil) から、このマシンの ID・organization・設定リポジトリと
// GitHub App の名前を決め、その書式を確かめる。外へは問い合わせない。`pochi setup` も、何かを変える前に使う (#180)。
// 保存済みの設定との食い違いは見ない (init の resolve が見る)。
func initTarget(o initOptions, saved *machine.Machine, hostname func() (string, error)) (want machine.Machine, appName string, err error) {
	id := o.id
	if id == "" && saved != nil {
		id = saved.ID
	}
	if id == "" {
		host, err := hostname()
		if err != nil {
			return want, "", fmt.Errorf("ホスト名を取れません (--id でマシン ID を指定してください): %v", err)
		}
		var made bool
		if id, made = machine.IDFromHostname(host); !made {
			return want, "", fmt.Errorf("ホスト名 %q からマシン ID を作れません。--id で指定してください", host)
		}
	}
	if err := machine.CheckID(id); err != nil {
		return want, "", fmt.Errorf("--id: %v", err)
	}
	want = machine.Machine{ID: id, Org: o.org, AppID: o.appID, ConfigRepo: machine.DefaultConfigRepo(o.org, id)}
	if saved != nil {
		// フラグを省いたら、保存済みの値を使う
		want.ConfigRepo = saved.ConfigRepo
	}
	if o.configRepo != "" {
		want.ConfigRepo.Name = o.configRepo
	}
	if o.branch != "" {
		want.ConfigRepo.Branch = o.branch
	}
	// organization の名前と、App の名前 (34 文字まで) を、GitHub へ行く前に確かめる。設定リポジトリの持ち主も
	// organization なので、こちらを先に見る (どの引数を直せばよいかを、組織名の誤りとして伝える)
	if appName, err = ghapp.AppName(o.org, id, o.appName); err != nil {
		return want, "", fmt.Errorf("%w (--org は GitHub の organization 名、--app-name はマシン ID を含む 34 文字までの名前にしてください)", err)
	}
	if err := configsync.CheckTarget(want.ConfigRepo.Owner, want.ConfigRepo.Name, want.ConfigRepo.Branch); err != nil {
		return want, "", fmt.Errorf("%w (--config-repo と --config-branch を確かめてください)", err)
	}
	return want, appName, nil
}

func initMain(ctx context.Context, deps initDeps, args []string, stdout, stderr io.Writer) int {
	o, err := parseInitArgs(args, stderr)
	c := &initCmd{deps: deps, o: o, args: args, stdout: stdout, stderr: stderr, layout: deps.service.Layout}
	var syntax *initSyntaxError
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, initUsage)
		return exitOK
	case errors.As(err, &syntax):
		fmt.Fprint(stderr, "\n"+initUsage)
		return exitUsage
	case err != nil:
		return c.usageError("%v", err)
	}
	// 使い方の誤りは OS を問わず先に返す。そのあとで、macOS でなければ何もせずに断る
	if deps.goos != "darwin" {
		// マシン ID の既定はホスト名から作るので、OS を問わず確かめられるものだけ先に見る
		if o.id != "" {
			if err := machine.CheckID(o.id); err != nil {
				return c.usageError("--id: %v", err)
			}
		}
		fmt.Fprintln(stderr, "pochi init: macOS でだけ使えます")
		return exitError
	}
	if err := checkAppleSilicon(deps.goarch); err != nil {
		fmt.Fprintf(stderr, "pochi init: %v\n", err)
		return exitError
	}
	if err := checkHostSampling(deps.hostSupported); err != nil {
		fmt.Fprintf(stderr, "pochi init: %v\n", err)
		return exitError
	}

	if code, ok := c.resolve(); !ok {
		return code
	}
	who, err := deps.username()
	if err != nil {
		return c.fail(err)
	}
	// 同じ Mac の init を重ねない (#122)。変える側の実行 (root と、隠しユーザーの段) だけが鍵を取る。
	// 計画を見せるだけの実行は、鍵を取らない
	stage := who == c.layout.User && !o.dryRun
	if stage || (deps.euid == 0 && !o.dryRun) {
		release, code, ok := c.lock(stage)
		if !ok {
			return code
		}
		defer release()
		// 鍵を取る前に読んだマシン側の設定は、先に動いていた init が書いたかもしれないので、読み直す
		if code, ok := c.resolve(); !ok {
			return code
		}
		// 鍵を取ってから見る。休止を始める側も同じ鍵を持つので、このあとで休止が始まることは無い
		if err := refuseDuringMaintenance(c.layout); err != nil {
			return c.fail(err)
		}
	}
	// root が隠しユーザーとして起こした段 (か、sudo -u _pochi で直接呼ばれたとき)。計画は親が見せてある
	if stage {
		return c.runnerUserStage(ctx)
	}

	if err := c.printPlan(ctx); err != nil {
		return c.fail(err)
	}
	if o.dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		fmt.Fprintln(stderr, "\npochi init: 管理者権限が要るので何も実行していません。上の内容でよければ sudo を付けて実行し直してください")
		return exitError
	}
	return c.rootStages(ctx)
}

// lock は、init が終わるまで持つ排他の鍵を取る。root は service.Layout.InitLockFile、隠しユーザーの段は InitStageLockFile。
// 分けるのは、root が鍵を持ったまま、同じコマンドを隠しユーザーとして起こすため (段を直接呼んだ実行とは、段の鍵で重ならない)。
// 待たずに止める: 先に動いている init は、ブラウザでの操作や設定リポジトリを長く待つことがあり、後から来た方が黙って待つと、
// 何を待っているのかが分からない。鍵は flock なので、先に動いていた方が異常終了しても残らず、同じコマンドで続けられる。
func (c *initCmd) lock(stage bool) (release func(), code int, ok bool) {
	path := c.layout.InitLockFile
	if stage {
		path = c.layout.InitStageLockFile
	}
	release, err := lockFile(path)
	if errors.Is(err, errInitBusy) {
		fmt.Fprintf(c.stderr, `pochi init: この Mac で、ほかの pochi init が動いています (%s の鍵を持っています)。
重ねて進めると、GitHub App やランナーを二重に作るので、何もせずに止めます。
先の init が終わってから、同じコマンドをやり直してください (済んだ段は飛ばします)。
先の init が止まっているように見えるなら、そのターミナルで Ctrl-C を押して止めてからやり直してください。
`, path)
		return nil, exitError, false
	}
	if err != nil {
		return nil, c.fail(err), false
	}
	return release, exitOK, true
}

func (c *initCmd) usageError(format string, a ...any) int {
	fmt.Fprintf(c.stderr, "pochi init: %s\n\n%s", fmt.Sprintf(format, a...), initUsage)
	return exitUsage
}

func (c *initCmd) fail(err error) int {
	fmt.Fprintf(c.stderr, "pochi init: %v\n", err)
	return exitError
}

// keyPath は、秘密鍵の置き場 (隠しユーザーだけが読める)。
func (c *initCmd) keyPath() string {
	return filepath.Join(c.layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
}

// resolve は、フラグと保存済みのマシン側の設定から、このマシンの ID・organization・設定リポジトリを決める。
// 保存済みの設定があれば、それが正本で、フラグが食い違えば止まる (別のマシン ID で黙って作り直さない)。
func (c *initCmd) resolve() (code int, ok bool) {
	// 鍵を取ったあとに読み直すので、前に読んだ結果を持ち越さない
	c.saved, c.found, c.unreadable = machine.Machine{}, false, false
	saved, err := machine.Load(c.layout.MachineFile)
	switch {
	case err == nil:
		c.saved, c.found = saved, true
	case errors.Is(err, machine.ErrNotInitialized):
	case errors.Is(err, fs.ErrPermission):
		// 置き場は隠しユーザーしか入れない。管理者権限が無いと、済んでいるかどうかを確かめられない
		c.unreadable = true
	default:
		return c.fail(fmt.Errorf("%w\n直せないときは、%s を消してから --app-id <App ID> を付けてやり直してください", err, c.layout.MachineFile)), false
	}

	var known *machine.Machine
	if c.found {
		known = &c.saved
	}
	want, appName, err := initTarget(c.o, known, c.deps.hostname)
	if err != nil {
		return c.usageError("%v", err), false
	}
	c.want, c.appName = want, appName

	if c.found {
		var diffs []string
		if !strings.EqualFold(c.saved.Org, c.want.Org) {
			diffs = append(diffs, fmt.Sprintf("organization が %s (指定は %s)", c.saved.Org, c.want.Org))
		}
		if c.saved.ID != c.want.ID {
			diffs = append(diffs, fmt.Sprintf("マシン ID が %s (指定は %s)", c.saved.ID, c.want.ID))
		}
		if c.o.appID > 0 && c.saved.AppID != c.o.appID {
			diffs = append(diffs, fmt.Sprintf("App ID が %d (指定は %d)", c.saved.AppID, c.o.appID))
		}
		if c.saved.ConfigRepo != c.want.ConfigRepo {
			diffs = append(diffs, fmt.Sprintf("設定リポジトリが %s (指定は %s)", repoString(c.saved.ConfigRepo), repoString(c.want.ConfigRepo)))
		}
		if len(diffs) > 0 {
			fmt.Fprintf(c.stderr, `pochi init: このマシンは、すでに別の内容で初期設定されています (%s):
  %s
続きから進めるなら、保存済みの内容に合わせて実行し直してください (--id などを省けば、保存済みの値を使います)。
作り直すなら、先に GitHub App を削除し、%s と %s を消してください。
`, c.layout.MachineFile, strings.Join(diffs, "\n  "), c.layout.MachineFile, c.keyPath())
			return exitError, false
		}
		c.want = c.saved
	}
	return exitOK, true
}

func repoString(r machine.Repo) string {
	return fmt.Sprintf("%s/%s (%s)", r.Owner, r.Name, r.Branch)
}

// printPlan は、行う段を実行の前に見せる。マシンの状態は読むだけで、変えない。
func (c *initCmd) printPlan(ctx context.Context) error {
	l, m := c.layout, c.want
	app := fmt.Sprintf("GitHub App %q をこの Mac のブラウザで作り、%s にインストールする", c.appName, m.Org)
	switch {
	case c.found:
		app = fmt.Sprintf("GitHub App (App ID %d) は作成済み", c.saved.AppID)
	case c.o.appID > 0:
		app = fmt.Sprintf("既にある GitHub App (App ID %d) を使う", c.o.appID)
	}
	note := ""
	if c.unreadable {
		note = fmt.Sprintf("\n(%s は %s だけが読めるので、どこまで済んでいるかは sudo を付けないと分かりません)\n", l.DataDir, l.User)
	}
	fmt.Fprintf(c.stdout, `この Mac を %s のセルフホストランナーにします (マシン ID: %s)。
%s
次の段を順に行います。済んでいる段は飛ばします:
  1. [root]    %s・%s ユーザーと置き場 (%s) を用意し、%s を置く
  2. [root]    設定リポジトリ %s を、管理者の gh の認証で用意する (無ければ作る)
               %s
               秘密鍵は %s、マシン側の設定は %s に置く。App ID が決まったら、設定リポジトリに pochi.yaml を書く
  3. [%s]  マシン ID が、%s に登録済みのランナー名 (%s-<連番>) と重ならないことを確かめる
  4. [%s]  App から設定リポジトリ %s の pochi.yaml を読めることを確かめる。読めなければ用意の仕方を表示して待つ
  5. [%s]  pochi.yaml の runners どおりに、足りないランナーを導入して登録する (ディレクトリは %s の持ち物)
  6. [root]    エージェントとランナーを LaunchDaemon として登録する

`, m.Org, m.ID, note, l.User, l.RunnerUser, l.DataDir, l.SudoersFile, repoString(m.ConfigRepo), app, c.keyPath(), l.MachineFile,
		l.User, m.Org, m.ID, l.User, repoString(m.ConfigRepo), l.User, l.RunnerUser)

	steps, err := c.planSetup(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.stdout, "1 の段:")
	printPlan(c.stdout, steps)
	services, err := c.planServices(ctx, c.stderr)
	switch {
	case errors.Is(err, fs.ErrPermission):
		// ランナーの置き場を読めない。登録するものは、実行の段で表示する
	case err != nil:
		return err
	case len(services.steps()) > 0:
		fmt.Fprintln(c.stdout, "\n6 の段 (いま分かっている分。ランナーは 5 の段のあとで決まる):")
		printPlan(c.stdout, services.steps())
		if names := services.reloads(); len(names) > 0 {
			if c.o.wait > 0 {
				fmt.Fprintf(c.stdout, "入れ直すランナー (%s) は、半数ずつ新しいジョブの受付を止め、実行中のジョブの完走を待ってから入れ直します (最長 %s。ジョブは止めません)\n",
					strings.Join(names, ", "), c.o.wait)
			} else {
				fmt.Fprintf(c.stdout, "入れ直すランナー (%s) は、直前にエージェントの状態を読み、ジョブを実行中か、実行中かが分からなければ置き直しません\n",
					strings.Join(names, ", "))
			}
		}
	}
	return nil
}

// rootStages は、root として行う段を進め、途中で隠しユーザーの段を起こす。
func (c *initCmd) rootStages(ctx context.Context) int {
	m := c.deps.service
	apply := func(title string, steps []service.Step) error {
		if len(steps) == 0 {
			return nil
		}
		fmt.Fprintf(c.stdout, "\n== %s\n", title)
		return m.Apply(ctx, steps, c.stdout)
	}

	if err := c.restoreReload(ctx); err != nil {
		return c.fail(err)
	}

	// 1. 隠しユーザーと置き場と sudoers。install -d は既にあるディレクトリにも所有者と権限を当て直すので、毎回行う。
	// ランナーごとの作業領域は、ランナーの LaunchDaemon を置くときに、無いものだけジョブのユーザーとして作る (service.Layout.JobAreaSteps)。
	// sudoers は 5 の段 (ランナーのユーザーへの切り替え) で使うので、ここで置く
	steps, err := c.planSetup(ctx)
	if err != nil {
		return c.fail(err)
	}
	if err := apply("1. "+c.layout.User+"・"+c.layout.RunnerUser+" ユーザーと置き場、sudo の許可を用意する", steps); err != nil {
		return c.fail(err)
	}

	// 2. 設定リポジトリと GitHub App と、マシン側の設定。設定リポジトリは、App のインストール画面で選べるよう、App より先に用意する
	fmt.Fprintf(c.stdout, "\n== 2. 設定リポジトリと GitHub App、マシン側の設定\n")
	admin, code, ok := c.prepareConfigRepo(ctx)
	if !ok {
		return code
	}
	if code, ok := c.ensureApp(ctx); !ok {
		return code
	}
	admin.finish(ctx)
	// root が保存した鍵を、隠しユーザーの所有にする (鍵は所有者しか読めない。docs/decisions/0015)。
	// 鍵の置き場は隠しユーザーが書けるので、root の所有の、ほかに名前 (ハードリンク) を持たない通常のファイルで
	// あるときだけ行う。隠しユーザーが置いたものの所有者を、root として変えることはしない
	if c.deps.rootOwned(c.keyPath()) {
		secure, err := service.SecureSteps(c.layout, c.keyPath())
		if err != nil {
			return c.fail(err)
		}
		if err := m.Apply(ctx, secure, c.stdout); err != nil {
			return c.fail(err)
		}
	}

	// 3〜5. 隠しユーザーとして、同じコマンドを起こす (pochi は sudo を呼ばず、root から直接ユーザーを切り替える)
	bin, err := c.deps.executable()
	if err != nil {
		return c.fail(fmt.Errorf("pochi 自身の場所が分からない: %w", err))
	}
	fmt.Fprintf(c.stdout, "\n== 3〜5. %s として、GitHub への問い合わせとランナーの導入を行う\n", c.layout.User)
	if err := c.deps.runAs(ctx, c.layout.User, append([]string{bin, "init"}, c.args...), c.stdout, c.stderr); err != nil {
		fmt.Fprintf(c.stderr, `
pochi init: %s として行う段が終わりませんでした (%v)。
上の表示に従って直してから、同じコマンドをやり直してください (済んだ段は飛ばします)。
%s を実行できないと表示されたときは、pochi のバイナリ (%s) を %s が実行できる場所 (例: /usr/local/bin) に置いてください。
`, c.layout.User, err, bin, bin, c.layout.User)
		return exitError
	}

	// 6. LaunchDaemon と sudoers
	services, err := c.planServices(ctx, c.stderr)
	if err != nil {
		return c.fail(err)
	}
	// 読み込み済みのランナーを入れ直すと、実行中のジョブが止まる。新しい版の配布物を取っている間に始まったジョブもあるので、
	// 受付を止めて完走を待つ (docs/decisions/0314)。止められなければ、入れ直す直前に、設定の同期と同じ判定で確かめる (#152・#248)
	names := services.reloads()
	var rolling []string
	var holds runnerHolds
	if c.canDrain(ctx, names) {
		rolling = c.idleFirst(ctx, names)
		dropHeld(&services, runnerHolds{busy: rolling})
	} else if ctx.Err() != nil {
		return c.fail(ctx.Err())
	} else {
		holds = c.holdBusyRunners(ctx, &services)
	}
	if err := apply("6. エージェントとランナーを LaunchDaemon として登録する", services.steps()); err != nil {
		return c.fail(err)
	}
	if !holds.empty() {
		holds.report(c.stderr)
		return exitError
	}
	if len(rolling) > 0 {
		if code := c.rollRunners(ctx, rolling); code != exitOK {
			return code
		}
	}
	if len(names) > 0 {
		// エージェントの起動時の検査は、入れ直す前の定義を見ている。「古い定義のまま」の警告を 1 日残さない
		restartAgent(ctx, m, c.stdout, c.stderr)
	}

	fmt.Fprintf(c.stdout, `
初期設定が終わりました。
  状態の確認:        pochi service status
  ランナーの一覧:    https://github.com/organizations/%s/settings/actions/runners
  これからの変更:    設定リポジトリ %s の pochi.yaml を PR で直す
`, c.want.Org, repoString(c.want.ConfigRepo))
	return exitOK
}

// ensureApp は、GitHub App・秘密鍵・マシン側の設定がそろった状態にする。そろっていれば何もしない。
func (c *initCmd) ensureApp(ctx context.Context) (code int, ok bool) {
	keyPath := c.keyPath()
	haveKey := false
	if info, err := os.Lstat(keyPath); err == nil {
		if !info.Mode().IsRegular() {
			return c.fail(fmt.Errorf("秘密鍵 %s が通常のファイルでない", keyPath)), false
		}
		haveKey = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return c.fail(err), false
	}
	// installKey は --key の鍵を置き場へ写す (所有者と権限は、このあとの段がそろえる)
	installKey := func() error {
		step, err := keyInstallStep(c.layout, c.o.key)
		if err != nil {
			return err
		}
		if err := c.deps.service.Apply(ctx, []service.Step{step}, c.stdout); err != nil {
			return err
		}
		fmt.Fprintf(c.stdout, "写したあとの元の秘密鍵 (%s) は消してください。秘密鍵を置くのは %s の置き場だけにします\n", c.o.key, c.layout.User)
		return nil
	}

	switch {
	case c.found && haveKey:
		fmt.Fprintf(c.stdout, "済み (App ID %d)\n", c.saved.AppID)
		if c.o.key != "" {
			fmt.Fprintf(c.stdout, "秘密鍵は %s に既にあるので、--key の鍵は写しません\n", keyPath)
		}
		return exitOK, true

	case c.found:
		// 設定はあるのに鍵が無い (鍵を保存できなかった・消した)
		if c.o.key == "" {
			fmt.Fprintf(c.stderr, `pochi init: GitHub App (App ID %d) の秘密鍵が %s にありません。
App の設定画面で秘密鍵を発行し直し ("Generate a private key")、--key <取得した PEM> を付けてやり直してください。
設定画面: %s
`, c.saved.AppID, keyPath, appSettingsURL(c.saved))
			return exitError, false
		}
		if err := installKey(); err != nil {
			return c.fail(err), false
		}
		return exitOK, true

	case c.o.appID > 0:
		// 既にある App を引き継ぐ
		if !haveKey {
			if c.o.key == "" {
				return c.usageError("--app-id の App の秘密鍵が %s にありません。--key で指定してください", keyPath), false
			}
			if err := installKey(); err != nil {
				return c.fail(err), false
			}
		}
		if err := machine.Save(c.layout.MachineFile, c.want); err != nil {
			return c.fail(err), false
		}
		c.saved, c.found = c.want, true
		fmt.Fprintf(c.stdout, "マシン側の設定を %s に書きました (App ID %d)\n", c.layout.MachineFile, c.want.AppID)
		return exitOK, true

	case haveKey:
		fmt.Fprintf(c.stderr, `pochi init: 秘密鍵 %s はあるのに、マシン側の設定 %s がありません (どの App の鍵かが分かりません)。
その鍵の App の ID が分かるなら --app-id <App ID> を付けてやり直してください (ID は App の設定画面にあります)。
分からなければ、App と鍵を消してからやり直してください。
`, keyPath, c.layout.MachineFile)
		return exitError, false
	}
	return c.createApp(ctx)
}

// createApp は、ブラウザの manifest フローで App を作る。秘密鍵とマシン側の設定は、App ができた直後に保存する
// (App ID はこのときにしか分からない。保存の前に止まると、鍵がどの App のものかを失う)。
func (c *initCmd) createApp(ctx context.Context) (code int, ok bool) {
	keyPath := c.keyPath()
	c.printAppBriefing()
	ctx, cancel := context.WithTimeout(ctx, c.o.timeout)
	defer cancel()
	res, err := c.deps.createApp(ctx, ghapp.Options{
		Org:       c.want.Org,
		MachineID: c.want.ID,
		Name:      c.o.appName,
		SaveKey: func(ctx context.Context, app ghapp.App, pem []byte) error {
			// 二度と取れない鍵を先に置く。そのあとで、App ID をマシン側の設定に残す
			if err := keySaver(keyPath)(ctx, app, pem); err != nil {
				return err
			}
			c.want.AppID, c.want.AppSlug = app.ID, app.Slug
			return machine.Save(c.layout.MachineFile, c.want)
		},
		OpenBrowser: c.deps.openBrowser,
		Out:         c.stdout,
		UserAgent:   "pochi/" + version,
	})
	app := res.App
	switch {
	case err == nil:
		c.saved, c.found = c.want, true
		fmt.Fprintf(c.stdout, "GitHub App %q (App ID %d) を作成し、%s にインストールしました\n", app.Name, app.ID, c.want.Org)
		return exitOK, true

	case errors.Is(err, ghapp.ErrInvalidInput):
		return c.usageError("%v", err), false

	case errors.Is(err, ghapp.ErrNotCreated):
		c.printAppNotCreated(err)
		return exitError, false

	case errors.Is(err, ghapp.ErrKeyNotSaved):
		if _, serr := os.Lstat(keyPath); serr == nil {
			// 鍵は置けたが、マシン側の設定を書けなかった
			fmt.Fprintf(c.stderr, `pochi init: %v

GitHub App %q (App ID: %d) は作成済みで、秘密鍵も %s に保存しましたが、マシン側の設定を書けませんでした。
原因を直してから、--app-id %d を付けてやり直してください (ブラウザでの作成は飛ばします)。
App のインストールがまだなら、先に次の URL から %s にインストールしてください:
  %s
`, err, app.Name, app.ID, keyPath, app.ID, c.want.Org, app.InstallURL)
			return exitError, false
		}
		fmt.Fprintf(c.stderr, `pochi init: %v

GitHub App %q (App ID: %d) は作成済みですが、秘密鍵を保存できませんでした。次のどちらかを行ってください:
  - App の設定画面で秘密鍵を発行し直し ("Generate a private key")、--app-id %d --key <取得した PEM> を付けてやり直す
  - App を削除して、同じコマンドをやり直す
設定画面: %s
`, err, app.Name, app.ID, app.ID, app.SettingsURL)
		return exitError, false

	case errors.Is(err, ghapp.ErrNotInstalled):
		// App と鍵とマシン側の設定は保存済み。インストールが済めば、やり直しで続きから進む
		fmt.Fprintf(c.stderr, `pochi init: %v

GitHub App %q (App ID: %d) は作成済みですが、インストールを確認できませんでした。
次の URL から %s にインストールしてから (owner の承認待ちなら、承認されてから)、同じコマンドをやり直してください:
  %s
`, err, app.Name, app.ID, c.want.Org, app.InstallURL)
		return exitError, false
	}
	return c.fail(err), false
}

// appSettingsURL は App の設定画面 (秘密鍵の再発行・削除) の URL。slug が分からなければ、organization の App の一覧。
func appSettingsURL(m machine.Machine) string {
	base := "https://github.com/organizations/" + m.Org + "/settings/apps"
	if m.AppSlug == "" {
		return base
	}
	return base + "/" + m.AppSlug
}

// appInstallURL は App を organization に入れる画面の URL。
func appInstallURL(m machine.Machine) string {
	if m.AppSlug == "" {
		return appSettingsURL(m) + " (App を選び、Install App から)"
	}
	return "https://github.com/apps/" + m.AppSlug + "/installations/new"
}

// planSetup は 1 の段の操作 (隠しユーザーと置き場・sudoers) を返す。読むだけで、マシンの状態は変えない。
//
// ランナーのユーザーを分ける前 (docs/decisions/0036) の置き方のマシンでは、何も返さずに止める。ランナーのディレクトリの
// 中まで持ち主が違うので、置き場の当て直しでは直らない。sudoers を置けない (pochi のバイナリが書き換えられる場所にある) ときも止める。
// ランナーの導入 (5 の段) が、sudoers の規則でランナーのユーザーに切り替えるため。
func (c *initCmd) planSetup(ctx context.Context) ([]service.Step, error) {
	m := c.deps.service
	legacy, err := c.deps.legacyRunners()
	if err != nil {
		return nil, err
	}
	if legacy {
		return nil, legacyLayoutError(m.Layout)
	}
	steps, err := m.PlanSetup(ctx)
	if err != nil {
		return nil, err
	}
	bin, err := c.deps.executable()
	if err != nil {
		return nil, fmt.Errorf("pochi 自身の場所が分からない: %w", err)
	}
	sudoers, err := m.PlanSudoers(ctx, bin)
	if err != nil {
		return nil, sudoersError(m.Layout, bin, err)
	}
	return append(steps, sudoers...), nil
}

// servicePlan は 6 の段の操作。ランナーごとに置き直すかを決められるよう、エージェントの分とランナーごとの分に分けて持つ。
type servicePlan struct {
	agent   []service.Step
	runners []runnerServicePlan
}

// runnerServicePlan は、ランナー 1 つを LaunchDaemon にする操作。
type runnerServicePlan struct {
	name  string
	steps []service.Step
	// reload は、読み込み済みのランナーを launchd から外して入れ直すか (ランナーが起こし直され、実行中のジョブが止まる)。
	reload bool
}

// steps は、行う操作を順に返す (エージェントが先)。
func (p servicePlan) steps() []service.Step {
	steps := slices.Clone(p.agent)
	for _, r := range p.runners {
		steps = append(steps, r.steps...)
	}
	return steps
}

// reloads は、入れ直す (実行中のジョブが止まる) ランナーの名前を返す。
func (p servicePlan) reloads() []string {
	var names []string
	for _, r := range p.runners {
		if r.reload {
			names = append(names, r.name)
		}
	}
	return names
}

const (
	// activityRetryInterval・activityRetries は、エージェントが「分からない」と答えたランナーを問い合わせ直す間隔と回数 (最長 30 秒)。
	// 起こし直した直後のエージェントは、GitHub のランナーの一覧を最初に確かめ終えるまで分からないと答えるため (#248)。
	activityRetryInterval = 2 * time.Second
	activityRetries       = 15
)

// runnerHolds は、6 の段で入れ直さなかったランナーと、その理由。
type runnerHolds struct {
	// busy は、エージェントがジョブを実行中と判定したランナー。
	busy []string
	// unknown は、エージェントが実行中かを確かめられていないランナー (判定が unknown か、応答に無い)。
	unknown []string
	// cause は、エージェントに問い合わせられなかった理由。nil でなければ、入れ直すランナーをすべて unknown に入れてある。
	cause error
}

func (h runnerHolds) empty() bool { return len(h.busy) == 0 && len(h.unknown) == 0 }

// report は、入れ直さなかったランナーを、理由ごとに次にすることと一緒に出す。
func (h runnerHolds) report(w io.Writer) {
	fmt.Fprintln(w)
	if len(h.busy) > 0 {
		fmt.Fprintf(w, "pochi init: 次のランナーは、ジョブを実行中なので、LaunchDaemon を入れ直していません (%s)。\n", strings.Join(h.busy, ", "))
	}
	if len(h.unknown) > 0 {
		reason := "エージェントが GitHub のランナーの一覧をまだ確かめられておらず、ジョブを実行中かが分からないので"
		if h.cause != nil {
			reason = fmt.Sprintf("エージェントに問い合わせられず (%v)、ジョブを実行中かを確かめられないので", h.cause)
		}
		fmt.Fprintf(w, "pochi init: 次のランナーは、%s、LaunchDaemon を入れ直していません (%s)。\n", reason, strings.Join(h.unknown, ", "))
	}
	fmt.Fprint(w, `入れ直すとランナーが起こし直され、実行中のジョブが止まるためです。ほかの段は済んでいます。
ジョブが終わってから、sudo pochi setup をやり直してください (済んだ段は飛ばします)。
`)
	switch {
	case errors.Is(h.cause, errActivityUnsupported):
		fmt.Fprintln(w, "エージェントがこの pochi より古いときは、エージェントを入れ直したあとのやり直しで確かめられます")
	case h.cause != nil:
		fmt.Fprintln(w, "エージェントが動いているかは pochi service status で確かめられます")
	case len(h.unknown) > 0:
		fmt.Fprintln(w, "GitHub に届いているか・App の権限は pochi doctor で確かめられます")
	}
}

// holdBusyRunners は、入れ直すランナーのうち、エージェントが「ジョブを実行していない」(idle) と判定しなかったものを plan から外し、
// 外したランナーと理由を返す (#152・#248)。入れ直すランナーが無ければ、エージェントに問い合わせない
// (エージェント単体の修復を、エージェントの応答で止めない)。
//
// 判定は、設定の同期がランナーを外すときと同じもの (cmd/pochi/agent_wiring.go の activity) を、エージェントに問い合わせて使う。
// 表示 (/v1/state) の busy だけでは、終了の hook の直後に GitHub が busy と返したランナー (次のジョブを受け取った) を見落とすため。
//
// 分からないものを止めないのは、リコンサイルの規則 (docs/decisions/0024) にそろえるため。分からないだけのときは最長 30 秒問い合わせ直すが、
// busy が idle になるのは待たず、やり直しは利用者に任せる。エージェントとほかのランナーの操作は外さない。
func (c *initCmd) holdBusyRunners(ctx context.Context, plan *servicePlan) runnerHolds {
	names := plan.reloads()
	if len(names) == 0 {
		return runnerHolds{}
	}
	return dropHeld(plan, pollRunnerActivity(ctx, c.deps.runnerActivity, c.deps.after, names, c.stdout))
}

// pollRunnerActivity は、names のランナーがジョブを実行中かをエージェントに問い合わせ、idle と判定されなかったものを理由ごとに返す。
// 分からない (unknown) だけのときは activityRetryInterval ごとに最長 activityRetries 回問い合わせ直し、待つことを progress に 1 度出す
// (起こし直した直後のエージェントのため。#248)。busy が idle になるのは待たない。init の 6 の段と uninstall (#294) が使う。
func pollRunnerActivity(ctx context.Context, ask func(context.Context, []string) (map[string]string, error),
	after func(time.Duration) <-chan time.Time, names []string, progress io.Writer) runnerHolds {
	for attempt := 0; ; attempt++ {
		holds := askActivity(ctx, ask, names)
		if holds.cause != nil || len(holds.busy) > 0 || len(holds.unknown) == 0 || attempt == activityRetries {
			return holds
		}
		if attempt == 0 {
			fmt.Fprintf(progress, "エージェントが、ランナーがジョブを実行中かを確かめるのを待っています (最長 %d 秒)\n", int((activityRetryInterval * activityRetries).Seconds()))
		}
		select {
		case <-ctx.Done():
			return runnerHolds{unknown: slices.Clone(names), cause: ctx.Err()}
		case <-after(activityRetryInterval):
		}
	}
}

// askActivity は、names の判定をエージェントに 1 回問い合わせ、idle でないものを理由ごとに分ける。
func askActivity(ctx context.Context, ask func(context.Context, []string) (map[string]string, error), names []string) runnerHolds {
	got, err := ask(ctx, names)
	if err != nil {
		return runnerHolds{unknown: slices.Clone(names), cause: err}
	}
	var holds runnerHolds
	for _, name := range names {
		switch got[name] {
		case "idle":
		case "busy":
			holds.busy = append(holds.busy, name)
		default:
			// unknown・応答に無い・知らない値は、確かめられなかったものとして扱う
			holds.unknown = append(holds.unknown, name)
		}
	}
	return holds
}

// dropHeld は、holds に入れたランナーの操作を plan から外す。
func dropHeld(plan *servicePlan, holds runnerHolds) runnerHolds {
	var kept []runnerServicePlan
	for _, r := range plan.runners {
		if r.reload && (slices.Contains(holds.busy, r.name) || slices.Contains(holds.unknown, r.name)) {
			continue
		}
		kept = append(kept, r)
	}
	plan.runners = kept
	return holds
}

// planServices は、エージェントと、登録の済んだ pochi のランナーを LaunchDaemon にする操作を返す。
// 変わりが無ければ操作は空。警告は warn へ出す。
func (c *initCmd) planServices(ctx context.Context, warn io.Writer) (servicePlan, error) {
	var plan servicePlan
	m := c.deps.service
	bin, err := c.deps.executable()
	if err != nil {
		return plan, fmt.Errorf("pochi 自身の場所が分からない: %w", err)
	}
	if !filepath.IsAbs(bin) {
		return plan, fmt.Errorf("pochi 自身の場所 %q が絶対パスでない", bin)
	}
	// sudoers は 1 の段で置いてある。エージェントを先に起こす
	if plan.agent, err = m.PlanInstall(ctx, m.Layout.AgentJob(bin)); err != nil {
		return plan, err
	}
	// 更新ジョブもエージェントと一緒に置く (docs/decisions/0045)
	update, err := planUpdateJob(ctx, m, bin, insideUpdateJob(), warn)
	if err != nil {
		return plan, err
	}
	plan.agent = append(plan.agent, update...)

	list, err := c.deps.local.List()
	if err != nil {
		return plan, err
	}
	for _, inst := range list {
		if !inst.Registered {
			fmt.Fprintf(warn, "警告: %s は登録の途中で止まった作りかけなので、起動しません (sudo -u %s pochi runner remove で片付ける)\n", inst.Name, m.Layout.User)
			continue
		}
		job, err := m.Layout.RunnerJob(inst.Name, inst.Dir)
		if err != nil {
			return plan, err
		}
		// 前の版で足したランナーには、作業領域がまだ無い。HOME と TMPDIR が無いまま起動させない (docs/decisions/0040)
		area, err := m.Layout.JobAreaSteps(inst.Name)
		if err != nil {
			return plan, err
		}
		// ランナーのディレクトリはランナーのユーザーが自分で作ったもので、所有者も権限もそろっている。
		// ジョブが中身を置ける木を、root として再帰的に chown しない (docs/decisions/0025)
		install, err := m.PlanInstall(ctx, job)
		if err != nil {
			return plan, err
		}
		plan.runners = append(plan.runners, runnerServicePlan{
			name: inst.Name, steps: append(area, install...), reload: service.Reloads(install),
		})
	}
	return plan, nil
}

// runnerUserStage は、隠しユーザーとして行う段 (3〜5)。GitHub App の秘密鍵は隠しユーザーしか読めず、
// ランナーの導入と登録も隠しユーザーとして行う (docs/decisions/0020)。
func (c *initCmd) runnerUserStage(ctx context.Context) int {
	if !c.found {
		fmt.Fprintf(c.stderr, "pochi init: マシン側の設定 %s がまだありません。先に sudo pochi init --org %s を実行してください\n",
			c.layout.MachineFile, c.o.org)
		return exitError
	}
	m := c.saved
	// job hooks のスクリプトを、この版のものに置き直す。今までは Add のときにしか書かれず、前の版で足したランナーは
	// 古い hook (片付けを呼ばない) のまま動き続けた。.env が指すパスは変わらないので、ランナーを起こし直さなくても次のジョブから効く
	// (docs/decisions/0040)
	if err := runner.InstallHooks(c.layout); err != nil {
		return c.fail(fmt.Errorf("job hooks を置けない: %w", err))
	}
	gh, err := c.deps.github(ctx, m)
	if errors.Is(err, ghauth.ErrNotInstalled) {
		fmt.Fprintf(c.stderr, `pochi init: %v
次の URL から GitHub App を %s にインストールしてから、同じコマンドをやり直してください:
  %s
`, err, m.Org, appInstallURL(m))
		return exitError
	}
	if err != nil {
		return c.fail(err)
	}
	defer gh.Close()

	local, err := c.deps.local.List()
	if err != nil {
		return c.fail(err)
	}
	if code, ok := c.checkRunnerNames(ctx, gh, m, local); !ok {
		return code
	}
	cfg, err := c.waitConfig(ctx, gh, m)
	if err != nil {
		return c.fail(err)
	}
	// 登録する前に、この Mac にジョブを送れるリポジトリの範囲を見せる。確かめられなくても、警告があっても止めない (docs/decisions/0050)
	c.showRunnerGroups(ctx, gh, m, cfg)
	// 足りない分は、待った後の一覧で決める。待っている間に、動いているエージェントのリコンサイルが
	// ランナーを補っていることがある (#122。済んでいるかを、行う直前に確かめる)
	if local, err = c.deps.local.List(); err != nil {
		return c.fail(err)
	}
	if err := c.addRunners(ctx, gh, m, cfg, local); err != nil {
		return c.fail(err)
	}
	return exitOK
}

// checkRunnerNames は、organization に、このマシンのものでない `<マシン ID>-<連番>` のランナーが無いことを確かめる。
// ランナーの登録は同じ名前を置き換える (--replace) ので、重なったまま進めると、ほかのマシンの登録を奪う。
func (c *initCmd) checkRunnerNames(ctx context.Context, gh initGitHub, m machine.Machine, local []runner.Instance) (code int, ok bool) {
	names, err := gh.RunnerNames(ctx)
	if err != nil {
		return c.fail(err), false
	}
	mine := map[string]bool{}
	for _, inst := range local {
		mine[inst.Name] = true
	}
	pattern := regexp.MustCompile(`^` + regexp.QuoteMeta(m.ID) + `-[0-9]+$`)
	var foreign []string
	for _, name := range names {
		// GitHub はランナー名の大文字と小文字を区別しない
		if lower := strings.ToLower(name); pattern.MatchString(lower) && !mine[lower] && !mine[name] {
			foreign = append(foreign, name)
		}
	}
	sort.Strings(foreign)
	if len(foreign) == 0 {
		fmt.Fprintf(c.stdout, "3. マシン ID %s は、%s のランナー名と重なっていません\n", m.ID, m.Org)
		return exitOK, true
	}
	if c.o.allowExistingRunners {
		fmt.Fprintf(c.stdout, "3. %s に登録済みの %s は、このマシンの以前の登録として扱います (--allow-existing-runners)\n",
			m.Org, strings.Join(foreign, "・"))
		return exitOK, true
	}
	fmt.Fprintf(c.stderr, `pochi init: %s に、このマシンには無いランナー %s が登録されています。
マシン ID %s を、ほかのマシンが使っているかもしれません。このまま進めると、その登録を置き換えてしまいます。

  - ほかのマシンのものなら: このマシンの ID を変える。作った GitHub App を削除し (%s)、
    %s と %s を消してから、--id <別の ID> でやり直す
  - このマシンの以前の登録の残りなら: GitHub の画面で消すか (https://github.com/organizations/%s/settings/actions/runners)、
    --allow-existing-runners を付けてやり直す (同じ名前の登録は置き換わる)
`, m.Org, strings.Join(foreign, "・"), m.ID, appSettingsURL(m), c.layout.MachineFile, c.keyPath(), m.Org)
	return exitError, false
}

// waitConfig は、設定リポジトリからこのマシンの設定が取れるまで待つ。取れない間は、何をすればよいかを表示する。
// 設定リポジトリは 2 の段が管理者の認証で用意する (docs/decisions/0038)。ここは App 自身が読めることを確かめ、
// 用意できなかったとき (App には organization にリポジトリを作る権限を持たせない。docs/decisions/0025) は人が作るのを待つ。
func (c *initCmd) waitConfig(ctx context.Context, gh initGitHub, m machine.Machine) (*config.Config, error) {
	ctx, cancel := context.WithTimeout(ctx, c.o.timeout)
	defer cancel()
	shown := ""
	for {
		cfg, err := gh.SyncConfig(ctx)
		if err == nil {
			err = m.CheckConfig(cfg)
		}
		if err == nil {
			fmt.Fprintf(c.stdout, "4. 設定リポジトリ %s の pochi.yaml を確かめました\n", repoString(m.ConfigRepo))
			return cfg, nil
		}
		if ctx.Err() != nil {
			break
		}
		// 同じ内容を繰り返し表示しない
		if msg := c.configHelp(m, gh.InstallationID(), cfg, err); msg != shown {
			fmt.Fprint(c.stdout, msg)
			shown = msg
		}
		select {
		case <-ctx.Done():
		case <-c.deps.after(configPollInterval):
			continue
		}
		break
	}
	return nil, fmt.Errorf(`設定リポジトリ %s が用意されるのを待つのをやめました (%w)。
用意してから (作れる人に頼んだときは、用意されてから)、同じコマンドをやり直してください。済んだ段は飛ばし、この確認から続けます。
待つ時間を延ばすなら、--timeout 1h の形で指定します (いまは %s)`,
		repoString(m.ConfigRepo), context.Cause(ctx), c.o.timeout)
}

// initialConfig は、このマシンの pochi.yaml の雛形を返す (organization にランナーを 1 つ置く)。
func initialConfig(m machine.Machine) ([]byte, error) {
	cfg := config.Config{
		Version: config.Version,
		ID:      m.ID,
		Sync:    config.Sync{Interval: config.DefaultSyncInterval},
		GitHub:  config.GitHub{AppID: m.AppID},
		Runners: []config.Runner{{
			Scope: config.Scope("org:" + m.Org),
			Group: config.DefaultRunnerGroup,
			Count: config.DefaultRunnerCount,
		}},
	}
	body, err := cfg.Marshal()
	if err != nil {
		return nil, err
	}
	header := "# pochi の設定 (この Mac 1 台分)。pochi init が作った雛形。書式は次の文書を参照:\n" +
		"# https://github.com/shinyaoguri/pochi/blob/main/docs/design/config-repo.md\n" +
		"# トークンや秘密鍵はここに書かない (pochi validate が弾く)。\n"
	return append([]byte(header), body...), nil
}

// validateRunnerHint は、pochi.yaml がこのマシンのものでないときの案内に添える。設定リポジトリの検査をこの Mac の
// ランナーに向けていると (#224)、pochi.yaml を直す PR の検査は、この待ちのあとで登録されるランナーを待ったまま始まらない。
// 検査が実際にこの Mac を待っているかは確かめず、条件を文で書いた固定の文にする (#231)。
// 文言は docs/guide/using-runners.md の 7 と templates/config/README.md の「検査を動かすランナー」とそろえる。
const validateRunnerHint = `
   設定リポジトリの検査 (validate) をこの Mac のランナーに向けていると (変数 POCHI_VALIDATE_RUNS_ON)、
   直す PR の検査は、ランナーが登録されるまで始まりません。中身を確かめてマージしてかまいません。
   validate を必須のチェックにしていてマージできないときは、管理者が必須のチェックから一時的に外します
`

// configHelp は、設定リポジトリからこのマシンの設定が取れない理由 cause に合わせて、次に何をすればよいかを返す。
// cfg は、設定リポジトリから読めて検査を通った設定 (読めなかったときは nil)。このマシンのものでないときの直し方に使う。
func (c *initCmd) configHelp(m machine.Machine, installationID int64, cfg *config.Config, cause error) string {
	repo := m.ConfigRepo
	var b strings.Builder
	var failure *configsync.Failure
	if errors.As(cause, &failure) && failure.Kind == configsync.FailureTemporary {
		fmt.Fprintf(&b, "\n4. 設定リポジトリを確かめられませんでした (一時的な失敗。%s ごとにやり直します): %s\n", configPollInterval, failure.Message)
		return b.String()
	}
	yaml, err := initialConfig(m)
	if err != nil {
		// マシン側の設定は検査済みなので、起きない
		yaml = []byte("(雛形を作れません: " + err.Error() + ")\n")
	}
	repoURL := fmt.Sprintf("https://github.com/%s/%s", repo.Owner, repo.Name)
	printYAML := func() {
		fmt.Fprintf(&b, "\n--- %s (%s ブランチの直下に置く) ---\n%s--- ここまで ---\n", config.FileName, repo.Branch, yaml)
	}

	switch {
	case errors.Is(cause, machine.ErrOtherMachine) && cfg != nil:
		// 読めて検査も通った設定なので、雛形で上書きさせず、食い違う行だけを示す。
		// 雛形を貼ると、ランナーの group・count・labels が既定に戻る (#223)
		fmt.Fprintf(&b, `
4. 設定リポジトリ %s の pochi.yaml が、このマシンのものになっていません:
     %v
   %s の pochi.yaml で、次の行だけを直してください。ほかの行 (ランナーの group・count・labels など) はそのまま残します:
`, repoString(repo), cause, repoURL)
		if cfg.ID != m.ID {
			fmt.Fprintf(&b, "     id: %s  →  id: %s\n", cfg.ID, m.ID)
		}
		if cfg.GitHub.AppID != m.AppID {
			fmt.Fprintf(&b, "     github.app_id: %d  →  github.app_id: %d\n", cfg.GitHub.AppID, m.AppID)
		}
		if len(cfg.Runners) == 0 {
			if runners, err := initialRunners(m); err == nil {
				fmt.Fprintf(&b, "   ランナーがありません。runners を次のように書くと、%s にランナーを 1 つ置きます:\n\n%s", m.Org, runners)
			}
		}
		b.WriteString(validateRunnerHint)

	case errors.Is(cause, machine.ErrOtherMachine):
		fmt.Fprintf(&b, `
4. 設定リポジトリ %s の pochi.yaml が、このマシンのものになっていません:
     %v
   %s の pochi.yaml を、次の内容に書き換えてください (template から作った直後は、id と github.app_id が仮の値です)。
`, repoString(repo), cause, repoURL)
		printYAML()
		b.WriteString(validateRunnerHint)

	case failure != nil && failure.Kind == configsync.FailureInvalid:
		fmt.Fprintf(&b, `
4. 設定リポジトリ %s の設定が検査を通りません:
%s
   %s で直してください。このマシンの pochi.yaml の雛形は次のとおりです。
`, repoString(repo), indent(failure.Message, "     "), repoURL)
		printYAML()

	default:
		fmt.Fprintf(&b, `
4. 設定リポジトリ %s を読めません:
     %v
   2 の段で用意できなかったときは (管理者の gh の認証を使えない・作れなかった)、次のどちらかで用意してください。
   GitHub App には、リポジトリを作る権限を持たせていません。

   自分で作れるとき: ブラウザで、次のどちらかの方法で private なリポジトリを作ってください。
`, repoString(repo), cause)
		newURL := fmt.Sprintf("https://github.com/new?owner=%s&name=%s&visibility=private", repo.Owner, repo.Name)
		installURL := fmt.Sprintf("https://github.com/organizations/%s/settings/installations/%d", m.Org, installationID)
		template := ""
		if owner, name, ok := strings.Cut(c.o.template, "/"); ok {
			template = fmt.Sprintf("。template %s から作ってよい", c.o.template)
			fmt.Fprintf(&b, `     A. template から作る (README と、pochi validate を回す CI が付く):
          %s&template_owner=%s&template_name=%s
        作ったら、pochi.yaml を下の内容に書き換える
     B. 空のリポジトリを作り、下の pochi.yaml を置く (template がまだ無い・使えないとき):
          %s
        README と CI の雛形は https://github.com/shinyaoguri/pochi/tree/main/templates/config にある
`, newURL, owner, name, newURL)
		} else {
			fmt.Fprintf(&b, `     空のリポジトリを作り、下の pochi.yaml を置く:
          %s
        README と CI の雛形は https://github.com/shinyaoguri/pochi/tree/main/templates/config にある
`, newURL)
		}
		app := "GitHub App"
		if m.AppSlug != "" {
			app = "GitHub App " + m.AppSlug
		}
		fmt.Fprintf(&b, `     作ったあとで、%s のインストール先にこのリポジトリを足す ("Only select repositories" のとき):
          %s

   自分で作れないとき: %s にリポジトリを作れる人 (organization の owner など) に、次を頼んでください。
   トークンや秘密鍵を渡す必要はありません:
     - organization %s に、private なリポジトリ %s を作る%s
     - ブランチ %s の直下に、下の %s を置く
     - %s のインストール先に、このリポジトリを足す ("Only select repositories" のとき):
         %s

   既にあるのに読めないときは、次を確かめてください:
     - %s のインストール先に、このリポジトリが入っている (上の画面)
     - ブランチ %s がある (空のリポジトリには、まだブランチが無い)
`, app, installURL, m.Org, m.Org, repo.Name, template, repo.Branch, config.FileName, app, installURL, app, repo.Branch)
		printYAML()
	}
	fmt.Fprintf(&b, `
用意されるまで、最長 %s 待ちます (%s ごとに確かめます。--timeout で変えられます。setup の最後の確認の --verify-timeout とは別です)。
待っている間に用意されれば、そのまま続きから進みます。時間切れや Ctrl-C で止まったときは、用意してから同じコマンドをやり直してください (済んだ段は飛ばします)。
`, c.o.timeout, configPollInterval)
	return b.String()
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n"+prefix)
}

// addRunners は、cfg の runners どおりになるよう、足りないランナーを導入して登録する。
// 足すだけで、消すことと作り直すことはしない (それはエージェントのリコンサイルが行う)。
func (c *initCmd) addRunners(ctx context.Context, gh initGitHub, m machine.Machine, cfg *config.Config, local []runner.Instance) error {
	// 既にあるランナーを、同じ指定の項目に 1 つずつ割り当てる
	free := make([]runner.Instance, 0, len(local))
	for _, inst := range local {
		if inst.Registered {
			free = append(free, inst)
		}
	}
	added := 0
	for i, r := range cfg.Runners {
		if org, _ := r.Scope.Org(); !strings.EqualFold(org, m.Org) {
			fmt.Fprintf(c.stdout, "5. runners[%d] (%s) は %s 以外への登録なので、ここでは行いません\n", i, r.Scope, m.Org)
			continue
		}
		need := r.Count
		for j := 0; j < len(free) && need > 0; {
			if sameRunner(free[j], m.ID, r) {
				free = slices.Delete(free, j, j+1)
				need--
				continue
			}
			j++
		}
		for ; need > 0; need-- {
			fmt.Fprintf(c.stdout, "5. ランナーを導入して登録します (%s・group %s)。配布物の取得に時間がかかることがあります\n", r.Scope, r.Group)
			inst, err := gh.AddRunner(ctx, runner.Spec{MachineID: m.ID, Scope: r.Scope, Group: r.Group, Labels: r.Labels})
			if err != nil {
				return err
			}
			added++
			fmt.Fprintf(c.stdout, "   %s を登録しました (actions/runner %s)\n", inst.Name, inst.RunnerVersion)
		}
	}
	switch {
	case len(cfg.Runners) == 0:
		fmt.Fprintln(c.stdout, "5. pochi.yaml の runners が空なので、ランナーは置きません")
	case added == 0:
		fmt.Fprintln(c.stdout, "5. ランナーは pochi.yaml の数だけそろっています")
	}
	return nil
}

// sameRunner は、inst が設定の項目 r のとおりに登録されたランナーかを返す。
// 比べ方はリコンサイルと同じにする (違うと、init が足したランナーをリコンサイルが余分と見なして消す。#56)。
func sameRunner(inst runner.Instance, machineID string, r config.Runner) bool {
	return reconcile.SameShape(
		runner.Spec{MachineID: inst.MachineID, Scope: inst.Scope, Group: inst.Group, Labels: inst.Labels},
		runner.Spec{MachineID: machineID, Scope: r.Scope, Group: r.Group, Labels: r.Labels},
	)
}

// machineTokens は、マシン側の設定 m と秘密鍵 keyPath から、GitHub API に渡すトークンの取得元を作る。
// インストール ID は保存していないので、App の JWT で引く (docs/decisions/0020)。秘密鍵は所有者しか読めないので、
// 隠しユーザーとして呼ぶ。apiBaseURL は空なら GitHub (テストで差し替える)。
//
// `pochi agent` も起動時にこれを呼び、返ったトークンの取得元を configsync と jobinfo へ渡す。
func machineTokens(ctx context.Context, m machine.Machine, keyPath, apiBaseURL string) (tokens ghauth.TokenSource, installationID int64, err error) {
	key, err := ghauth.LoadPrivateKey(keyPath)
	if err != nil {
		return nil, 0, err
	}
	cfg := ghauth.AppConfig{AppID: m.AppID, Key: key, BaseURL: apiBaseURL}
	if cfg.InstallationID, err = ghauth.OrgInstallationID(ctx, cfg, m.Org); err != nil {
		return nil, 0, err
	}
	src, err := ghauth.NewAppTokenSource(cfg)
	if err != nil {
		return nil, 0, err
	}
	return src, cfg.InstallationID, nil
}

// liveGitHub は initGitHub の実機での実装。
type liveGitHub struct {
	m              machine.Machine
	installationID int64
	runners        *runner.Manager
	syncer         *configsync.Syncer
	tmp            string
}

// openInitGitHub は、実機で GitHub に触る口を開く関数を返す。apiBaseURL は空なら GitHub。
// bin は pochi 自身のパス (sudoers の規則に書いたもの。ランナーのユーザーへの切り替えに使う)。
func openInitGitHub(layout service.Layout, apiBaseURL string, bin func() (string, error)) func(context.Context, machine.Machine) (initGitHub, error) {
	return func(ctx context.Context, m machine.Machine) (initGitHub, error) {
		bin, err := bin()
		if err != nil {
			return nil, fmt.Errorf("pochi 自身の場所が分からない: %w", err)
		}
		keyPath := filepath.Join(layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
		tokens, installationID, err := machineTokens(ctx, m, keyPath, apiBaseURL)
		if err != nil {
			return nil, err
		}
		// 設定の確認には、エージェントの置き場 (last-known-good) を使わない。動いているエージェントと取り合わないよう、
		// 使い捨てのディレクトリへ取る
		tmp, err := os.MkdirTemp("", "pochi-init-")
		if err != nil {
			return nil, err
		}
		syncer, err := configsync.New(configsync.Options{
			Owner: m.ConfigRepo.Owner, Repo: m.ConfigRepo.Name, Branch: m.ConfigRepo.Branch,
			Tokens: tokens, Dir: tmp, BaseURL: apiBaseURL,
		})
		if err != nil {
			os.RemoveAll(tmp)
			return nil, err
		}
		return &liveGitHub{
			m:              m,
			installationID: installationID,
			// ランナーのディレクトリを触る操作は、1 の段で置いた sudoers の規則で、ランナーのユーザーに切り替えて行う
			// (docs/decisions/0036)。規則に書いたのは、この pochi 自身のパス
			runners: &runner.Manager{
				Layout: layout, Tokens: tokens, APIBaseURL: apiBaseURL,
				AsRunner: &reconcile.SudoRunnerUser{RunnerUser: layout.RunnerUser, Pochi: bin},
				Tools:    m.Tools,
			},
			syncer: syncer,
			tmp:    tmp,
		}, nil
	}
}

func (g *liveGitHub) InstallationID() int64 { return g.installationID }

func (g *liveGitHub) RunnerNames(ctx context.Context) ([]string, error) {
	return g.runners.RegisteredNames(ctx, g.m.Org)
}

func (g *liveGitHub) SyncConfig(ctx context.Context) (*config.Config, error) {
	if err := g.syncer.Sync(ctx); err != nil {
		return nil, err
	}
	rev, ok := g.syncer.Current()
	if !ok {
		return nil, errors.New("設定を取得できていない")
	}
	return rev.Config, nil
}

func (g *liveGitHub) RunnerGroups(ctx context.Context, refs []runner.GroupRef) ([]runner.GroupUse, error) {
	return g.runners.UsedGroups(ctx, g.m.Org, refs)
}

func (g *liveGitHub) AddRunner(ctx context.Context, spec runner.Spec) (runner.Instance, error) {
	return g.runners.Add(ctx, spec)
}

func (g *liveGitHub) Close() { os.RemoveAll(g.tmp) }

// legacyLayoutError は、ランナーのユーザーを分ける前 (docs/decisions/0036) の置き方のマシンで、入れ直しを案内する誤り。
// 新しい版の init・install は、置き場を当て直すと古い置き方の各ランナーのディレクトリだけが取り残されるので、その手前で止める。
// 取り除くのは、いま入っている (古い版の) pochi で行う。古い置き方のまま登録を解除できる
func legacyLayoutError(l service.Layout) error {
	return fmt.Errorf(`%s は、ジョブを %s で動かす前の置き方 (ランナーが %s の持ち物) です。置き直しでは移れません。
  いま入っている pochi (%s) で sudo pochi uninstall を実行して取り除いてから、新しい pochi で sudo ./pochi install と
  sudo pochi init をやり直してください (GitHub App と設定リポジトリはそのまま使えます。--app-id <App ID> --key <秘密鍵> を付けるか、
  App の設定画面で秘密鍵を発行し直して渡します)`, l.RunnersDir, l.RunnerUser, l.User, l.BinPath)
}

// legacyRunnersDir は、ランナーの置き場が、エージェントのユーザーの持ち物 (ランナーのユーザーを分ける前の置き方。
// docs/decisions/0036) かを返す。置き場もエージェントのユーザーもまだ無ければ false。
func legacyRunnersDir(l service.Layout) (bool, error) {
	info, err := os.Lstat(l.RunnersDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s を調べられない: %w", l.RunnersDir, err)
	}
	u, err := user.Lookup(l.User)
	var unknown user.UnknownUserError
	if errors.As(err, &unknown) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ユーザー %s を調べられない: %w", l.User, err)
	}
	return strconv.Itoa(service.OwnerUID(info)) == u.Uid, nil
}

// errInitBusy は、同じ Mac で、ほかの `pochi init` が鍵を持っていること。
var errInitBusy = errors.New("ほかの pochi init が鍵を持っている")

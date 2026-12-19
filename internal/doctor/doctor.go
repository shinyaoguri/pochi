// Package doctor は、性善説の運用でも気付いておきたい設定の抜けを調べる (docs/decisions/0005・0032)。
//
// 調べるだけで、何も変えず、sudo も呼ばない。結果は項目ごとに「問題なし・警告・調べられない」の 3 つで、
// 知らない出力や権限の不足は「問題なし」に倒さず「調べられない」にする。
//
// `pochi doctor` (CLI) からも、`_pochi` で動くエージェントからも呼べるよう、表示の仕方は持たない。
// マシンに触るのは Commander とファイルの読み取りの境界の向こうだけで、OS に依存するビルドの分けは無い。
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"slices"
	"strconv"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// ID は検査項目の安定した名前。表示の文面を変えても変えない。
type ID string

// 検査項目。
const (
	FileVault        ID = "filevault"
	RemoteLogin      ID = "remote-login"
	ScreenSharing    ID = "screen-sharing"
	Firewall         ID = "firewall"
	CommandLineTools ID = "command-line-tools"
	DataPermissions  ID = "data-permissions"
	LogFiles         ID = "log-files"
	PrivateKey       ID = "private-key"
	Sudoers          ID = "sudoers"
	RunnerVersion    ID = "runner-version"
	UpdateHeld       ID = "update-held"
	DisplayAppVer    ID = "display-app-version"
	ForkPRApproval   ID = "fork-pr-approval"
	// RunnerGroupAccess は runner group の利用範囲 (docs/decisions/0050)。
	RunnerGroupAccess ID = "runner-group-access"
	// Maintenance は、保守のための休止を解き忘れていないか (docs/decisions/0060)。
	Maintenance ID = "maintenance"
	// RunnerReload は、ランナーの入れ直しが途中で止まっていないか、古い定義のまま動いていないか (docs/decisions/0314)。
	RunnerReload     ID = "runner-reload"
	ACSleep          ID = "ac-sleep"
	PowerRestart     ID = "power-restart"
	WorkSpace        ID = "work-space"
	OtherRunners     ID = "other-runners"
	TimeMachine      ID = "time-machine"
	Spotlight        ID = "spotlight"
	VMLoad           ID = "vm-load"
	MacOSAutoInstall ID = "macos-auto-install"
	JobHTTPS         ID = "job-https"
	JobAccess        ID = "job-access"
)

// Status は 1 項目の結果。ゼロ値は Unknown (結果を入れ忘れても「問題なし」にならない)。
type Status int

const (
	// Unknown は調べられなかった。理由は Detail に入る。
	Unknown Status = iota
	// OK は問題なし。
	OK
	// Warning は問題あり。
	Warning
)

// Result は 1 項目の結果。
type Result struct {
	ID ID
	// Title は項目の表示名。
	Title  string
	Status Status
	// Detail は、分かったことか、調べられなかった理由。
	Detail string
	// Hint は、直し方か、調べ方。無ければ空。
	Hint string
}

// DefaultTimeout は、1 回の検査を打ち切る時間の既定。項目は並べて調べるので、全体でもこの時間で終わる。
const DefaultTimeout = 15 * time.Second

// Runners は、導入済みのランナーと、公式の最新版を調べる口。*runner.Manager が満たす。
type Runners interface {
	List() ([]runner.Instance, error)
	InstalledVersion(inst runner.Instance) (string, error)
	LatestRelease(ctx context.Context) (runner.Release, error)
}

// Checker は検査を行う。New で作る。
type Checker struct {
	// Layout は pochi の置き場と、あるべき所有者・権限の正本。
	Layout service.Layout
	// KeyPath は GitHub App の秘密鍵の場所。
	KeyPath string
	// Cmd は外部コマンドを実行する境界。
	Cmd service.Commander
	// Runners は導入済みのランナーと最新版の取得元。
	Runners Runners
	// Timeout は 1 回の検査を打ち切る時間。
	Timeout time.Duration
	// Update は、エージェントの状態の配信の agent.update (pochi 本体の更新の様子。docs/decisions/0045) を読む。
	// エージェントが更新を扱っていなければ nil で、誤りも nil。nil の関数なら、その項目は「調べられない」。
	Update func(ctx context.Context) (*protocol.Update, error)
	// Version は、調べる pochi の版 (main.version)。表示専用ユーザーの表示アプリの版と比べる (docs/decisions/0047)。
	Version string
	// OpenGitHub は、マシン側の設定 m の organization を、この Mac の GitHub App のトークンで読む口を開く (runner-group-access)。
	// nil なら、その項目は「調べられない」。
	OpenGitHub func(ctx context.Context, m machine.Machine) (GitHub, error)

	// RunAsJob はジョブのユーザーで固定の診断コマンドを実行する。nil なら権限が無い。
	RunAsJob func(ctx context.Context, argv []string) (stdout string, code int, err error)

	// 以下は負荷・時計・ファイル・ユーザーの読み取りの境界。テストで差し替える。
	readHost   func() (host.Sample, error)
	waitSample func(context.Context) error
	readWork   func([]string) (host.WorkSpace, error)
	now        func() time.Time
	lstat      func(path string) (fs.FileInfo, error)
	readFile   func(path string) ([]byte, error)
	lookupUID  func(name string) (int, error)
	lookupGID  func(name string) (int, error)
	// inGroup は、ユーザー name が gid のグループに (補助グループとして) 入っているかを返す。
	inGroup     func(name string, gid int) (bool, error)
	checkKey    func(path string, uid int) error
	checkBinary func(bin string) error
}

// New は、layout の置き場を実際のマシンで調べる Checker を返す。
func New(layout service.Layout) *Checker {
	return &Checker{
		Layout:      layout,
		KeyPath:     ghauth.DefaultPrivateKeyPath,
		Cmd:         ExecCommander{},
		Runners:     &runner.Manager{Layout: layout},
		Timeout:     DefaultTimeout,
		now:         time.Now,
		readWork:    host.ReadWorkSpace,
		readHost:    host.Read,
		waitSample:  waitSample,
		lstat:       os.Lstat,
		readFile:    os.ReadFile,
		lookupUID:   lookupUID,
		lookupGID:   lookupGID,
		inGroup:     inGroup,
		checkKey:    ghauth.CheckPrivateKeyFile,
		checkBinary: service.CheckSudoersBinary,
	}
}

func lookupUID(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

func lookupGID(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

func inGroup(name string, gid int) (bool, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return false, err
	}
	ids, err := u.GroupIds()
	if err != nil {
		return false, err
	}
	return slices.Contains(ids, strconv.Itoa(gid)), nil
}

// finding は、項目の名前を除いた結果。
type finding struct {
	status       Status
	detail, hint string
}

func ok(format string, a ...any) finding {
	return finding{status: OK, detail: fmt.Sprintf(format, a...)}
}

func warning(hint, format string, a ...any) finding {
	return finding{status: Warning, hint: hint, detail: fmt.Sprintf(format, a...)}
}

func unknown(hint, format string, a ...any) finding {
	return finding{status: Unknown, hint: hint, detail: fmt.Sprintf(format, a...)}
}

// item は検査項目 1 つ。
type item struct {
	id    ID
	title string
	check func(ctx context.Context) finding
}

// items は、表示する順に並べた検査項目。
func (c *Checker) items() []item {
	return append([]item{
		{FileVault, "FileVault (ディスクの暗号化)", c.checkFileVault},
		{RemoteLogin, "リモートログイン (SSH)", c.checkRemoteLogin},
		{ScreenSharing, "画面共有", c.checkScreenSharing},
		{Firewall, "ファイアウォール", c.checkFirewall},
		{CommandLineTools, "Xcode Command Line Tools (ジョブの git)", c.checkCommandLineTools},
		{DataPermissions, "pochi の置き場の所有者と権限", c.checkDataPermissions},
		{LogFiles, "LaunchDaemon のログファイル", c.checkLogFiles},
		{PrivateKey, "GitHub App の秘密鍵の所有者と権限", c.checkPrivateKey},
		{Sudoers, "エージェントに許した sudo", c.checkSudoers},
		{RunnerVersion, "ランナーの版", c.checkRunnerVersion},
		{UpdateHeld, "設定で選んだ pochi の版", c.checkUpdateHeld},
		{DisplayAppVer, "表示専用ユーザーの表示アプリの版", c.checkDisplayAppVersion},
		{ForkPRApproval, "fork からの PR の承認設定", c.checkForkPRApproval},
		{RunnerGroupAccess, "runner group の利用範囲", c.checkRunnerGroupAccess},
		{Maintenance, "保守のための休止", c.checkMaintenance},
		{RunnerReload, "ランナーの入れ直し", c.checkRunnerReload},
	}, c.environmentItems()...)
}

// Run はすべての項目を調べ、決まった順に返す。どの項目も必ず結果を持つ。
//
// 項目は並べて調べ、Timeout か ctx で打ち切る。時間内に終わらなかった項目は、コマンドの終わりを待たずに
// Unknown にする (止められないコマンドがあっても、呼んだ側は待ち続けない)。
func (c *Checker) Run(ctx context.Context) []Result {
	return c.runItems(ctx, c.items())
}

// RunEnvironment は setup がこの Mac で一度だけ調べる項目。GitHub の登録や版は問い合わせない。
func (c *Checker) RunEnvironment(ctx context.Context) []Result {
	return c.runItems(ctx, c.environmentItems())
}

func (c *Checker) runItems(ctx context.Context, items []item) []Result {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	interrupted := func() finding {
		if ctx.Err() != nil {
			return unknown("", "途中で打ち切られた")
		}
		return unknown("pochi doctor で調べ直す", "%s のうちに終わらなかった", timeout)
	}

	found := make([]chan finding, len(items))
	for i, it := range items {
		// 待つのをやめたあとに届いても送る側が止まらないよう、1 つ分の余裕を持たせる
		ch := make(chan finding, 1)
		found[i] = ch
		go func() {
			f := it.check(runCtx)
			// 打ち切られたコマンドの誤り (signal: killed など) より、打ち切ったことのほうを伝える
			if f.status == Unknown && runCtx.Err() != nil {
				f = interrupted()
			}
			ch <- f
		}()
	}

	results := make([]Result, len(items))
	for i, it := range items {
		var f finding
		select {
		case f = <-found[i]:
		case <-runCtx.Done():
			// 打ち切る前に終わっていたものは使う
			select {
			case f = <-found[i]:
			default:
				f = interrupted()
			}
		}
		results[i] = Result{ID: it.id, Title: it.title, Status: f.status, Detail: f.detail, Hint: f.hint}
	}
	return results
}

// isDenied は、権限が足りずに読めなかったかを返す。
func isDenied(err error) bool {
	return errors.Is(err, fs.ErrPermission)
}

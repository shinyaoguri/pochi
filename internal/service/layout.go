// Package service は、エージェントを隠しユーザー `_pochi`、ランナー (= ジョブ) を隠しユーザー `_pochirunner` の
// LaunchDaemon として動かす (docs/decisions/0005・0017・0036)。
//
// このパッケージは「何を実行するか」を Step の列として組み立てる部分と、それを実行する部分 (Manager.Apply) を
// 分けてある。管理者権限が要る操作を、実行する前にそのまま見せられるようにするため。
// plist とコマンド列の組み立ては OS に依存しない関数で、マシンに触るのは Commander の向こうだけなので、
// Linux でもテストできる。
package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// LabelPrefix は pochi が作る LaunchDaemon のラベルの接頭辞。
// 持っているドメインが無いので、GitHub のアカウントを逆順にした名前を使う。
const LabelPrefix = "io.github.shinyaoguri.pochi."

// agentName はエージェントのラベルの末尾と、CLI で指す名前。
const agentName = "agent"

// runnerPrefix はランナーのラベルの、LabelPrefix に続く部分。
const runnerPrefix = "runner."

// daemonPath は LaunchDaemon に渡す PATH。launchd の既定 (/usr/bin:/bin:/usr/sbin:/sbin) には
// Homebrew が入らず、ジョブが brew で入れた道具を見つけられないので足す。
const daemonPath = "/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// JobPath は、ランナー (= ジョブ) とエージェントの LaunchDaemon に渡す PATH。ジョブから見える道具の正本で、
// setup が「入っているか」を探すとき (internal/envsetup) と、ジョブのユーザーで確かめるときも、この値を使う。
func JobPath() string { return daemonPath }

// Layout は pochi がマシンに置くものの場所と、それを持つユーザー。
// テストでは LaunchDaemonsDir を一時ディレクトリに向ける。
type Layout struct {
	// User と Group はエージェントを動かす隠しユーザーとそのグループ。App の秘密鍵と設定を持つ。
	User, Group string
	// RunnerUser と RunnerGroup はランナー (= ジョブ) を動かす隠しユーザーとそのグループ (docs/decisions/0036)。
	// User をこのグループのメンバーにし、エージェントはランナーの印と job hooks の受け口をグループの権限で読む。
	// RunnerUser には、User の持ち物を読む権限も sudo も与えない。
	RunnerUser, RunnerGroup string
	// DataDir は pochi のデータの根。RunnerUser はグループで一覧でき、ほかの人は通り抜けだけができる (#94)。
	DataDir string
	// HomeDir は User のホーム。
	HomeDir string
	// RunnerHomeDir は RunnerUser のアカウントのホーム (`sudo -u RunnerUser -H` が使う)。ジョブの HOME ではない。
	// ジョブの HOME はランナーごとの作業領域 (JobArea) に分けた (docs/decisions/0040)。
	RunnerHomeDir string
	// JobsDir の下に、ランナー 1 つにつき 1 つ、ジョブの作業領域 (HOME と TMPDIR) を置く (docs/decisions/0040)。RunnerUser の持ち物。
	// ランナーのディレクトリ (RunnersDir) と分けるのは、ランナー本体と登録情報を、ジョブが書き散らすものと混ぜないため。
	JobsDir string
	// RunnersDir の下に、ランナー 1 つにつき 1 ディレクトリを置く。RunnerUser の持ち物。
	RunnersDir string
	// SecretsDir は秘密鍵・トークンの置き場。この値が正本で、ghauth.DefaultPrivateKeyPath はこの下を指す
	// (import ではつながず、値をそろえる。docs/decisions/0015・0017)。
	SecretsDir string
	// ConfigDir は設定リポジトリの last-known-good の置き場 (docs/decisions/0021)。エージェントが読み書きし、ジョブからは読めない。
	// internal/configsync の DefaultDir と値をそろえる (import ではつながない)。
	ConfigDir string
	// HooksDir は job hooks のスクリプト (internal/jobhook の Install が書く 2 本) の置き場。ランナーのディレクトリの
	// 外に置く (actions/runner の文書が、中に置かないよう求めている)。全ランナーで共有する。
	HooksDir string
	// HookInboxDir は job hooks の受け口 (docs/decisions/0018)。hook が <ランナー名>.jsonl へ追記し、エージェントが読む。
	// `pochi agent` の --hook-inbox の既定と同じ場所にする。
	HookInboxDir string
	// MachineFile はマシン側の設定 (internal/machine。docs/decisions/0025) の置き場。
	MachineFile string
	// MaintenanceFile は、保守のための休止の記録 (internal/maintenance。docs/decisions/0060)。休止している間だけある。
	MaintenanceFile string
	// ReloadFile は、`pochi setup` がランナーを入れ直すために受付を止めている間の記録 (docs/decisions/0314)。書式は MaintenanceFile と同じ。
	// 保守の休止と分けるのは、人が off を打つまで続くものと、setup が自分で戻すものを取り違えないため。
	ReloadFile string
	// LogDir は LaunchDaemon の標準出力・標準エラーの出力先。
	LogDir string
	// LaunchDaemonsDir は plist の置き場。
	LaunchDaemonsDir string
	// LaunchAgentsDir は、ログインしたユーザーのセッションで動く LaunchAgent の置き場。表示専用ユーザー (docs/decisions/0046) だけが使う。
	LaunchAgentsDir string
	// DisplayApp は、表示専用ユーザーのために pochi が置く表示アプリ (.app) の置き場 (docs/decisions/0047)。
	// root の所有の場所にし、表示専用ユーザーにも User にも書き換えさせない。人が /Applications に置いたものとは別にする。
	DisplayApp string
	// BinPath は pochi のバイナリの置き場 (`pochi install` が置く。docs/decisions/0028)。sudoers が許すバイナリなので、
	// root の所有で、根までのディレクトリも管理者以外が書けない場所にする (CheckSudoersBinary)。
	BinPath string
	// SudoersFile は、隠しユーザーに LaunchDaemon の登録と解除だけを許す sudoers の drop-in (docs/decisions/0025)。
	// sudo は名前に `.` を含むファイルを読まないので、拡張子を付けない。
	SudoersFile string
	// InitLockFile は、root として動く `pochi init` が、終わるまで flock で持つ鍵 (docs/decisions/0025)。
	// 同じ Mac の init が重ならないようにする。置き場 (DataDir) ができる前から要るので、root の持ち物の場所に置く。
	// 中身は使わない。鍵はプロセスが終われば外れるので、ファイルが残っていてもよい
	InitLockFile string
	// InitStageLockFile は、User として動く init の段 (root が起こしたものも、直接呼ばれたものも) が持つ鍵。
	// root の鍵とは分ける (root が鍵を持ったまま、同じコマンドを User として起こすため)
	InitStageLockFile string
	// SetupLockFile は、root として動く `pochi setup` が、標準環境を揃える段から終わりまで持つ鍵 (docs/decisions/0044)。
	// init の鍵とは分ける (setup が鍵を持ったまま、init を子プロセスとして起こすため)
	SetupLockFile string
}

// PreviousBinPath は、`pochi install` が置き換える前の pochi を残す場所 (BinPath の隣。docs/decisions/0028)。
// 更新した版が動かなければ、ここから戻す。root が実行するので、BinPath と同じく管理者以外が書けない場所に置く
// (/var/pochi は隠しユーザーの持ち物なので使わない)。
func (l Layout) PreviousBinPath() string {
	return l.BinPath + ".previous"
}

// StagingBinPath は、`pochi install` が新しい pochi を BinPath へ置く前に、持ち主と権限を付けて書いておく一時ファイル (BinPath の隣)。
// 書き終えてから名前を付け替えるので、BinPath は古いか新しいかのどちらかの、実行できる pochi を指し続ける (docs/decisions/0061)。
func (l Layout) StagingBinPath() string {
	return l.BinPath + ".new"
}

// DefaultLayout は実機での配置を返す (docs/decisions/0017)。
func DefaultLayout() Layout {
	return Layout{
		User:             "_pochi",
		Group:            "_pochi",
		RunnerUser:       "_pochirunner",
		RunnerGroup:      "_pochirunner",
		DataDir:          "/var/pochi",
		HomeDir:          "/var/pochi/home",
		RunnerHomeDir:    "/var/pochi/runner-home",
		JobsDir:          "/var/pochi/jobs",
		RunnersDir:       "/var/pochi/runners",
		SecretsDir:       "/var/pochi/secrets",
		ConfigDir:        "/var/pochi/config",
		HooksDir:         "/var/pochi/hooks",
		HookInboxDir:     "/var/pochi/hooks/inbox",
		MachineFile:      "/var/pochi/machine.json",
		MaintenanceFile:  "/var/pochi/maintenance.json",
		ReloadFile:       "/var/pochi/reload.json",
		LogDir:           "/Library/Logs/pochi",
		LaunchDaemonsDir: "/Library/LaunchDaemons",
		LaunchAgentsDir:  "/Library/LaunchAgents",
		DisplayApp:       "/Library/Application Support/pochi/pochi.app",
		BinPath:          "/usr/local/bin/pochi",
		SudoersFile:      "/etc/sudoers.d/pochi",
		// /var/run は起動のたびに空になる。鍵が意味を持つのは動いている間だけなので、それでよい
		InitLockFile:      "/var/run/pochi-init.lock",
		InitStageLockFile: "/var/pochi/home/init.lock",
		SetupLockFile:     "/var/run/pochi-setup.lock",
	}
}

// Placement は、pochi が置くもの 1 つの場所と、あるべき所有者・権限。
type Placement struct {
	// Desc は、置くときに見せる説明。
	Desc string
	// Path は場所。
	Path string
	// Owner と Group は所有者とグループの名前。
	Owner, Group string
	// Mode は種類 (ディレクトリなら fs.ModeDir) と権限。
	Mode fs.FileMode
}

// Dirs は、pochi のディレクトリと、その所有者・権限を返す。用意する側 (Manager.PlanSetup) と
// 確かめる側 (internal/doctor) が同じ値を使う。並びは作る順 (親が先)。
//
// ジョブ (RunnerUser) が触れるのは、ランナーの置き場・作業領域の置き場・RunnerUser のホーム・受け口だけ。ほかは User の持ち物で、
// ジョブからは読めない (docs/decisions/0036)。ランナーごとの作業領域の中は JobAreaDirs。
func (l Layout) Dirs() []Placement {
	place := func(desc, dir, owner, group string, perm fs.FileMode) Placement {
		return Placement{Desc: desc, Path: dir, Owner: owner, Group: group, Mode: fs.ModeDir | perm}
	}
	return []Placement{
		// RunnerUser は、グループで一覧して下のランナーの置き場・ホーム・hook へ通り抜けられる。actions/runner が、ランナーの
		// ディレクトリから / までを一覧できることを求めるため (#94)。見えるのは直下の名前だけで、中は User だけが読める。
		// ほかの人は通り抜けだけ (sudo なしの pochi install が、ランナーの置き場を調べられるように)
		place("データの根を作る ("+l.RunnerUser+" はグループで一覧でき、ほかの人は通り抜けだけできる)", l.DataDir, l.User, l.RunnerGroup, 0o751),
		place("ホームを作る", l.HomeDir, l.User, l.Group, 0o700),
		place("秘密情報の置き場を作る", l.SecretsDir, l.User, l.Group, 0o700),
		// エージェントが使うときに作らせない。macOS では新しいディレクトリが親 (DataDir) のグループ (RunnerGroup) を継ぐので、
		// 先に User のグループで作っておく (#98)
		place("設定の置き場を作る", l.ConfigDir, l.User, l.Group, 0o700),
		place(l.RunnerUser+" のホームを作る", l.RunnerHomeDir, l.RunnerUser, l.RunnerGroup, 0o700),
		// 中のランナーごとの領域は、ランナーを足すときに RunnerUser が作る (JobAreaDirs)
		place("ジョブの作業領域の置き場を作る", l.JobsDir, l.RunnerUser, l.RunnerGroup, 0o700),
		place("ランナーの置き場を作る ("+l.User+" はグループで読む)", l.RunnersDir, l.RunnerUser, l.RunnerGroup, 0o750),
		// スクリプトは User が書き、ジョブは実行だけできる (ジョブから書き換えさせない)
		place("job hooks のスクリプトの置き場を作る", l.HooksDir, l.User, l.Group, 0o755),
		// hook (ジョブ) が書き、エージェントが読んで回す。ファイルのグループはディレクトリのものを継ぐ
		place("job hooks の受け口を作る (ジョブが書き、"+l.User+" が読む)", l.HookInboxDir, l.User, l.RunnerGroup, 0o770),
		// ログは管理者が sudo なしで読めるよう、誰でも読めるようにする。置き場は root の所有にして、
		// 隠しユーザー (ジョブ) がログの名前をシンボリックリンクなどへ差し替えられないようにする (#54)。
		// ファイルは LaunchDaemon を置くときに 1 つずつ用意する (Manager.PlanInstall)
		{Desc: "ログの置き場を作る", Path: l.LogDir, Owner: "root", Group: "wheel", Mode: fs.ModeDir | 0o755},
	}
}

// JobArea は、ランナー 1 つのジョブの作業領域 (docs/decisions/0040)。ランナーごとに分けるので、並行して動く別のランナーの
// ジョブと HOME や一時ファイルを共有しない。
type JobArea struct {
	// Root は領域の根 (JobsDir/<ランナー名>)。ランナーを消すときは、これを丸ごと消す。
	Root string
	// Home はジョブの HOME。
	Home string
	// Tmp はジョブの TMPDIR。
	Tmp string
}

// JobArea は、name のランナーのジョブの作業領域を返す。name はランナー名 (RunnerLabel が受け付けるもの) を渡す。
func (l Layout) JobArea(name string) JobArea {
	root := filepath.Join(l.JobsDir, name)
	return JobArea{Root: root, Home: filepath.Join(root, "home"), Tmp: filepath.Join(root, "tmp")}
}

// JobAreaDirs は、name のランナーの作業領域に用意しておくディレクトリを、作る順 (親が先) に返す。どれも RunnerUser の 0700。
// HOME の中の Documents・Library は、ふつうの macOS のホームにあり、ある前提で動く道具がある
// (Processing は ~/Documents/Processing を作れずに落ちた。#105)。
//
// Dirs には入れない。中はジョブの持ち物で、ジョブがいつでも消したり、権限を変えたり、シンボリックリンクに差し替えたりできる。
// そのため、用意する側 (JobAreaSteps・runner の AddLocal) は、無いときに RunnerUser として作るだけで、あるものには触らない
// (root が所有者と権限を当て直すと、リンクの先にあるジョブの外のファイルまで変えてしまう。#90)。
// 確かめる側 (internal/doctor) も見張らない (docs/decisions/0036)。
func (l Layout) JobAreaDirs(name string) []Placement {
	area := l.JobArea(name)
	place := func(desc, path string) Placement {
		return Placement{Desc: name + " のジョブの" + desc + "を作る", Path: path,
			Owner: l.RunnerUser, Group: l.RunnerGroup, Mode: fs.ModeDir | 0o700}
	}
	return []Placement{
		place("作業領域", area.Root),
		place(" HOME ", area.Home),
		place(" HOME に Documents ", filepath.Join(area.Home, "Documents")),
		place(" HOME に Library ", filepath.Join(area.Home, "Library")),
		place(" TMPDIR ", area.Tmp),
	}
}

// SudoersPlacement は、sudoers の drop-in の場所と、あるべき所有者・権限を返す。
func (l Layout) SudoersPlacement() Placement {
	return Placement{Path: l.SudoersFile, Owner: "root", Group: "wheel", Mode: sudoersMode}
}

// Check は、p.Path を (リンクをたどらずに) 調べた info が、p のとおりかを確かめる。uid は p.Owner の番号、
// gid は p.Group の番号。種類と所有者とグループが同じで、権限が p.Mode より緩くなければよい (厳しい分は誤りにしない)。
func (p Placement) Check(info fs.FileInfo, uid, gid int) error {
	if info.Mode().Type() != p.Mode.Type() {
		return fmt.Errorf("service: %s の種類が想定と違う (%s)", p.Path, info.Mode())
	}
	if got, ok := ownerUID(info); !ok || got != uid {
		return fmt.Errorf("service: %s の所有者が %s でない", p.Path, p.Owner)
	}
	// グループの権限を与えている場所は、グループが違うと、読めるはずの相手が読めないか、読めないはずの相手が読める
	if got, ok := ownerGID(info); !ok || got != gid {
		return fmt.Errorf("service: %s のグループが %s でない", p.Path, p.Group)
	}
	if perm := info.Mode().Perm(); perm&^p.Mode.Perm() != 0 {
		return fmt.Errorf("service: %s の権限が %04o (想定の %04o より緩い)", p.Path, perm, p.Mode.Perm())
	}
	return nil
}

// RunnerDir は名前から決まる、ランナーの既定のディレクトリ。
func (l Layout) RunnerDir(name string) string {
	return filepath.Join(l.RunnersDir, name)
}

// PlistPath はラベルに対応する plist の場所。launchd の慣習どおり <ラベル>.plist にする。
func (l Layout) PlistPath(label string) string {
	return filepath.Join(l.LaunchDaemonsDir, label+".plist")
}

// LogPath はラベルに対応するログの場所 (agent.log・runner.<名前>.log)。
func (l Layout) LogPath(label string) string {
	return filepath.Join(l.LogDir, strings.TrimPrefix(label, LabelPrefix)+".log")
}

// LogPlacement は、ラベルに対応するログファイルの場所と、あるべき所有者・権限 (Manager.PlanInstall が用意するもの)。
// launchd はログを LaunchDaemon の UserName として開くので、そのジョブを動かすユーザーの持ち物にする。
// 管理者が sudo なしで読めるよう、誰でも読める。
func (l Layout) LogPlacement(label string) Placement {
	owner, group := l.User, l.Group
	switch {
	case strings.HasPrefix(label, LabelPrefix+runnerPrefix):
		owner, group = l.RunnerUser, l.RunnerGroup
	case label == UpdateLabel():
		owner, group = "root", "wheel"
	}
	return Placement{Desc: "ログファイルを用意する", Path: l.LogPath(label), Owner: owner, Group: group, Mode: 0o644}
}

// InstalledLabels は、plist が置かれている pochi のサービスのラベルを、名前順に返す。置き場が無ければ空。
func (l Layout) InstalledLabels() ([]string, error) {
	entries, err := os.ReadDir(l.LaunchDaemonsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("service: plist の置き場を読めない: %w", err)
	}
	var labels []string
	for _, entry := range entries {
		label, ok := strings.CutSuffix(entry.Name(), ".plist")
		if ok && strings.HasPrefix(label, LabelPrefix) {
			labels = append(labels, label)
		}
	}
	sort.Strings(labels)
	return labels, nil
}

// updateName は、pochi 本体の更新ジョブのラベルの末尾 (docs/decisions/0045)。
const updateName = "update"

// UpdateLabel は、pochi 本体の更新ジョブ (`pochi update run`) の LaunchDaemon のラベル。
func UpdateLabel() string {
	return LabelPrefix + updateName
}

// UpdateEnvironment は、更新ジョブの中で動いていることを、子のプロセス (取り出した版の `pochi install`) に伝える環境変数。
// install は、これがあれば更新ジョブ自身の LaunchDaemon を入れ直さない (動いている自分を launchd が止めるため)。
const UpdateEnvironment = "POCHI_UPDATE_JOB"

// UpdateJob は、pochi 本体の更新ジョブの LaunchDaemon の定義を返す (docs/decisions/0045)。bin は pochi のバイナリの絶対パス。
// root で動く、pochi の唯一の LaunchDaemon。中身は固定で、_pochi から渡るのは要求の版 (UpdateRequestPath) だけ。
// RunAtLoad も KeepAlive も付けず、`pochi update start` が kickstart したときだけ 1 回動く (動いている間の kickstart は何もしない)。
func (l Layout) UpdateJob(bin string) Job {
	label := UpdateLabel()
	return Job{
		Label:            label,
		ProgramArguments: []string{bin, updateName, "run"},
		UserName:         "root",
		GroupName:        "wheel",
		WorkingDirectory: "/",
		Environment:      l.environment("root", "/var/root", map[string]string{UpdateEnvironment: "1"}),
		LogPath:          l.LogPath(label),
		Umask:            0o022,
		OnDemand:         true,
	}
}

// UpdateRequestPath は、`pochi update start` が要求の版を書き、更新ジョブが読むファイル。
// UpdateResultPath は、更新ジョブが結果を書き、エージェントと `pochi update status` が読むファイル。
// UpdateLockPath は、更新ジョブが重ならないよう握るファイル。
// どれもログの置き場 (LogDir) に置く。root の所有で、隠しユーザーもジョブも中の名前を差し替えられない
// (docs/decisions/0028 の更新中の印と同じ理由)。誰でも読めるので、結果は sudo なしで見られる。
func (l Layout) UpdateRequestPath() string { return filepath.Join(l.LogDir, "update-request") }

// UpdateResultPath は UpdateRequestPath を参照。
func (l Layout) UpdateResultPath() string { return filepath.Join(l.LogDir, "update-result.json") }

// UpdateLockPath は UpdateRequestPath を参照。
func (l Layout) UpdateLockPath() string { return filepath.Join(l.LogDir, "update.lock") }

// AgentLabel はエージェントの LaunchDaemon のラベル。
func AgentLabel() string {
	return LabelPrefix + agentName
}

// runnerNameRE はランナー名に使える文字。ラベルと plist のファイル名に入るので、
// 区切りに使う `.` と `/` を含めない。
var runnerNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// RunnerLabel はランナーの LaunchDaemon のラベル。名前に使えない文字があれば誤り。
func RunnerLabel(name string) (string, error) {
	if !runnerNameRE.MatchString(name) {
		return "", fmt.Errorf("service: ランナー名 %q は使えない (英数字で始まり、英数字・_・- だけの 64 文字まで)", name)
	}
	return LabelPrefix + runnerPrefix + name, nil
}

// ParseTarget は CLI で指す名前 (`agent`・`runner/<名前>`) をラベルに直す。
func ParseTarget(target string) (string, error) {
	if target == agentName {
		return AgentLabel(), nil
	}
	if name, ok := strings.CutPrefix(target, "runner/"); ok {
		return RunnerLabel(name)
	}
	return "", fmt.Errorf("service: 対象 %q が分からない (agent か runner/<名前>)", target)
}

// Target はラベルを CLI で指す名前に戻す。pochi のラベルでなければそのまま返す。
func Target(label string) string {
	rest, ok := strings.CutPrefix(label, LabelPrefix)
	if !ok {
		return label
	}
	if name, ok := strings.CutPrefix(rest, runnerPrefix); ok {
		return "runner/" + name
	}
	return rest
}

// AgentJob は `pochi agent` を動かす LaunchDaemon の定義を返す。bin は pochi のバイナリの絶対パス。
func (l Layout) AgentJob(bin string) Job {
	label := AgentLabel()
	return Job{
		Label:            label,
		ProgramArguments: []string{bin, agentName},
		UserName:         l.User,
		GroupName:        l.Group,
		// 補助グループ (RunnerGroup) を与える。ランナーの印と job hooks の受け口を、グループの権限で読む
		InitGroups:       true,
		WorkingDirectory: l.HomeDir,
		Environment:      l.environment(l.User, l.HomeDir, nil),
		LogPath:          l.LogPath(label),
		Umask:            0o077,
	}
}

// RunnerJob は dir にあるランナー 1 インスタンスを動かす LaunchDaemon の定義を返す。
// dir の中身 (展開と登録) は呼び出す側が用意する。
func (l Layout) RunnerJob(name, dir string) (Job, error) {
	label, err := RunnerLabel(name)
	if err != nil {
		return Job{}, err
	}
	if err := checkTreePath(dir); err != nil {
		return Job{}, err
	}
	area := l.JobArea(name)
	return Job{
		Label: label,
		// 入口は公式に文書化されている run.sh。svc.sh が使う runsvc.sh は `svc.sh install` が
		// 複製して初めてできるファイルなので当てにしない
		ProgramArguments: []string{filepath.Join(dir, "run.sh")},
		// ジョブはエージェントと別のユーザーで動かし、App の秘密鍵や設定を読ませない (docs/decisions/0036)
		UserName:         l.RunnerUser,
		GroupName:        l.RunnerGroup,
		WorkingDirectory: dir,
		// run.sh は RUNNER_MANUALLY_TRAP_SIG があるときだけ SIGTERM を受けてリスナーへ SIGINT を送る。
		// 無いと、launchd が止めるときに実行中のジョブを畳む間が無い
		// HOME と TMPDIR はランナーごとの作業領域。並行するジョブと共有しない (docs/decisions/0040)。
		// CFFIXED_USER_HOME は、HOME を見ない NSHomeDirectory() (JDK の user.home・Swift・Objective-C の道具が使う) にも
		// 同じ場所を返させる。無いとアカウントのホーム (RunnerHomeDir) になり、ランナーをまたいで共有され、片付けられない (#240)
		Environment: l.environment(l.RunnerUser, area.Home, map[string]string{
			"CFFIXED_USER_HOME":        area.Home,
			"TMPDIR":                   area.Tmp,
			"RUNNER_MANUALLY_TRAP_SIG": "1",
		}),
		LogPath: l.LogPath(label),
		// run.sh は「再試行しない」終わり方でも 0 を返す。登録が消えたランナーを launchd が
		// 起こし続けても空回りが軽くて済むよう、間隔を既定の 10 秒より広げる
		ThrottleInterval: 30,
		// 公式の plist と同じ。ジョブが launchd の省電力の絞り込みを受けないようにする
		ProcessType: "Interactive",
		Umask:       0o077,
	}, nil
}

// environment は LaunchDaemon に渡す環境変数。UserName を指定したときに launchd が何を入れるかに
// 頼らず、ランナーとジョブが当てにする値を明示する。
func (l Layout) environment(user, home string, extra map[string]string) map[string]string {
	env := map[string]string{
		"HOME":    home,
		"USER":    user,
		"LOGNAME": user,
		"PATH":    daemonPath,
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

// checkTreePath は、再帰的に所有者と権限を変えてよいパスかを確かめる。
// 絶対パスで、正規化済みで、根から 2 階層以上深いこと (`/` や `/Users` を丸ごと変えないため)。
func checkTreePath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("service: %q は正規化済みの絶対パスでない", path)
	}
	if strings.Count(path, "/") < 2 {
		return fmt.Errorf("service: %q は浅すぎる (根から 2 階層以上にする)", path)
	}
	return nil
}

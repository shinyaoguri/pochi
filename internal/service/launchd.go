package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// domain は LaunchDaemon が入る launchd のドメイン。
const domain = "system"

// Manager はサービスの操作を組み立て、実行する。
// Plan で始まるメソッドはマシンの状態を読むだけで、変えるのは Apply だけ。
type Manager struct {
	Layout Layout
	Cmd    Commander
	// Sleep は待ちに使う。nil なら time.Sleep (テストで待たないために差し替える)。
	Sleep func(time.Duration)
	// CheckBinary は、sudoers で許すバイナリを隠しユーザーが書き換えられないことを確かめる。
	// nil なら CheckSudoersBinary (テストでは、root の所有のバイナリを用意できないので差し替える)。
	CheckBinary func(bin string) error
	// RunnerDirCheck は、CheckRunnerDir の中身。nil なら本物 (ランナーのディレクトリの持ち主と権限を見る)。
	// テストでは、_pochirunner の持ち物のディレクトリを用意できないので差し替える。
	RunnerDirCheck func(ctx context.Context, dir string) error
}

// ErrNotInstalled は、plist が置かれていないサービスを操作しようとしたときに返す。
var ErrNotInstalled = errors.New("service: インストールされていない")

func serviceTarget(label string) string {
	return domain + "/" + label
}

// loaded は、サービスが launchd に読み込まれているかを返す。
func (m *Manager) loaded(ctx context.Context, label string) (bool, []byte, error) {
	out, err := m.Cmd.Run(ctx, []string{launchctlPath, "print", serviceTarget(label)})
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		// 読み込まれていなければ 0 以外で終わる
		return false, nil, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("service: launchctl を実行できない: %w", err)
	}
	return true, out, nil
}

func (m *Manager) installed(label string) (bool, error) {
	_, err := os.Stat(m.Layout.PlistPath(label))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// bootoutSteps は、サービスを launchd から外して、外れ切るのを待つ操作を返す。
// bootout の直後は bootstrap が入出力エラーで失敗することがあるので、待ちを挟む。
func bootoutSteps(label string) []Step {
	return []Step{
		run("サービスを止めて launchd から外す", launchctlPath, "bootout", serviceTarget(label)),
		{
			Kind: StepWaitFail,
			Desc: "launchd から外れるのを待つ",
			Argv: []string{launchctlPath, "print", serviceTarget(label)},
		},
	}
}

func (m *Manager) bootstrapSteps(label string) []Step {
	return []Step{
		// stop が付けた「無効」の印が残っていると bootstrap が失敗するので、先に外す
		run("サービスを有効にする", launchctlPath, "enable", serviceTarget(label)),
		run("サービスを launchd に登録して起動する", launchctlPath, "bootstrap", domain, m.Layout.PlistPath(label)),
	}
}

// PlanInstall は job を LaunchDaemon として登録する操作を返す。
// 同じ内容の plist が置かれていて読み込み済みなら、何も返さない。内容が変わっていれば入れ直す。
func (m *Manager) PlanInstall(ctx context.Context, job Job) ([]Step, error) {
	data, err := job.Plist()
	if err != nil {
		return nil, err
	}
	path := m.Layout.PlistPath(job.Label)
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("service: 置かれている plist を読めない: %w", err)
	}
	same := err == nil && bytes.Equal(current, data)
	isLoaded, _, err := m.loaded(ctx, job.Label)
	if err != nil {
		return nil, err
	}
	logSteps, err := m.logSteps(job)
	if err != nil {
		return nil, err
	}
	if same && isLoaded && len(logSteps) == 0 {
		return nil, nil
	}

	var steps []Step
	if isLoaded {
		steps = append(steps, bootoutSteps(job.Label)...)
	}
	if !same {
		steps = append(steps, Step{
			Kind: StepWriteFile,
			Desc: "LaunchDaemon の plist を置く",
			Path: path,
			Data: data,
		})
	}
	steps = append(steps, logSteps...)
	return append(steps, m.bootstrapSteps(job.Label)...), nil
}

// Reloads は、steps (PlanInstall の結果) が、読み込み済みのサービスを launchd から外すかを返す。
// 外すと、動いているプロセスは止まる (ランナーなら、実行中のジョブが止まる)。
// PlanInstall が外すのは、読み込み済みで、置かれた定義が変わるか、ログファイルを作り直すとき。
func Reloads(steps []Step) bool {
	for _, s := range steps {
		if s.Kind == StepRun && len(s.Argv) >= 2 && s.Argv[0] == launchctlPath && s.Argv[1] == "bootout" {
			return true
		}
	}
	return false
}

// logSteps は、job のログファイルを用意する操作を返す。用意できていれば何も返さない。
//
// ログの置き場は root の所有なので、隠しユーザーはその中の名前を差し替えられない。launchd はログを UserName として
// 開く (docs/decisions/0017 の「実機で確かめたこと」) ので、ファイルは UserName の所有で先に作っておく (#54)。
// 置き場が隠しユーザーの所有だった頃に差し替えられたもの (シンボリックリンク・ほかに名前を持つファイルなど) は、
// 消して作り直す。使えるファイルなら触らない (それまでのログを残す)。
func (m *Manager) logSteps(job Job) ([]Step, error) {
	path := job.LogPath
	info, err := os.Lstat(path)
	state, err := ClassifyLogFile(info, err)
	if err != nil {
		return nil, fmt.Errorf("service: ログファイルを確かめられない: %w", err)
	}
	switch state {
	case LogFileOK:
		return nil, nil
	case LogFileDirectory:
		return nil, fmt.Errorf("service: ログファイルの場所 %s がディレクトリになっている", path)
	case LogFileReplaced:
		steps := []Step{{Kind: StepRemoveFile, Desc: "差し替えられたログファイルを消す", Path: path}}
		return append(steps, m.createLogStep(job)), nil
	}
	return []Step{m.createLogStep(job)}, nil
}

// LogFileState は、LaunchDaemon のログファイルの様子。
type LogFileState int

const (
	// LogFileOK はそのまま使える (通常のファイルで、ほかに名前を持たない)。
	LogFileOK LogFileState = iota
	// LogFileMissing は無い。launchd は作り直さず、ジョブは EX_CONFIG で起動しなくなる (#97)。
	LogFileMissing
	// LogFileReplaced はシンボリックリンク・ほかに名前を持つファイルなどに差し替えられている。
	LogFileReplaced
	// LogFileDirectory はディレクトリになっている。中身があるかもしれないので、pochi は消さない。
	LogFileDirectory
)

// String は、「ログファイル … が」に続ける言い方を返す。
func (s LogFileState) String() string {
	switch s {
	case LogFileOK:
		return "使える"
	case LogFileMissing:
		return "無い"
	case LogFileReplaced:
		return "通常のファイルでない (シンボリックリンクか、ほかに名前を持つ)"
	case LogFileDirectory:
		return "ディレクトリになっている"
	}
	return fmt.Sprintf("LogFileState(%d)", int(s))
}

// Fix は、target (`agent`・`runner/<名前>`) のログファイルがこの様子のときの直し方を返す。使えるなら空。
func (s LogFileState) Fix(target string) string {
	install := "sudo pochi service install " + target
	switch s {
	case LogFileOK:
		return ""
	case LogFileDirectory:
		return "中を確かめて取り除いてから、" + install + " で作り直す"
	}
	return install + " で作り直す"
}

// ClassifyLogFile は、ログファイルを os.Lstat した結果 (info・err) から様子を決める。
// err が「無い」以外の誤りなら、それを返す。
func ClassifyLogFile(info fs.FileInfo, err error) (LogFileState, error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return LogFileMissing, nil
	case err != nil:
		return LogFileOK, err
	case info.IsDir():
		return LogFileDirectory, nil
	case !safeLogFile(info):
		return LogFileReplaced, nil
	}
	return LogFileOK, nil
}

func (m *Manager) createLogStep(job Job) Step {
	return run("ログファイルを用意する", installPath, "-o", job.UserName, "-g", job.GroupName, "-m", "644", os.DevNull, job.LogPath)
}

// safeLogFile は、ログファイルがそのまま使える (通常のファイルで、ほかに名前を持たない) かを返す。
func safeLogFile(info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	n, ok := linkCount(info)
	return ok && n == 1
}

// PlanUninstall は登録を解除する操作を返す。登録されていなければ何も返さない。
// 隠しユーザーとデータ・ログは残す。
func (m *Manager) PlanUninstall(ctx context.Context, label string) ([]Step, error) {
	isLoaded, _, err := m.loaded(ctx, label)
	if err != nil {
		return nil, err
	}
	hasPlist, err := m.installed(label)
	if err != nil {
		return nil, err
	}
	var steps []Step
	if isLoaded {
		steps = append(steps, bootoutSteps(label)...)
	}
	if hasPlist {
		steps = append(steps, Step{
			Kind: StepRemoveFile,
			Desc: "LaunchDaemon の plist を消す",
			Path: m.Layout.PlistPath(label),
		})
	}
	return steps, nil
}

// PlanStart は止めてあるサービスを動かす操作を返す。次の再起動からも自動で動く。
func (m *Manager) PlanStart(ctx context.Context, label string) ([]Step, error) {
	hasPlist, err := m.installed(label)
	if err != nil {
		return nil, err
	}
	if !hasPlist {
		return nil, fmt.Errorf("%w: %s", ErrNotInstalled, Target(label))
	}
	isLoaded, _, err := m.loaded(ctx, label)
	if err != nil {
		return nil, err
	}
	if isLoaded {
		// 読み込み済みなら launchd が面倒を見ている。止まっていたときのために起こすだけ (動いていれば何もしない)
		return []Step{run("サービスを起こす", launchctlPath, "kickstart", serviceTarget(label))}, nil
	}
	return m.bootstrapSteps(label), nil
}

// PlanReregister は、置いてある plist のまま launchd の登録を作り直す操作を返す。動いていれば止まる。
// 止めてあるサービス (無効の印) も動くようになるので、呼ぶ側が先に状態を確かめる。
func (m *Manager) PlanReregister(ctx context.Context, label string) ([]Step, error) {
	hasPlist, err := m.installed(label)
	if err != nil {
		return nil, err
	}
	if !hasPlist {
		return nil, fmt.Errorf("%w: %s", ErrNotInstalled, Target(label))
	}
	isLoaded, _, err := m.loaded(ctx, label)
	if err != nil {
		return nil, err
	}
	var steps []Step
	if isLoaded {
		steps = bootoutSteps(label)
	}
	return append(steps, m.bootstrapSteps(label)...), nil
}

// PlanStop はサービスを止める操作を返す。KeepAlive のサービスは kill しても起こされるので、
// launchd から外す。再起動しても止まったままにするため、無効の印も付ける (PlanStart が外す)。
func (m *Manager) PlanStop(ctx context.Context, label string) ([]Step, error) {
	hasPlist, err := m.installed(label)
	if err != nil {
		return nil, err
	}
	if !hasPlist {
		return nil, fmt.Errorf("%w: %s", ErrNotInstalled, Target(label))
	}
	isLoaded, _, err := m.loaded(ctx, label)
	if err != nil {
		return nil, err
	}
	steps := []Step{run("再起動しても動き出さないよう無効にする", launchctlPath, "disable", serviceTarget(label))}
	if isLoaded {
		steps = append(steps, bootoutSteps(label)...)
	}
	return steps, nil
}

// State はサービスの状態。
type State string

const (
	// StateNotInstalled は plist が無く、launchd にも読み込まれていない。
	StateNotInstalled State = "not-installed"
	// StateStopped は、plist はあるが launchd に読み込まれておらず、launchd の無効の印が付いている
	// (`pochi service stop` で止めた)。OS を再起動しても読み込まれない。
	//
	// 管理者が止めたかどうかの正本は、この無効の印 (`launchctl print-disabled system`) に置く。pochi は別の印を持たない
	// (docs/decisions/0024)。印は launchd の側に残るので、エージェントを起こし直しても同じ判定になる。
	StateStopped State = "stopped"
	// StateNotStarted は、plist はあるが launchd に読み込まれておらず、無効の印も付いていない
	// (plist を書いたあと bootstrap だけが失敗した、disable を付けずに手で bootout した、など)。
	// OS を再起動すれば launchd が読み込むものなので、エージェントのリコンサイルは起こし直す (#145)。
	StateNotStarted State = "not-started"
	// StateRunning はプロセスが動いている。
	StateRunning State = "running"
	// StateWaiting は launchd に読み込まれているがプロセスが動いていない (起こし直しを待っている)。
	StateWaiting State = "waiting"
)

// Status は 1 つのサービスの状態。
type Status struct {
	Label string
	State State
	// PID は動いているプロセスの番号。動いていなければ 0。
	PID int
	// LastExit は launchd が覚えている、前回の終わり方 (`0`・`(never exited)` など)。分からなければ空。
	LastExit string
	// SpawnFailed は、停止中で job state が spawn failed か (launchd が、前回プロセスを起こせなかった)。
	SpawnFailed bool
	// SpawnFailure は停止中で job state が spawn failed のときの前回の終了理由。launchd が理由を残していなければ空。
	SpawnFailure string
	// Log はログファイルの様子。plist が置かれているときだけ調べる。調べられなければ LogFileOK のまま
	// (表示の補助なので、状態そのものを誤りにはしない。確かめるのは pochi doctor の log-files)。
	Log LogFileState
}

// Status はサービスの状態を返す。読むだけで、管理者権限は要らない。
func (m *Manager) Status(ctx context.Context, label string) (Status, error) {
	isLoaded, out, err := m.loaded(ctx, label)
	if err != nil {
		return Status{}, err
	}
	st := Status{State: StateWaiting}
	if isLoaded {
		st = parsePrint(out)
	} else {
		hasPlist, err := m.installed(label)
		if err != nil {
			return Status{}, err
		}
		if !hasPlist {
			return Status{Label: label, State: StateNotInstalled}, nil
		}
		// 止めたものか、起動していないだけかは、launchd の無効の印で決める (#145)
		disabled, err := m.disabled(ctx, label)
		if err != nil {
			return Status{}, err
		}
		st.State = StateNotStarted
		if disabled {
			st.State = StateStopped
		}
	}
	st.Label = label
	info, err := os.Lstat(m.Layout.LogPath(label))
	if log, err := ClassifyLogFile(info, err); err == nil {
		st.Log = log
	}
	return st, nil
}

// disabled は、label に launchd の無効の印が付いているかを返す (`launchctl print-disabled system`)。
// 印は PlanStop が付け、PlanInstall・PlanStart が外す。読むだけで、管理者権限は要らないはず (実機での確認は
// docs/guide/real-machine-check.md)。実行できない・出力を読めないときは誤りを返す。
func (m *Manager) disabled(ctx context.Context, label string) (bool, error) {
	argv := []string{launchctlPath, "print-disabled", domain}
	out, err := m.Cmd.Run(ctx, argv)
	if err != nil {
		return false, fmt.Errorf("service: launchd の無効の印を読めない (%s): %w", Quote(argv), err)
	}
	disabled, err := parseDisabled(out, label)
	if err != nil {
		return false, fmt.Errorf("service: launchd の無効の印を読めない (%s): %w", Quote(argv), err)
	}
	return disabled, nil
}

// parseDisabled は `launchctl print-disabled system` の出力から、label に無効の印が付いているかを拾う。
//
//	disabled services = {
//		"<ラベル>" => disabled
//		"<ラベル>" => enabled
//	}
//
// 値は、新しい macOS では disabled / enabled、古い macOS では true / false なので、どちらも受ける。
// 一覧に無いラベルは、印が付いていない (pochi の plist は Disabled を書かないので、launchd の既定では有効)。
// 見出しの無い出力と、読めない値は誤りにする。止めたものを起動していないと取り違えて起こし直さないため。
func parseDisabled(out []byte, label string) (bool, error) {
	key := `"` + label + `"`
	found, in := false, false
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !in {
			if strings.HasPrefix(line, "disabled services = {") {
				found, in = true, true
			}
			continue
		}
		if line == "}" {
			// 無効の一覧はここまで。あとに続く別の一覧は読まない
			break
		}
		name, value, ok := strings.Cut(line, " => ")
		if !ok || name != key {
			continue
		}
		switch value {
		case "disabled", "true":
			return true, nil
		case "enabled", "false":
			return false, nil
		}
		return false, fmt.Errorf("%s の値 %q を読めない", label, value)
	}
	if !found {
		return false, errors.New("無効の一覧 (disabled services) が出力に無い")
	}
	return false, nil
}

// parsePrint は `launchctl print system/<ラベル>` の出力から状態を拾う。
// この出力は安定した形式だと約束されていないので、拾えなかった項目は空のままにし、誤りにはしない。
func parsePrint(out []byte) Status {
	st := Status{State: StateWaiting}
	var stopped, spawnFailed bool
	var reason string
	for _, line := range strings.Split(string(out), "\n") {
		// 最上位の項目はタブ 1 つ。入れ子の辞書にも同じ名前の項目があるが、タブが残るのでキーが一致しない
		rest, ok := strings.CutPrefix(line, "\t")
		if !ok {
			continue
		}
		key, value, ok := strings.Cut(rest, " = ")
		if !ok {
			continue
		}
		switch key {
		case "state":
			stopped = value == "not running"
			if value == "running" {
				st.State = StateRunning
			}
		case "pid":
			st.PID, _ = strconv.Atoi(value)
		case "last exit code":
			st.LastExit = value
		case "last exit reason":
			reason = value
		case "job state":
			spawnFailed = value == "spawn failed"
		}
	}
	// 起動途中 (xpcproxy) にも前回の失敗が残る。
	if stopped && st.PID == 0 && spawnFailed {
		st.SpawnFailed, st.SpawnFailure = true, reason
	}
	return st
}

// Labels は plist が置かれている pochi のサービスのラベルを、名前順に返す。
func (m *Manager) Labels() ([]string, error) {
	return m.Layout.InstalledLabels()
}

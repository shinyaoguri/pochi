package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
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

// logSteps は、job のログファイルを用意する操作を返す。用意できていれば何も返さない。
//
// ログの置き場は root の所有なので、隠しユーザーはその中の名前を差し替えられない。launchd がログを
// root と UserName のどちらで開いても書けるよう、ファイルは UserName の所有で先に作っておく (#54)。
// 置き場が隠しユーザーの所有だった頃に差し替えられたもの (シンボリックリンク・ほかに名前を持つファイルなど) は、
// 消して作り直す。ファイルの中身 (それまでのログ) は残す。
func (m *Manager) logSteps(job Job) ([]Step, error) {
	path := job.LogPath
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("service: ログファイルを確かめられない: %w", err)
	case safeLogFile(info):
		return nil, nil
	default:
		if info.IsDir() {
			return nil, fmt.Errorf("service: ログファイルの場所 %s がディレクトリになっている", path)
		}
		steps := []Step{{Kind: StepRemoveFile, Desc: "差し替えられたログファイルを消す", Path: path}}
		return append(steps, m.createLogStep(job)), nil
	}
	return []Step{m.createLogStep(job)}, nil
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
	// StateStopped は plist はあるが launchd に読み込まれていない (stop した)。
	StateStopped State = "stopped"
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
}

// Status はサービスの状態を返す。読むだけで、管理者権限は要らない。
func (m *Manager) Status(ctx context.Context, label string) (Status, error) {
	isLoaded, out, err := m.loaded(ctx, label)
	if err != nil {
		return Status{}, err
	}
	if !isLoaded {
		hasPlist, err := m.installed(label)
		if err != nil {
			return Status{}, err
		}
		state := StateNotInstalled
		if hasPlist {
			state = StateStopped
		}
		return Status{Label: label, State: state}, nil
	}
	st := parsePrint(out)
	st.Label = label
	return st, nil
}

// parsePrint は `launchctl print system/<ラベル>` の出力から状態を拾う。
// この出力は安定した形式だと約束されていないので、拾えなかった項目は空のままにし、誤りにはしない。
func parsePrint(out []byte) Status {
	st := Status{State: StateWaiting}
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
			if value == "running" {
				st.State = StateRunning
			}
		case "pid":
			st.PID, _ = strconv.Atoi(value)
		case "last exit code":
			st.LastExit = value
		}
	}
	return st
}

// Labels は plist が置かれている pochi のサービスのラベルを、名前順に返す。
func (m *Manager) Labels() ([]string, error) {
	entries, err := os.ReadDir(m.Layout.LaunchDaemonsDir)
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

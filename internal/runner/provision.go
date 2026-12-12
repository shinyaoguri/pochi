package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/jobhook"
)

// MarkerName は、pochi が作ったランナーのディレクトリに置く印のファイル名。
// これがあるディレクトリだけを pochi のランナーとして扱い、無いものには触れない (docs/decisions/0020)。
const MarkerName = ".pochi-runner.json"

// DirMode と MarkerMode は、ランナーのディレクトリと印の権限。持ち主はランナーのユーザーで、グループ (メンバーは
// エージェントのユーザー) が印を読める。ほかの中身は展開したときの権限 (グループには与えない) のまま (docs/decisions/0036)。
const (
	DirMode    = 0o750
	MarkerMode = 0o640
)

// markerVersion は印の書式の版。読めない版の印は誤りにする (知らない書式のランナーを勝手に消さない)。
const markerVersion = 1

// marker は印の中身。リコンサイルが設定と比べる項目 (scope・group・labels) を、登録したときの値で持つ。
type marker struct {
	Version       int      `json:"version"`
	Name          string   `json:"name"`
	MachineID     string   `json:"machine_id"`
	Scope         string   `json:"scope"`
	Group         string   `json:"group"`
	Labels        []string `json:"labels"`
	RunnerVersion string   `json:"runner_version"`
	// Registered は config.sh による登録が済んだか。false なら、登録の途中で止まった作りかけ。
	Registered bool `json:"registered"`
}

// provision は、展開したランナーのディレクトリに pochi が置くものを置く。
//
// Add が、展開のあと・config.sh の前に 1 回だけ呼ぶ。ランナーのディレクトリへ pochi が足すものは
// ここに集める: 印と、job hooks のスクリプトを指す `.env` の 2 行 (docs/decisions/0018)。
// config.sh は既にある `.env` に足りない行を足すだけなので、先に置いてよい。
//
// hook のスクリプトそのものは、ランナーのディレクトリの外 (Layout.HooksDir) に、エージェントのユーザーの持ち物として置く
// (Add。全ランナーで共有する)。受け口のディレクトリは init とエージェントが作る。無い間、hook は何も書かずに終わる。
func (m *Manager) provision(inst Instance) error {
	// 印を最初に置く。このあとで止まっても、pochi が作ったディレクトリだと分かり、Remove で片付けられる
	if err := writeMarker(inst); err != nil {
		return err
	}
	// スクリプトそのものは Add が先に置いてある (ランナーのユーザーはスクリプトの置き場に書けない)
	scripts := jobhook.ScriptPaths(m.Layout.HooksDir)
	if _, err := jobhook.WriteEnv(filepath.Join(inst.Dir, envFileName), scripts); err != nil {
		return fmt.Errorf("runner: job hooks を置けない: %w", err)
	}
	return nil
}

// envFileName は、actions/runner が起動時に読む環境変数のファイル (ランナーのディレクトリの直下)。
const envFileName = ".env"

// inboxFiles は、name のランナーの hook が受け口に作るファイル (本体と、退かした 1 世代。docs/decisions/0018)。
func (m *Manager) inboxFiles(name string) []string {
	base := filepath.Join(m.Layout.HookInboxDir, name+".jsonl")
	return []string{base, base + ".1"}
}

// removeInbox は、消したランナーの受け口のファイルを片付ける。無ければ何もしない。
func (m *Manager) removeInbox(name string) error {
	var errs []error
	for _, path := range m.inboxFiles(name) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writeMarker は inst の印を inst.Dir に書く (一時ファイルに書いてから rename する)。
func writeMarker(inst Instance) error {
	labels := inst.Labels
	if labels == nil {
		labels = []string{}
	}
	data, err := json.MarshalIndent(marker{
		Version:       markerVersion,
		Name:          inst.Name,
		MachineID:     inst.MachineID,
		Scope:         string(inst.Scope),
		Group:         inst.Group,
		Labels:        labels,
		RunnerVersion: inst.RunnerVersion,
		Registered:    inst.Registered,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("runner: 印を書けない: %w", err)
	}
	tmp, err := os.CreateTemp(inst.Dir, MarkerName+".*")
	if err != nil {
		return fmt.Errorf("runner: 印を書けない: %w", err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	// エージェントのユーザーが、グループの権限で読む (docs/decisions/0036)
	err = tmp.Chmod(MarkerMode)
	if err == nil {
		_, err = tmp.Write(append(data, '\n'))
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(inst.Dir, MarkerName))
	}
	if err != nil {
		return fmt.Errorf("runner: 印を書けない: %w", err)
	}
	return nil
}

// readMarker は dir の印を読む。印が無ければ ErrNotManaged を返す。
func readMarker(dir string) (Instance, error) {
	path := filepath.Join(dir, MarkerName)
	// リンクはたどらない。印は pochi が通常のファイルとして書く
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Instance{}, fmt.Errorf("%w: %s", ErrNotManaged, dir)
	}
	if err != nil {
		return Instance{}, fmt.Errorf("runner: 印を読めない: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Instance{}, fmt.Errorf("runner: 印 %s が通常のファイルでない", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Instance{}, fmt.Errorf("runner: 印を読めない: %w", err)
	}
	var mk marker
	if err := json.Unmarshal(data, &mk); err != nil {
		return Instance{}, fmt.Errorf("runner: 印 %s を解釈できない: %w", path, err)
	}
	if mk.Version != markerVersion {
		return Instance{}, fmt.Errorf("runner: 印 %s の版 %d には対応していない", path, mk.Version)
	}
	// ディレクトリを写したり名前を変えたりした跡。別のランナーの登録を消さないよう、誤りにする
	if mk.Name != filepath.Base(dir) {
		return Instance{}, fmt.Errorf("runner: 印 %s の名前 %q がディレクトリの名前と違う", path, mk.Name)
	}
	return Instance{
		Name:          mk.Name,
		MachineID:     mk.MachineID,
		Scope:         config.Scope(mk.Scope),
		Group:         mk.Group,
		Labels:        mk.Labels,
		RunnerVersion: mk.RunnerVersion,
		Registered:    mk.Registered,
		Dir:           dir,
	}, nil
}

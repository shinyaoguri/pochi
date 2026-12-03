package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/shinyaoguri/pochi/internal/config"
)

// MarkerName は、pochi が作ったランナーのディレクトリに置く印のファイル名。
// これがあるディレクトリだけを pochi のランナーとして扱い、無いものには触れない (docs/decisions/0020)。
const MarkerName = ".pochi-runner.json"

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
// ここに集める。job hooks のスクリプトと `.env` (internal/jobhook の Install・WriteEnv。#12) も
// ここで置く。config.sh は既にある `.env` に足りない行を足すだけなので、先に置いてよい。
func provision(inst Instance) error {
	// 印を最初に置く。このあとで止まっても、pochi が作ったディレクトリだと分かり、Remove で片付けられる
	return writeMarker(inst)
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
	_, err = tmp.Write(append(data, '\n'))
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

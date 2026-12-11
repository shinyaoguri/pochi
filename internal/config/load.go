package config

import (
	"errors"
	"io/fs"
	"os"
	"sort"
)

// LoadDir は設定リポジトリのディレクトリ dir を検査し、通れば設定を返す (Load を os.DirFS(dir) で呼ぶ)。
func LoadDir(dir string) (*Config, error) {
	// ディレクトリが無いときは「pochi.yaml が無い」ではなく、そのまま読み込みの失敗として返す
	if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	return Load(os.DirFS(dir))
}

// Load は設定リポジトリ 1 リビジョン分 (fsys の直下が設定リポジトリの直下) を検査し、通れば設定を返す。
//
// 検査するのは pochi.yaml のスキーマと、pochi.yaml と display/ 配下の秘密情報らしき文字列。
// display/ の書式は表示側のものなので解釈しない (docs/decisions/0012)。display/ は無くてもよい。
// エージェントの同期も使うので、パックの書式の検査 (internal/displaypack。pochi validate だけが呼ぶ) をここに足さない
// (docs/decisions/0030)。
//
// 設定に問題があるときの error は Problems (errors.As で取り出せる)。それ以外の error は読み込みの失敗。
func Load(fsys fs.FS) (*Config, error) {
	var problems Problems

	cfg, ps, err := loadFile(fsys)
	if err != nil {
		return nil, err
	}
	problems = append(problems, ps...)

	ps, err = scanDisplay(fsys)
	if err != nil {
		return nil, err
	}
	problems = append(problems, ps...)

	if len(problems) > 0 {
		return nil, problems
	}
	return cfg, nil
}

// loadFile は pochi.yaml を読んで検証する。
func loadFile(fsys fs.FS) (*Config, Problems, error) {
	info, err := fs.Lstat(fsys, FileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Problems{{File: FileName, Message: "ファイルがありません (設定リポジトリの直下に置いてください)"}}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, Problems{{File: FileName, Message: "通常のファイルではありません (シンボリックリンクやディレクトリは使えません)"}}, nil
	}
	data, err := fs.ReadFile(fsys, FileName)
	if err != nil {
		return nil, nil, err
	}
	problems := ScanSecrets(FileName, data)
	cfg, ps := Parse(data)
	return cfg, append(problems, ps...), nil
}

// scanDisplay は display/ 配下のすべてのファイルに、秘密情報の検査だけをかける。
func scanDisplay(fsys fs.FS) (Problems, error) {
	info, err := fs.Lstat(fsys, DisplayDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return Problems{{File: DisplayDir, Message: "ディレクトリではありません"}}, nil
	}

	var problems Problems
	err = fs.WalkDir(fsys, DisplayDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return nil
		case !entry.Type().IsRegular():
			// リンク先は設定リポジトリの外かもしれず、検査も配信もできない
			problems = append(problems, Problem{File: path, Message: "通常のファイルではありません (display/ にシンボリックリンクなどは置けません)"})
			return nil
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		problems = append(problems, ScanSecrets(path, data)...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return problems, nil
}

// sortByLine は問題を行の順に並べる (行の分からないものが先)。
func sortByLine(problems Problems) {
	sort.SliceStable(problems, func(i, j int) bool { return problems[i].Line < problems[j].Line })
}

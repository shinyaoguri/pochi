package runner

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// binDirName は、ランナーのディレクトリの中の、actions/runner の本体の置き場。
const binDirName = "bin"

// InstalledVersion は、inst に今入っている actions/runner の版を返す。読むだけで、ランナーの中のものは実行しない
// (root で呼ばれても、隠しユーザーが書き換えられるファイルを root として動かさないため)。
//
// ランナーは自分で更新するので、印の版 (導入したときの版) だけでは分からない。更新は、新しい版を `bin.<版>` に置き、
// `bin` をそこへのシンボリックリンクに替える (actions/runner の update.sh.template)。この作りは文書化されて
// いないので、知らない形なら推測せずに誤りにする。
func (m *Manager) InstalledVersion(inst Instance) (string, error) {
	path := filepath.Join(inst.Dir, binDirName)
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("runner: %s の版を調べられない: %w", inst.Name, err)
	}
	version := inst.RunnerVersion
	switch info.Mode().Type() {
	case fs.ModeDir: // 展開したまま。まだ更新していない
	case fs.ModeSymlink:
		target, err := os.Readlink(path)
		if err != nil {
			return "", fmt.Errorf("runner: %s の版を調べられない: %w", inst.Name, err)
		}
		version = strings.TrimPrefix(filepath.Base(target), binDirName+".")
	default:
		version = ""
	}
	if !versionRE.MatchString(version) {
		return "", fmt.Errorf("runner: %s の版が分からない (%s が知らない形になっている)", inst.Name, path)
	}
	return version, nil
}

// OlderVersion は、版 a (`2.338.2` の形) が b より古いかを返す。どちらかが版の形でなければ誤り。
func OlderVersion(a, b string) (bool, error) {
	va, err := parseVersion(a)
	if err != nil {
		return false, err
	}
	vb, err := parseVersion(b)
	if err != nil {
		return false, err
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] < vb[i], nil
		}
	}
	return false, nil
}

func parseVersion(s string) (v [3]int, err error) {
	if !versionRE.MatchString(s) {
		return v, fmt.Errorf("runner: %q を版として読めない", s)
	}
	for i, part := range strings.Split(s, ".") {
		if v[i], err = strconv.Atoi(part); err != nil {
			return v, fmt.Errorf("runner: %q を版として読めない", s)
		}
	}
	return v, nil
}

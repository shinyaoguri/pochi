package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// rmPath は、置き場を片付けるときに使う rm。
const rmPath = "/bin/rm"

// PlanInstallBinary は、src にある pochi のバイナリを Layout.BinPath へ root の所有で置く操作を返す (docs/decisions/0028)。
// 同じ内容が置かれていれば何も返さない。読むだけで、マシンの状態は変えない。
//
// 置くのは `install -S` (一時ファイルに書いてから rename する) なので、動いているエージェントが読んでいる途中の
// バイナリを壊さない。置き場のディレクトリは、無いときだけ作る (既にあるものの所有者は変えない。
// 管理者の所有だった場合は、sudoers の検査 (CheckSudoersBinary) が init で止める)。
func (m *Manager) PlanInstallBinary(src string) ([]Step, error) {
	dst := m.Layout.BinPath
	if !filepath.IsAbs(src) || !filepath.IsAbs(dst) {
		return nil, fmt.Errorf("service: バイナリの場所 %q・%q が絶対パスでない", src, dst)
	}
	want, err := os.ReadFile(src)
	if err != nil {
		return nil, fmt.Errorf("service: 置く pochi (%s) を読めない: %w", src, err)
	}
	if info, err := os.Lstat(dst); err == nil && info.Mode().IsRegular() {
		if have, err := os.ReadFile(dst); err == nil && bytes.Equal(have, want) && info.Mode().Perm() == 0o755 {
			if uid, ok := ownerUID(info); ok && uid == 0 {
				return nil, nil
			}
		}
	}

	var steps []Step
	dir := filepath.Dir(dst)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		steps = append(steps, run("バイナリの置き場を作る", installPath, "-d", "-o", "root", "-g", "wheel", "-m", "755", dir))
	} else if err != nil {
		return nil, fmt.Errorf("service: %s を確かめられない: %w", dir, err)
	}
	return append(steps, run("pochi を root の所有で置く (一時ファイルに書いてから置き換える)",
		installPath, "-S", "-o", "root", "-g", "wheel", "-m", "755", src, dst)), nil
}

// PlanRestart は、読み込まれているサービスを起こし直す操作を返す (置き換えたバイナリを読ませる)。
// 読み込まれていなければ何も返さない。
func (m *Manager) PlanRestart(ctx context.Context, label string) ([]Step, error) {
	isLoaded, _, err := m.loaded(ctx, label)
	if err != nil || !isLoaded {
		return nil, err
	}
	return []Step{run("サービスを起こし直す", launchctlPath, "kickstart", "-k", serviceTarget(label))}, nil
}

// PlanTeardown は、PlanSetup と PlanInstallBinary が用意したものを消す操作を返す (`pochi uninstall`。docs/decisions/0028):
// データの根 (ランナー・秘密鍵・設定の写しを含む)、ログの置き場、隠しユーザーとグループ、pochi のバイナリ。
// LaunchDaemon と sudoers は含めない (先に PlanUninstall・PlanRemoveSudoers で外す)。無いものは飛ばす。
func (m *Manager) PlanTeardown(ctx context.Context) ([]Step, error) {
	l := m.Layout
	var steps []Step
	for _, dir := range []struct{ desc, path string }{
		{"データの根 (ランナー・秘密鍵・設定の写し) を消す", l.DataDir},
		{"ログの置き場を消す", l.LogDir},
	} {
		if err := checkRemovable(dir.path); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(dir.path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		// rm -R はシンボリックリンクをたどらない (隠しユーザーが中に置いたリンクの先は消さない)
		steps = append(steps, run(dir.desc, rmPath, "-R", "-f", "--", dir.path))
	}

	users, err := m.listIDs(ctx, "/Users", "UniqueID")
	if err != nil {
		return nil, err
	}
	groups, err := m.listIDs(ctx, "/Groups", "PrimaryGroupID")
	if err != nil {
		return nil, err
	}
	// ランナーのユーザーから消す (エージェントのユーザーは、ランナーのグループのメンバー)。作った順の逆
	accounts := l.accounts()
	slices.Reverse(accounts)
	for _, a := range accounts {
		if _, ok := users[a.user]; ok {
			steps = append(steps, run("隠しユーザー "+a.user+" を消す", dsclPath, ".", "-delete", "/Users/"+a.user))
		}
		if _, ok := groups[a.group]; ok {
			steps = append(steps, run("グループ "+a.group+" を消す", dsclPath, ".", "-delete", "/Groups/"+a.group))
		}
	}

	if info, err := os.Lstat(l.BinPath); err == nil {
		// 置いたもの (root の所有の通常のファイル) だけを消す。同じ場所に別の手段で入れたものには触れない
		if uid, ok := ownerUID(info); ok && uid == 0 && info.Mode().IsRegular() {
			steps = append(steps, Step{Kind: StepRemoveFile, Desc: "pochi のバイナリを消す", Path: l.BinPath})
		}
	}
	return steps, nil
}

// checkRemovable は、丸ごと消す置き場が、根や浅すぎる場所を指していないことを確かめる (Layout の取り違えへの備え)。
func checkRemovable(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) || clean != path || strings.Count(clean, "/") < 2 {
		return fmt.Errorf("service: %q は丸ごと消す置き場として浅すぎる", path)
	}
	return nil
}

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
	return append(steps, m.placeBinary("pochi を root の所有で置く", src)...), nil
}

// placeBinary は、src を BinPath へ root の所有で置く操作を返す。隣の一時ファイル (StagingBinPath) に持ち主と権限を付けて書いてから、
// mv (rename) で名前を付け替える。BinPath は、置き換えの最中も古いか新しいかのどちらかの、実行できる pochi を指す。
//
// job hooks はジョブの実行中にも BinPath の pochi を起こすので (`pochi job-clean`)、ここが途切れるとジョブが止まる (docs/decisions/0061)。
// macOS の `install -S` は、一時ファイルの名前を付け替えてから持ち主と権限を付けるので、その間は 0600 で、ジョブのユーザーは起こせない。
func (m *Manager) placeBinary(desc, src string) []Step {
	staging := m.Layout.StagingBinPath()
	return []Step{
		run(desc+" (隣の一時ファイルに、持ち主と権限を付けて書く)", installPath, "-o", "root", "-g", "wheel", "-m", "755", src, staging),
		run(desc+" (一時ファイルの名前を付け替えて置き換える)", mvPath, "-f", staging, m.Layout.BinPath),
	}
}

// PlanKeepPrevious は、いま BinPath にある pochi を PreviousBinPath へ写す操作を返す (更新に失敗したら戻すため)。
// 写した先は root の所有にする。BinPath に通常のファイルが無ければ (初めて置くとき) 何も返さない。
func (m *Manager) PlanKeepPrevious() ([]Step, error) {
	info, err := os.Lstat(m.Layout.BinPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("service: %s を確かめられない: %w", m.Layout.BinPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	return []Step{run("直前の版を残す (更新した版が動かなければ戻す)",
		installPath, "-S", "-o", "root", "-g", "wheel", "-m", "755", m.Layout.BinPath, m.Layout.PreviousBinPath())}, nil
}

// PlanRestorePrevious は、PreviousBinPath に残した pochi を BinPath へ戻す操作を返す。残っていなければ何も返さない。
// 戻したものは root が実行するので、sudoers で許すバイナリと同じく、隠しユーザーが書き換えられないことを確かめる。
func (m *Manager) PlanRestorePrevious() ([]Step, error) {
	prev := m.Layout.PreviousBinPath()
	if _, err := os.Lstat(prev); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("service: %s を確かめられない: %w", prev, err)
	}
	check := m.CheckBinary
	if check == nil {
		check = CheckSudoersBinary
	}
	if err := check(prev); err != nil {
		return nil, fmt.Errorf("service: 直前の版 %s を戻せない: %w", prev, err)
	}
	return m.placeBinary("直前の版に戻す", prev), nil
}

// rootRegular は、path が root の所有の通常のファイルかを返す。無ければ false。
func rootRegular(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("service: %s を確かめられない: %w", path, err)
	}
	uid, ok := ownerUID(info)
	return ok && uid == 0 && info.Mode().IsRegular(), nil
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

	// 置いたもの (root の所有の通常のファイル) だけを消す。同じ場所に別の手段で入れたものには触れない
	for _, bin := range []struct{ desc, path string }{
		{"pochi のバイナリを消す", l.BinPath},
		{"更新の前に残した pochi のバイナリを消す", l.PreviousBinPath()},
		{"置き換えの途中で残った pochi の一時ファイルを消す", l.StagingBinPath()},
	} {
		if ok, _ := rootRegular(bin.path); ok {
			steps = append(steps, Step{Kind: StepRemoveFile, Desc: bin.desc, Path: bin.path})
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

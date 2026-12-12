package service

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
)

// 実行するコマンドは絶対パスで呼ぶ。root で動かすので、PATH に置かれた同名のものを拾わないようにする。
const (
	dsclPath      = "/usr/bin/dscl"
	launchctlPath = "/bin/launchctl"
	installPath   = "/usr/bin/install"
	chownPath     = "/usr/sbin/chown"
	chmodPath     = "/bin/chmod"
	mkdirPath     = "/bin/mkdir"
	// dseditgroupPath はグループのメンバーを足すのに使う。dscl の -append と違い、既にいるメンバーを重ねて書かない
	dseditgroupPath = "/usr/sbin/dseditgroup"
)

// 隠しユーザーの UID・GID を探す範囲。500 未満はログイン画面に出ない。
// Apple の予約 (200 番台から 300 番台の前半へ伸びている) と、Nix のビルドユーザー (351〜) から離す
// (docs/decisions/0017)。
const (
	MinID = 450
	MaxID = 499
)

// ParseIDs は `dscl . -list /Users UniqueID` (または /Groups PrimaryGroupID) の出力を、名前から番号への対応に直す。
func ParseIDs(out []byte) (map[string]int, error) {
	ids := map[string]int{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("service: dscl の出力を読めない: %q", line)
		}
		id, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, fmt.Errorf("service: dscl の出力を読めない: %q", line)
		}
		ids[fields[0]] = id
	}
	return ids, nil
}

// ParseMembers は `dscl . -list /Groups GroupMembership` の出力を、グループ名からメンバーの名前への対応に直す。
// メンバーのいないグループは、名前だけの行になる。
func ParseMembers(out []byte) map[string][]string {
	members := map[string][]string{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		members[fields[0]] = append(members[fields[0]], fields[1:]...)
	}
	return members
}

// account は、pochi が作る隠しユーザー 1 つ。
type account struct {
	user, group, home, realName string
}

// accounts は、エージェントとランナー (= ジョブ) の隠しユーザーを、作る順に返す (docs/decisions/0036)。
func (l Layout) accounts() []account {
	return []account{
		{user: l.User, group: l.Group, home: l.HomeDir, realName: "pochi agent"},
		{user: l.RunnerUser, group: l.RunnerGroup, home: l.RunnerHomeDir, realName: "pochi runner"},
	}
}

// PlanUser は、隠しユーザー 2 つ (エージェントの User とランナーの RunnerUser) とそのグループを作り、
// User を RunnerGroup のメンバーにする操作を返す。そろっていれば何も返さない。
// users と groups は、いまあるユーザー・グループの名前から番号への対応 (ParseIDs の結果)、
// members はグループのメンバー (ParseMembers の結果)。
func PlanUser(l Layout, users, groups map[string]int, members map[string][]string) ([]Step, error) {
	// 同じ計画の中で 2 つ目のユーザーに同じ番号を渡さないよう、決めた番号を足しながら探す
	usedUsers, usedGroups := maps.Clone(users), maps.Clone(groups)
	var steps []Step
	for _, a := range l.accounts() {
		more, err := planAccount(a, usedUsers, usedGroups)
		if err != nil {
			return nil, err
		}
		steps = append(steps, more...)
	}
	if !slices.Contains(members[l.RunnerGroup], l.User) {
		steps = append(steps, run(l.User+" を "+l.RunnerGroup+" のグループに入れる (ランナーの印と job hooks の受け口を読む)",
			dseditgroupPath, "-o", "edit", "-a", l.User, "-t", "user", l.RunnerGroup))
	}
	return steps, nil
}

// planAccount は隠しユーザー a とそのグループを作る操作を返し、使った番号を users・groups に足す。
// どちらも既にあれば何も返さない。
func planAccount(a account, users, groups map[string]int) ([]Step, error) {
	_, hasUser := users[a.user]
	gid, hasGroup := groups[a.group]
	if hasUser && hasGroup {
		return nil, nil
	}
	if hasUser {
		// 作りかけか、手で触られた状態。ユーザーの PrimaryGroupID を知らないままグループを足すと食い違う
		return nil, fmt.Errorf("service: ユーザー %s はあるのにグループ %s が無い。どちらかを手で直してから実行し直す", a.user, a.group)
	}

	id, err := freeID(users, groups)
	if err != nil {
		return nil, err
	}
	var steps []Step
	if !hasGroup {
		gid = id
		groups[a.group] = gid
		group := "/Groups/" + a.group
		steps = append(steps,
			run("グループ "+a.group+" を作る", dsclPath, ".", "-create", group),
			run("グループの GID を決める", dsclPath, ".", "-create", group, "PrimaryGroupID", strconv.Itoa(gid)),
			run("グループをパスワードで使えなくする", dsclPath, ".", "-create", group, "Password", "*"),
		)
	}
	users[a.user] = id
	user := "/Users/" + a.user
	steps = append(steps,
		run("隠しユーザー "+a.user+" を作る", dsclPath, ".", "-create", user),
		run("ユーザーの UID を決める (500 未満はログイン画面に出ない)", dsclPath, ".", "-create", user, "UniqueID", strconv.Itoa(id)),
		run("ユーザーのグループを決める", dsclPath, ".", "-create", user, "PrimaryGroupID", strconv.Itoa(gid)),
		run("ユーザーのホームを決める", dsclPath, ".", "-create", user, "NFSHomeDirectory", a.home),
		run("ログインシェルを無効にする", dsclPath, ".", "-create", user, "UserShell", "/usr/bin/false"),
		run("表示名を付ける", dsclPath, ".", "-create", user, "RealName", a.realName),
		run("パスワードでログインできなくする", dsclPath, ".", "-create", user, "Password", "*"),
		run("ユーザーを一覧から隠す", dsclPath, ".", "-create", user, "IsHidden", "1"),
	)
	return steps, nil
}

// freeID は、ユーザーにもグループにも使われていない番号を MinID から順に探す。
// UID と GID を同じ番号にそろえるため、両方で空いているものだけを選ぶ。
func freeID(users, groups map[string]int) (int, error) {
	used := map[int]bool{}
	for _, id := range users {
		used[id] = true
	}
	for _, id := range groups {
		used[id] = true
	}
	for id := MinID; id <= MaxID; id++ {
		if !used[id] {
			return id, nil
		}
	}
	return 0, fmt.Errorf("service: %d〜%d に空いている UID・GID が無い", MinID, MaxID)
}

// PlanSetup は、サービスを入れる前に要るもの (隠しユーザーと、pochi のディレクトリ) をそろえる操作を返す。
// いまあるユーザーとグループ、ジョブのホームのフォルダがあるかを読むだけで、マシンの状態は変えない。
func (m *Manager) PlanSetup(ctx context.Context) ([]Step, error) {
	users, err := m.listIDs(ctx, "/Users", "UniqueID")
	if err != nil {
		return nil, err
	}
	groups, err := m.listIDs(ctx, "/Groups", "PrimaryGroupID")
	if err != nil {
		return nil, err
	}
	out, err := m.Cmd.Run(ctx, []string{dsclPath, ".", "-list", "/Groups", "GroupMembership"})
	if err != nil {
		return nil, fmt.Errorf("service: グループのメンバーの一覧を取れない: %w", err)
	}
	steps, err := PlanUser(m.Layout, users, groups, ParseMembers(out))
	if err != nil {
		return nil, err
	}
	steps = append(steps, dirSteps(m.Layout)...)
	return append(steps, runnerHomeSteps(m.Layout)...), nil
}

func (m *Manager) listIDs(ctx context.Context, path, key string) (map[string]int, error) {
	out, err := m.Cmd.Run(ctx, []string{dsclPath, ".", "-list", path, key})
	if err != nil {
		return nil, fmt.Errorf("service: %s の一覧を取れない: %w", path, err)
	}
	return ParseIDs(out)
}

// dirSteps は pochi のディレクトリを作り、所有者と権限をそろえる操作を返す。
// install -d は既にあるディレクトリにも所有者と権限を当て直すので、毎回入れてよい。
func dirSteps(l Layout) []Step {
	var steps []Step
	for _, d := range l.Dirs() {
		steps = append(steps, run(d.Desc, installPath, "-d", "-o", d.Owner, "-g", d.Group,
			"-m", strconv.FormatUint(uint64(d.Mode.Perm()), 8), d.Path))
	}
	return steps
}

// runnerHomeSteps は、ジョブのホームのフォルダ (Layout.RunnerHomeFolders) のうち、まだ無いものを作る操作を返す。
// ジョブのホームを作る操作 (dirSteps) より後に置く。
//
// 名前が既にあれば、ディレクトリでなくても触らない (ジョブが消したり置き換えたりしたものは、ジョブの持ち物)。
// 作るのも root ではなく RunnerUser として行う。計画から実行までの間にジョブがシンボリックリンクを置いても、
// ジョブ自身の権限でたどるだけになる (#90)。mkdir -p は既にあるディレクトリの権限を変えず、作ったものにだけ -m を当てる。
// グループは、macOS では親 (ジョブのホーム。RunnerGroup) のものを継ぐ。
// 調べられないとき (root でない計画の表示など) は、作る操作を入れておく。
func runnerHomeSteps(l Layout) []Step {
	var steps []Step
	for _, p := range l.RunnerHomeFolders() {
		if _, err := os.Lstat(p.Path); err == nil {
			continue
		}
		steps = append(steps, run(p.Desc+" ("+p.Owner+" として。既にあれば触らない)",
			sudoPath, "-n", "-u", p.Owner, mkdirPath, "-p", "-m", strconv.FormatUint(uint64(p.Mode.Perm()), 8), p.Path))
	}
	return steps
}

// SecureSteps は path 以下を隠しユーザーの所有にし、本人だけが読めるようにする操作を返す。
// 秘密情報のファイル (ジョブの書けない /var/pochi/secrets の中) に使う。ジョブの書ける木には使わない (#90)。
func SecureSteps(l Layout, path string) ([]Step, error) {
	if err := checkTreePath(path); err != nil {
		return nil, err
	}
	return []Step{
		// -h: シンボリックリンクは先ではなくリンク自体を変える
		run(path+" を "+l.User+" の所有にする", chownPath, "-R", "-h", l.User+":"+l.Group, path),
		run(path+" を本人だけが読めるようにする", chmodPath, "-R", "go-rwx", path),
	}, nil
}

// runnerDirPermMask は、ランナーのディレクトリに立っていてはいけない権限。グループ (エージェント) は読めてよいが書けず、ほかの人は入れない。
// `pochi runner-user add` が作るディレクトリ (internal/runner の DirMode = 0750) は通る。
const runnerDirPermMask = 0o027

// CheckRunnerDir は、ランナーのディレクトリ dir が、ランナーのユーザー (RunnerUser) とグループ (RunnerGroup) の持ち物で、
// グループが書けず、ほかの人が入れないことを確かめる。管理者が `pochi service install runner/<名前>` を root で直接打つときに使う。
//
// 揃っていなくても当て直さない。dir はジョブが書けるので、root が中身を再帰的に chown・chmod すると、ジョブが置いた
// ハードリンクを通して、木の外の (同じボリュームの) ファイルの所有者や権限まで変えてしまう (#90)。root は dir 自体を見るだけで、中を辿らない。
func (m *Manager) CheckRunnerDir(ctx context.Context, dir string) error {
	if m.RunnerDirCheck != nil {
		return m.RunnerDirCheck(ctx, dir)
	}
	return m.checkRunnerDir(ctx, dir)
}

func (m *Manager) checkRunnerDir(ctx context.Context, dir string) error {
	if err := checkTreePath(dir); err != nil {
		return err
	}
	l := m.Layout
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("service: ランナーのディレクトリ %s を確かめられない: %w", dir, err)
	}
	users, err := m.listIDs(ctx, "/Users", "UniqueID")
	if err != nil {
		return err
	}
	groups, err := m.listIDs(ctx, "/Groups", "PrimaryGroupID")
	if err != nil {
		return err
	}
	wantUID, ok := users[l.RunnerUser]
	if !ok {
		return fmt.Errorf("service: ランナーのユーザー %s がまだいない (sudo pochi init で作る)", l.RunnerUser)
	}
	wantGID, ok := groups[l.RunnerGroup]
	if !ok {
		return fmt.Errorf("service: ランナーのグループ %s がまだいない (sudo pochi init で作る)", l.RunnerGroup)
	}
	if err := checkRunnerDirInfo(dir, info, wantUID, wantGID); err != nil {
		return fmt.Errorf(`%w
  pochi runner add で作ったディレクトリを使う。--dir で自分で用意したなら、ジョブを一度も動かす前に、次で揃える:
    sudo chown -R -h %s:%s %s
    sudo chmod -R o-rwx %s
    sudo chmod 0750 %s`, err, l.RunnerUser, l.RunnerGroup, dir, dir, dir)
	}
	return nil
}

// checkRunnerDirInfo は CheckRunnerDir の、ディレクトリ自体を見る部分。
func checkRunnerDirInfo(dir string, info fs.FileInfo, wantUID, wantGID int) error {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("service: ランナーのディレクトリ %s がシンボリックリンク", dir)
	case !info.IsDir():
		return fmt.Errorf("service: ランナーのディレクトリ %s がディレクトリでない", dir)
	case info.Mode().Perm()&runnerDirPermMask != 0:
		return fmt.Errorf("service: ランナーのディレクトリ %s の権限 %04o が広すぎる (グループが書ける・ほかの人が入れる)", dir, info.Mode().Perm())
	}
	if uid, ok := ownerUID(info); !ok || uid != wantUID {
		return fmt.Errorf("service: ランナーのディレクトリ %s の所有者が uid %d でない", dir, wantUID)
	}
	if gid, ok := ownerGID(info); !ok || gid != wantGID {
		return fmt.Errorf("service: ランナーのディレクトリ %s のグループが gid %d でない", dir, wantGID)
	}
	return nil
}

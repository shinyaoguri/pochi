package service

import (
	"context"
	"fmt"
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

// PlanUser は隠しユーザーとそのグループを作る操作を返す。どちらも既にあれば何も返さない。
// users と groups は、いまあるユーザー・グループの名前から番号への対応 (ParseIDs の結果)。
func PlanUser(l Layout, users, groups map[string]int) ([]Step, error) {
	_, hasUser := users[l.User]
	gid, hasGroup := groups[l.Group]
	if hasUser && hasGroup {
		return nil, nil
	}
	if hasUser {
		// 作りかけか、手で触られた状態。ユーザーの PrimaryGroupID を知らないままグループを足すと食い違う
		return nil, fmt.Errorf("service: ユーザー %s はあるのにグループ %s が無い。どちらかを手で直してから実行し直す", l.User, l.Group)
	}

	id, err := freeID(users, groups)
	if err != nil {
		return nil, err
	}
	var steps []Step
	if !hasGroup {
		gid = id
		group := "/Groups/" + l.Group
		steps = append(steps,
			run("グループ "+l.Group+" を作る", dsclPath, ".", "-create", group),
			run("グループの GID を決める", dsclPath, ".", "-create", group, "PrimaryGroupID", strconv.Itoa(gid)),
			run("グループをパスワードで使えなくする", dsclPath, ".", "-create", group, "Password", "*"),
		)
	}
	user := "/Users/" + l.User
	steps = append(steps,
		run("隠しユーザー "+l.User+" を作る", dsclPath, ".", "-create", user),
		run("ユーザーの UID を決める (500 未満はログイン画面に出ない)", dsclPath, ".", "-create", user, "UniqueID", strconv.Itoa(id)),
		run("ユーザーのグループを決める", dsclPath, ".", "-create", user, "PrimaryGroupID", strconv.Itoa(gid)),
		run("ユーザーのホームを決める", dsclPath, ".", "-create", user, "NFSHomeDirectory", l.HomeDir),
		run("ログインシェルを無効にする", dsclPath, ".", "-create", user, "UserShell", "/usr/bin/false"),
		run("表示名を付ける", dsclPath, ".", "-create", user, "RealName", "pochi runner"),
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
// いまあるユーザーとグループを読むだけで、マシンの状態は変えない。
func (m *Manager) PlanSetup(ctx context.Context) ([]Step, error) {
	users, err := m.listIDs(ctx, "/Users", "UniqueID")
	if err != nil {
		return nil, err
	}
	groups, err := m.listIDs(ctx, "/Groups", "PrimaryGroupID")
	if err != nil {
		return nil, err
	}
	steps, err := PlanUser(m.Layout, users, groups)
	if err != nil {
		return nil, err
	}
	return append(steps, dirSteps(m.Layout)...), nil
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
	private := func(desc, dir string) Step {
		return run(desc, installPath, "-d", "-o", l.User, "-g", l.Group, "-m", "700", dir)
	}
	return []Step{
		private("データの根を "+l.User+" だけが入れるようにする", l.DataDir),
		private("ホームを作る", l.HomeDir),
		private("ランナーの置き場を作る", l.RunnersDir),
		private("秘密情報の置き場を作る", l.SecretsDir),
		// ログは管理者が sudo なしで読めるよう、誰でも読めるようにする。置き場は root の所有にして、
		// 隠しユーザー (ジョブ) がログの名前をシンボリックリンクなどへ差し替えられないようにする (#54)。
		// ファイルは LaunchDaemon を置くときに 1 つずつ用意する (Manager.PlanInstall)
		run("ログの置き場を作る", installPath, "-d", "-o", "root", "-g", "wheel", "-m", "755", l.LogDir),
	}
}

// SecureSteps は path 以下を隠しユーザーの所有にし、本人だけが読めるようにする操作を返す。
// ランナーのディレクトリと、秘密情報のファイルに使う。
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

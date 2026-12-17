package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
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
	mvPath        = "/bin/mv"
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

// ParseNames は `dscl . -list /Users` (または /Groups) の出力を、レコードの名前の集合に直す。
// 属性を指定した一覧 (`-list /Users UniqueID`) は、その属性の無いレコードを出さないので、レコードがあるかはこちらで知る。
func ParseNames(out []byte) map[string]bool {
	names := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			names[fields[0]] = true
		}
	}
	return names
}

// Record は、dscl のレコード 1 つの属性。キーは属性の名前 (`dsAttrTypeStandard:` を外したもの)、値はその値の並び。
// 標準でない属性 (IsHidden など) は `dsAttrTypeNative:` を付けたまま入る。名前で引くときは Attr を使う。
type Record map[string][]string

// Attr は、属性 name の値を返す。標準の属性 (`dsAttrTypeStandard:` を外した名前) に無ければ、
// `dsAttrTypeNative:<name>` を見る。`dscl . -create <パス> IsHidden 1` で書いた属性は、
// `dscl -plist` では `dsAttrTypeNative:IsHidden` として出る (#222)。
func (r Record) Attr(name string) []string {
	if v, ok := r[name]; ok {
		return v
	}
	return r["dsAttrTypeNative:"+name]
}

// ParseRecord は `dscl -plist . -read <パス>` の出力 (plist) を Record に直す。
// 値は <string> だけを読み、ほかの型 (dscl は出さない) は無視する。
func ParseRecord(out []byte) (Record, error) {
	dec := xml.NewDecoder(bytes.NewReader(out))
	rec := Record{}
	var (
		key, text    string
		inArray      bool
		sawPlist     bool
		readingKey   bool
		readingValue bool
	)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("service: dscl のレコードを読めない: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "plist":
				sawPlist = true
			case "key":
				readingKey, text = true, ""
			case "array":
				if key == "" {
					return nil, errors.New("service: dscl のレコードを読めない: 属性の名前の無い値がある")
				}
				inArray = true
				rec[key] = []string{}
			case "string":
				if inArray {
					readingValue, text = true, ""
				}
			}
		case xml.CharData:
			if readingKey || readingValue {
				text += string(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "key":
				readingKey = false
				key = strings.TrimPrefix(text, "dsAttrTypeStandard:")
			case "string":
				if readingValue {
					readingValue = false
					rec[key] = append(rec[key], text)
				}
			case "array":
				inArray, key = false, ""
			}
		}
	}
	if !sawPlist {
		return nil, errors.New("service: dscl のレコードを読めない: plist ではない")
	}
	return rec, nil
}

// Directory は、隠しユーザーを計画するのに使う、いまのディレクトリの状態。読むのは Manager.PlanSetup。
type Directory struct {
	// Users と Groups は、番号を持つユーザー・グループの名前から番号への対応 (ParseIDs の結果)。空き番号を探すのに使う。
	Users, Groups map[string]int
	// Members はグループのメンバー (ParseMembers の結果)。
	Members map[string][]string
	// Records は、pochi のアカウントのうち、あるレコードの属性 (パス `/Users/_pochi` などから)。無いレコードは入れない。
	Records map[string]Record
}

// account は、pochi が作る隠しユーザー 1 つ。
type account struct {
	user, group, home, realName string
}

func (a account) userPath() string  { return "/Users/" + a.user }
func (a account) groupPath() string { return "/Groups/" + a.group }

// accounts は、エージェントとランナー (= ジョブ) の隠しユーザーを、作る順に返す (docs/decisions/0036)。
func (l Layout) accounts() []account {
	return []account{
		{user: l.User, group: l.Group, home: l.HomeDir, realName: "pochi agent"},
		{user: l.RunnerUser, group: l.RunnerGroup, home: l.RunnerHomeDir, realName: "pochi runner"},
	}
}

// PlanUser は、隠しユーザー 2 つ (エージェントの User とランナーの RunnerUser) とそのグループを作り、
// User を RunnerGroup のメンバーにする操作を返す。そろっていれば何も返さない。
//
// 作る途中で止まったもの (レコードはあるが属性が足りない) は、足りない属性だけを補う (#123)。
// 既にある属性が pochi の作る値と食い違えば、何も変えずに誤りを返す (同じ名前の別のアカウントかもしれないため)。
func PlanUser(l Layout, d Directory) ([]Step, error) {
	// 同じ計画の中で 2 つ目のユーザーに同じ番号を渡さないよう、決めた番号を足しながら探す
	p := accountPlanner{dir: d, users: maps.Clone(d.Users), groups: maps.Clone(d.Groups)}
	if p.users == nil {
		p.users = map[string]int{}
	}
	if p.groups == nil {
		p.groups = map[string]int{}
	}
	for _, a := range l.accounts() {
		if err := p.plan(a); err != nil {
			return nil, err
		}
	}
	if len(p.conflicts) > 0 {
		return nil, fmt.Errorf("service: 既にあるアカウントが、pochi の作るものと食い違う:\n  - %s\n"+
			"pochi が作りかけたものでなければ、同じ名前の別のアカウント。pochi は変えないので、"+
			"dscl . -read <レコード> で中身を確かめ、直すか片付けてから実行し直す",
			strings.Join(p.conflicts, "\n  - "))
	}
	if !slices.Contains(d.Members[l.RunnerGroup], l.User) {
		p.steps = append(p.steps, run(l.User+" を "+l.RunnerGroup+" のグループに入れる (ランナーの印と job hooks の受け口を読む)",
			dseditgroupPath, "-o", "edit", "-a", l.User, "-t", "user", l.RunnerGroup))
	}
	return p.steps, nil
}

// accountPlanner は、PlanUser が隠しユーザーを 1 つずつ計画するときの途中の状態。
type accountPlanner struct {
	dir           Directory
	users, groups map[string]int // 使われている番号。計画で決めた番号も足す
	steps         []Step
	conflicts     []string
}

// plan は、隠しユーザー a とそのグループについて、無いレコードを作り、足りない属性を補う操作を足す。
func (p *accountPlanner) plan(a account) error {
	grec, hasGroup := p.dir.Records[a.groupPath()]
	urec, hasUser := p.dir.Records[a.userPath()]
	if hasUser && !hasGroup {
		// 作る順 (グループが先) では起きない。手で触られた状態で、ユーザーの PrimaryGroupID と食い違うグループを足しかねない
		return fmt.Errorf("service: ユーザー %s はあるのにグループ %s が無い。どちらかを手で直してから実行し直す", a.user, a.group)
	}
	gid, hasGID, err := intAttr(a.groupPath(), grec, "PrimaryGroupID")
	if err != nil {
		return err
	}
	uid, hasUID, err := intAttr(a.userPath(), urec, "UniqueID")
	if err != nil {
		return err
	}
	// UID と GID は同じ番号にそろえる (docs/decisions/0017)。片方だけ決まっていれば、空いている限りその番号を使う
	if !hasGID {
		if gid, err = p.pickID(uid, hasUID, p.groups); err != nil {
			return err
		}
		p.groups[a.group] = gid
	}
	if !hasUID {
		if uid, err = p.pickID(gid, true, p.users); err != nil {
			return err
		}
		p.users[a.user] = uid
	}

	group := a.groupPath()
	if !hasGroup {
		p.steps = append(p.steps, run("グループ "+a.group+" を作る", dsclPath, ".", "-create", group))
	}
	p.ensure(group, grec, "PrimaryGroupID", strconv.Itoa(gid), "グループの GID を決める", true)
	p.ensure(group, grec, "Password", "*", "グループをパスワードで使えなくする", true)

	user := a.userPath()
	if !hasUser {
		p.steps = append(p.steps, run("隠しユーザー "+a.user+" を作る", dsclPath, ".", "-create", user))
	}
	p.ensure(user, urec, "UniqueID", strconv.Itoa(uid), "ユーザーの UID を決める (500 未満はログイン画面に出ない)", true)
	p.ensure(user, urec, "PrimaryGroupID", strconv.Itoa(gid), "ユーザーのグループを決める", true)
	p.ensure(user, urec, "NFSHomeDirectory", a.home, "ユーザーのホームを決める", true)
	p.ensure(user, urec, "UserShell", "/usr/bin/false", "ログインシェルを無効にする", true)
	// 表示名は #91 より前に作った _pochi では "pochi runner" なので、一致は求めない
	p.ensure(user, urec, "RealName", a.realName, "表示名を付ける", false)
	p.ensure(user, urec, "Password", "*", "パスワードでログインできなくする", true)
	p.ensure(user, urec, "IsHidden", "1", "ユーザーを一覧から隠す", false)
	return nil
}

// ensure は、レコード path の属性 key が無ければ want にする操作を足す。
// あれば、must のときだけ want と一致するかを確かめ、食い違いを覚える (変える操作は足さない)。
func (p *accountPlanner) ensure(path string, rec Record, key, want, desc string, must bool) {
	got := rec.Attr(key)
	if len(got) == 0 {
		p.steps = append(p.steps, run(desc, dsclPath, ".", "-create", path, key, want))
		return
	}
	if must && !(len(got) == 1 && got[0] == want) {
		p.conflicts = append(p.conflicts, fmt.Sprintf("%s の %s が %s (pochi は %s にする)",
			path, key, strings.Join(got, " "), want))
	}
}

// pickID は、まだ決まっていない UID か GID を選ぶ。相方の番号 (other) が決まっていて、範囲内で、
// 同じ種類 (used) のアカウントに使われていなければそれを使い、そうでなければ両方で空いている番号を探す。
func (p *accountPlanner) pickID(other int, hasOther bool, used map[string]int) (int, error) {
	if hasOther && other >= MinID && other <= MaxID && !slices.Contains(slices.Collect(maps.Values(used)), other) {
		return other, nil
	}
	return freeID(p.users, p.groups)
}

// intAttr は、レコードの番号の属性を読む。無ければ ok が false。
func intAttr(path string, rec Record, key string) (n int, ok bool, err error) {
	v := rec.Attr(key)
	switch len(v) {
	case 0:
		return 0, false, nil
	case 1:
		if n, err := strconv.Atoi(v[0]); err == nil {
			return n, true, nil
		}
	}
	return 0, false, fmt.Errorf("service: %s の %s を番号として読めない: %q", path, key, v)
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
// いまあるユーザーとグループ (pochi のアカウントは属性まで) を読むだけで、マシンの状態は変えない。
// ランナーごとの作業領域は、ランナーの名前が分かってから JobAreaSteps で作る。
func (m *Manager) PlanSetup(ctx context.Context) ([]Step, error) {
	d, err := m.readDirectory(ctx)
	if err != nil {
		return nil, err
	}
	steps, err := PlanUser(m.Layout, d)
	if err != nil {
		return nil, err
	}
	return append(steps, dirSteps(m.Layout)...), nil
}

// readDirectory は、PlanUser に渡す状態を dscl で読む。
func (m *Manager) readDirectory(ctx context.Context) (Directory, error) {
	var d Directory
	var err error
	if d.Users, err = m.listIDs(ctx, "/Users", "UniqueID"); err != nil {
		return d, err
	}
	if d.Groups, err = m.listIDs(ctx, "/Groups", "PrimaryGroupID"); err != nil {
		return d, err
	}
	out, err := m.Cmd.Run(ctx, []string{dsclPath, ".", "-list", "/Groups", "GroupMembership"})
	if err != nil {
		return d, fmt.Errorf("service: グループのメンバーの一覧を取れない: %w", err)
	}
	d.Members = ParseMembers(out)
	userNames, err := m.listNames(ctx, "/Users")
	if err != nil {
		return d, err
	}
	groupNames, err := m.listNames(ctx, "/Groups")
	if err != nil {
		return d, err
	}

	d.Records = map[string]Record{}
	for _, a := range m.Layout.accounts() {
		for _, r := range []struct {
			name, path string
			names      map[string]bool
			ids        map[string]int
		}{
			{a.group, a.groupPath(), groupNames, d.Groups},
			{a.user, a.userPath(), userNames, d.Users},
		} {
			if _, hasID := r.ids[r.name]; !r.names[r.name] && !hasID {
				continue
			}
			rec, err := m.readRecord(ctx, r.path)
			if err != nil {
				return d, err
			}
			if rec != nil {
				d.Records[r.path] = rec
			}
		}
	}
	return d, nil
}

func (m *Manager) listIDs(ctx context.Context, path, key string) (map[string]int, error) {
	out, err := m.Cmd.Run(ctx, []string{dsclPath, ".", "-list", path, key})
	if err != nil {
		return nil, fmt.Errorf("service: %s の一覧を取れない: %w", path, err)
	}
	return ParseIDs(out)
}

func (m *Manager) listNames(ctx context.Context, path string) (map[string]bool, error) {
	out, err := m.Cmd.Run(ctx, []string{dsclPath, ".", "-list", path})
	if err != nil {
		return nil, fmt.Errorf("service: %s の一覧を取れない: %w", path, err)
	}
	return ParseNames(out), nil
}

// readRecord は、レコード path の属性をすべて読む。一覧を取ってから読むまでの間に消えていれば nil を返す。
// 属性を指定すると、無い属性について dscl が「No such key」を出し、出力の plist に混ざるので、指定しない。
func (m *Manager) readRecord(ctx context.Context, path string) (Record, error) {
	out, err := m.Cmd.Run(ctx, []string{dsclPath, "-plist", ".", "-read", path})
	if exitErr, ok := errors.AsType[*ExitError](err); ok && strings.Contains(exitErr.Output, "eDSRecordNotFound") {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("service: %s を読めない: %w", path, err)
	}
	return ParseRecord(out)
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

// JobAreaSteps は、name のランナーの作業領域 (Layout.JobAreaDirs) のうち、まだ無いものを作る操作を返す (docs/decisions/0040)。
// 置き場 (Layout.JobsDir) を作る操作 (PlanSetup) より後、ランナーの LaunchDaemon を置く前に入れる。
// 既にあるランナーを新しい版で置き直すとき (init・service install) に、HOME と TMPDIR が無いまま起動させないため。
//
// 名前が既にあれば、ディレクトリでなくても触らない (ジョブが消したり置き換えたりしたものは、ジョブの持ち物)。
// 作るのも root ではなく RunnerUser として行う。計画から実行までの間にジョブがシンボリックリンクを置いても、
// ジョブ自身の権限でたどるだけになる (#90)。mkdir -p は既にあるディレクトリの権限を変えず、作ったものにだけ -m を当てる。
// グループは、macOS では親 (置き場。RunnerGroup) のものを継ぐ。
// 調べられないとき (root でない計画の表示など) は、作る操作を入れておく。
func (l Layout) JobAreaSteps(name string) ([]Step, error) {
	if _, err := RunnerLabel(name); err != nil {
		return nil, err
	}
	var steps []Step
	for _, p := range l.JobAreaDirs(name) {
		if _, err := os.Lstat(p.Path); err == nil {
			continue
		}
		steps = append(steps, run(p.Desc+" ("+p.Owner+" として。既にあれば触らない)",
			sudoPath, "-n", "-u", p.Owner, mkdirPath, "-p", "-m", strconv.FormatUint(uint64(p.Mode.Perm()), 8), p.Path))
	}
	return steps, nil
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

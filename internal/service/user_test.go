package service

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestParseIDs(t *testing.T) {
	got, err := ParseIDs([]byte("_oahd                    441\nroot  0\n\nnobody\t-2\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"_oahd": 441, "root": 0, "nobody": -2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseIDs = %v, want %v", got, want)
	}
	if got, err := ParseIDs(nil); err != nil || len(got) != 0 {
		t.Errorf("空の出力: %v, %v", got, err)
	}
	for _, bad := range []string{"name", "name abc", "a b 1"} {
		if _, err := ParseIDs([]byte(bad)); err == nil {
			t.Errorf("ParseIDs(%q) が誤りにならない", bad)
		}
	}
}

func TestParseMembers(t *testing.T) {
	got := ParseMembers([]byte("_pochirunner        _pochi\nadmin   root so\n\nstaff\n"))
	want := map[string][]string{"_pochirunner": {"_pochi"}, "admin": {"root", "so"}, "staff": nil}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseMembers = %v, want %v", got, want)
	}
}

// groupSteps と userSteps は、PlanUser が 1 つの隠しユーザーに出す操作。
func groupSteps(name string, gid int) []string {
	g := "/Groups/" + name
	return []string{
		"/usr/bin/dscl . -create " + g,
		fmt.Sprintf("/usr/bin/dscl . -create %s PrimaryGroupID %d", g, gid),
		"/usr/bin/dscl . -create " + g + " Password '*'",
	}
}

func userSteps(name string, uid, gid int, home, realName string) []string {
	u := "/Users/" + name
	return []string{
		"/usr/bin/dscl . -create " + u,
		fmt.Sprintf("/usr/bin/dscl . -create %s UniqueID %d", u, uid),
		fmt.Sprintf("/usr/bin/dscl . -create %s PrimaryGroupID %d", u, gid),
		"/usr/bin/dscl . -create " + u + " NFSHomeDirectory " + home,
		"/usr/bin/dscl . -create " + u + " UserShell /usr/bin/false",
		"/usr/bin/dscl . -create " + u + " RealName '" + realName + "'",
		"/usr/bin/dscl . -create " + u + " Password '*'",
		"/usr/bin/dscl . -create " + u + " IsHidden 1",
	}
}

const addMember = "/usr/sbin/dseditgroup -o edit -a _pochi -t user _pochirunner"

func TestPlanUser(t *testing.T) {
	l := DefaultLayout()
	agent := func(uid, gid int) []string {
		return append(groupSteps("_pochi", gid), userSteps("_pochi", uid, gid, "/var/pochi/home", "pochi agent")...)
	}
	runnerUser := func(uid, gid int) []string {
		return append(groupSteps("_pochirunner", gid), userSteps("_pochirunner", uid, gid, "/var/pochi/runner-home", "pochi runner")...)
	}
	member := map[string][]string{"_pochirunner": {"_pochi"}}
	tests := []struct {
		name    string
		users   map[string]int
		groups  map[string]int
		members map[string][]string
		want    []string // 空なら何もしない
		wantErr string
	}{
		{
			name:   "どちらも無ければ、ユーザーごとに同じ番号でグループとユーザーを作り、エージェントをランナーのグループに入れる",
			users:  map[string]int{"root": 0, "_oahd": 441},
			groups: map[string]int{"wheel": 0},
			want:   slices.Concat(agent(450, 450), runnerUser(451, 451), []string{addMember}),
		},
		{
			name:    "そろっていれば何もしない",
			users:   map[string]int{"_pochi": 450, "_pochirunner": 451},
			groups:  map[string]int{"_pochi": 450, "_pochirunner": 451},
			members: member,
		},
		{
			name:   "グループのメンバーだけ足りない",
			users:  map[string]int{"_pochi": 450, "_pochirunner": 451},
			groups: map[string]int{"_pochi": 450, "_pochirunner": 451},
			// 別のグループのメンバーでは足りない
			members: map[string][]string{"_pochi": {"_pochi"}, "_pochirunner": {"someone"}},
			want:    []string{addMember},
		},
		{
			name:   "ランナーのユーザーを分ける前のマシンには、ランナーのユーザーを足す",
			users:  map[string]int{"_pochi": 450},
			groups: map[string]int{"_pochi": 450},
			want:   slices.Concat(runnerUser(451, 451), []string{addMember}),
		},
		{
			name:   "2 つ目のユーザーは、1 つ目に決めた番号とほかの番号を避ける",
			users:  map[string]int{"x": 450},
			groups: map[string]int{"y": 452},
			want:   slices.Concat(agent(451, 451), runnerUser(453, 453), []string{addMember}),
		},
		{
			name:   "グループだけあれば、その GID と同じ番号でユーザーだけ作る",
			users:  map[string]int{},
			groups: map[string]int{"_pochi": 460},
			want: slices.Concat(userSteps("_pochi", 460, 460, "/var/pochi/home", "pochi agent"),
				runnerUser(450, 450), []string{addMember}),
		},
		{
			name:   "グループの GID をほかのユーザーが使っていれば、空いている番号でユーザーを作る",
			users:  map[string]int{"_other": 460},
			groups: map[string]int{"_pochi": 460},
			want: slices.Concat(userSteps("_pochi", 450, 460, "/var/pochi/home", "pochi agent"),
				runnerUser(451, 451), []string{addMember}),
		},
		{
			name:    "ユーザーだけあるのは直せない",
			users:   map[string]int{"_pochi": 450, "_pochirunner": 451},
			groups:  map[string]int{"_pochi": 450},
			wantErr: "グループ _pochirunner が無い",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			users, groups := maps.Clone(tt.users), maps.Clone(tt.groups)
			steps, err := PlanUser(l, Directory{Users: tt.users, Groups: tt.groups, Members: tt.members,
				Records: completeRecords(tt.users, tt.groups)})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q を含む誤り", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// 渡した対応を書き換えない (呼んだ側が、あとでいまの状態として使う)
			if !maps.Equal(users, tt.users) || !maps.Equal(groups, tt.groups) {
				t.Errorf("渡した対応が書き換わった: %v %v", tt.users, tt.groups)
			}
			got := stepLines(steps)
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("操作が違う:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// completeRecords は、users・groups にある pochi のアカウントを、完成したレコードとして返す。
// ユーザーの PrimaryGroupID は、同じ名前のグループがあればその GID、無ければ UID にする。
func completeRecords(users, groups map[string]int) map[string]Record {
	recs := map[string]Record{}
	for _, a := range DefaultLayout().accounts() {
		gid, hasGroup := groups[a.group]
		if hasGroup {
			recs[a.groupPath()] = Record{"PrimaryGroupID": {strconv.Itoa(gid)}, "Password": {"*"}}
		}
		uid, hasUser := users[a.user]
		if !hasUser {
			continue
		}
		if !hasGroup {
			gid = uid
		}
		recs[a.userPath()] = Record{
			"UniqueID": {strconv.Itoa(uid)}, "PrimaryGroupID": {strconv.Itoa(gid)},
			"NFSHomeDirectory": {a.home}, "UserShell": {"/usr/bin/false"}, "RealName": {a.realName},
			"Password": {"*"}, "IsHidden": {"1"},
		}
	}
	return recs
}

// completePlists は、_pochi (450) と _pochirunner (451) が完成している状態の dscl -plist . -read の出力を返す。
func completePlists() map[string]string {
	ids := map[string]int{"_pochi": 450, "_pochirunner": 451}
	out := map[string]string{}
	for path, rec := range completeRecords(ids, ids) {
		out[path] = plistOf(rec)
	}
	return out
}

// 番号は、ユーザーにもグループにも使われていない最小のものを選ぶ。
func TestFreeID(t *testing.T) {
	full := map[string]int{}
	for id := MinID; id <= MaxID; id++ {
		full[strings.Repeat("u", id)] = id
	}
	last := map[string]int{}
	for id := MinID; id < MaxID; id++ {
		last[strings.Repeat("u", id)] = id
	}
	tests := []struct {
		name   string
		users  map[string]int
		groups map[string]int
		want   int // 0 なら誤り
	}{
		{"空いていれば下限", nil, nil, MinID},
		{"範囲の外は気にしない", map[string]int{"a": MinID - 1, "b": MaxID + 1}, nil, MinID},
		{"ユーザーが使っている番号を避ける", map[string]int{"a": MinID}, nil, MinID + 1},
		{"グループが使っている番号も避ける", map[string]int{"a": MinID}, map[string]int{"g": MinID + 1}, MinID + 2},
		{"最後の 1 つ", last, nil, MaxID},
		{"空きが無い", full, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := freeID(tt.users, tt.groups)
			if tt.want == 0 {
				if err == nil {
					t.Errorf("freeID = %d, 誤りになるはず", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("freeID = %d, %v, want %d", got, err, tt.want)
			}
		})
	}
}

// setupManager は、ログの置き場を実機の場所のままにした Manager を返す (PlanSetup は置き場を読まないので、計画の文面だけを比べる)。
func setupManager(t *testing.T, cmd *fakeCommander) *Manager {
	m := newManager(t, cmd)
	m.Layout.LogDir = DefaultLayout().LogDir
	return m
}

func TestPlanSetup(t *testing.T) {
	ctx := context.Background()
	dirs := []string{
		"/usr/bin/install -d -o _pochi -g _pochirunner -m 751 /var/pochi",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/home",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/secrets",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/config",
		"/usr/bin/install -d -o _pochirunner -g _pochirunner -m 700 /var/pochi/runner-home",
		"/usr/bin/install -d -o _pochirunner -g _pochirunner -m 750 /var/pochi/runners",
		"/usr/bin/install -d -o _pochi -g _pochi -m 755 /var/pochi/hooks",
		"/usr/bin/install -d -o _pochi -g _pochirunner -m 770 /var/pochi/hooks/inbox",
		"/usr/bin/install -d -o root -g wheel -m 755 /Library/Logs/pochi",
		// ジョブのホームのフォルダは、ジョブのホームを作ったあとで、ジョブのユーザーとして作る (テストを動かす Mac には無いか、root でなく調べられないので両方出る)
		"/usr/bin/sudo -n -u _pochirunner /bin/mkdir -p -m 700 /var/pochi/runner-home/Documents",
		"/usr/bin/sudo -n -u _pochirunner /bin/mkdir -p -m 700 /var/pochi/runner-home/Library",
	}

	t.Run("ユーザーとメンバーがあればディレクトリだけ", func(t *testing.T) {
		cmd := &fakeCommander{
			users:   "_pochi 450\n_pochirunner 451\n",
			groups:  "_pochi 450\n_pochirunner 451\n",
			members: "_pochirunner _pochi\n",
			records: completePlists(),
		}
		steps, err := setupManager(t, cmd).PlanSetup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := stepLines(steps); !reflect.DeepEqual(got, dirs) {
			t.Errorf("操作が違う:\n got %q\nwant %q", got, dirs)
		}
		if got := cmd.mutations(); len(got) != 0 {
			t.Errorf("計画の段階で状態を変えるコマンドを実行した: %q", got)
		}
	})

	t.Run("ユーザーが無ければ、作ってからディレクトリ", func(t *testing.T) {
		cmd := &fakeCommander{users: "root 0\n_other 450\n", groups: "wheel 0\n"}
		steps, err := setupManager(t, cmd).PlanSetup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := stepLines(steps)
		const users = 11 + 11 + 1 // 2 つのアカウントと、グループのメンバー
		if len(got) != users+len(dirs) {
			t.Fatalf("操作の数 = %d, want %d: %q", len(got), users+len(dirs), got)
		}
		// 450 は使われているので 451、次のアカウントは 452
		if want := "/usr/bin/dscl . -create /Users/_pochi UniqueID 451"; got[4] != want {
			t.Errorf("got[4] = %q, want %q", got[4], want)
		}
		if want := "/usr/bin/dscl . -create /Users/_pochirunner UniqueID 452"; got[15] != want {
			t.Errorf("got[15] = %q, want %q", got[15], want)
		}
		if got[22] != addMember {
			t.Errorf("got[22] = %q, want %q", got[22], addMember)
		}
		// 所有者を指定するので、ディレクトリはユーザーを作ったあと
		if !reflect.DeepEqual(got[users:], dirs) {
			t.Errorf("ディレクトリの操作が最後に無い: %q", got[users:])
		}
	})

	t.Run("dscl が失敗したら計画しない", func(t *testing.T) {
		cmd := &fakeCommander{fail: "/usr/bin/dscl . -list /Groups"}
		if _, err := newManager(t, cmd).PlanSetup(ctx); err == nil {
			t.Error("一覧を取れないのに計画ができた")
		}
	})

	t.Run("dscl の出力が読めなければ計画しない", func(t *testing.T) {
		cmd := &fakeCommander{users: "これは一覧ではない 何か 別のもの\n"}
		if _, err := newManager(t, cmd).PlanSetup(ctx); err == nil {
			t.Error("一覧を読めないのに計画ができた")
		}
	})
}

// ジョブのホームのフォルダは、無いものだけを作る。あるもの (ジョブが権限を変えたもの・置き換えたものを含む) には触らない (#105)。
func TestPlanSetupRunnerHomeFolders(t *testing.T) {
	ctx := context.Background()
	cmd := &fakeCommander{
		users:   "_pochi 450\n_pochirunner 451\n",
		groups:  "_pochi 450\n_pochirunner 451\n",
		members: "_pochirunner _pochi\n",
		records: completePlists(),
	}
	m := newManager(t, cmd)
	m.Layout.RunnerHomeDir = filepath.Join(t.TempDir(), "runner-home")
	// ジョブのユーザーのホームも、置き換えたホームに合わせておく (食い違うと計画が止まる)
	runner := completeRecords(map[string]int{"_pochirunner": 451}, map[string]int{"_pochirunner": 451})["/Users/_pochirunner"]
	runner["NFSHomeDirectory"] = []string{m.Layout.RunnerHomeDir}
	cmd.records["/Users/_pochirunner"] = plistOf(runner)
	documents := filepath.Join(m.Layout.RunnerHomeDir, "Documents")
	library := filepath.Join(m.Layout.RunnerHomeDir, "Library")
	mkdir := func(path string) string {
		return "/usr/bin/sudo -n -u _pochirunner /bin/mkdir -p -m 700 " + path
	}
	// folderSteps は、ジョブのホームの中を触る操作を返す
	folderSteps := func() []string {
		t.Helper()
		steps, err := m.PlanSetup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, line := range stepLines(steps) {
			if strings.Contains(line, m.Layout.RunnerHomeDir+"/") {
				got = append(got, line)
			}
		}
		return got
	}

	// ジョブのホームがまだ無い (初めての init)
	if got, want := folderSteps(), []string{mkdir(documents), mkdir(library)}; !reflect.DeepEqual(got, want) {
		t.Errorf("ホームが無いとき:\n got %q\nwant %q", got, want)
	}

	if err := os.MkdirAll(m.Layout.RunnerHomeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// ジョブが権限を変えた Documents は、そのままにする
	if err := os.Mkdir(documents, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := folderSteps(), []string{mkdir(library)}; !reflect.DeepEqual(got, want) {
		t.Errorf("Documents があるとき:\n got %q\nwant %q", got, want)
	}

	// ジョブが置き換えたもの (ディレクトリでないもの・リンク) にも触らない
	if err := os.Symlink(filepath.Join(m.Layout.RunnerHomeDir, "無い先"), library); err != nil {
		t.Fatal(err)
	}
	if got := folderSteps(); len(got) != 0 {
		t.Errorf("どちらもあるのに触った: %q", got)
	}
	if got := cmd.mutations(); len(got) != 0 {
		t.Errorf("計画の段階で状態を変えるコマンドを実行した: %q", got)
	}
}

// ジョブのホームのフォルダは、確かめる側 (internal/doctor) が見張る Dirs に入れない。ジョブがいつでも変えられるため。
// ジョブのホームの中に置き、所有者はジョブのユーザー、ほかの人からは読めない。
func TestRunnerHomeFolders(t *testing.T) {
	l := DefaultLayout()
	folders := l.RunnerHomeFolders()
	var names []string
	for _, p := range folders {
		names = append(names, filepath.Base(p.Path))
		if filepath.Dir(p.Path) != l.RunnerHomeDir {
			t.Errorf("%s がジョブのホームの直下でない", p.Path)
		}
		if p.Owner != l.RunnerUser || p.Group != l.RunnerGroup || p.Mode != fs.ModeDir|0o700 {
			t.Errorf("%s は %s:%s %s (want %s:%s drwx------)", p.Path, p.Owner, p.Group, p.Mode, l.RunnerUser, l.RunnerGroup)
		}
		for _, d := range l.Dirs() {
			if d.Path == p.Path {
				t.Errorf("%s が Dirs にも入っている (doctor が見張ってしまう)", p.Path)
			}
		}
	}
	if want := []string{"Documents", "Library"}; !slices.Equal(names, want) {
		t.Errorf("フォルダ = %q, want %q", names, want)
	}
}

func TestSecureSteps(t *testing.T) {
	l := DefaultLayout()
	steps, err := SecureSteps(l, "/var/pochi/runners/mac-01")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/usr/sbin/chown -R -h _pochi:_pochi /var/pochi/runners/mac-01",
		"/bin/chmod -R go-rwx /var/pochi/runners/mac-01",
	}
	if got := stepLines(steps); !reflect.DeepEqual(got, want) {
		t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
	}

	// 広すぎる・あいまいなパスは、再帰的に変える前に弾く
	for _, bad := range []string{"", "/", "/Users", "relative/dir", "/var/pochi/../..", "/var/pochi/"} {
		if _, err := SecureSteps(l, bad); err == nil {
			t.Errorf("SecureSteps(%q) が誤りにならない", bad)
		}
		if _, err := l.RunnerJob("a", bad); err == nil {
			t.Errorf("RunnerJob(%q) が誤りにならない", bad)
		}
	}
	// 境界: ちょうど 2 階層は通す
	if _, err := SecureSteps(l, "/opt/runner"); err != nil {
		t.Errorf("2 階層のパスが弾かれた: %v", err)
	}
}

// root がランナーのディレクトリを確かめるだけで、中身に触らないこと (#90)。
func TestCheckRunnerDir(t *testing.T) {
	uid, gid := os.Getuid(), os.Getgid()
	ids := func(user, group int) *fakeCommander {
		return &fakeCommander{
			users:  fmt.Sprintf("root 0\n_pochirunner %d\n", user),
			groups: fmt.Sprintf("wheel 0\n_pochirunner %d\n", group),
		}
	}
	// runner-user add が作るのと同じ 0750 のディレクトリ (今のユーザーの物。偽の dscl で _pochirunner を今のユーザーにする)
	newDir := func(t *testing.T, mode os.FileMode) string {
		dir := filepath.Join(t.TempDir(), "runner")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("揃っていれば通り、何も実行しない", func(t *testing.T) {
		cmd := ids(uid, gid)
		m := &Manager{Layout: DefaultLayout(), Cmd: cmd}
		dir := newDir(t, 0o750)
		// 中にジョブが置いたもの (ほかの人が読めるファイル) があっても、中は見ない
		if err := os.WriteFile(filepath.Join(dir, "planted"), nil, 0o666); err != nil {
			t.Fatal(err)
		}
		if err := m.CheckRunnerDir(context.Background(), dir); err != nil {
			t.Fatal(err)
		}
		for _, call := range cmd.calls {
			if !strings.Contains(call, " -list ") {
				t.Errorf("読む以外のコマンドを実行した: %q", call)
			}
		}
	})

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(newDir(t, 0o750), link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		dir      string
		cmd      *fakeCommander
		contains string
	}{
		{"ほかの人が読める", newDir(t, 0o755), ids(uid, gid), "広すぎる"},
		{"グループが書ける", newDir(t, 0o770), ids(uid, gid), "広すぎる"},
		{"シンボリックリンク", link, ids(uid, gid), "シンボリックリンク"},
		{"ディレクトリでない", file, ids(uid, gid), "ディレクトリでない"},
		{"無い", filepath.Join(t.TempDir(), "missing"), ids(uid, gid), "確かめられない"},
		{"所有者が違う", newDir(t, 0o750), ids(uid+1, gid), "所有者"},
		{"グループが違う", newDir(t, 0o750), ids(uid, gid+1), "グループ"},
		{"ユーザーがまだいない", newDir(t, 0o750), &fakeCommander{users: "root 0\n", groups: fmt.Sprintf("_pochirunner %d\n", gid)}, "まだいない"},
		{"浅すぎる", "/var", ids(uid, gid), "浅すぎる"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{Layout: DefaultLayout(), Cmd: tc.cmd}
			err := m.CheckRunnerDir(context.Background(), tc.dir)
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("err = %v, want %q を含む誤り", err, tc.contains)
			}
		})
	}

	// 合わないときは、当て直す手順を人に示す (ジョブを動かす前に限る)
	m := &Manager{Layout: DefaultLayout(), Cmd: ids(uid, gid)}
	dir := newDir(t, 0o755)
	err := m.CheckRunnerDir(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "sudo chown -R -h _pochirunner:_pochirunner "+dir) {
		t.Errorf("揃える手順が無い: %v", err)
	}

	// 差し替え口があれば、そちらを使う
	called := ""
	m.RunnerDirCheck = func(_ context.Context, dir string) error { called = dir; return nil }
	if err := m.CheckRunnerDir(context.Background(), "/x/y"); err != nil || called != "/x/y" {
		t.Errorf("差し替え口を使っていない: %v, %q", err, called)
	}
}

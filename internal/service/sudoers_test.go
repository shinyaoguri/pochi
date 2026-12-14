package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const testBin = "/usr/local/bin/pochi"

func TestSudoersContent(t *testing.T) {
	data, err := SudoersContent(DefaultLayout(), testBin)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	var rules []string
	for _, line := range lines {
		if !strings.HasPrefix(line, "#") {
			rules = append(rules, line)
		}
	}
	// 規則は 3 行だけ。足すときは ADR を書く (docs/decisions/0024・0036・0045)
	want := []string{
		`_pochi ALL = (root) NOPASSWD: /usr/local/bin/pochi ^service (install|uninstall) runner/[a-z0-9]([a-z0-9-]{0,22}[a-z0-9])?-[1-9][0-9]{0,2}$`,
		`_pochi ALL = (root) NOPASSWD: /usr/local/bin/pochi ^update start v[0-9]+[.][0-9]+[.][0-9]+$`,
		`_pochi ALL = (_pochirunner) NOPASSWD: /usr/local/bin/pochi ^runner-user (add|(remove|forget) [a-z0-9]([a-z0-9-]{0,22}[a-z0-9])?-[1-9][0-9]{0,2})$`,
	}
	if !slices.Equal(rules, want) {
		t.Fatalf("規則が変わった:\n%s", data)
	}
	// ランナーのユーザー (= ジョブ) には何も許さない
	for _, rule := range rules {
		if strings.HasPrefix(rule, "_pochirunner") || strings.Contains(rule, "SETENV") {
			t.Errorf("許しすぎている: %q", rule)
		}
	}
	// 引数はワイルドカードではなく正規表現で縛る (`*` は空白をまたぎ、余計な引数を足せる)
	args := strings.TrimPrefix(rules[0], "_pochi ALL = (root) NOPASSWD: /usr/local/bin/pochi ")
	if !strings.HasPrefix(args, "^") || !strings.HasSuffix(args, "$") || strings.Contains(args, "*") && !strings.Contains(args, "]*") {
		t.Errorf("引数が正規表現で縛られていない: %q", args)
	}
	if strings.Contains(args, ".") {
		t.Errorf("引数の正規表現に、何にでも合う `.` がある: %q", args)
	}

	// sudo は引数を空白でつないだ 1 つの文字列を正規表現に掛ける。同じ掛け方で、通すものと通さないものを確かめる
	re := regexp.MustCompile(args)
	for _, ok := range []string{
		"service install runner/mac-mini-1-1",
		"service uninstall runner/mac-mini-1-999",
		"service install runner/a-1",
		"service install runner/" + strings.Repeat("a", 24) + "-12",
	} {
		if !re.MatchString(ok) {
			t.Errorf("%q を通さない", ok)
		}
	}
	for _, ng := range []string{
		"service install agent",
		"service install runner/mac-mini-1-1 --dir /tmp/evil",
		"service install --dir /tmp/evil runner/mac-mini-1-1",
		"service install --bin /tmp/evil agent",
		"service install runner/mac-mini-1-1 runner/x-1",
		"service install runner/../../etc-1",
		"service install runner/Mac-1",
		"service install runner/mac_mini-1",
		"service install runner/mac-mini-1-0",
		"service install runner/mac-mini-1-1000",
		"service install runner/" + strings.Repeat("a", 25) + "-1",
		"service install runner/-a-1",
		"service stop runner/mac-mini-1-1",
		"service start runner/mac-mini-1-1",
		"service install  runner/mac-mini-1-1",
		"service install runner/mac-mini-1-1 ",
		"service install runner/mac-mini-1-1\n--dir /tmp",
		"runner remove mac-mini-1-1",
		"init --org mylab",
		"",
	} {
		if re.MatchString(ng) {
			t.Errorf("%q を通す", ng)
		}
	}

	// 更新の要求 (docs/decisions/0045)。渡せるのは版の文字列だけ。`.` は文字の集まり [.] にして、sudoers の `\` のエスケープに頼らない
	args = strings.TrimPrefix(rules[1], "_pochi ALL = (root) NOPASSWD: /usr/local/bin/pochi ")
	if !strings.HasPrefix(args, "^") || !strings.HasSuffix(args, "$") || strings.Contains(strings.ReplaceAll(args, "[.]", ""), ".") ||
		strings.Contains(args, `\`) {
		t.Errorf("引数が正規表現で縛られていない: %q", args)
	}
	re = regexp.MustCompile(args)
	for _, ok := range []string{"update start v0.3.1", "update start v10.0.12"} {
		if !re.MatchString(ok) {
			t.Errorf("%q を通さない", ok)
		}
	}
	for _, ng := range []string{
		"update start 0.3.1",
		"update start v0.3",
		"update start v0x3x1",
		"update start v0.3.1-rc1",
		"update start v0.3.1 --base-url http://evil",
		"update start --base-url http://evil v0.3.1",
		"update start latest",
		"update run",
		"update start v0.3.1\nrun",
		"update start  v0.3.1",
		"update start v0.3.1 ",
		"update start ../v0.3.1",
		"",
	} {
		if re.MatchString(ng) {
			t.Errorf("%q を通す", ng)
		}
	}

	// ランナーのユーザーとしての規則
	args = strings.TrimPrefix(rules[2], "_pochi ALL = (_pochirunner) NOPASSWD: /usr/local/bin/pochi ")
	if !strings.HasPrefix(args, "^") || !strings.HasSuffix(args, "$") || strings.Contains(args, ".") {
		t.Errorf("引数が正規表現で縛られていない: %q", args)
	}
	re = regexp.MustCompile(args)
	for _, ok := range []string{
		"runner-user add",
		"runner-user remove mac-mini-1-1",
		"runner-user forget mac-mini-1-999",
	} {
		if !re.MatchString(ok) {
			t.Errorf("%q を通さない", ok)
		}
	}
	for _, ng := range []string{
		"runner-user add mac-mini-1-1",
		"runner-user add --token x",
		"runner-user remove",
		"runner-user remove mac-mini-1-1 mac-mini-1-2",
		"runner-user remove ../x-1",
		"runner-user forget Mac-1",
		"runner-user list",
		// 環境の確認は root の pochi setup だけが起こす (docs/decisions/0044)。エージェントからは呼べない
		"runner-user probe mac-mini-1-1",
		"runner add",
		"service install runner/mac-mini-1-1",
		"agent",
		"runner-user add ",
		"runner-user  add",
		"",
	} {
		if re.MatchString(ng) {
			t.Errorf("%q を通す", ng)
		}
	}
}

// 生成した文面を、この環境の visudo で検査する (読むだけ。visudo が無い環境では飛ばす)。
// sudoers を置くのは macOS だけなので、macOS でだけ確かめる。Linux の配布物の sudo には、引数の正規表現に
// 対応しない組み方のものがあり (CI の Ubuntu がそうだった)、文面が正しくても検査を通らない。
func TestSudoersContentPassesVisudo(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sudoers を置くのは macOS だけ")
	}
	if _, err := os.Stat(visudoPath); err != nil {
		t.Skip("visudo が無い")
	}
	data, err := SudoersContent(DefaultLayout(), testBin)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "pochi")
	if err := os.WriteFile(file, data, 0o440); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(visudoPath, "-cf", file).CombinedOutput(); err != nil {
		t.Errorf("visudo の検査を通らない: %v\n%s", err, out)
	}
}

func TestSudoersContentRejects(t *testing.T) {
	for _, bin := range []string{
		"", "pochi", "/usr/local/bin/my pochi", "/usr/local/bin/pochi*", "/usr/local/bin/pochi,ALL",
		"/usr/local/bin/../bin/pochi", "/usr/local/bin/pochi\n_pochi ALL=(ALL) NOPASSWD: ALL", "/usr/local/bin/", "/tmp/a:b", `/tmp/a\b`,
	} {
		if data, err := SudoersContent(DefaultLayout(), bin); err == nil {
			t.Errorf("パス %q を受け付けた:\n%s", bin, data)
		}
	}
	for _, user := range []string{"root", "", "_pochi ALL", "%admin", "a,b"} {
		l := DefaultLayout()
		l.User = user
		if _, err := SudoersContent(l, testBin); err == nil {
			t.Errorf("ユーザー名 %q を受け付けた", user)
		}
		l = DefaultLayout()
		l.RunnerUser = user
		if _, err := SudoersContent(l, testBin); err == nil {
			t.Errorf("ランナーのユーザー名 %q を受け付けた", user)
		}
	}
}

func TestSudoersBinary(t *testing.T) {
	l := DefaultLayout()
	for _, bin := range []string{testBin, "/opt/homebrew/bin/pochi"} {
		data, err := SudoersContent(l, bin)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := SudoersBinary(l, data); err != nil || got != bin {
			t.Errorf("SudoersBinary = %q, %v。want %q", got, err, bin)
		}
	}

	data, err := SudoersContent(l, testBin)
	if err != nil {
		t.Fatal(err)
	}
	for name, changed := range map[string]string{
		"空":          "",
		"何でも許す":      "_pochi ALL = (root) NOPASSWD: ALL\n",
		"規則を足した":     string(data) + "_pochi ALL = (root) NOPASSWD: ALL\n",
		"引数を広げた":     strings.Replace(string(data), "(install|uninstall)", "(install|uninstall|stop)", 1),
		"使えないパスを許した": strings.Replace(string(data), testBin, "/usr/local/bin/*", 1),
	} {
		if bin, err := SudoersBinary(l, []byte(changed)); err == nil {
			t.Errorf("%s: 変えられた文面を受け付けた (%s)", name, bin)
		}
	}
}

func TestManagedRunnerName(t *testing.T) {
	for _, name := range []string{"mac-mini-1-1", "a-1", "0-999", "a-b-c-10"} {
		if !ManagedRunnerName(name) {
			t.Errorf("%q を通さない", name)
		}
	}
	for _, name := range []string{"", "a", "a-0", "a-01", "a-1000", "A-1", "a_b-1", "-a-1", "a--", "manual", "a-1 --dir x", "../a-1", strings.Repeat("a", 25) + "-1"} {
		if ManagedRunnerName(name) {
			t.Errorf("%q を通す", name)
		}
	}
}

// trustedTree は、いまのユーザーの所有で group・other が書けない top/bin/pochi を作る。
func trustedTree(t *testing.T) (top, bin string) {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(top, "bin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "pochi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return top, bin
}

func TestCheckTrustedPath(t *testing.T) {
	uid := os.Getuid()
	top, bin := trustedTree(t)
	if err := checkTrustedPath(bin, top, uid); err != nil {
		t.Fatalf("正しい配置を弾いた: %v", err)
	}

	tests := map[string]struct {
		breakIt func(t *testing.T, top, bin string) string
		want    string
		problem PathProblem
		// parent は、通らなかったのがバイナリの上のディレクトリか (置き直しでは直らない)
		parent bool
	}{
		"バイナリを group が書ける": {func(t *testing.T, _, bin string) string { chmod(t, bin, 0o775); return bin }, "所有者以外が書ける", PathWritable, false},
		"バイナリを other が書ける": {func(t *testing.T, _, bin string) string { chmod(t, bin, 0o757); return bin }, "所有者以外が書ける", PathWritable, false},
		"ディレクトリを group が書ける (Homebrew の形)": {func(t *testing.T, _, bin string) string {
			chmod(t, filepath.Dir(bin), 0o775)
			return bin
		}, "所有者以外が書ける", PathWritable, true},
		"上のディレクトリを other が書ける": {func(t *testing.T, top, bin string) string { chmod(t, top, 0o757); return bin }, "所有者以外が書ける", PathWritable, true},
		"バイナリがシンボリックリンク": {func(t *testing.T, _, bin string) string {
			link := filepath.Join(filepath.Dir(bin), "link")
			if err := os.Symlink(bin, link); err != nil {
				t.Skip(err)
			}
			return link
		}, "シンボリックリンク", PathSymlink, false},
		"途中がシンボリックリンク": {func(t *testing.T, top, _ string) string {
			if err := os.Symlink(filepath.Join(top, "bin"), filepath.Join(top, "alias")); err != nil {
				t.Skip(err)
			}
			return filepath.Join(top, "alias", "pochi")
		}, "シンボリックリンク", PathSymlink, true},
		"バイナリが無い":     {func(_ *testing.T, _, bin string) string { return bin + "-missing" }, "確かめられない", PathUnreadable, false},
		"バイナリがディレクトリ": {func(_ *testing.T, _, bin string) string { return filepath.Dir(bin) }, "通常のファイルでない", PathNotRegular, false},
		"相対パス":        {func(*testing.T, string, string) string { return "bin/pochi" }, "絶対パスでない", PathNotClean, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			top, bin := trustedTree(t)
			target := tt.breakIt(t, top, bin)
			err := checkTrustedPath(target, top, uid)
			// 一時ディレクトリのパスにはテストの名前が入るので、除いてから比べる
			if err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), top, ""), tt.want) {
				t.Errorf("エラー %v が %q を含まない", err, tt.want)
			}
			var perr *UntrustedPathError
			if !errors.As(err, &perr) {
				t.Fatalf("エラー %v が *UntrustedPathError でない", err)
			}
			if perr.Problem != tt.problem || perr.InParent() != tt.parent || perr.Bin != target {
				t.Errorf("Problem = %d, InParent = %v, Bin = %s (Path %s)。想定は %d, %v, %s", perr.Problem, perr.InParent(), perr.Bin, perr.Path, tt.problem, tt.parent, target)
			}
		})
	}

	// 所有者が違えば弾く (いまのユーザーの所有のファイルを、別の uid のものとして確かめる)
	err := checkTrustedPath(bin, top, uid+1)
	var perr *UntrustedPathError
	if err == nil || !strings.Contains(err.Error(), "所有者") || !errors.As(err, &perr) {
		t.Fatalf("所有者の違いを見逃した: %v", err)
	}
	if perr.Problem != PathOwner || perr.UID != uid || perr.WantUID != uid+1 || perr.InParent() {
		t.Errorf("所有者の違いの中身 = %+v", perr)
	}
	// 根まで確かめる本物の検査では、いまのユーザーの所有のバイナリは通らない (root でテストを動かさない限り)
	if uid != 0 {
		if err := CheckSudoersBinary(bin); err == nil {
			t.Error("root の所有でないバイナリを通した")
		}
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// visudoCommander は visudo の呼び出しを記録し、fail があればそれを返す。検査の時点のファイルの中身も覚える。
type visudoCommander struct {
	// sudoVersion は `sudo -V` の出力。空なら対応している版を返す。
	sudoVersion string
	calls       [][]string
	seen        []byte
	mode        os.FileMode
	fail        error
}

func (c *visudoCommander) Run(_ context.Context, argv []string) ([]byte, error) {
	c.calls = append(c.calls, argv)
	if len(argv) == 2 && argv[0] == sudoPath {
		if c.sudoVersion == "" {
			return []byte("Sudo version 1.9.17p2\n"), nil
		}
		return []byte(c.sudoVersion), nil
	}
	if len(argv) == 3 && argv[0] == visudoPath {
		c.seen, _ = os.ReadFile(argv[2])
		if info, err := os.Stat(argv[2]); err == nil {
			c.mode = info.Mode().Perm()
		}
	}
	return nil, c.fail
}

func sudoersManager(t *testing.T) (*Manager, *visudoCommander) {
	t.Helper()
	l := DefaultLayout()
	l.SudoersFile = filepath.Join(t.TempDir(), "pochi")
	cmd := &visudoCommander{}
	return &Manager{Layout: l, Cmd: cmd}, cmd
}

func TestInstallSudoers(t *testing.T) {
	m, cmd := sudoersManager(t)
	data, _ := SudoersContent(m.Layout, testBin)
	steps, err := m.planSudoers(data)
	if err != nil || len(steps) != 1 || steps[0].Kind != StepInstallSudoers {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	if !strings.Contains(steps[0].String(), "visudo -cf") || !strings.Contains(steps[0].String(), "0440") {
		t.Errorf("表示に検査と権限が出ない: %s", steps[0])
	}
	if err := m.Apply(context.Background(), steps, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	// visudo には、置く前の一時ファイルを渡す。その名前は sudo が読まない形 (`.` を含む)
	if len(cmd.calls) != 1 || cmd.calls[0][0] != visudoPath || cmd.calls[0][1] != "-cf" {
		t.Fatalf("visudo の呼び出し: %v", cmd.calls)
	}
	tmp := cmd.calls[0][2]
	if tmp == m.Layout.SudoersFile || !strings.Contains(filepath.Base(tmp), ".") || filepath.Dir(tmp) != filepath.Dir(m.Layout.SudoersFile) {
		t.Errorf("検査したファイルが %s", tmp)
	}
	if string(cmd.seen) != string(data) || cmd.mode != 0o440 {
		t.Errorf("検査の時点の中身・権限が違う: %04o\n%s", cmd.mode, cmd.seen)
	}
	got, err := os.ReadFile(m.Layout.SudoersFile)
	if err != nil || string(got) != string(data) {
		t.Fatalf("置かれた中身が違う: %v\n%s", err, got)
	}
	if info, _ := os.Stat(m.Layout.SudoersFile); info.Mode().Perm() != 0o440 {
		t.Errorf("権限が %04o", info.Mode().Perm())
	}
	if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
		t.Errorf("一時ファイルが残っている")
	}

	// 同じ内容なら何もしない
	if steps, err := m.planSudoers(data); err != nil || len(steps) != 0 {
		t.Errorf("同じ内容なのに操作がある: %+v, %v", steps, err)
	}
	// 内容が変われば (バイナリの場所が変わった)、置き直す
	other, _ := SudoersContent(m.Layout, "/usr/local/sbin/pochi")
	steps, _ = m.planSudoers(other)
	if len(steps) != 1 {
		t.Fatalf("内容が変わったのに操作が無い")
	}
	if err := m.Apply(context.Background(), steps, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(m.Layout.SudoersFile); string(got) != string(other) {
		t.Errorf("置き直されていない:\n%s", got)
	}
	// 権限が緩んでいれば (sudo が読まなくなる)、置き直す
	chmod(t, m.Layout.SudoersFile, 0o644)
	if steps, _ := m.planSudoers(other); len(steps) != 1 {
		t.Errorf("権限が違うのに操作が無い")
	}

	// 消す。置かれていなければ何もしない
	remove := m.PlanRemoveSudoers()
	if len(remove) != 1 || remove[0].Kind != StepRemoveFile || remove[0].Path != m.Layout.SudoersFile {
		t.Fatalf("remove = %+v", remove)
	}
	if err := m.Apply(context.Background(), remove, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if steps := m.PlanRemoveSudoers(); len(steps) != 0 {
		t.Errorf("もう無いのに操作がある: %+v", steps)
	}
}

// visudo の検査を通らない文面は置かない。前からあるファイルもそのまま残す。
func TestInstallSudoersRejectedByVisudo(t *testing.T) {
	m, cmd := sudoersManager(t)
	if err := os.WriteFile(m.Layout.SudoersFile, []byte("# old\n"), 0o440); err != nil {
		t.Fatal(err)
	}
	cmd.fail = &ExitError{Argv: []string{visudoPath}, Code: 1, Output: "syntax error near line 3"}
	steps, err := m.planSudoers([]byte("broken\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = m.Apply(context.Background(), steps, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "visudo の検査を通らない") || !strings.Contains(err.Error(), "syntax error") {
		t.Fatalf("エラーが違う: %v", err)
	}
	if got, _ := os.ReadFile(m.Layout.SudoersFile); string(got) != "# old\n" {
		t.Errorf("検査を通らない文面で置き換えた:\n%s", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(m.Layout.SudoersFile))
	if len(entries) != 1 {
		t.Errorf("一時ファイルが残っている: %v", entries)
	}
	// visudo を起動できないときも置かない
	cmd.fail = errors.New("exec: not found")
	if err := m.Apply(context.Background(), steps, &strings.Builder{}); err == nil {
		t.Error("visudo を起動できないのに置いた")
	}
}

// 書き換えられる場所のバイナリには、sudoers を置かない。
func TestPlanSudoersRefusesUntrustedBinary(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root では、一時ディレクトリのバイナリも root の所有になる")
	}
	m, _ := sudoersManager(t)
	_, bin := trustedTree(t)
	steps, err := m.PlanSudoers(context.Background(), bin)
	if err == nil || len(steps) != 0 || !strings.Contains(err.Error(), "所有者") {
		t.Errorf("root の所有でないバイナリを許した: %+v, %v", steps, err)
	}
}

func TestUntrustedPathErrorFixCommand(t *testing.T) {
	tests := map[PathProblem]string{
		PathWritable:   "sudo chmod go-w /usr/local/bin",
		PathOwner:      "sudo chown root:wheel /usr/local/bin",
		PathSymlink:    "",
		PathNotDir:     "",
		PathUnreadable: "",
	}
	for problem, want := range tests {
		e := &UntrustedPathError{Bin: "/usr/local/bin/pochi", Path: "/usr/local/bin", Problem: problem}
		if got := e.FixCommand(); got != want {
			t.Errorf("Problem %d の FixCommand = %q、想定は %q", problem, got, want)
		}
	}
}

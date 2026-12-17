package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/service"
)

// recordingCommander は実行されたコマンドを記録し、マシンには触らない。
// launchctl print は loaded にあるラベルだけ成功させ、bootout でそのラベルを外す。
// enable・disable は無効の表 disabled を書き換え、print-disabled はその表を答える。
type recordingCommander struct {
	calls  []string
	loaded map[string]string
	// disabled は launchd の無効の表 (ラベル → 無効か)。表に無いラベルは印が付いていない。
	disabled map[string]bool
	// failOn が空でなければ、それを含むコマンドを失敗させる。
	failOn string
	// sudoVersion は `sudo -V` の出力。空なら対応している版を返す。
	sudoVersion string
	// displayUser なら、pochi が作った表示専用ユーザー pochi-display (UID 502。ログインしていない) がいる。
	displayUser bool
}

func (c *recordingCommander) Run(_ context.Context, argv []string) ([]byte, error) {
	line := service.Quote(argv)
	c.calls = append(c.calls, line)
	if c.failOn != "" && strings.Contains(line, c.failOn) {
		return []byte("boom"), &service.ExitError{Argv: argv, Code: 1, Output: "boom"}
	}
	switch {
	case strings.Contains(line, "launchctl print system/"):
		out, ok := c.loaded[strings.TrimPrefix(argv[2], "system/")]
		if !ok {
			return nil, &service.ExitError{Argv: argv, Code: 113}
		}
		return []byte(out), nil
	case strings.Contains(line, "launchctl bootout system/"):
		delete(c.loaded, strings.TrimPrefix(argv[2], "system/"))
	case strings.Contains(line, "launchctl print-disabled system"):
		out := "disabled services = {\n"
		for label, disabled := range c.disabled {
			out += fmt.Sprintf("\t%q => %s\n", label, map[bool]string{true: "disabled", false: "enabled"}[disabled])
		}
		return []byte(out + "}\n"), nil
	case strings.Contains(line, "launchctl enable system/"), strings.Contains(line, "launchctl disable system/"):
		if c.disabled == nil {
			c.disabled = map[string]bool{}
		}
		c.disabled[strings.TrimPrefix(argv[2], "system/")] = argv[1] == "disable"
	case argv[0] == "/usr/bin/install" && len(argv) >= 2 && argv[len(argv)-2] == os.DevNull:
		// ログファイルの用意。次の計画で「用意済み」と読めるよう、置き場 (テストでは一時ディレクトリ) に作る
		if err := os.WriteFile(argv[len(argv)-1], nil, 0o644); err != nil {
			return nil, err
		}
	case line == "/usr/bin/sudo -V" && c.sudoVersion != "":
		return []byte(c.sudoVersion), nil
	case line == "/usr/bin/sudo -V":
		return []byte("Sudo version 1.9.17p2\nSudoers policy plugin version 1.9.17p2\n"), nil
	case c.displayUser && line == "/usr/bin/dscl . -list /Users":
		return []byte("root\npochi-display\n"), nil
	case c.displayUser && line == "/usr/bin/dscl -plist . -read /Users/pochi-display":
		return []byte(`<?xml version="1.0"?><plist version="1.0"><dict>` +
			`<key>dsAttrTypeStandard:UniqueID</key><array><string>502</string></array>` +
			`<key>dsAttrTypeStandard:Comment</key><array><string>` + service.DisplayUserMarker + `</string></array>` +
			`</dict></plist>`), nil
	case strings.HasPrefix(line, "/usr/bin/dsmemberutil checkmembership"):
		return []byte("user is not a member of the group\n"), nil
	case strings.HasPrefix(line, "/bin/launchctl print gui/"):
		return nil, &service.ExitError{Argv: argv, Code: 113}
	case strings.Contains(line, "-list /Users"):
		return []byte("root 0\n"), nil
	case strings.Contains(line, "-list /Groups"):
		return []byte("wheel 0\n"), nil
	}
	return nil, nil
}

// mutations は、読むだけのコマンドを除いた実行の記録。
func (c *recordingCommander) mutations() []string {
	var out []string
	for _, call := range c.calls {
		if strings.Contains(call, "launchctl print ") || strings.Contains(call, "launchctl print-disabled ") || strings.Contains(call, " -list ") || strings.HasSuffix(call, "sudo -V") {
			continue
		}
		out = append(out, call)
	}
	return out
}

func newServiceDeps(t *testing.T, euid int) (serviceDeps, *recordingCommander) {
	t.Helper()
	cmd := &recordingCommander{loaded: map[string]string{}}
	layout := service.DefaultLayout()
	layout.LaunchDaemonsDir = t.TempDir()
	layout.LogDir = t.TempDir()
	layout.SudoersFile = filepath.Join(t.TempDir(), "pochi")
	return serviceDeps{
		goos:       "darwin",
		euid:       euid,
		executable: func() (string, error) { return "/opt/homebrew/bin/pochi", nil },
		manager: &service.Manager{
			Layout: layout, Cmd: cmd, Sleep: func(time.Duration) {},
			// 実機の /opt/homebrew/bin は管理者の所有で、本物の検査は通らない。ここでは通るものとして扱う
			CheckBinary: func(string) error { return nil },
			// ランナーのディレクトリ (_pochirunner の持ち物) も用意できない。本物の検査は internal/service で確かめる
			RunnerDirCheck: func(context.Context, string) error { return nil },
		},
	}, cmd
}

const agentLabel = "io.github.shinyaoguri.pochi.agent"

// 管理者権限が無ければ、実行する操作を見せるだけで何も実行しない。
func TestServiceInstallWithoutRootOnlyShowsPlan(t *testing.T) {
	deps, cmd := newServiceDeps(t, 501)
	var stdout, stderr bytes.Buffer
	code := serviceMain(context.Background(), deps, []string{"install", "agent"}, &stdout, &stderr)
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	for _, want := range []string{
		"/usr/bin/dscl . -create /Users/_pochi UniqueID 450",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/secrets",
		"<string>/opt/homebrew/bin/pochi</string>",
		"/bin/launchctl bootstrap system " + deps.manager.Layout.PlistPath(agentLabel),
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("表示した操作に %q が無い:\n%s", want, stdout.String())
		}
	}
	check(t, "stderr", stderr.String(), "sudo")
	if got := cmd.mutations(); len(got) != 0 {
		t.Errorf("管理者権限が無いのに実行した: %q", got)
	}
	if _, err := os.Stat(deps.manager.Layout.PlistPath(agentLabel)); !errors.Is(err, os.ErrNotExist) {
		t.Error("管理者権限が無いのに plist を書いた")
	}
}

// ランナーのディレクトリが揃っていなければ、何も実行せずに止まる。当て直しはしない (#90)。
func TestServiceInstallRunnerRejectsUnownedDir(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	deps.manager.RunnerDirCheck = func(context.Context, string) error {
		return errors.New("所有者が違う")
	}
	code, stdout, stderr := svcRun(deps, "install", "runner/mac-01")
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	check(t, "stderr", stderr, "所有者が違う")
	if got := cmd.mutations(); len(got) != 0 {
		t.Errorf("揃っていないのに実行した: %q (stdout: %s)", got, stdout)
	}
}

// root でなければ置き場を覗けないことがある。そのときは計画を見せ、確かめるのは sudo で実行したときにする。
func TestServiceInstallRunnerWithoutRootDefersDirCheck(t *testing.T) {
	deps, _ := newServiceDeps(t, 501)
	deps.manager.RunnerDirCheck = func(_ context.Context, dir string) error {
		return &fs.PathError{Op: "lstat", Path: dir, Err: fs.ErrPermission}
	}
	code, stdout, stderr := svcRun(deps, "install", "--dry-run", "runner/mac-01")
	if code != exitOK {
		t.Errorf("終了コード = %d, want %d (stderr: %s)", code, exitOK, stderr)
	}
	check(t, "stderr", stderr, "sudo を付けて実行したときに確かめます")
	if !strings.Contains(stdout, "runner.mac-01") {
		t.Errorf("計画を見せていない:\n%s", stdout)
	}
	// root なら、確かめられないのは誤り
	deps.euid = 0
	if code, _, _ := svcRun(deps, "install", "--dry-run", "runner/mac-01"); code != exitError {
		t.Errorf("root で確かめられないのに続けた: 終了コード %d", code)
	}
}

// --dry-run は root でも実行しない。
func TestServiceInstallDryRun(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	var stdout, stderr bytes.Buffer
	code := serviceMain(context.Background(), deps, []string{"install", "--dry-run", "runner/mac-01"}, &stdout, &stderr)
	if code != exitOK {
		t.Errorf("終了コード = %d, want %d (stderr: %s)", code, exitOK, stderr.String())
	}
	if want := "<string>/var/pochi/runners/mac-01/run.sh</string>"; !strings.Contains(stdout.String(), want) {
		t.Errorf("表示した操作に %q が無い:\n%s", want, stdout.String())
	}
	// ランナーのディレクトリの中身は当て直さない (#90)
	for _, unwanted := range []string{"chown", "chmod"} {
		if strings.Contains(stdout.String(), unwanted) {
			t.Errorf("表示した操作に %s がある:\n%s", unwanted, stdout.String())
		}
	}
	check(t, "stderr", stderr.String(), "")
	if got := cmd.mutations(); len(got) != 0 {
		t.Errorf("--dry-run なのに実行した: %q", got)
	}
}

func TestServiceInstallAsRoot(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	var checked []string
	deps.manager.RunnerDirCheck = func(_ context.Context, dir string) error {
		checked = append(checked, dir)
		return nil
	}
	var stdout, stderr bytes.Buffer
	args := []string{"install", "--dir", "/opt/runners/a", "runner/a"}
	code := serviceMain(context.Background(), deps, args, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("終了コード = %d, want %d (stderr: %s)", code, exitOK, stderr.String())
	}
	label := "io.github.shinyaoguri.pochi.runner.a"
	got := cmd.mutations()
	// ユーザー (2 つで 22 とメンバー 1) → ディレクトリ (10) → ランナーの作業領域 (5。ジョブのユーザーとして作る。0040) →
	// ログファイル (1) → launchctl (enable と bootstrap の 2) の順。ランナーのディレクトリには触らない (#90)
	if len(got) != 41 {
		t.Fatalf("実行したコマンドの数 = %d, want 41: %q", len(got), got)
	}
	for _, call := range got {
		if strings.Contains(call, "/opt/runners/a") && !strings.Contains(call, "launchctl") {
			t.Errorf("ランナーのディレクトリに触った: %q", call)
		}
	}
	if !slices.Equal(checked, []string{"/opt/runners/a"}) {
		t.Errorf("確かめたディレクトリ = %q, want /opt/runners/a", checked)
	}
	for i, want := range map[int]string{
		0:  "/usr/bin/dscl . -create /Groups/_pochi",
		23: "/usr/bin/install -d -o _pochi -g _pochirunner -m 751 /var/pochi",
		33: "/usr/bin/sudo -n -u _pochirunner /bin/mkdir -p -m 700 " + deps.manager.Layout.JobArea("a").Root,
		37: "/usr/bin/sudo -n -u _pochirunner /bin/mkdir -p -m 700 " + deps.manager.Layout.JobArea("a").Tmp,
		38: service.Quote([]string{"/usr/bin/install", "-o", "_pochirunner", "-g", "_pochirunner", "-m", "644", "/dev/null", deps.manager.Layout.LogPath(label)}),
		40: "/bin/launchctl bootstrap system " + deps.manager.Layout.PlistPath(label),
	} {
		if got[i] != want {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want)
		}
	}
	data, err := os.ReadFile(deps.manager.Layout.PlistPath(label))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<string>/opt/runners/a/run.sh</string>") {
		t.Errorf("plist が --dir を指していない:\n%s", data)
	}

	// 入れ終えたあとにもう一度実行しても、何もしない
	cmd.loaded[label] = ""
	cmd.calls = nil
	stdout.Reset()
	if code := serviceMain(context.Background(), deps, args, &stdout, &stderr); code != exitOK {
		t.Fatalf("2 回目の終了コード = %d (stderr: %s)", code, stderr.String())
	}
	check(t, "stdout", stdout.String(), "変更はありません")
	if got := cmd.mutations(); len(got) != 0 {
		t.Errorf("2 回目に実行した: %q", got)
	}
}

func TestServiceLifecycle(t *testing.T) {
	ctx := context.Background()
	deps, cmd := newServiceDeps(t, 0)
	path := deps.manager.Layout.PlistPath(agentLabel)
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd.loaded[agentLabel] = "\tstate = running\n\tpid = 42\n"
	if err := os.WriteFile(deps.manager.Layout.LogPath(agentLabel), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		args       []string
		wantCalls  []string
		wantStdout string
	}{
		{[]string{"status"}, nil, "agent\trunning\tpid 42"},
		{[]string{"stop", "agent"}, []string{
			"/bin/launchctl disable system/" + agentLabel,
			"/bin/launchctl bootout system/" + agentLabel,
		}, "完了しました"},
		{[]string{"status", "agent"}, nil, "agent\tstopped"},
		{[]string{"start", "agent"}, []string{
			"/bin/launchctl enable system/" + agentLabel,
			"/bin/launchctl bootstrap system " + path,
		}, "完了しました"},
		{[]string{"uninstall", "agent"}, nil, "完了しました"},
		{[]string{"status", "agent"}, nil, "agent\tnot-installed"},
		{[]string{"status"}, nil, "登録されているサービスはありません"},
		{[]string{"uninstall", "agent"}, nil, "変更はありません"},
	}
	for _, step := range steps {
		cmd.calls = nil
		var stdout, stderr bytes.Buffer
		if code := serviceMain(ctx, deps, step.args, &stdout, &stderr); code != exitOK {
			t.Fatalf("%v: 終了コード = %d (stderr: %s)", step.args, code, stderr.String())
		}
		check(t, "stdout", stdout.String(), step.wantStdout)
		if got := strings.Join(cmd.mutations(), "\n"); got != strings.Join(step.wantCalls, "\n") {
			t.Errorf("%v: 実行したコマンドが違う:\n got %q\nwant %q", step.args, got, step.wantCalls)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("uninstall しても plist が残っている")
	}
}

// ログファイルが消えていたら、status が理由と直し方を添える (#97)。
func TestServiceStatusReportsMissingLog(t *testing.T) {
	deps, cmd := newServiceDeps(t, 501)
	runnerLabel := "io.github.shinyaoguri.pochi.runner.mac-1-1"
	for _, label := range []string{agentLabel, runnerLabel} {
		if err := os.WriteFile(deps.manager.Layout.PlistPath(label), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd.loaded[agentLabel] = "\tstate = spawn scheduled\n\tlast exit code = 78: EX_CONFIG\n"
	cmd.loaded[runnerLabel] = "\tstate = running\n\tpid = 42\n"

	var stdout, stderr bytes.Buffer
	if code := serviceMain(context.Background(), deps, []string{"status"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr.String())
	}
	logs := deps.manager.Layout.LogDir
	want := "agent\twaiting\t前回の終了: 78: EX_CONFIG\n" +
		"  注意: ログファイル " + filepath.Join(logs, "agent.log") + " が無い。launchd は作り直さないので起動できない。" +
		"sudo pochi service install agent で作り直す\n" +
		"runner/mac-1-1\trunning\tpid 42\n" +
		"  注意: ログファイル " + filepath.Join(logs, "runner.mac-1-1.log") + " が無い。launchd は作り直さないので次に起動し直すときに失敗する。" +
		"sudo pochi service install runner/mac-1-1 で作り直す\n"
	if got := stdout.String(); got != want {
		t.Errorf("stdout:\n got %q\nwant %q", got, want)
	}

	// 作り直せば、添えない
	for _, label := range []string{agentLabel, runnerLabel} {
		if err := os.WriteFile(deps.manager.Layout.LogPath(label), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	if code := serviceMain(context.Background(), deps, []string{"status"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "注意") {
		t.Errorf("ログファイルがあるのに注意を添えた: %q", stdout.String())
	}
}

func TestServiceErrors(t *testing.T) {
	tests := []struct {
		name       string
		goos       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{"操作なし", "darwin", nil, exitUsage, "使い方"},
		{"未知の操作", "darwin", []string{"restart", "agent"}, exitUsage, `未知の操作 "restart"`},
		{"未知のフラグ", "darwin", []string{"stop", "--force", "agent"}, exitUsage, "force"},
		{"未知の対象", "darwin", []string{"start", "display"}, exitUsage, `対象 "display" が分からない`},
		{"使えないランナー名", "darwin", []string{"install", "runner/a.b"}, exitUsage, "使えない"},
		{"install は対象 1 つ", "darwin", []string{"install", "agent", "runner/a"}, exitUsage, "対象を 1 つ指定する"},
		{"stop は対象が要る", "darwin", []string{"stop"}, exitUsage, "対象を 1 つ以上指定する"},
		{"--dir は runner だけ", "darwin", []string{"install", "--dir", "/opt/x/y", "agent"}, exitUsage, "--dir は runner"},
		{"--bin は agent だけ", "darwin", []string{"install", "--bin", "/opt/pochi", "runner/a"}, exitUsage, "--bin は agent"},
		{"--bin は絶対パス", "darwin", []string{"install", "--bin", "pochi", "agent"}, exitUsage, "絶対パス"},
		{"--dir が浅すぎる", "darwin", []string{"install", "--dir", "/Users", "runner/a"}, exitUsage, "浅すぎる"},
		{"登録されていないものは start できない", "darwin", []string{"start", "agent"}, exitError, "インストールされていない: agent"},
		{"macOS 以外", "linux", []string{"status"}, exitError, "macOS でだけ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, cmd := newServiceDeps(t, 0)
			deps.goos = tt.goos
			var stdout, stderr bytes.Buffer
			code := serviceMain(context.Background(), deps, tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("終了コード = %d, want %d (stderr: %s)", code, tt.wantCode, stderr.String())
			}
			check(t, "stderr", stderr.String(), tt.wantStderr)
			if len(cmd.calls) != 0 && tt.wantCode == exitUsage {
				t.Errorf("使い方の誤りなのにコマンドを実行した: %q", cmd.calls)
			}
			if tt.goos != "darwin" && len(cmd.calls) != 0 {
				t.Errorf("macOS 以外でコマンドを実行した: %q", cmd.calls)
			}
		})
	}
}

func TestServiceHelp(t *testing.T) {
	deps, _ := newServiceDeps(t, 501)
	for _, args := range [][]string{{"--help"}, {"install", "--help"}} {
		var stdout, stderr bytes.Buffer
		if code := serviceMain(context.Background(), deps, args, &stdout, &stderr); code != exitOK {
			t.Errorf("%v: 終了コード = %d", args, code)
		}
		check(t, "stdout", stdout.String(), "pochi service install")
		check(t, "stderr", stderr.String(), "")
	}
}

// ヘルプは、ランナーを _pochirunner の LaunchDaemon として書く (docs/decisions/0036)。
// ユーザーを分ける前の「ランナーとエージェントを _pochi ユーザーの LaunchDaemon として」が残っていた (#326)
func TestServiceHelpNamesRunnerUser(t *testing.T) {
	deps, _ := newServiceDeps(t, 501)
	var stdout, stderr bytes.Buffer
	if code := serviceMain(context.Background(), deps, []string{"--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d", code)
	}
	help := stdout.String()
	first, _, _ := strings.Cut(help, "\n")
	check(t, "1 行目", first, "エージェントは _pochi")
	check(t, "1 行目", first, "ランナーは _pochirunner")
	check(t, "uninstall の行", helpLine(help, "uninstall は"), "_pochi と _pochirunner のユーザー")
}

// helpLine は、ヘルプの中で prefix から始まる最初の行を返す。無ければ空。
func helpLine(help, prefix string) string {
	for line := range strings.SplitSeq(help, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// ランナーの置き場がエージェントのユーザーの持ち物 (ユーザーを分ける前の置き方) なら、置き場を当て直さずに止まる。
// 実機の _pochi の代わりに、いまのユーザーと、その持ち物のディレクトリを使う
func TestServiceInstallStopsOnLegacyLayout(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Skip("いまのユーザーが分からない:", err)
	}
	for _, target := range []string{"agent", "runner/mac-01"} {
		deps, cmd := newServiceDeps(t, 0)
		deps.manager.Layout.User = me.Username
		deps.manager.Layout.RunnersDir = t.TempDir()
		var stdout, stderr bytes.Buffer
		code := serviceMain(context.Background(), deps, []string{"install", target}, &stdout, &stderr)
		if code == exitOK || !strings.Contains(stderr.String(), "sudo pochi uninstall") {
			t.Errorf("%s: 終了コード = %d (stderr: %s)", target, code, stderr.String())
		}
		if got := cmd.mutations(); len(got) != 0 {
			t.Errorf("%s: 止まる前に実行した: %q", target, got)
		}
	}
}

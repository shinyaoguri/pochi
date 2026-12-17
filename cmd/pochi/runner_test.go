package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// fakeRunnerOps は GitHub とマシンに触らない runnerOps。呼ばれ方を記録する。
type fakeRunnerOps struct {
	added   []runner.Spec
	removed []string
	err     error
}

func (f *fakeRunnerOps) Add(_ context.Context, spec runner.Spec) (runner.Instance, error) {
	f.added = append(f.added, spec)
	if f.err != nil {
		return runner.Instance{}, f.err
	}
	return runner.Instance{
		Name: spec.MachineID + "-1", Scope: spec.Scope, Group: spec.Group, Labels: spec.Labels,
		RunnerVersion: "2.338.2", Registered: true, Dir: "/var/pochi/runners/" + spec.MachineID + "-1",
	}, nil
}

func (f *fakeRunnerOps) Remove(_ context.Context, name string) error {
	f.removed = append(f.removed, name)
	return f.err
}

type runnerFixture struct {
	deps   runnerDeps
	ops    *fakeRunnerOps
	cmd    *recordingCommander
	opened []runnerAuth
	layout service.Layout
}

// newRunnerFixture は、一時ディレクトリを置き場にした runnerDeps を返す。user は実行しているユーザーの名前。
func newRunnerFixture(t *testing.T, user string, euid int) *runnerFixture {
	t.Helper()
	root := t.TempDir()
	layout := service.DefaultLayout()
	layout.RunnersDir = filepath.Join(root, "runners")
	layout.SecretsDir = filepath.Join(root, "secrets")
	layout.ConfigDir = filepath.Join(root, "config")
	layout.HooksDir = filepath.Join(root, "hooks")
	layout.HookInboxDir = filepath.Join(root, "hooks", "inbox")
	layout.MachineFile = filepath.Join(root, "machine.json")
	layout.SudoersFile = filepath.Join(root, "sudoers.d", "pochi")
	layout.LaunchDaemonsDir = filepath.Join(root, "LaunchDaemons")
	layout.LogDir = filepath.Join(root, "Logs")
	for _, dir := range []string{layout.RunnersDir, layout.SecretsDir, layout.LaunchDaemonsDir, layout.LogDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := &runnerFixture{
		ops:    &fakeRunnerOps{},
		cmd:    &recordingCommander{loaded: map[string]string{}},
		layout: layout,
	}
	f.deps = runnerDeps{
		goos:     "darwin",
		euid:     euid,
		username: func() (string, error) { return user, nil },
		service:  &service.Manager{Layout: layout, Cmd: f.cmd, Sleep: func(time.Duration) {}},
		local:    &runner.Manager{Layout: layout},
		open: func(_ context.Context, auth runnerAuth) (runnerOps, error) {
			f.opened = append(f.opened, auth)
			return f.ops, nil
		},
	}
	return f
}

func (f *runnerFixture) run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runnerMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// putMarker は、pochi が作ったランナーのディレクトリを印だけで用意する。
func (f *runnerFixture) putMarker(t *testing.T, name, marker string) string {
	t.Helper()
	dir := f.layout.RunnerDir(name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, runner.MarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func registeredMarker(name string) string {
	return `{"version":1,"name":"` + name + `","machine_id":"mac-mini-1","scope":"org:mylab","group":"lab-default",` +
		`"labels":["macos","gpu"],"runner_version":"2.338.2","registered":true}`
}

func TestRunnerUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"操作が無い", nil, "使い方"},
		{"未知の操作", []string{"nope"}, `未知の操作 "nope"`},
		{"未知のフラグ", []string{"add", "--nope"}, "nope"},
		{"add に --id が無い", []string{"add", "--app-id", "1", "--org", "mylab"}, "必須"},
		{"add に --app-id が無い", []string{"add", "--id", "mac-mini-1", "--org", "mylab"}, "必須"},
		{"add に --org が無い", []string{"add", "--id", "mac-mini-1", "--app-id", "1"}, "必須"},
		{"add に余分な引数", []string{"add", "--id", "mac-mini-1", "--app-id", "1", "--org", "mylab", "x"}, "必須"},
		{"add のマシン ID が使えない", []string{"add", "--id", "Mac_Mini", "--app-id", "1", "--org", "mylab"}, "id"},
		{"add の org が使えない", []string{"add", "--id", "mac-mini-1", "--app-id", "1", "--org", "my/lab"}, "scope"},
		{"add のラベルが使えない", []string{"add", "--id", "mac-mini-1", "--app-id", "1", "--org", "mylab", "--labels", "a,,b"}, "labels[1]"},
		{"remove に名前が無い", []string{"remove", "--app-id", "1"}, "ランナー名"},
		{"remove に --app-id が無い", []string{"remove", "mac-mini-1-1"}, "--app-id"},
		{"remove の名前が使えない", []string{"remove", "--app-id", "1", "../x"}, "使えない"},
		{"list に余分な引数", []string{"list", "x"}, "余分な引数"},
		{"setup に余分な引数", []string{"setup", "x"}, "余分な引数"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t, "_pochi", 450)
			// 使い方の誤りは OS を問わず同じ
			f.deps.goos = "linux"
			code, stdout, stderr := f.run(tt.args...)
			if code != exitUsage {
				t.Errorf("終了コード = %d, want %d", code, exitUsage)
			}
			check(t, "stdout", stdout, "")
			check(t, "stderr", stderr, tt.want)
			if len(f.opened) != 0 {
				t.Errorf("使い方の誤りなのに GitHub へつなごうとした")
			}
		})
	}
}

func TestRunnerHelp(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	for _, args := range [][]string{{"--help"}, {"add", "--help"}} {
		code, stdout, stderr := f.run(args...)
		if code != exitOK {
			t.Errorf("%v: 終了コード = %d", args, code)
		}
		check(t, "stdout", stdout, "pochi runner remove")
		check(t, "stderr", stderr, "")
	}
}

// setup は _pochi と _pochirunner の両方を作る (service.Layout.accounts。docs/decisions/0036)。ヘルプもそう書く (#326)
func TestRunnerHelpNamesRunnerUser(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	code, stdout, _ := f.run("--help")
	if code != exitOK {
		t.Fatalf("終了コード = %d", code)
	}
	check(t, "setup の行", helpLine(stdout, "setup は"), "_pochi と _pochirunner のユーザー")
}

func TestRunnerRefusesOtherOS(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	f.deps.goos = "linux"
	code, _, stderr := f.run("add", "--id", "mac-mini-1", "--app-id", "1", "--org", "mylab")
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	check(t, "stderr", stderr, "macOS でだけ")
	if len(f.opened) != 0 {
		t.Errorf("macOS でないのに GitHub へつなごうとした")
	}
}

var addArgs = []string{"add", "--id", "mac-mini-1", "--app-id", "123", "--org", "mylab", "--group", "lab-default", "--labels", "macos,gpu"}

func TestRunnerAdd(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	code, stdout, stderr := f.run(addArgs...)
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	wantAuth := []runnerAuth{{appID: 123, org: "mylab", keyPath: ghauth.DefaultPrivateKeyPath}}
	if !reflect.DeepEqual(f.opened, wantAuth) {
		t.Errorf("認証 = %+v, want %+v", f.opened, wantAuth)
	}
	wantSpec := []runner.Spec{{MachineID: "mac-mini-1", Scope: "org:mylab", Group: "lab-default", Labels: []string{"macos", "gpu"}}}
	if !reflect.DeepEqual(f.ops.added, wantSpec) {
		t.Errorf("Add に渡した指定 = %+v, want %+v", f.ops.added, wantSpec)
	}
	for _, want := range []string{
		// 実行する前に、config.sh の呼び出しを見せる。トークンは伏せる
		"config.sh --unattended --url https://github.com/mylab --token '<登録トークン>' --name mac-mini-1-N --runnergroup lab-default --replace --labels macos,gpu",
		"ランナー mac-mini-1-1 を org:mylab に登録しました",
		"sudo pochi service install runner/mac-mini-1-1",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout に %q が無い:\n%s", want, stdout)
		}
	}
	check(t, "stderr", stderr, "")
}

// _pochi 以外 (管理者や root) で実行したら、行う操作を見せるだけで何もしない。
func TestRunnerAddAsOtherUserOnlyShowsPlan(t *testing.T) {
	for _, user := range []string{"admin", "root"} {
		f := newRunnerFixture(t, user, 0)
		code, stdout, stderr := f.run(addArgs...)
		if code != exitError {
			t.Errorf("%s: 終了コード = %d, want %d", user, code, exitError)
		}
		check(t, "stdout", stdout, "config.sh --unattended")
		check(t, "stderr", stderr, "sudo -u _pochi")
		if len(f.opened) != 0 || len(f.ops.added) != 0 {
			t.Errorf("%s: _pochi でないのに実行した", user)
		}
	}
}

func TestRunnerAddDryRun(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	code, stdout, stderr := f.run(append([]string{"add", "--dry-run"}, addArgs[1:]...)...)
	if code != exitOK {
		t.Errorf("終了コード = %d", code)
	}
	check(t, "stdout", stdout, "config.sh --unattended")
	check(t, "stderr", stderr, "")
	if len(f.opened) != 0 || len(f.ops.added) != 0 {
		t.Errorf("--dry-run なのに実行した")
	}
}

func TestRunnerAddFailure(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	f.ops.err = errors.New("runner: mylab の registration-token を取得できない")
	code, stdout, stderr := f.run(addArgs...)
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	check(t, "stderr", stderr, "registration-token を取得できない")
	if strings.Contains(stdout, "登録しました") {
		t.Errorf("失敗したのに登録したと表示した:\n%s", stdout)
	}
}

func TestRunnerRemove(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	f.putMarker(t, "mac-mini-1-1", registeredMarker("mac-mini-1-1"))
	f.putMarker(t, "mac-mini-1-2", registeredMarker("mac-mini-1-2"))
	code, stdout, stderr := f.run("remove", "--app-id", "123", "--key", "/tmp/runner-key.pem", "mac-mini-1-1", "mac-mini-1-2")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if !slices.Equal(f.ops.removed, []string{"mac-mini-1-1", "mac-mini-1-2"}) {
		t.Errorf("Remove した名前 = %v", f.ops.removed)
	}
	// organization は印から読む
	want := runnerAuth{appID: 123, org: "mylab", keyPath: "/tmp/runner-key.pem"}
	if len(f.opened) != 2 || f.opened[0] != want {
		t.Errorf("認証 = %+v, want %+v を 2 回", f.opened, want)
	}
	check(t, "stdout", stdout, "config.sh remove --token '<登録解除のトークン>'")
	// LaunchDaemon の状態は読むだけで、変えない
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("マシンの状態を変えるコマンドを実行した: %q", got)
	}
}

// 手で登録したランナー (印の無いディレクトリ) には触れない。
func TestRunnerRemoveRefusesUnmanaged(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	manual := f.layout.RunnerDir("manual-1")
	if err := os.Mkdir(manual, 0o700); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := f.run("remove", "--app-id", "123", "manual-1")
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	check(t, "stderr", stderr, "pochi が作ったランナーではないので、触れません")
	if len(f.opened) != 0 || len(f.ops.removed) != 0 {
		t.Errorf("印が無いのに削除しようとした")
	}
	if _, err := os.Stat(manual); err != nil {
		t.Errorf("手で置かれたディレクトリが消えた: %v", err)
	}
}

// LaunchDaemon として登録されたままのランナーは消さない。
func TestRunnerRemoveRefusesInstalledService(t *testing.T) {
	const label = "io.github.shinyaoguri.pochi.runner.mac-mini-1-1"
	tests := []struct {
		name  string
		setup func(t *testing.T, f *runnerFixture)
		want  string
	}{
		{"動いている", func(_ *testing.T, f *runnerFixture) { f.cmd.loaded[label] = "\tstate = running\n" }, "running"},
		{"止めてあるが plist が残っている", func(t *testing.T, f *runnerFixture) {
			if err := os.WriteFile(f.layout.PlistPath(label), []byte("<plist/>"), 0o644); err != nil {
				t.Fatal(err)
			}
			f.cmd.disabled = map[string]bool{label: true}
		}, "stopped"},
		{"起動していないが plist が残っている", func(t *testing.T, f *runnerFixture) {
			if err := os.WriteFile(f.layout.PlistPath(label), []byte("<plist/>"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "not-started"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t, "_pochi", 450)
			dir := f.putMarker(t, "mac-mini-1-1", registeredMarker("mac-mini-1-1"))
			tt.setup(t, f)
			code, _, stderr := f.run("remove", "--app-id", "123", "mac-mini-1-1")
			if code != exitError {
				t.Errorf("終了コード = %d, want %d", code, exitError)
			}
			check(t, "stderr", stderr, "sudo pochi service uninstall runner/mac-mini-1-1")
			check(t, "stderr", stderr, tt.want)
			if len(f.ops.removed) != 0 {
				t.Errorf("登録されたままなのに削除した")
			}
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("ディレクトリが消えた: %v", err)
			}
		})
	}
}

// 登録の途中で止まった作りかけは、GitHub へつながずに片付ける。
func TestRunnerRemoveIncomplete(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	marker := strings.Replace(registeredMarker("mac-mini-1-1"), `"registered":true`, `"registered":false`, 1)
	dir := f.putMarker(t, "mac-mini-1-1", marker)
	code, _, stderr := f.run("remove", "--app-id", "123", "mac-mini-1-1")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if len(f.opened) != 0 {
		t.Errorf("登録していないのに GitHub へつなごうとした")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("作りかけが残っている: %v", err)
	}
}

func TestRunnerRemoveAsOtherUserOnlyShowsPlan(t *testing.T) {
	f := newRunnerFixture(t, "admin", 501)
	dir := f.putMarker(t, "mac-mini-1-1", registeredMarker("mac-mini-1-1"))
	code, stdout, stderr := f.run("remove", "--app-id", "123", "mac-mini-1-1")
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	check(t, "stdout", stdout, "config.sh remove")
	check(t, "stderr", stderr, "sudo -u _pochi")
	if len(f.ops.removed) != 0 {
		t.Errorf("_pochi でないのに削除した")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("ディレクトリが消えた: %v", err)
	}
}

func TestRunnerList(t *testing.T) {
	f := newRunnerFixture(t, "_pochi", 450)
	code, stdout, _ := f.run("list")
	if code != exitOK {
		t.Errorf("終了コード = %d", code)
	}
	check(t, "stdout", stdout, "pochi が作ったランナーはありません")

	f.putMarker(t, "mac-mini-1-1", registeredMarker("mac-mini-1-1"))
	f.putMarker(t, "mac-mini-1-2", `{"version":1,"name":"mac-mini-1-2","machine_id":"mac-mini-1","scope":"org:mylab","group":"Default","labels":[],"runner_version":"2.338.2","registered":false}`)
	// 印の無いディレクトリは出さない
	if err := os.Mkdir(f.layout.RunnerDir("manual-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := f.run("list")
	if code != exitOK {
		t.Errorf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := "mac-mini-1-1\torg:mylab\tlab-default\tmacos,gpu\t2.338.2\tregistered\n" +
		"mac-mini-1-2\torg:mylab\tDefault\t-\t2.338.2\tincomplete\n"
	if stdout != want {
		t.Errorf("stdout = %q\nwant     %q", stdout, want)
	}
}

func TestRunnerSetupShowsPlanWithoutRoot(t *testing.T) {
	f := newRunnerFixture(t, "admin", 501)
	key := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(key, []byte("pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := f.run("setup", "--key", key)
	if code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	for _, want := range []string{
		"/usr/bin/dscl . -create /Users/_pochi UniqueID 450",
		"/usr/bin/install -d -o _pochirunner -g _pochirunner -m 750 " + f.layout.RunnersDir,
		"/usr/bin/install -o _pochi -g _pochi -m 600 " + key + " " + filepath.Join(f.layout.SecretsDir, "app-private-key.pem"),
		"元の秘密鍵",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("表示した操作に %q が無い:\n%s", want, stdout)
		}
	}
	check(t, "stderr", stderr, "sudo")
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("管理者権限が無いのに実行した: %q", got)
	}
}

func TestRunnerSetupAppliesAsRoot(t *testing.T) {
	f := newRunnerFixture(t, "root", 0)
	key := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(key, []byte("pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := f.run("setup", "--key", key)
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	check(t, "stdout", stdout, "完了しました")
	got := f.cmd.mutations()
	// ユーザー (2 つで 22 個とグループのメンバー 1 個) → ディレクトリ (10 個) → 鍵の順に実行する。
	// ランナーごとの作業領域は、ランナーを足すときに作る (docs/decisions/0040)
	if len(got) != 34 {
		t.Fatalf("実行したコマンドが %d 個:\n%s", len(got), strings.Join(got, "\n"))
	}
	if want := "/usr/bin/install -o _pochi -g _pochi -m 600 " + key + " " + filepath.Join(f.layout.SecretsDir, "app-private-key.pem"); got[33] != want {
		t.Errorf("最後のコマンド = %s\nwant           %s", got[33], want)
	}

	// --dry-run は root でも実行しない。--key を省けば鍵は写さない
	f = newRunnerFixture(t, "root", 0)
	code, stdout, _ = f.run("setup", "--dry-run")
	if code != exitOK {
		t.Errorf("--dry-run の終了コード = %d", code)
	}
	if strings.Contains(stdout, "app-private-key.pem") {
		t.Errorf("--key が無いのに鍵を写す操作がある:\n%s", stdout)
	}
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("--dry-run なのに実行した: %q", got)
	}
}

func TestRunnerSetupRejectsBadKey(t *testing.T) {
	t.Run("鍵が無い", func(t *testing.T) {
		f := newRunnerFixture(t, "root", 0)
		code, _, stderr := f.run("setup", "--key", filepath.Join(t.TempDir(), "missing.pem"))
		if code != exitError {
			t.Errorf("終了コード = %d", code)
		}
		check(t, "stderr", stderr, "秘密鍵を読めない")
		if got := f.cmd.mutations(); len(got) != 0 {
			t.Errorf("鍵が無いのに実行した: %q", got)
		}
	})
	t.Run("置き場に既に鍵がある", func(t *testing.T) {
		f := newRunnerFixture(t, "root", 0)
		key := filepath.Join(t.TempDir(), "app.pem")
		existing := filepath.Join(f.layout.SecretsDir, "app-private-key.pem")
		for _, p := range []string{key, existing} {
			if err := os.WriteFile(p, []byte("pem"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		code, _, stderr := f.run("setup", "--key", key)
		if code != exitError {
			t.Errorf("終了コード = %d", code)
		}
		check(t, "stderr", stderr, "上書きしません")
		if got := f.cmd.mutations(); len(got) != 0 {
			t.Errorf("既に鍵があるのに実行した: %q", got)
		}
	})
}

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// installFixture は、一時ディレクトリを置き場にした installDeps。root として実行した形にしてある。
type installFixture struct {
	layout service.Layout
	cmd    *recordingCommander
	deps   installDeps
	src    string
	// ranAs は、隠しユーザーとして起こしたコマンド。
	ranAs  [][]string
	runErr error
	// now は確かめに使う時計 (sleep で進む)。ran は、戻したバイナリとして実行したコマンド。
	now    time.Time
	ran    [][]string
	ranErr error
	// activity は、エージェントに問い合わせるたびに先頭から 1 つずつ返す判定 (最後のものを使い続ける)。空なら、全部 idle と答える。
	// activityErr があれば問い合わせに失敗する。asked は、問い合わせた名前 (回ごと)。
	activity    []map[string]string
	activityErr error
	asked       [][]string
}

func newInstallFixture(t *testing.T) *installFixture {
	t.Helper()
	root := t.TempDir()
	layout := service.DefaultLayout()
	layout.DataDir = filepath.Join(root, "var", "pochi")
	layout.HomeDir = filepath.Join(layout.DataDir, "home")
	layout.RunnersDir = filepath.Join(layout.DataDir, "runners")
	layout.SecretsDir = filepath.Join(layout.DataDir, "secrets")
	layout.ConfigDir = filepath.Join(layout.DataDir, "config")
	layout.MachineFile = filepath.Join(layout.DataDir, "machine.json")
	layout.MaintenanceFile = filepath.Join(layout.DataDir, "maintenance.json")
	layout.ReloadFile = filepath.Join(layout.DataDir, "reload.json")
	layout.LogDir = filepath.Join(root, "Logs", "pochi")
	layout.LaunchDaemonsDir = filepath.Join(root, "LaunchDaemons")
	// 表示専用ユーザーの LaunchAgent と表示アプリも、この Mac の本物を見ない
	layout.LaunchAgentsDir = filepath.Join(root, "LaunchAgents")
	layout.DisplayApp = filepath.Join(root, "Library", "Application Support", "pochi", "pochi.app")
	layout.SudoersFile = filepath.Join(root, "sudoers.d", "pochi")
	layout.BinPath = filepath.Join(root, "usr", "local", "bin", "pochi")
	for _, dir := range []string{layout.LaunchDaemonsDir, layout.LaunchAgentsDir, layout.LogDir, filepath.Dir(layout.SudoersFile)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := &installFixture{layout: layout, cmd: &recordingCommander{loaded: map[string]string{}}}
	f.src = filepath.Join(root, "build", "pochi")
	if err := os.MkdirAll(filepath.Dir(f.src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.src, []byte("新しい pochi"), 0o755); err != nil {
		t.Fatal(err)
	}
	// macOS の一時ディレクトリは /var → /private/var のリンクを通る。install はリンクを解いた場所を写す
	var err error
	if f.src, err = filepath.EvalSymlinks(f.src); err != nil {
		t.Fatal(err)
	}
	f.deps = installDeps{
		goos:          "darwin",
		goarch:        "arm64",
		hostSupported: true,
		euid:          0,
		executable:    func() (string, error) { return f.src, nil },
		service: &service.Manager{Layout: layout, Cmd: f.cmd, Sleep: func(time.Duration) {},
			CheckBinary: func(string) error { return nil }},
		local: &runner.Manager{Layout: layout},
		runAs: func(_ context.Context, username string, argv []string, _, _ io.Writer) error {
			f.ranAs = append(f.ranAs, append([]string{username}, argv...))
			return f.runErr
		},
		stdin:         strings.NewReader(""),
		legacyRunners: func() (bool, error) { return false, nil },
		runnerActivity: func(_ context.Context, names []string) (map[string]string, error) {
			f.asked = append(f.asked, slices.Clone(names))
			if f.activityErr != nil {
				return nil, f.activityErr
			}
			if len(f.activity) == 0 {
				got := map[string]string{}
				for _, name := range names {
					got[name] = "idle"
				}
				return got, nil
			}
			got := f.activity[0]
			if len(f.activity) > 1 {
				f.activity = f.activity[1:]
			}
			return got, nil
		},
		after: func(time.Duration) <-chan time.Time {
			c := make(chan time.Time, 1)
			c <- time.Time{}
			return c
		},
	}
	f.now = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	f.deps.verify = verifyDeps{
		// 既定では、起こし直すとすぐ、この版のエージェントがいまの時刻に動き始めたと答える
		fetchAgent: func(context.Context) (*protocol.Agent, error) {
			return &protocol.Agent{Version: version, StartedAt: f.now}, nil
		},
		runBinary: func(_ context.Context, argv []string, _, _ io.Writer) error {
			f.ran = append(f.ran, argv)
			return f.ranErr
		},
		now:   func() time.Time { return f.now },
		sleep: func(d time.Duration) { f.now = f.now.Add(d) },
	}
	return f
}

func (f *installFixture) install(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = installMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func (f *installFixture) uninstall(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = uninstallMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// installAgent は、エージェントが LaunchDaemon として入っている状態にする。
func (f *installFixture) installAgent(t *testing.T, bin string) {
	t.Helper()
	data, err := f.layout.AgentJob(bin).Plist()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.layout.PlistPath(agentLabel), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.layout.LogPath(agentLabel), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.cmd.loaded[agentLabel] = ""
}

// useASCIIBinPath は、バイナリの置き場を英数字だけのパスにする。sudoers に書けるパスは英数字と記号の一部だけで、
// t.TempDir() はテスト名 (日本語) を含むので、別に取る。
func (f *installFixture) useASCIIBinPath(t *testing.T) {
	t.Helper()
	ascii, err := os.MkdirTemp("", "pochi-install")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(ascii) })
	f.layout.BinPath = filepath.Join(ascii, "pochi")
	f.deps.service.Layout.BinPath = f.layout.BinPath
}

// placed は、置き場に root の所有で同じ内容のバイナリが置かれた形にする (テストは root で動かず、
// recordingCommander は install を実行しないので、計画が空になるところだけを作る)。
// 呼び出しの記録と、失敗させるコマンドも消す。
func (f *installFixture) placed() {
	f.deps.planBinary = func(string) ([]service.Step, error) { return nil, nil }
	f.cmd.failOn = ""
	f.cmd.calls = nil
}

func (f *installFixture) pending(t *testing.T) bool {
	t.Helper()
	pending, err := installPending(installPendingPath(f.layout))
	if err != nil {
		t.Fatal(err)
	}
	return pending
}

// installLine は、src を dst へ写す行 (直前の版を残すとき)。
func installLine(src, dst string) string {
	return service.Quote([]string{"/usr/bin/install", "-S", "-o", "root", "-g", "wheel", "-m", "755", src, dst})
}

// placeLines は、src を dst (置き場の pochi) へ置く行。隣の一時ファイルに権限まで付けて書き、名前を付け替える (docs/decisions/0061)。
func placeLines(src, dst string) []string {
	return []string{
		service.Quote([]string{"/usr/bin/install", "-o", "root", "-g", "wheel", "-m", "755", src, dst + ".new"}),
		service.Quote([]string{"/bin/mv", "-f", dst + ".new", dst}),
	}
}

func TestInstallPlacesBinary(t *testing.T) {
	f := newInstallFixture(t)
	code, stdout, stderr := f.install()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want := append([]string{
		service.Quote([]string{"/usr/bin/install", "-d", "-o", "root", "-g", "wheel", "-m", "755", filepath.Dir(f.layout.BinPath)}),
	}, placeLines(f.src, f.layout.BinPath)...)
	if got := f.cmd.mutations(); !slices.Equal(got, want) {
		t.Errorf("実行したコマンドが違う:\n got %q\nwant %q", got, want)
	}
	check(t, "stdout", stdout, "sudo pochi init --org <org>")
}

// ランナーのユーザーを分ける前の置き方のマシンでは、バイナリを置かずに止まり、いまの pochi で取り除くよう案内する。
func TestInstallStopsOnLegacyLayout(t *testing.T) {
	f := newInstallFixture(t)
	f.deps.legacyRunners = func() (bool, error) { return true, nil }
	code, _, stderr := f.install()
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	check(t, "stderr", stderr, "sudo pochi uninstall")
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("止まる前に実行した: %q", got)
	}
	if _, err := os.Lstat(f.layout.BinPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("バイナリを置いた: %v", err)
	}
}

func TestInstallWithoutRootOnlyShowsPlan(t *testing.T) {
	for _, tc := range []struct {
		name string
		euid int
		args []string
		code int
	}{
		{"sudo なし", 501, nil, exitError},
		{"--dry-run", 0, []string{"--dry-run"}, exitOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstallFixture(t)
			f.deps.euid = tc.euid
			code, stdout, _ := f.install(tc.args...)
			if code != tc.code {
				t.Errorf("終了コード = %d, want %d", code, tc.code)
			}
			for _, line := range placeLines(f.src, f.layout.BinPath) {
				check(t, "stdout", stdout, line)
			}
			if got := f.cmd.mutations(); len(got) != 0 {
				t.Errorf("実行した: %q", got)
			}
		})
	}
}

// エージェントが入っていれば、置いた場所のバイナリで入れ直す。plist が変わらなければ起こし直すだけ。
func TestInstallRefreshesAgent(t *testing.T) {
	t.Run("plist が変わらなければ起こし直す", func(t *testing.T) {
		f := newInstallFixture(t)
		f.installAgent(t, f.layout.BinPath)
		code, _, stderr := f.install()
		if code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
		}
		got := f.cmd.mutations()
		if !hasCall(got, "launchctl kickstart -k system/"+agentLabel) || bootstraps(got, agentLabel) {
			t.Errorf("起こし直していない: %q", got)
		}
		// 更新ジョブが無ければ、エージェントと一緒に置く (docs/decisions/0045)。置くだけで、起動はしない (RunAtLoad が無い)
		if !bootstraps(got, service.UpdateLabel()) {
			t.Errorf("更新ジョブを置いていない: %q", got)
		}
	})

	t.Run("別の場所のバイナリで入っていれば、置いた場所へ入れ直す", func(t *testing.T) {
		f := newInstallFixture(t)
		f.useASCIIBinPath(t)
		f.installAgent(t, "/opt/homebrew/bin/pochi")
		code, _, stderr := f.install()
		if code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
		}
		got := f.cmd.mutations()
		if !hasCall(got, service.Quote([]string{"/bin/launchctl", "bootstrap", "system", f.layout.PlistPath(agentLabel)})) || hasCall(got, "kickstart") {
			t.Errorf("入れ直していない: %q", got)
		}
		plist, _ := os.ReadFile(f.layout.PlistPath(agentLabel))
		if !strings.Contains(string(plist), "<string>"+f.layout.BinPath+"</string>") {
			t.Errorf("plist が置いた場所を指していない:\n%s", plist)
		}
		// sudoers も置いた場所のバイナリで置く
		sudoers, err := os.ReadFile(f.layout.SudoersFile)
		if err != nil || !strings.Contains(string(sudoers), f.layout.BinPath+" ^service") {
			t.Errorf("sudoers = %q (%v)", sudoers, err)
		}
	})
}

// 置いたあとの起こし直し (kickstart -k) に失敗したら、同じ内容のやり直しで起こし直しだけを行う (#121)。
func TestInstallResumesAfterRestartFailure(t *testing.T) {
	f := newInstallFixture(t)
	f.installAgent(t, f.layout.BinPath)
	f.cmd.failOn = "launchctl kickstart"
	code, _, stderr := f.install()
	if code != exitError || !strings.Contains(stderr, "同じコマンドをやり直す") {
		t.Fatalf("終了コード = %d、stderr:\n%s", code, stderr)
	}
	if !f.pending(t) {
		t.Fatal("起こし直せなかったのに、更新中の印が無い")
	}

	f.placed()
	code, stdout, stderr := f.install()
	if code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, stderr)
	}
	check(t, "stdout", stdout, "前回の更新はエージェントを起こし直す前に止まっています")
	if got := f.cmd.mutations(); !hasCall(got, "launchctl kickstart -k system/"+agentLabel) {
		t.Errorf("起こし直していない: %q", got)
	}
	if f.pending(t) {
		t.Error("起こし直したのに、更新中の印が残っている")
	}

	// 済んだあとは、正常な再実行として何もしない
	f.cmd.calls = nil
	if code, stdout, _ := f.install(); code != exitOK || !strings.Contains(stdout, "変更はありません") || len(f.cmd.calls) != 0 {
		t.Errorf("終了コード = %d、呼び出し %q\n%s", code, f.cmd.calls, stdout)
	}
}

// plist が変わり、bootout のあとの bootstrap に失敗したら (エージェントは登録されていない)、やり直しで登録する (#121)。
func TestInstallResumesAfterBootstrapFailure(t *testing.T) {
	f := newInstallFixture(t)
	f.useASCIIBinPath(t)
	f.installAgent(t, "/opt/homebrew/bin/pochi")
	f.cmd.failOn = "launchctl bootstrap"
	code, _, stderr := f.install()
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if _, loaded := f.cmd.loaded[agentLabel]; loaded || !f.pending(t) {
		t.Fatalf("前提が違う: 読み込み %v、印 %v", loaded, f.pending(t))
	}

	f.placed()
	code, _, stderr = f.install()
	if code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, stderr)
	}
	got := f.cmd.mutations()
	if !hasCall(got, service.Quote([]string{"/bin/launchctl", "bootstrap", "system", f.layout.PlistPath(agentLabel)})) {
		t.Errorf("登録していない: %q", got)
	}
	if f.pending(t) {
		t.Error("登録したのに、更新中の印が残っている")
	}
}

// 正常に更新し終えたあとの再実行は、launchctl を呼ばない (毎回起こし直さない。止めてあるエージェントも起こさない)。
func TestInstallRerunAfterSuccessDoesNothing(t *testing.T) {
	f := newInstallFixture(t)
	f.installAgent(t, f.layout.BinPath)
	if code, _, stderr := f.install(); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if f.pending(t) {
		t.Fatal("更新し終えたのに、更新中の印が残っている")
	}
	f.placed()
	// エージェントを止めてある (bootout 済み) 形にしても、起こさない
	delete(f.cmd.loaded, agentLabel)
	code, stdout, stderr := f.install()
	if code != exitOK {
		t.Fatalf("再実行の終了コード = %d (stderr: %s)", code, stderr)
	}
	check(t, "stdout", stdout, "変更はありません")
	if len(f.cmd.calls) != 0 {
		t.Errorf("呼び出した: %q", f.cmd.calls)
	}
}

// plist の置き場を読めなければ、エージェントが入っていないと見なして置くだけで終わらずに止まる。
func TestInstallStopsWhenLabelsUnreadable(t *testing.T) {
	f := newInstallFixture(t)
	notDir := filepath.Join(t.TempDir(), "LaunchDaemons")
	if err := os.WriteFile(notDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.deps.service.Layout.LaunchDaemonsDir = notDir
	code, _, stderr := f.install()
	if code != exitError || !strings.Contains(stderr, "plist の置き場を読めない") {
		t.Fatalf("終了コード = %d、stderr:\n%s", code, stderr)
	}
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("止まる前に実行した: %q", got)
	}
}

// 前回の印が残っていても、エージェントが入っていなければ、印を消すだけで起こさない。
func TestInstallClearsStaleMarkerWithoutAgent(t *testing.T) {
	f := newInstallFixture(t)
	if err := os.WriteFile(installPendingPath(f.layout), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.placed()
	code, _, stderr := f.install()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if len(f.cmd.calls) != 0 || f.pending(t) {
		t.Errorf("呼び出し %q、印 %v", f.cmd.calls, f.pending(t))
	}
}

func TestInstallUsageErrors(t *testing.T) {
	f := newInstallFixture(t)
	if code, _, _ := f.install("extra"); code != exitUsage {
		t.Errorf("余分な引数: 終了コード = %d", code)
	}
	f.deps.goos = "linux"
	if code, _, stderr := f.install(); code != exitError || !strings.Contains(stderr, "macOS でだけ") {
		t.Errorf("macOS 以外: %d %s", code, stderr)
	}
}

// Intel の Mac (amd64 の pochi) では、何も置かずに止める (docs/decisions/0037)。
func TestInstallRefusesIntel(t *testing.T) {
	f := newInstallFixture(t)
	f.deps.goarch = "amd64"
	code, _, stderr := f.install()
	if code != exitError || !strings.Contains(stderr, "Apple シリコン") || !strings.Contains(stderr, "amd64") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, stderr)
	}
	if len(f.cmd.calls) != 0 {
		t.Errorf("マシンに触った: %v", f.cmd.calls)
	}
}

// 負荷を取れないビルド (cgo 無し) の pochi は、何も置かずに止める (#111)。
func TestInstallRefusesWithoutHostSampling(t *testing.T) {
	f := newInstallFixture(t)
	f.deps.hostSupported = false
	code, _, stderr := f.install()
	if code != exitError || !strings.Contains(stderr, "負荷を取れないビルド") || !strings.Contains(stderr, "Command Line Tools") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, stderr)
	}
	if len(f.cmd.calls) != 0 {
		t.Errorf("マシンに触った: %v", f.cmd.calls)
	}
}

// pochi init 済みの Mac を作る: マシン側の設定・登録済みのランナー 1 つと作りかけ 1 つ・LaunchDaemon・sudoers。
func (f *installFixture) initialized(t *testing.T) {
	t.Helper()
	for _, dir := range []string{f.layout.DataDir, f.layout.RunnersDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m := machine.Machine{ID: "mac-mini-1", Org: "mylab", AppID: 123456, AppSlug: "pochi-mylab-mac-mini-1",
		ConfigRepo: machine.Repo{Owner: "mylab", Name: "pochi-config-mac-mini-1", Branch: "main"}}
	if err := machine.Save(f.layout.MachineFile, m); err != nil {
		t.Fatal(err)
	}
	for name, marker := range map[string]string{
		"mac-mini-1-1": registeredMarker("mac-mini-1-1"),
		"mac-mini-1-2": strings.Replace(registeredMarker("mac-mini-1-2"), `"registered":true`, `"registered":false`, 1),
	} {
		dir := f.layout.RunnerDir(name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, runner.MarkerName), []byte(marker), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.installAgent(t, f.layout.BinPath)
	job, err := f.layout.RunnerJob("mac-mini-1-1", f.layout.RunnerDir("mac-mini-1-1"))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := job.Plist()
	if err := os.WriteFile(f.layout.PlistPath(job.Label), data, 0o644); err != nil {
		t.Fatal(err)
	}
	f.cmd.loaded[job.Label] = ""
	if err := os.WriteFile(f.layout.SudoersFile, []byte("# pochi\n"), 0o440); err != nil {
		t.Fatal(err)
	}
}

const runnerLabel1 = "io.github.shinyaoguri.pochi.runner.mac-mini-1-1"

func TestUninstallRemovesEverything(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	f.deps.stdin = strings.NewReader("y\n")
	// 登録の解除は、sudoers の規則でランナーのユーザーに切り替えて行う。sudoers はそのあとで外す
	runAs := f.deps.runAs
	f.deps.runAs = func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error {
		if _, err := os.Lstat(f.layout.SudoersFile); err != nil {
			t.Errorf("登録を解除する時点で sudoers が無い: %v", err)
		}
		return runAs(ctx, username, argv, stdout, stderr)
	}
	code, stdout, stderr := f.uninstall()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)\n%s", code, stderr, stdout)
	}
	got := f.cmd.mutations()
	// エージェントを先に外し、ランナーの LaunchDaemon を外してから、置き場を消す
	order := []string{
		"launchctl bootout system/" + agentLabel,
		"launchctl bootout system/" + runnerLabel1,
		"/bin/rm -R -f -- " + f.layout.DataDir,
	}
	last := -1
	for _, want := range order {
		i := slices.IndexFunc(got, func(call string) bool { return strings.Contains(call, want) })
		if i <= last {
			t.Fatalf("%q が順に無い: %q", want, got)
		}
		last = i
	}
	for _, path := range []string{f.layout.PlistPath(agentLabel), f.layout.PlistPath(runnerLabel1), f.layout.SudoersFile} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s が残っている", path)
		}
	}
	// 登録の解除は、登録済みのものだけを、隠しユーザーとして行う
	want := []string{"_pochi", f.src, "runner", "remove", "--app-id", "123456", "mac-mini-1-1"}
	if len(f.ranAs) != 1 || !slices.Equal(f.ranAs[0], want) {
		t.Errorf("隠しユーザーとして実行したもの = %q, want %q", f.ranAs, want)
	}
	check(t, "stdout", stdout, "https://github.com/organizations/mylab/settings/apps/pochi-mylab-mac-mini-1")
	check(t, "stdout", stdout, "https://github.com/mylab/pochi-config-mac-mini-1/settings")
}

// 表示専用ユーザーの LaunchAgent と pochi が置いた表示アプリは外し、アカウントは消さずに消し方を示す (docs/decisions/0046・0047)。
func TestUninstallRemovesDisplayAgentAndKeepsAccount(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	f.cmd.displayUser = true
	if err := os.WriteFile(f.layout.DisplayAgentPath(), f.layout.DisplayAgentPlist(), 0o644); err != nil {
		t.Fatal(err)
	}
	// 取得の途中で止まって残った一時ディレクトリも一緒に消す
	stage := filepath.Join(f.layout.DisplayAppDir(), ".staging-1", "pochi.app")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := f.uninstall("--yes")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)\n%s", code, stderr, stdout)
	}
	if _, err := os.Lstat(f.layout.DisplayAgentPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("LaunchAgent が残っている: %v", err)
	}
	if _, err := os.Lstat(f.layout.DisplayAppDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pochi が置いた表示アプリの置き場が残っている: %v", err)
	}
	for _, call := range f.cmd.calls {
		if strings.Contains(call, "pochi-display") && (strings.Contains(call, "-delete") || strings.Contains(call, "sysadminctl")) {
			t.Errorf("表示専用ユーザーのアカウントに触った: %s", call)
		}
	}
	check(t, "stdout", stdout, "sudo /usr/sbin/sysadminctl -deleteUser pochi-display")
}

func TestUninstallAsksBeforeRemoving(t *testing.T) {
	for _, answer := range []string{"", "n\n", "no\n"} {
		f := newInstallFixture(t)
		f.initialized(t)
		f.deps.stdin = strings.NewReader(answer)
		code, stdout, _ := f.uninstall()
		if code != exitError || !strings.Contains(stdout, "何も変えずに終わります") {
			t.Errorf("答え %q: 終了コード = %d\n%s", answer, code, stdout)
		}
		if got := f.cmd.mutations(); len(got) != 0 || len(f.ranAs) != 0 {
			t.Errorf("答え %q: 確かめる前に実行した: %q %q", answer, got, f.ranAs)
		}
	}
	// --yes なら聞かない
	f := newInstallFixture(t)
	f.initialized(t)
	if code, stdout, stderr := f.uninstall("--yes"); code != exitOK || strings.Contains(stdout, "[y/N]") {
		t.Errorf("--yes: 終了コード = %d (stderr: %s)", code, stderr)
	}
}

func TestUninstallStopsWhenDeregistrationFails(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	f.runErr = errors.New("exit status 1")
	code, _, stderr := f.uninstall("--yes")
	if code != exitError || !strings.Contains(stderr, "--keep-registrations") {
		t.Errorf("終了コード = %d (stderr: %s)", code, stderr)
	}
	// 置き場 (秘密鍵とランナー) は残して、やり直せるようにする
	if hasCall(f.cmd.mutations(), "/bin/rm") {
		t.Errorf("解除に失敗したのに置き場を消した: %q", f.cmd.mutations())
	}
	if _, err := os.Stat(f.layout.MachineFile); err != nil {
		t.Errorf("マシン側の設定が無くなった: %v", err)
	}
	// やり直しの解除に、sudoers の規則が要る
	if _, err := os.Lstat(f.layout.SudoersFile); err != nil {
		t.Errorf("解除に失敗したのに sudoers を外した: %v", err)
	}
}

func TestUninstallKeepRegistrations(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	code, stdout, stderr := f.uninstall("--yes", "--keep-registrations")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if len(f.ranAs) != 0 {
		t.Errorf("登録を解除した: %q", f.ranAs)
	}
	check(t, "stdout", stdout, "GitHub に登録が残っているランナー: mac-mini-1-1")
	check(t, "stdout", stdout, "https://github.com/organizations/mylab/settings/actions/runners")
}

// 登録済みのランナーがあるのにマシン側の設定が無ければ、App の ID が分からないので止める。
func TestUninstallNeedsMachineToDeregister(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	if err := os.Remove(f.layout.MachineFile); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := f.uninstall("--yes")
	if code != exitError || !strings.Contains(stderr, "--keep-registrations") {
		t.Errorf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("止めたのに実行した: %q", got)
	}
}

func TestUninstallNothingInstalled(t *testing.T) {
	f := newInstallFixture(t)
	if err := os.Remove(f.layout.LogDir); err != nil {
		t.Fatal(err)
	}
	// 記録用の Commander の dscl は、_pochi ユーザーもグループも無いマシンとして答える
	code, stdout, stderr := f.uninstall()
	if code != exitOK || !strings.Contains(stdout, "入っていません") {
		t.Errorf("終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

// #294 の再現: ジョブを実行中のランナーがあれば、確かめの前に、何も変えずに止まる。--yes でも同じ。
func TestUninstallStopsWhenRunnerBusy(t *testing.T) {
	for _, args := range [][]string{nil, {"--yes"}} {
		f := newInstallFixture(t)
		f.initialized(t)
		f.deps.stdin = strings.NewReader("y\n")
		f.activity = []map[string]string{{"mac-mini-1-1": "busy"}}
		code, stdout, stderr := f.uninstall(args...)
		if code != exitError {
			t.Fatalf("%q: 終了コード = %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		if got := f.cmd.mutations(); len(got) != 0 || len(f.ranAs) != 0 {
			t.Errorf("%q: ジョブの実行中に実行した: %q %q", args, got, f.ranAs)
		}
		if strings.Contains(stdout, "[y/N]") {
			t.Errorf("%q: 止めるのに確かめた: %s", args, stdout)
		}
		check(t, "stderr", stderr, "mac-mini-1-1")
		check(t, "stderr", stderr, "ジョブを実行中")
		check(t, "stderr", stderr, "sudo pochi maintenance on")
		// busy は待たない (分からないときだけ問い合わせ直す)
		if len(f.asked) != 1 {
			t.Errorf("%q: 問い合わせた回数 = %d", args, len(f.asked))
		}
	}
}

// 問い合わせるのは、LaunchDaemon が入っているランナーだけ (作りかけの mac-mini-1-2 は動いていない)。
// LaunchDaemon の入ったランナーが無ければ、エージェントに問い合わせない (エージェントが止まっていても取り除ける)。
func TestUninstallAsksOnlyLoadedRunners(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	if code, stdout, stderr := f.uninstall("--yes"); code != exitOK {
		t.Fatalf("終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if len(f.asked) != 1 || !slices.Equal(f.asked[0], []string{"mac-mini-1-1"}) {
		t.Errorf("問い合わせた名前 = %q", f.asked)
	}

	f = newInstallFixture(t)
	f.initialized(t)
	if err := os.Remove(f.layout.PlistPath(runnerLabel1)); err != nil {
		t.Fatal(err)
	}
	f.activityErr = errors.New("connection refused")
	if code, stdout, stderr := f.uninstall("--yes"); code != exitOK {
		t.Fatalf("ランナーの LaunchDaemon が無い: 終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if len(f.asked) != 0 {
		t.Errorf("ランナーの LaunchDaemon が無いのに問い合わせた: %q", f.asked)
	}
}

// エージェントに問い合わせられなければ、分からないので止まり、--skip-job-check を案内する。付ければ問い合わせずに進む。
func TestUninstallStopsWhenActivityUnknown(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	f.activityErr = errors.New("connection refused")
	code, stdout, stderr := f.uninstall("--yes")
	if code != exitError {
		t.Fatalf("終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if got := f.cmd.mutations(); len(got) != 0 || len(f.ranAs) != 0 {
		t.Errorf("確かめられないのに実行した: %q %q", got, f.ranAs)
	}
	check(t, "stderr", stderr, "connection refused")
	check(t, "stderr", stderr, "--skip-job-check")

	f = newInstallFixture(t)
	f.initialized(t)
	f.activityErr = errors.New("connection refused")
	if code, stdout, stderr := f.uninstall("--yes", "--skip-job-check"); code != exitOK {
		t.Fatalf("--skip-job-check: 終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if len(f.asked) != 0 {
		t.Errorf("--skip-job-check なのに問い合わせた: %q", f.asked)
	}
	if !hasCall(f.cmd.mutations(), "launchctl bootout system/"+runnerLabel1) {
		t.Errorf("--skip-job-check で取り除いていない: %q", f.cmd.mutations())
	}
}

// エージェントが「分からない」と答えるうちは問い合わせ直し (起こし直した直後。#248)、idle になれば進む。
// 最後まで分からなければ止まる。
func TestUninstallRetriesUnknownActivity(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	f.activity = []map[string]string{{"mac-mini-1-1": "unknown"}, {}, {"mac-mini-1-1": "idle"}}
	if code, stdout, stderr := f.uninstall("--yes"); code != exitOK {
		t.Fatalf("終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if len(f.asked) != 3 {
		t.Errorf("問い合わせた回数 = %d, want 3", len(f.asked))
	}

	f = newInstallFixture(t)
	f.initialized(t)
	f.activity = []map[string]string{{"mac-mini-1-1": "unknown"}}
	code, stdout, stderr := f.uninstall("--yes")
	if code != exitError {
		t.Fatalf("分からないまま: 終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("分からないまま実行した: %q", got)
	}
	if len(f.asked) != activityRetries+1 {
		t.Errorf("問い合わせた回数 = %d, want %d", len(f.asked), activityRetries+1)
	}
	check(t, "stderr", stderr, "mac-mini-1-1")
	check(t, "stderr", stderr, "--skip-job-check")
}

// --dry-run は表示するだけで、エージェントにも問い合わせない。
func TestUninstallDryRunDoesNotAsk(t *testing.T) {
	f := newInstallFixture(t)
	f.initialized(t)
	f.activity = []map[string]string{{"mac-mini-1-1": "busy"}}
	if code, stdout, stderr := f.uninstall("--dry-run"); code != exitOK {
		t.Fatalf("終了コード = %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if len(f.asked) != 0 {
		t.Errorf("--dry-run で問い合わせた: %q", f.asked)
	}
}

// setup の段として呼ばれたときは、次に打つコマンド (init) を案内しない (setup が続けて行う)。
func TestInstallFromSetupOmitsInitHint(t *testing.T) {
	f := newInstallFixture(t)
	f.deps.fromSetup = true
	code, stdout, stderr := f.install()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if strings.Contains(stdout, "sudo pochi init") {
		t.Errorf("init を案内した: %q", stdout)
	}
	if len(f.cmd.mutations()) == 0 {
		t.Error("バイナリを置いていない")
	}
}

// 更新ジョブの中から起こした install は、更新ジョブ自身の定義を入れ直さない (入れ直すと、launchd が動いている自分を止める)。
// 人が打った install なら入れ直す (docs/decisions/0045)。
func TestInstallKeepsRunningUpdateJob(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inside  bool
		reloads bool
	}{
		{"更新ジョブの中", true, false},
		{"人が打った", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstallFixture(t)
			f.installAgent(t, f.layout.BinPath)
			// 前の版が置いた、中身の違う更新ジョブの定義
			job := f.layout.UpdateJob("/usr/local/bin/pochi-old")
			data, err := job.Plist()
			if err != nil {
				t.Fatal(err)
			}
			label := service.UpdateLabel()
			if err := os.WriteFile(f.layout.PlistPath(label), data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.layout.LogPath(label), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			f.cmd.loaded[label] = ""
			f.deps.insideUpdateJob = tc.inside
			code, _, stderr := f.install()
			if code != exitOK {
				t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
			}
			got := f.cmd.mutations()
			if hasCall(got, "launchctl bootout system/"+label) != tc.reloads {
				t.Errorf("更新ジョブを外したか = %v (期待は %v): %q", !tc.reloads, tc.reloads, got)
			}
			if !hasCall(got, "launchctl kickstart -k system/"+agentLabel) {
				t.Errorf("エージェントを起こし直していない: %q", got)
			}
			if tc.inside {
				check(t, "stderr", stderr, "更新ジョブの中なので入れ直しません")
			}
		})
	}
}

// bootstraps は、calls に label の plist を launchd に登録する呼び出しがあるかを返す (パスは引用符で囲まれて出る)。
func bootstraps(calls []string, label string) bool {
	for _, call := range calls {
		if strings.Contains(call, "launchctl bootstrap system ") && strings.Contains(call, "/"+label+".plist") {
			return true
		}
	}
	return false
}

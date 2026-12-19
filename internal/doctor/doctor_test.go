package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// reply は、模擬のコマンド 1 つの答え。
type reply struct {
	out  string
	code int
	err  error
}

// fakeCommander は、決めた答えを返すだけの Commander。項目は並べて呼ばれるので、動いている間は書き換えない。
type fakeCommander map[string]reply

func (c fakeCommander) Run(_ context.Context, argv []string) ([]byte, error) {
	r, ok := c[strings.Join(argv, " ")]
	if !ok {
		return nil, fmt.Errorf("想定していないコマンド: %q", argv)
	}
	if r.err != nil {
		return nil, r.err
	}
	if r.code != 0 {
		return []byte(r.out), &service.ExitError{Argv: argv, Code: r.code, Output: r.out}
	}
	return []byte(r.out), nil
}

const (
	cmdFileVault = "/usr/bin/fdesetup isactive"
	cmdSSH       = "/bin/launchctl print system/com.openssh.sshd"
	cmdScreen    = "/bin/launchctl print system/com.apple.screensharing"
	cmdFirewall  = "/usr/libexec/ApplicationFirewall/socketfilterfw --getglobalstate"
	cmdCLT       = "/usr/bin/env -u DEVELOPER_DIR /usr/bin/xcode-select -p"

	notLoaded = "Bad request.\nCould not find service \"x\" in domain for system\n"
	// noCLT は、開発者ツールが無い Mac で `xcode-select -p` が出す文言 (終了コードは 2)。
	// macOS 27.2 で、Xcode と /Library/Developer を読めなくして確かめた
	noCLT = "xcode-select: error: Unable to get active developer directory. Use `sudo xcode-select --switch path/to/Xcode.app` to set one (or see `man xcode-select`)\n"
)

// fakeRunners は Runners の代わり。
type fakeRunners struct {
	list      []runner.Instance
	listErr   error
	versions  map[string]string
	latest    string
	latestErr error
	// published は、最新版が公開された時刻。
	published time.Time
	// asked は、最新版を問い合わせたか。
	asked bool
}

func (r *fakeRunners) List() ([]runner.Instance, error) { return r.list, r.listErr }

func (r *fakeRunners) InstalledVersion(inst runner.Instance) (string, error) {
	if v, ok := r.versions[inst.Name]; ok {
		return v, nil
	}
	return "", errors.New("runner: " + inst.Name + " の版が分からない")
}

func (r *fakeRunners) LatestRelease(context.Context) (runner.Release, error) {
	r.asked = true
	return runner.Release{Version: r.latest, PublishedAt: r.published}, r.latestErr
}

// fakeGitHub は GitHub の代わり。in は、ランナー (小文字) がいま入っている group の id。選んだリポジトリの件数は groups に入れておく。
type fakeGitHub struct {
	in     map[string]int64
	groups []runner.Group
	err    error
	// names は、GroupsOfRunners に渡された名前。
	names []string
}

func (g *fakeGitHub) GroupsOfRunners(_ context.Context, _ string, names []string) (uses []runner.GroupUse, missing []string, err error) {
	g.names = names
	if g.err != nil {
		return nil, nil, g.err
	}
	used := map[int64]bool{}
	for _, name := range names {
		id, ok := g.in[strings.ToLower(name)]
		if !ok {
			missing = append(missing, name)
		}
		used[id] = true
	}
	for _, gr := range g.groups {
		if used[gr.ID] {
			uses = append(uses, runner.GroupUse{Ref: runner.GroupRef{ID: gr.ID}, Found: true, Group: gr})
		}
	}
	return uses, missing, nil
}

// fixture は、初期設定が済んで何も問題の無い Mac を、一時ディレクトリの上に作ったもの。
// 置いたものの所有者はテストを動かすユーザーなので、`_pochi` も root もその番号に読み替える。
type fixture struct {
	*Checker
	cmd     fakeCommander
	runners *fakeRunners
	// denied は、調べると権限の不足になる場所 (とその下)。
	denied []string
	// cltDir は、`xcode-select -p` が示す、Command Line Tools の場所の代わり。
	cltDir string
	// update と updateErr は、エージェントの状態の配信が返す agent.update。
	update    *protocol.Update
	updateErr error
	// github は GitHub の代わり。openErr は、それを開くときの誤り。
	github  *fakeGitHub
	openErr error
}

func ptr[T any](v T) *T { return &v }

// pausedRecord は、group 9 へ移して休止している記録。
const pausedRecord = `{"version":1,"started_at":"2026-12-17T03:00:00Z","group_id":9,"runners":[]}`

// heldAfter は、v0.4.0 への更新が reason で失敗して止まった agent.update。
func heldAfter(reason string) *protocol.Update {
	return &protocol.Update{Mode: protocol.UpdatePinned, Target: ptr("0.4.0"), Status: protocol.UpdateHeld,
		Last: &protocol.UpdateResult{Target: "0.4.0", Outcome: "failed", Reason: ptr(reason), At: testNow.Add(-time.Hour)}}
}

// cltDir は、root の下に置く Command Line Tools の場所の代わり。
func cltDir(root string) string {
	return filepath.Join(root, "CommandLineTools")
}

// placeRunnerJobs は、ランナーの LaunchDaemon の定義を、この版が置く内容で置く。
func placeRunnerJobs(t *testing.T, f *fixture) {
	t.Helper()
	for _, inst := range f.runners.list {
		job, err := f.Layout.RunnerJob(inst.Name, inst.Dir)
		if err != nil {
			t.Fatal(err)
		}
		plist, err := job.Plist()
		if err != nil {
			t.Fatal(err)
		}
		write(t, f.Layout.PlistPath(job.Label), string(plist), 0o644)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	l := service.DefaultLayout()
	l.DataDir = filepath.Join(root, "pochi")
	l.HomeDir = filepath.Join(l.DataDir, "home")
	l.RunnerHomeDir = filepath.Join(l.DataDir, "runner-home")
	l.JobsDir = filepath.Join(l.DataDir, "jobs")
	l.RunnersDir = filepath.Join(l.DataDir, "runners")
	l.SecretsDir = filepath.Join(l.DataDir, "secrets")
	l.ConfigDir = filepath.Join(l.DataDir, "config")
	l.HooksDir = filepath.Join(l.DataDir, "hooks")
	l.HookInboxDir = filepath.Join(l.HooksDir, "inbox")
	l.MachineFile = filepath.Join(l.DataDir, "machine.json")
	l.MaintenanceFile = filepath.Join(l.DataDir, "maintenance.json")
	l.ReloadFile = filepath.Join(l.DataDir, "reload.json")
	l.LogDir = filepath.Join(root, "logs")
	l.LaunchDaemonsDir = filepath.Join(root, "LaunchDaemons")
	l.SudoersFile = filepath.Join(root, "sudoers")

	for _, dir := range l.Dirs() {
		if err := os.Mkdir(dir.Path, dir.Mode.Perm()); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(l.LaunchDaemonsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cltDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	sudoers, err := service.SudoersContent(l, l.BinPath)
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(l.SecretsDir, "app-private-key.pem")
	write(t, key, "鍵の代わり (doctor は中身を読まない)", 0o600)
	write(t, l.SudoersFile, string(sudoers), 0o440)
	write(t, l.PlistPath(service.AgentLabel()), "", 0o644)
	write(t, l.LogPath(service.AgentLabel()), "エージェントのログ\n", 0o644)
	if err := machine.Save(l.MachineFile, machine.Machine{
		ID: "mac-1", Org: "mylab", AppID: 1, ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1"),
	}); err != nil {
		t.Fatal(err)
	}

	f := &fixture{
		cmd: fakeCommander{
			cmdPower:     {out: "AC Power:\n sleep 0\n autorestart 1\n"},
			cmdActive:    {out: "System-wide power settings:\nCurrently in use:\n sleep 10\n"},
			cmdProcesses: {out: "    0 /sbin/launchd\n"},
			cmdFileVault: {out: "true\n"},
			cmdSSH:       {out: notLoaded, code: 113},
			cmdScreen:    {out: notLoaded, code: 113},
			cmdFirewall:  {out: "Firewall is enabled. (State = 1) \n"},
			cmdCLT:       {out: cltDir(root) + "\n"},
		},
		cltDir: cltDir(root),
		runners: &fakeRunners{
			list: []runner.Instance{{Name: "mac-1-1", Dir: l.RunnerDir("mac-1-1"), Registered: true},
				{Name: "mac-1-2", Dir: l.RunnerDir("mac-1-2"), Registered: true}},
			versions: map[string]string{"mac-1-1": "2.340.0", "mac-1-2": "2.340.0"},
			latest:   "2.340.0",
			// 猶予はとうに過ぎている
			published: testNow.Add(-60 * 24 * time.Hour),
		},
	}
	c := New(l)
	c.KeyPath = key
	c.Cmd = f.cmd
	f.cmd[cmdAutoInstall] = reply{out: "false"}
	for _, root := range []string{l.JobsDir, l.RunnersDir} {
		f.cmd[backupCmd(root)] = reply{out: "[Excluded]  " + root}
		f.cmd[indexCmd(root)] = reply{out: "0"}
		f.cmd["/bin/test -r "+root+" -a -x "+root] = reply{}
	}
	f.cmd[cmdUsage] = reply{out: "0.0 100 /sbin/launchd"}
	c.waitSample = func(context.Context) error { return nil }
	c.readHost = samples(10, 10, 10, false)
	c.RunAsJob = func(_ context.Context, argv []string) (string, int, error) {
		if argv[0] == "/usr/bin/curl" {
			return "200", 0, nil
		}
		if argv[0] == "/bin/test" {
			return "", 0, nil
		}
		return "", 0, fs.ErrPermission
	}
	c.readWork = func(paths []string) (host.WorkSpace, error) {
		if !slices.Equal(paths, []string{l.JobsDir, l.RunnersDir}) {
			return host.WorkSpace{}, fs.ErrNotExist
		}
		return host.WorkSpace{AvailBytes: 10 << 30}, nil
	}
	c.Runners = f.runners
	c.lstat = func(path string) (fs.FileInfo, error) {
		if strings.HasPrefix(path, "/System/Library/LaunchDaemons/") {
			return os.Lstat(root) // 中身は見ないので、あることだけを示す
		}
		if err := f.deny("lstat", path); err != nil {
			return nil, err
		}
		return os.Lstat(path)
	}
	c.readFile = func(path string) ([]byte, error) {
		if err := f.deny("open", path); err != nil {
			return nil, err
		}
		return os.ReadFile(path)
	}
	c.checkKey = func(path string, uid int) error {
		if err := f.deny("lstat", path); err != nil {
			return fmt.Errorf("ghauth: 秘密鍵を調べられない: %w", err)
		}
		return ghauth.CheckPrivateKeyFile(path, uid)
	}
	c.lookupUID = func(string) (int, error) { return os.Getuid(), nil }
	// 作ったディレクトリのグループは、作る OS によって親のものかプロセスのものになる。作ったものに合わせる
	gid := os.Getgid()
	if info, err := os.Lstat(l.DataDir); err == nil {
		gid = int(info.Sys().(*syscall.Stat_t).Gid)
	}
	c.lookupGID = func(string) (int, error) { return gid, nil }
	c.inGroup = func(string, int) (bool, error) { return true, nil }
	c.checkBinary = func(string) error { return nil }
	c.now = func() time.Time { return testNow }
	c.Update = func(context.Context) (*protocol.Update, error) { return f.update, f.updateErr }
	f.update = &protocol.Update{Mode: protocol.UpdatePinned, Target: ptr("0.3.1"), Status: protocol.UpdateIdle,
		Last: &protocol.UpdateResult{Target: "0.3.1", Outcome: "applied", At: testNow.Add(-time.Hour)}}
	f.github = &fakeGitHub{
		in:     map[string]int64{"mac-1-1": 1, "mac-1-2": 1},
		groups: []runner.Group{{ID: 1, Name: "Default", Default: true, Visibility: "all", Repositories: -1}},
	}
	c.OpenGitHub = func(context.Context, machine.Machine) (GitHub, error) {
		if f.openErr != nil {
			return nil, f.openErr
		}
		return f.github, nil
	}
	f.Checker = c
	return f
}

// runnerLabel は、テストで足すランナーの LaunchDaemon のラベル。
const runnerLabel = service.LabelPrefix + "runner.mac-1-1"

// agentLog は、エージェントのログファイルの場所。
// useDisplayUser は、表示専用ユーザーを使う設定にし、置き場に版 version の表示アプリを置く。pochi は v0.3.0。
func (f *fixture) useDisplayUser(t *testing.T, version string) {
	t.Helper()
	f.Version = "0.3.0"
	m, err := machine.Load(f.Layout.MachineFile)
	if err != nil {
		t.Fatal(err)
	}
	m.DisplayUser = true
	if err := machine.Save(f.Layout.MachineFile, m); err != nil {
		t.Fatal(err)
	}
	f.Layout.DisplayApp = filepath.Join(filepath.Dir(f.Layout.DataDir), "Application Support", "pochi", "pochi.app")
	if err := os.MkdirAll(filepath.Dir(f.Layout.DisplayAppBinary()), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, f.Layout.DisplayAppBinary(), "", 0o755)
	f.cmd[f.plutilVersion()] = reply{out: version + "\n"}
}

// plutilVersion は、表示アプリの版を読むコマンド。
func (f *fixture) plutilVersion() string {
	return "/usr/bin/plutil -extract CFBundleShortVersionString raw -o - " + filepath.Join(f.Layout.DisplayApp, "Contents", "Info.plist")
}

func (f *fixture) agentLog() string {
	return f.Layout.LogPath(service.AgentLabel())
}

func (f *fixture) deny(op, path string) error {
	for _, d := range f.denied {
		if path == d || strings.HasPrefix(path, d+"/") {
			return &fs.PathError{Op: op, Path: path, Err: fs.ErrPermission}
		}
	}
	return nil
}

func write(t *testing.T, path, data string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	chmod(t, path, mode)
}

func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// testNow は、doctor に見せる現在時刻。
var testNow = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

// result は、すべてを調べて id の結果だけを返す。
func (f *fixture) result(t *testing.T, id ID) Result {
	t.Helper()
	for _, r := range f.Run(context.Background()) {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("項目 %s の結果が無い", id)
	return Result{}
}

func TestChecks(t *testing.T) {
	boom := reply{err: errors.New("起動できない")}
	tests := []struct {
		name  string
		id    ID
		setup func(t *testing.T, f *fixture)
		want  Status
		// detail と hint は、含まれるべき文字列。
		detail, hint string
	}{
		{"有効", FileVault, nil, OK, "有効", ""},
		{"無効", FileVault, func(_ *testing.T, f *fixture) { f.cmd[cmdFileVault] = reply{out: "false\n", code: 1} }, Warning, "無効", "FileVault"},
		{"言葉と終了コードが食い違う", FileVault, func(_ *testing.T, f *fixture) { f.cmd[cmdFileVault] = reply{out: "false\n"} }, Unknown, "読めない", "FileVault"},
		{"知らない出力", FileVault, func(_ *testing.T, f *fixture) { f.cmd[cmdFileVault] = reply{out: "Error: not supported", code: 11} }, Unknown, "終了コード 11", ""},
		{"出力が空", FileVault, func(_ *testing.T, f *fixture) { f.cmd[cmdFileVault] = reply{} }, Unknown, "読めない", ""},
		{"コマンドが無い", FileVault, func(_ *testing.T, f *fixture) { f.cmd[cmdFileVault] = boom }, Unknown, "起動できない", ""},

		{"無効", RemoteLogin, nil, OK, "無効", ""},
		{"有効", RemoteLogin, func(_ *testing.T, f *fixture) { f.cmd[cmdSSH] = reply{out: "system/com.openssh.sshd = {"} }, Warning, "有効", "リモートログイン"},
		{"知らない終了コード", RemoteLogin, func(_ *testing.T, f *fixture) { f.cmd[cmdSSH] = reply{out: "denied", code: 1} }, Unknown, "終了コード 1", ""},
		{"コマンドが無い", RemoteLogin, func(_ *testing.T, f *fixture) { f.cmd[cmdSSH] = boom }, Unknown, "起動できない", ""},
		{"この macOS に定義が無い", RemoteLogin, func(_ *testing.T, f *fixture) {
			f.lstat = func(path string) (fs.FileInfo, error) {
				return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
			}
		}, Unknown, "ssh.plist", ""},

		{"無効", ScreenSharing, nil, OK, "無効", ""},
		{"有効", ScreenSharing, func(_ *testing.T, f *fixture) {
			f.cmd[cmdScreen] = reply{out: "system/com.apple.screensharing = {"}
		}, Warning, "有効", "画面共有"},
		{"知らない終了コード", ScreenSharing, func(_ *testing.T, f *fixture) { f.cmd[cmdScreen] = reply{code: 64} }, Unknown, "終了コード 64", ""},

		{"有効", Firewall, nil, OK, "有効", ""},
		{"すべての受信をブロック", Firewall, func(_ *testing.T, f *fixture) {
			f.cmd[cmdFirewall] = reply{out: "Firewall is blocking all non-essential incoming connections. (State = 2)"}
		}, OK, "有効", ""},
		{"無効", Firewall, func(_ *testing.T, f *fixture) {
			f.cmd[cmdFirewall] = reply{out: "Firewall is disabled. (State = 0)"}
		}, Warning, "無効", "ファイアウォール"},
		{"言葉と番号が食い違う", Firewall, func(_ *testing.T, f *fixture) {
			f.cmd[cmdFirewall] = reply{out: "Firewall is disabled. (State = 1)"}
		}, Unknown, "読めない", ""},
		{"知らない番号", Firewall, func(_ *testing.T, f *fixture) {
			f.cmd[cmdFirewall] = reply{out: "Firewall is enabled. (State = 3)"}
		}, Unknown, "読めない", ""},
		{"知らない文言", Firewall, func(_ *testing.T, f *fixture) {
			f.cmd[cmdFirewall] = reply{out: "Firewall settings cannot be modified from command line on managed Mac computers."}
		}, Unknown, "読めない", ""},
		{"失敗した", Firewall, func(_ *testing.T, f *fixture) {
			f.cmd[cmdFirewall] = reply{out: "Firewall is enabled. (State = 1)", code: 1}
		}, Unknown, "終了コード 1", ""},

		{"入っている", CommandLineTools, nil, OK, "CommandLineTools", ""},
		// #103: ジョブから git を使えず、actions/checkout の作業ツリーに .git が無くなる
		{"入っていない", CommandLineTools, func(_ *testing.T, f *fixture) { f.cmd[cmdCLT] = reply{out: noCLT, code: 2} }, Warning,
			".git が無い", "xcode-select --install"},
		{"古い macOS の文言", CommandLineTools, func(_ *testing.T, f *fixture) {
			f.cmd[cmdCLT] = reply{out: "xcode-select: error: unable to get active developer directory, use `sudo xcode-select --switch path/to/Xcode.app` to set it (or see `man xcode-select`)", code: 2}
		}, Warning, "入っていない", "xcode-select --install"},
		{"示す場所が無い", CommandLineTools, func(t *testing.T, f *fixture) { remove(t, f.cltDir) }, Warning,
			"CommandLineTools が無い", "xcode-select --reset"},
		{"示す場所を読む権限が無い", CommandLineTools, func(_ *testing.T, f *fixture) { f.denied = []string{f.cltDir} }, Unknown,
			"調べられない", "xcode-select -p"},
		{"示す場所がファイル", CommandLineTools, func(t *testing.T, f *fixture) {
			remove(t, f.cltDir)
			write(t, f.cltDir, "", 0o644)
		}, Unknown, "ディレクトリでない", ""},
		{"知らない終了コード", CommandLineTools, func(_ *testing.T, f *fixture) {
			f.cmd[cmdCLT] = reply{out: "env: /usr/bin/xcode-select: No such file or directory", code: 127}
		}, Unknown,
			"終了コード 127", ""},
		{"終了コード 2 で知らない文言", CommandLineTools, func(_ *testing.T, f *fixture) {
			f.cmd[cmdCLT] = reply{out: "xcode-select: error: invalid argument", code: 2}
		}, Unknown,
			"終了コード 2", ""},
		{"成功したがパスでない", CommandLineTools, func(_ *testing.T, f *fixture) { f.cmd[cmdCLT] = reply{out: "Developer"} }, Unknown, "読めない", ""},
		{"成功したが出力が空", CommandLineTools, func(_ *testing.T, f *fixture) { f.cmd[cmdCLT] = reply{} }, Unknown, "読めない", ""},
		{"コマンドが無い", CommandLineTools, func(_ *testing.T, f *fixture) { f.cmd[cmdCLT] = boom }, Unknown, "起動できない", ""},

		{"想定どおり", DataPermissions, nil, OK, "想定どおり", ""},
		{"想定より厳しい", DataPermissions, func(t *testing.T, f *fixture) { chmod(t, f.Layout.LogDir, 0o700) }, OK, "", ""},
		// ランナーの作業領域の中 (HOME・Documents・Library・TMPDIR。#105・0040) はジョブの持ち物で、ジョブがいつでも消したり権限を変えたりできるので見ない
		{"作業領域の中をジョブが変えた", DataPermissions, func(t *testing.T, f *fixture) {
			// HOME の中の 1 つは誰でも書けるようにし、TMPDIR は消す
			dirs := f.Layout.JobAreaDirs("mac-01")
			if err := os.MkdirAll(dirs[2].Path, 0o700); err != nil {
				t.Fatal(err)
			}
			chmod(t, dirs[2].Path, 0o777)
			chmod(t, dirs[0].Path, 0o755)
		}, OK, "想定どおり", ""},
		{"作業領域の置き場をほかの人が読める", DataPermissions, func(t *testing.T, f *fixture) { chmod(t, f.Layout.JobsDir, 0o755) }, Warning, "jobs の権限が 0755", "pochi init"},
		{"ほかの人が読める", DataPermissions, func(t *testing.T, f *fixture) { chmod(t, f.Layout.SecretsDir, 0o750) }, Warning, "secrets の権限が 0750", "pochi init"},
		// 設定の置き場もエージェントが作るのを待たずに見る。グループに開けると、親のグループを継いだときにジョブから読める (#98)
		{"設定の置き場をグループに開けた", DataPermissions, func(t *testing.T, f *fixture) { chmod(t, f.Layout.ConfigDir, 0o750) }, Warning, "config の権限が 0750", "pochi init"},
		{"ログの置き場を誰でも書ける", DataPermissions, func(t *testing.T, f *fixture) { chmod(t, f.Layout.LogDir, 0o777) }, Warning, "logs の権限が 0777", ""},
		{"所有者が違う", DataPermissions, func(_ *testing.T, f *fixture) {
			f.lookupUID = func(name string) (int, error) {
				if name == "root" {
					return os.Getuid() + 1, nil
				}
				return os.Getuid(), nil
			}
		}, Warning, "logs の所有者が root でない", ""},
		{"リンクに替わっている", DataPermissions, func(t *testing.T, f *fixture) {
			remove(t, f.Layout.HomeDir)
			if err := os.Symlink(f.Layout.RunnersDir, f.Layout.HomeDir); err != nil {
				t.Fatal(err)
			}
		}, Warning, "home の種類が想定と違う", ""},
		{"権限が無くても、見えた問題は伝える", DataPermissions, func(t *testing.T, f *fixture) {
			chmod(t, f.Layout.DataDir, 0o755)
			f.denied = []string{f.Layout.SecretsDir}
		}, Warning, "pochi の権限が 0755", ""},
		{"読む権限が無い", DataPermissions, func(_ *testing.T, f *fixture) { f.denied = []string{f.Layout.SecretsDir} }, Unknown, "secrets (読む権限が無い)", "sudo pochi doctor"},
		{"一部が無い", DataPermissions, func(t *testing.T, f *fixture) { remove(t, f.Layout.HomeDir) }, Unknown, "home (無い)", "pochi init"},
		{"グループが違う", DataPermissions, func(_ *testing.T, f *fixture) {
			prev := f.lookupGID
			f.lookupGID = func(name string) (int, error) {
				if name == f.Layout.RunnerGroup {
					return os.Getgid() + 1000, nil
				}
				return prev(name)
			}
		}, Warning, "inbox のグループが _pochirunner でない", "pochi init"},
		{"エージェントがランナーのグループに入っていない", DataPermissions, func(_ *testing.T, f *fixture) {
			f.inGroup = func(string, int) (bool, error) { return false, nil }
		}, Warning, "_pochi が _pochirunner のグループに入っていない", "pochi init"},
		{"グループのメンバーを調べられない", DataPermissions, func(_ *testing.T, f *fixture) {
			f.inGroup = func(string, int) (bool, error) { return false, errors.New("引けない") }
		}, Unknown, "_pochi のグループを調べられない", ""},
		{"ランナーのユーザーを分ける前の置き方", DataPermissions, func(_ *testing.T, f *fixture) {
			// ディレクトリはどれも _pochi (= このテストのユーザー) の持ち物で、_pochirunner は別のユーザー
			f.lookupUID = func(name string) (int, error) {
				if name == f.Layout.RunnerUser {
					return os.Getuid() + 1, nil
				}
				return os.Getuid(), nil
			}
		}, Warning, "runners の所有者が _pochirunner でない", "sudo pochi uninstall"},
		{"ランナーの置き場だけ持ち主が違う", DataPermissions, func(_ *testing.T, f *fixture) {
			// 置き場の持ち主が、_pochi でも _pochirunner でもない。入れ直しは勧めない
			f.lookupUID = func(name string) (int, error) {
				if name == f.Layout.RunnerUser || name == f.Layout.User {
					return os.Getuid() + 1, nil
				}
				return os.Getuid(), nil
			}
		}, Warning, "runners の所有者が _pochirunner でない", "sudo pochi init をやり直して"},
		{"ユーザーが分からない", DataPermissions, func(_ *testing.T, f *fixture) {
			f.lookupUID = func(string) (int, error) { return 0, errors.New("引けない") }
		}, Unknown, "ユーザー _pochi が分からない", ""},
		{"pochi init の前", DataPermissions, func(t *testing.T, f *fixture) { remove(t, f.Layout.DataDir) }, Unknown, "まだ無い", "pochi init"},

		{"想定どおり", LogFiles, nil, OK, "1 個のログファイル", ""},
		{"想定より厳しい", LogFiles, func(t *testing.T, f *fixture) { chmod(t, f.agentLog(), 0o600) }, OK, "", ""},
		// #97: launchd は作り直さないので、エージェントもランナーも起動しなくなる
		{"エージェントのログが無い", LogFiles, func(t *testing.T, f *fixture) { remove(t, f.agentLog()) }, Warning,
			"agent.log が無い", "sudo pochi service install agent で作り直す"},
		{"ランナーのログだけ無い", LogFiles, func(t *testing.T, f *fixture) {
			write(t, f.Layout.PlistPath(runnerLabel), "", 0o644)
		}, Warning, "runner.mac-1-1.log が無い", "sudo pochi service install runner/mac-1-1 で作り直す"},
		{"シンボリックリンクに替わっている", LogFiles, func(t *testing.T, f *fixture) {
			remove(t, f.agentLog())
			if err := os.Symlink(f.Layout.MachineFile, f.agentLog()); err != nil {
				t.Fatal(err)
			}
		}, Warning, "通常のファイルでない", "service install agent"},
		{"ディレクトリになっている", LogFiles, func(t *testing.T, f *fixture) {
			remove(t, f.agentLog())
			if err := os.Mkdir(f.agentLog(), 0o755); err != nil {
				t.Fatal(err)
			}
		}, Warning, "ディレクトリになっている", "中を確かめて取り除いてから"},
		{"誰でも書ける", LogFiles, func(t *testing.T, f *fixture) { chmod(t, f.agentLog(), 0o666) }, Warning,
			"agent.log の権限が 0666", "sudo chmod 644"},
		{"持ち主が違う", LogFiles, func(_ *testing.T, f *fixture) {
			// ログファイルを開くのは _pochi。root の持ち物になっていると、launchd が開けない
			f.lookupUID = func(name string) (int, error) {
				if name == f.Layout.User {
					return os.Getuid() + 1, nil
				}
				return os.Getuid(), nil
			}
		}, Warning, "agent.log の所有者が _pochi でない", "sudo chown _pochi:_pochi"},
		{"読む権限が無い", LogFiles, func(_ *testing.T, f *fixture) { f.denied = []string{f.Layout.LogDir} }, Unknown,
			"agent.log (読む権限が無い)", "sudo pochi doctor"},
		{"ユーザーが分からない", LogFiles, func(_ *testing.T, f *fixture) {
			f.lookupUID = func(string) (int, error) { return 0, errors.New("引けない") }
		}, Unknown, "ユーザー _pochi が分からない", ""},
		{"登録が無い", LogFiles, func(t *testing.T, f *fixture) { remove(t, f.Layout.PlistPath(service.AgentLabel())) }, Unknown,
			"まだ無い", "pochi init"},

		{"本人だけ", PrivateKey, nil, OK, "_pochi だけ", ""},
		{"ほかの人が読める", PrivateKey, func(t *testing.T, f *fixture) { chmod(t, f.KeyPath, 0o640) }, Warning, "0640", "chmod 600"},
		{"所有者が違う", PrivateKey, func(_ *testing.T, f *fixture) {
			f.lookupUID = func(string) (int, error) { return os.Getuid() + 1, nil }
		}, Warning, "所有者", "chown _pochi:_pochi"},
		{"読む権限が無い", PrivateKey, func(_ *testing.T, f *fixture) { f.denied = []string{f.Layout.SecretsDir} }, Unknown, "権限が無い", "sudo pochi doctor"},
		{"まだ無い", PrivateKey, func(t *testing.T, f *fixture) { remove(t, f.KeyPath) }, Unknown, "まだ無い", "pochi init"},
		{"ユーザーがまだ無い", PrivateKey, func(_ *testing.T, f *fixture) {
			f.lookupUID = func(name string) (int, error) { return 0, user.UnknownUserError(name) }
		}, Unknown, "_pochi がまだ無い", "pochi init"},

		{"条件を満たす", Sudoers, nil, OK, "/usr/local/bin/pochi", ""},
		{"バイナリを書き換えられる", Sudoers, func(_ *testing.T, f *fixture) {
			f.checkBinary = func(bin string) error {
				return &service.UntrustedPathError{Bin: bin, Path: bin, Problem: service.PathWritable, Perm: 0o775}
			}
		}, Warning, "を所有者以外が書ける (権限 0775)", "pochi install"},
		{"文面が許す、別の場所のバイナリを確かめる", Sudoers, func(t *testing.T, f *fixture) {
			data, err := service.SudoersContent(f.Layout, "/opt/homebrew/bin/pochi")
			if err != nil {
				t.Fatal(err)
			}
			remove(t, f.Layout.SudoersFile)
			write(t, f.Layout.SudoersFile, string(data), 0o440)
			f.checkBinary = func(bin string) error {
				if bin == f.Layout.BinPath {
					return nil
				}
				return errors.New("service: " + bin + " の所有者が違う")
			}
		}, Warning, "/opt/homebrew/bin/pochi", ""},
		{"文面が広げられている", Sudoers, func(t *testing.T, f *fixture) {
			remove(t, f.Layout.SudoersFile)
			write(t, f.Layout.SudoersFile, "_pochi ALL = (root) NOPASSWD: ALL\n", 0o440)
		}, Warning, "文面と違う", ""},
		{"ほかの人が書ける", Sudoers, func(t *testing.T, f *fixture) { chmod(t, f.Layout.SudoersFile, 0o666) }, Warning, "0666", ""},
		{"置かれていない", Sudoers, func(t *testing.T, f *fixture) { remove(t, f.Layout.SudoersFile) }, Warning, "増減できない", "service install agent"},
		{"バイナリの条件を満たさず、置かれていない", Sudoers, func(t *testing.T, f *fixture) {
			remove(t, f.Layout.SudoersFile)
			f.checkBinary = func(string) error { return errors.New("service: /usr/local/bin の所有者が uid 0 でない") }
		}, Warning, "置けない理由: /usr/local/bin の所有者", ""},
		{"エージェントを入れる前", Sudoers, func(t *testing.T, f *fixture) {
			remove(t, f.Layout.SudoersFile)
			remove(t, f.Layout.PlistPath(service.AgentLabel()))
		}, Unknown, "まだ無い", "pochi init"},
		{"文面を読めない", Sudoers, func(_ *testing.T, f *fixture) {
			f.readFile = func(path string) ([]byte, error) {
				return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
			}
		}, Unknown, "文面を読む権限が無い", "sudo pochi doctor"},
		{"文面は読めないが、既定の置き場に問題がある", Sudoers, func(_ *testing.T, f *fixture) {
			f.readFile = func(path string) ([]byte, error) {
				return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
			}
			f.checkBinary = func(string) error { return errors.New("service: 書ける") }
		}, Warning, "書ける", ""},
		{"文面を読めず、既定の置き場にも無い", Sudoers, func(_ *testing.T, f *fixture) {
			f.readFile = func(path string) ([]byte, error) {
				return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
			}
			f.checkBinary = func(bin string) error {
				return fmt.Errorf("service: %s を確かめられない: %w", bin, fs.ErrNotExist)
			}
		}, Unknown, "確かめられない", "sudo pochi doctor"},
		{"許したバイナリが無い", Sudoers, func(_ *testing.T, f *fixture) {
			f.checkBinary = func(bin string) error {
				return fmt.Errorf("service: %s を確かめられない: %w", bin, fs.ErrNotExist)
			}
		}, Warning, "/usr/local/bin/pochi", ""},

		{"最新", RunnerVersion, nil, OK, "2.340.0", ""},
		{"1 つだけ古い", RunnerVersion, func(_ *testing.T, f *fixture) { f.runners.versions["mac-1-2"] = "2.99.1" }, Warning, "最新の 2.340.0 より古い: mac-1-2 (2.99.1)", "更新"},
		{"古いが、猶予が終わる直前", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.versions["mac-1-2"] = "2.99.1"
			f.runners.published = testNow.Add(-RunnerUpdateGrace + time.Second)
		}, Unknown, "最新の 2.340.0 より古いが、公開されたばかり", "待つだけでよい"},
		{"古いまま、猶予が終わった", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.versions["mac-1-2"] = "2.99.1"
			f.runners.published = testNow.Add(-RunnerUpdateGrace)
		}, Warning, "最新の 2.340.0 より古い: mac-1-2 (2.99.1)", "更新"},
		{"公開されたばかりの版に、もう更新している", RunnerVersion, func(_ *testing.T, f *fixture) { f.runners.published = testNow.Add(-time.Hour) }, OK, "2.340.0", ""},
		{"古く、公開された時刻が分からない", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.versions["mac-1-2"] = "2.99.1"
			f.runners.published = time.Time{}
		}, Warning, "mac-1-2 (2.99.1)", "更新"},
		{"公開より新しい", RunnerVersion, func(_ *testing.T, f *fixture) { f.runners.latest = "2.339.9" }, OK, "", ""},
		{"最新版を取れない", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.latestErr = errors.New("runner: リリースの情報を取得できない: 403")
		}, Unknown, "取得できない", "ネットワーク"},
		{"最新版を読めない", RunnerVersion, func(_ *testing.T, f *fixture) { f.runners.latest = "" }, Unknown, "版として読めない", ""},
		{"1 つの版が分からない", RunnerVersion, func(_ *testing.T, f *fixture) { delete(f.runners.versions, "mac-1-2") }, Unknown, "mac-1-2 の版が分からない", ""},
		{"1 つは分からず、1 つは古い", RunnerVersion, func(_ *testing.T, f *fixture) { f.runners.versions = map[string]string{"mac-1-1": "2.1.0"} }, Warning, "mac-1-1", ""},
		{"作りかけは数えない", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.list[1].Registered = false
			f.runners.versions["mac-1-2"] = "2.1.0"
		}, OK, "", ""},
		{"読む権限が無い", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.listErr = fmt.Errorf("runner: 読めない: %w", fs.ErrPermission)
		}, Unknown, "権限が無い", "sudo pochi doctor"},
		{"印が壊れている", RunnerVersion, func(_ *testing.T, f *fixture) {
			f.runners.listErr = errors.New("runner: 印 x を解釈できない")
		}, Unknown, "印 x を解釈できない", ""},

		{"適用済み", UpdateHeld, nil, OK, "v0.3.1", ""},
		{"手動", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = &protocol.Update{Mode: protocol.UpdateManual, Status: protocol.UpdateIdle}
		}, OK, "自動では更新しない", ""},
		{"手動に変えたあとの古い失敗", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = heldAfter("rolled-back")
			f.update.Mode, f.update.Target, f.update.Status = protocol.UpdateManual, nil, protocol.UpdateIdle
		}, OK, "自動では更新しない", ""},
		{"別の版を選び直した", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = heldAfter("broken")
			f.update.Target, f.update.Status = ptr("0.4.1"), protocol.UpdateApplying
		}, OK, "v0.4.1", ""},
		{"待ち時間の中", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = heldAfter("unavailable")
			f.update.Status = protocol.UpdateWaiting
		}, OK, "waiting", ""},
		{"最新をまだ調べていない", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = &protocol.Update{Mode: protocol.UpdateLatest, Status: protocol.UpdateUnknown}
		}, OK, "まだ調べている", ""},
		{"手元のビルド", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = &protocol.Update{Mode: protocol.UpdatePinned, Target: ptr("0.4.0"), Status: protocol.UpdateHeld}
		}, OK, "手元でビルド", ""},
		{"手元のビルドで、前の版の失敗が残っている", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = heldAfter("broken")
			f.update.Target = ptr("0.4.1")
		}, OK, "手元でビルド", ""},
		{"手元のビルドで、同じ版の適用済みが残っている", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = heldAfter("")
			f.update.Last.Outcome, f.update.Last.Reason = "applied", nil
		}, OK, "手元でビルド", ""},
		{"署名が合わずに止まった", UpdateHeld, func(_ *testing.T, f *fixture) { f.update = heldAfter("broken") }, Warning, "v0.4.0 への更新が broken で失敗", "pochi update status"},
		{"起動できずに戻した", UpdateHeld, func(_ *testing.T, f *fixture) { f.update = heldAfter("rolled-back") }, Warning, "rolled-back", "sudo pochi setup"},
		{"理由が無い失敗", UpdateHeld, func(_ *testing.T, f *fixture) {
			f.update = heldAfter("")
			f.update.Last.Reason = nil
		}, Warning, "理由不明", ""},
		{"エージェントに届かない", UpdateHeld, func(_ *testing.T, f *fixture) { f.updateErr = errors.New("connection refused") }, Unknown, "connection refused", "launchctl print"},
		{"更新を扱っていない", UpdateHeld, func(_ *testing.T, f *fixture) { f.update = nil }, Unknown, "扱っていない", "pochi --version"},
		{"読む口が無い", UpdateHeld, func(_ *testing.T, f *fixture) { f.Update = nil }, Unknown, "読む口が無い", ""},

		{"表示専用ユーザーを使っていない", DisplayAppVer, nil, OK, "使っていない", ""},
		{"表示アプリが同じ版", DisplayAppVer, func(t *testing.T, f *fixture) { f.useDisplayUser(t, "0.3.0") }, OK, "v0.3.0 (pochi と同じ)", ""},
		{"表示アプリの版が違う", DisplayAppVer, func(t *testing.T, f *fixture) { f.useDisplayUser(t, "0.2.9") }, Warning, "v0.2.9 で、pochi の v0.3.0 と違う", "sudo pochi setup"},
		{"表示アプリが無い", DisplayAppVer, func(t *testing.T, f *fixture) {
			f.useDisplayUser(t, "0.3.0")
			remove(t, f.Layout.DisplayAppBinary())
		}, Warning, "表示アプリ", "sudo pochi setup"},
		{"表示アプリの版が書かれていない", DisplayAppVer, func(t *testing.T, f *fixture) {
			f.useDisplayUser(t, "0.3.0")
			f.cmd[f.plutilVersion()] = reply{out: "No value at that key path", code: 1}
		}, Warning, "版を読めない", "sudo pochi setup"},
		{"手元のビルドは版を比べない", DisplayAppVer, func(t *testing.T, f *fixture) {
			f.useDisplayUser(t, "0.2.9")
			f.Version = "0.0.0"
		}, OK, "手元でビルド", ""},
		{"表示アプリを確かめられない", DisplayAppVer, func(t *testing.T, f *fixture) {
			f.useDisplayUser(t, "0.3.0")
			f.denied = append(f.denied, f.Layout.DisplayApp)
		}, Unknown, "確かめられない", ""},
		{"plutil を動かせない", DisplayAppVer, func(t *testing.T, f *fixture) {
			f.useDisplayUser(t, "0.3.0")
			f.cmd[f.plutilVersion()] = reply{err: errors.New("exec: no such file")}
		}, Unknown, "plutil を実行できない", ""},
		{"マシン側の設定が壊れている", DisplayAppVer, func(t *testing.T, f *fixture) { write(t, f.Layout.MachineFile, "{", 0o644) }, Unknown, "読めない", ""},

		{"画面を案内する", ForkPRApproval, nil, Unknown, "Administration: read", "https://github.com/organizations/mylab/settings/actions"},
		{"organization が分からない", ForkPRApproval, func(t *testing.T, f *fixture) { remove(t, f.Layout.MachineFile) }, Unknown, "", "https://github.com/organizations/<org>/settings/actions"},

		// 研究室だけの organization では、すべての private リポジトリに使わせるのが意図どおりのことがある
		{"全 private", RunnerGroupAccess, nil, OK, "Default: すべてのリポジトリ・公開リポジトリを許さない", ""},
		{"全 private (private)", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.github.groups[0].Visibility = "private" }, OK, "公開でないリポジトリすべて", ""},
		{"限定", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.groups[0].Visibility, f.github.groups[0].Repositories = "selected", 2
		}, OK, "選んだリポジトリ 2 件", ""},
		{"公開許可", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.github.groups[0].AllowsPublicRepositories = true }, Warning,
			"公開リポジトリのジョブも受け取る", "https://github.com/organizations/mylab/settings/actions/runner-groups/1 で Allow public repositories をオフにする"},
		{"対象なし", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.groups[0].Visibility, f.github.groups[0].Repositories = "selected", 0
		}, Warning, "ジョブが来ない", "使わせるリポジトリを選ぶ"},
		// 休止中は、わざと空の group に入れている。休止していなければ、同じ group でも警告する
		{"休止用の group で休止中", RunnerGroupAccess, func(t *testing.T, f *fixture) {
			f.github.in["mac-1-1"], f.github.in["mac-1-2"] = 9, 9
			f.github.groups = append(f.github.groups, runner.Group{ID: 9, Name: "pochi-maintenance", Visibility: "selected"})
			write(t, f.Layout.MaintenanceFile, pausedRecord, 0o644)
		}, OK, "休止中", ""},
		{"休止用の group に残っている", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.in["mac-1-1"] = 9
			f.github.groups = append(f.github.groups, runner.Group{ID: 9, Name: "pochi-maintenance", Visibility: "selected"})
		}, Warning, "ジョブが来ない", ""},
		{"休止していない", Maintenance, nil, OK, "休止していない", ""},
		{"休止中", Maintenance, func(t *testing.T, f *fixture) { write(t, f.Layout.MaintenanceFile, pausedRecord, 0o644) }, Warning,
			"2026-12-", "sudo pochi maintenance off"},
		{"入れ直し中の group", RunnerGroupAccess, func(t *testing.T, f *fixture) {
			f.github.in["mac-1-1"] = 9
			f.github.groups = append(f.github.groups, runner.Group{ID: 9, Name: "pochi-maintenance", Visibility: "selected"})
			write(t, f.Layout.ReloadFile, pausedRecord, 0o644)
		}, OK, "入れ直しの途中", ""},
		{"入れ直しの要るランナーが無い", RunnerReload, placeRunnerJobs, OK, "入れ直しの要るランナーは無い", ""},
		{"入れ直しが途中で止まった", RunnerReload, func(t *testing.T, f *fixture) { write(t, f.Layout.ReloadFile, pausedRecord, 0o644) }, Warning,
			"2026-12-", "sudo pochi setup"},
		{"入れ直しの記録が壊れている", RunnerReload, func(t *testing.T, f *fixture) { write(t, f.Layout.ReloadFile, "{", 0o644) }, Unknown, "読めない", "sudo pochi setup"},
		{"入れ直しの記録を読む権限が無い", RunnerReload, func(t *testing.T, f *fixture) {
			write(t, f.Layout.ReloadFile, pausedRecord, 0o000)
		}, Unknown, "権限が無い", ""},
		{"古い定義のまま", RunnerReload, func(t *testing.T, f *fixture) {
			placeRunnerJobs(t, f)
			write(t, f.Layout.PlistPath(service.LabelPrefix+"runner.mac-1-2"), "前の版の plist", 0o644)
		}, Warning, "古い定義のまま動いている: mac-1-2", "sudo pochi setup"},
		{"定義が無い", RunnerReload, func(t *testing.T, f *fixture) {
			placeRunnerJobs(t, f)
			remove(t, f.Layout.PlistPath(service.LabelPrefix+"runner.mac-1-2"))
		}, Unknown, "mac-1-2 の LaunchDaemon の定義が無い", "sudo pochi setup"},
		{"休止の記録が壊れている", Maintenance, func(t *testing.T, f *fixture) { write(t, f.Layout.MaintenanceFile, "{", 0o644) }, Unknown, "読めない", ""},

		// 登録したときの group が Default でも、ランナーがいま実際に入っている group で決める
		{"移した先で決める", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.in["mac-1-1"] = 7
			f.github.groups = append(f.github.groups, runner.Group{ID: 7, Name: "open", Visibility: "all", AllowsPublicRepositories: true, Repositories: -1})
		}, Warning, "open: すべてのリポジトリ・公開リポジトリも許す", "runner-groups/7"},
		{"見えた問題は伝える", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.in["mac-1-1"] = 7
			f.github.groups = append(f.github.groups, runner.Group{ID: 7, Name: "open", Visibility: "selected", Repositories: 0})
			f.github.groups[0].Visibility = "internal"
		}, Warning, "ジョブが来ない", ""},
		{"知らない visibility", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.github.groups[0].Visibility = "internal" }, Unknown,
			"範囲を読めない", "https://github.com/organizations/mylab/settings/actions/runner-groups"},
		// 登録したときの group の名前で範囲を決めつけない
		{"どの group にも見つからない", RunnerGroupAccess, func(_ *testing.T, f *fixture) { delete(f.github.in, "mac-1-2") }, Unknown,
			"ランナー mac-1-2 が mylab のどの runner group にも見つからない", "runner-groups"},
		{"見つからなくても、見えた問題は伝える", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			delete(f.github.in, "mac-1-2")
			f.github.groups[0].AllowsPublicRepositories = true
		}, Warning, "公開リポジトリのジョブも受け取る", "runner-groups/1"},
		{"権限不足", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.err = fmt.Errorf("runner: mylab の runner group の一覧を取得できない: %w: 403 Forbidden", runner.ErrGroupsForbidden)
		}, Unknown, "読ませてもらえない", "Self-hosted runners"},
		{"ランナーの一覧を読ませてもらえない", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.github.err = fmt.Errorf("%w: 404", runner.ErrForbidden)
		}, Unknown, "読ませてもらえない", "Self-hosted runners"},
		{"ネットワーク", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.github.err = errors.New("dial tcp: i/o timeout") }, Unknown,
			"問い合わせられない", "ネットワーク"},
		// root は鍵を読めても所有者でないので使わない。エージェントのユーザーで調べるよう案内する
		{"鍵の所有者でない", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.openErr = fmt.Errorf("%w: /var/pochi/secrets/app-private-key.pem: 所有者が uid 0 でない", ghauth.ErrInsecureKeyFile)
		}, Unknown, "秘密鍵を使えない", "sudo -u _pochi /usr/local/bin/pochi doctor"},
		{"鍵を読めない", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.openErr = fmt.Errorf("ghauth: 秘密鍵を読めない: %w", &fs.PathError{Op: "lstat", Path: "x", Err: fs.ErrPermission})
		}, Unknown, "秘密鍵を使えない", "sudo -u _pochi"},
		{"鍵が無い", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.openErr = fmt.Errorf("ghauth: 秘密鍵を読めない: %w", &fs.PathError{Op: "lstat", Path: "x", Err: fs.ErrNotExist})
		}, Unknown, "秘密鍵が無い", "pochi init"},
		{"App が入っていない", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.openErr = fmt.Errorf("%w (mylab)", ghauth.ErrNotInstalled)
		}, Unknown, "インストールされていない", "インストールする"},
		{"トークンを取れない", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.openErr = errors.New("502 Bad Gateway") }, Unknown,
			"問い合わせられない", "ネットワーク"},
		{"ランナーが無い", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.runners.list = nil }, Unknown, "導入済みのランナーが無い", "pochi init"},
		{"作りかけだけ", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.runners.list = []runner.Instance{{Name: "mac-1-1"}} }, Unknown, "導入済みのランナーが無い", ""},
		{"ランナーの置き場を読めない", RunnerGroupAccess, func(_ *testing.T, f *fixture) {
			f.runners.listErr = &fs.PathError{Op: "open", Path: "runners", Err: fs.ErrPermission}
		}, Unknown, "読む権限が無い", "sudo -u _pochi"},
		{"初期設定の前", RunnerGroupAccess, func(t *testing.T, f *fixture) { remove(t, f.Layout.MachineFile) }, Unknown, "初期設定されていない", "pochi init"},
		{"問い合わせる口が無い", RunnerGroupAccess, func(_ *testing.T, f *fixture) { f.OpenGitHub = nil }, Unknown, "口が無い", ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.id)+"/"+tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.setup != nil {
				tt.setup(t, f)
			}
			got := f.result(t, tt.id)
			if got.Status != tt.want {
				t.Errorf("Status = %d, want %d (%+v)", got.Status, tt.want, got)
			}
			if !strings.Contains(got.Detail, tt.detail) || got.Detail == "" {
				t.Errorf("Detail = %q, %q を含まない", got.Detail, tt.detail)
			}
			if !strings.Contains(got.Hint, tt.hint) {
				t.Errorf("Hint = %q, %q を含まない", got.Hint, tt.hint)
			}
		})
	}
}

// sudoers の検査の直し方は、バイナリの検査に通らない原因で分ける (#191)。置き場の上のディレクトリは置き直しでは変わらないので、
// 置き直しを案内せず、pochi が変えないことと、管理者が直すコマンドを示す。
func TestSudoersFixByCause(t *testing.T) {
	parent := func(problem service.PathProblem) func(f *fixture) func(string) error {
		return func(f *fixture) func(string) error {
			return func(bin string) error {
				return &service.UntrustedPathError{Bin: bin, Path: filepath.Dir(bin), Problem: problem, Perm: 0o775, UID: 501}
			}
		}
	}
	tests := []struct {
		name    string
		missing bool
		check   func(f *fixture) func(string) error
		want    []string
		notWant []string
	}{
		{"上のディレクトリを書ける", false, parent(service.PathWritable),
			[]string{"上のディレクトリ", "置き直しでは直らない", "pochi は所有者も権限も変えない", "Intel 版の Homebrew", "sudo chmod go-w "},
			[]string{"pochi install", "service install agent"}},
		{"上のディレクトリを書け、sudoers も無い", true, parent(service.PathWritable),
			[]string{"置き直しでは直らない", "sudo chmod go-w ", "そのあと sudo pochi service install agent"},
			[]string{"pochi install で"}},
		{"上のディレクトリの所有者が違う", false, parent(service.PathOwner),
			[]string{"置き直しでは直らない", "sudo chown root:wheel "}, []string{"pochi install"}},
		{"上のディレクトリがリンク", false, parent(service.PathSymlink),
			[]string{"置き直しでは直らない", "root の所有の (リンクでない) ディレクトリにする"}, []string{"pochi install", "sudo ch"}},
		{"上のディレクトリを確かめられない", false, parent(service.PathUnreadable),
			[]string{"sudo pochi install で置き直し"}, []string{"上のディレクトリ"}},
		{"バイナリ自身を書ける", false, func(*fixture) func(string) error {
			return func(bin string) error {
				return &service.UntrustedPathError{Bin: bin, Path: bin, Problem: service.PathWritable, Perm: 0o775}
			}
		}, []string{"sudo pochi install で置き直し", "service install agent"}, []string{"上のディレクトリ"}},
		{"型の分からない誤り", true, func(*fixture) func(string) error {
			return func(string) error { return errors.New("service: 何か") }
		}, []string{"sudo pochi install で置き直し"}, []string{"上のディレクトリ"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.missing {
				remove(t, f.Layout.SudoersFile)
			}
			f.checkBinary = tt.check(f)
			got := f.result(t, Sudoers)
			if got.Status != Warning {
				t.Fatalf("Status = %d, want Warning (%+v)", got.Status, got)
			}
			for _, w := range tt.want {
				if !strings.Contains(got.Hint, w) {
					t.Errorf("Hint = %q, %q を含まない", got.Hint, w)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(got.Hint, w) {
					t.Errorf("Hint = %q, %q を含む", got.Hint, w)
				}
			}
		})
	}

	// 文面が別の場所のバイナリを許していて、その上のディレクトリが通らないときは、置き直しで直る
	// (/usr/local/bin に置き直し、service install agent が sudoers を既定の置き場に書き直す)
	f := newFixture(t)
	other := filepath.Join(t.TempDir(), "bin", "pochi")
	data, err := service.SudoersContent(f.Layout, other)
	if err != nil {
		t.Fatal(err)
	}
	remove(t, f.Layout.SudoersFile)
	write(t, f.Layout.SudoersFile, string(data), 0o440)
	f.checkBinary = func(bin string) error {
		if bin == f.Layout.BinPath {
			return nil
		}
		return &service.UntrustedPathError{Bin: bin, Path: filepath.Dir(bin), Problem: service.PathWritable, Perm: 0o777}
	}
	if got := f.result(t, Sudoers); got.Status != Warning || !strings.Contains(got.Hint, "sudo pochi install で置き直し") {
		t.Errorf("別の場所のバイナリの上のディレクトリ: %+v", got)
	}
}

// 作りかけのランナー (登録が済んでいない) の group は調べない。
func TestRunnerGroupAccessNames(t *testing.T) {
	f := newFixture(t)
	f.runners.list = append(f.runners.list, runner.Instance{Name: "mac-1-4", Group: "half"})
	f.result(t, RunnerGroupAccess)
	if want := []string{"mac-1-1", "mac-1-2"}; !slices.Equal(f.github.names, want) {
		t.Errorf("調べたランナー = %q, want %q", f.github.names, want)
	}
}

// GitHub の画面でランナーを別の group に移したら、登録したときの group ではなく、移した先の範囲で判断する (#291)。
// 応答は、実際の GitHub と同じく runner_group_id を含まない形にする。
func TestRunnerGroupAccessAfterMove(t *testing.T) {
	f := newFixture(t)
	const mac1 = `{"id":101,"name":"MAC-1-1","os":"macOS","status":"online","busy":false,"version":"2.339.0","labels":[]}`
	const mac2 = `{"id":102,"name":"mac-1-2","os":"macOS","status":"online","busy":false,"version":"2.339.0","labels":[]}`
	replies := map[string]string{
		"/orgs/mylab/actions/runner-groups": `{"total_count":2,"runner_groups":[` +
			`{"id":1,"name":"Default","visibility":"all","default":true,"allows_public_repositories":false},` +
			`{"id":7,"name":"open","visibility":"all","allows_public_repositories":true}]}`,
		"/orgs/mylab/actions/runner-groups/1/runners": `{"total_count":1,"runners":[` + mac2 + `]}`,
		"/orgs/mylab/actions/runner-groups/7/runners": `{"total_count":1,"runners":[` + mac1 + `]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := replies[r.URL.Path]
		if !ok {
			t.Errorf("想定していないリクエスト: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	f.OpenGitHub = func(context.Context, machine.Machine) (GitHub, error) {
		return &runner.Manager{Tokens: ghauth.StaticToken("ghs_dummy"), HTTPClient: srv.Client(), APIBaseURL: srv.URL}, nil
	}
	got := f.result(t, RunnerGroupAccess)
	if got.Status != Warning || !strings.Contains(got.Detail, "open: すべてのリポジトリ・公開リポジトリも許す") || !strings.Contains(got.Hint, "runner-groups/7") {
		t.Errorf("結果 = %+v", got)
	}
}

// 導入済みのランナーが無ければ、GitHub に問い合わせない。
func TestRunnerVersionWithoutRunners(t *testing.T) {
	f := newFixture(t)
	f.runners.list = nil
	if got := f.result(t, RunnerVersion); got.Status != Unknown {
		t.Errorf("結果 = %+v", got)
	}
	if f.runners.asked {
		t.Error("最新版を問い合わせた")
	}
}

// 項目の名前と順は、状態プロトコルに載せる約束なので固定する。
func TestItemIDsAreStable(t *testing.T) {
	var got []string
	for _, r := range newFixture(t).Run(context.Background()) {
		got = append(got, string(r.ID))
		if r.Title == "" {
			t.Errorf("%s の表示名が無い", r.ID)
		}
	}
	want := []string{"filevault", "remote-login", "screen-sharing", "firewall", "command-line-tools", "data-permissions", "log-files",
		"private-key", "sudoers", "runner-version", "update-held", "display-app-version", "fork-pr-approval", "runner-group-access",
		"maintenance", "runner-reload", "ac-sleep", "power-restart", "work-space", "other-runners",
		"time-machine", "spotlight", "vm-load", "macos-auto-install", "job-https", "job-access"}
	if !slices.Equal(got, want) {
		t.Errorf("項目 = %q, want %q", got, want)
	}
}

// pochi を入れる前の Mac では、pochi が置くものを調べる項目はどれも「調べられない」になり、警告にも「問題なし」にもならない。
func TestBeforeInit(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(t.TempDir(), "まだ無い")
	f.RunAsJob = nil
	f.Layout.DataDir = root
	f.Layout.HomeDir = filepath.Join(root, "home")
	f.Layout.RunnerHomeDir = filepath.Join(root, "runner-home")
	f.Layout.JobsDir = filepath.Join(root, "jobs")
	f.Layout.RunnersDir = filepath.Join(root, "runners")
	f.Layout.HooksDir = filepath.Join(root, "hooks")
	f.Layout.HookInboxDir = filepath.Join(root, "hooks", "inbox")
	f.Layout.SecretsDir = filepath.Join(root, "secrets")
	f.Layout.ConfigDir = filepath.Join(root, "config")
	f.Layout.MachineFile = filepath.Join(root, "machine.json")
	f.Layout.LaunchDaemonsDir = root
	f.Layout.SudoersFile = filepath.Join(root, "sudoers")
	f.KeyPath = filepath.Join(f.Layout.SecretsDir, "app-private-key.pem")
	f.lookupUID = func(name string) (int, error) { return 0, user.UnknownUserError(name) }
	f.Runners = &runner.Manager{Layout: f.Layout, ReleaseURL: "http://127.0.0.1:0/問い合わせない"}
	f.updateErr = errors.New("エージェントが動いていない")
	for _, r := range f.Run(context.Background()) {
		switch r.ID {
		case DataPermissions, LogFiles, PrivateKey, Sudoers, RunnerVersion, UpdateHeld, DisplayAppVer, ForkPRApproval, RunnerGroupAccess, RunnerReload, WorkSpace, TimeMachine, Spotlight, JobHTTPS, JobAccess:
			if r.Status != Unknown || r.Detail == "" || r.Hint == "" {
				t.Errorf("%s = %+v", r.ID, r)
			}
		default:
			if r.Status != OK {
				t.Errorf("%s = %+v", r.ID, r)
			}
		}
	}
}

// stuckCommander は、ctx を無視して、解かれるまで返らないコマンド。
type stuckCommander chan struct{}

func (c stuckCommander) Run(context.Context, []string) ([]byte, error) {
	<-c
	return nil, errors.New("遅れて終わった")
}

// runBounded は Run を呼び、戻ってこなければテストを止める。
func (f *fixture) runBounded(t *testing.T, ctx context.Context) []Result {
	t.Helper()
	done := make(chan []Result, 1)
	go func() { done <- f.Run(ctx) }()
	select {
	case results := <-done:
		return results
	case <-time.After(10 * time.Second):
		t.Fatal("固まったコマンドを待ち続けている")
		return nil
	}
}

// 止められないコマンドがあっても、時間で打ち切り、ほかの項目の結果は残す。
func TestRunDoesNotWaitForStuckCommand(t *testing.T) {
	f := newFixture(t)
	stuck := make(stuckCommander)
	t.Cleanup(func() { close(stuck) })
	f.Cmd = stuck
	f.Timeout = 200 * time.Millisecond

	for _, r := range f.runBounded(t, context.Background()) {
		switch r.ID {
		case FileVault, RemoteLogin, ScreenSharing, Firewall, CommandLineTools, ACSleep, PowerRestart, OtherRunners, TimeMachine, Spotlight, VMLoad, MacOSAutoInstall:
			if r.Status != Unknown || !strings.Contains(r.Detail, "のうちに終わらなかった") {
				t.Errorf("%s = %+v", r.ID, r)
			}
		case DataPermissions, PrivateKey, Sudoers, RunnerVersion:
			if r.Status != OK {
				t.Errorf("%s = %+v", r.ID, r)
			}
		}
	}
}

func TestRunCancelled(t *testing.T) {
	f := newFixture(t)
	stuck := make(stuckCommander)
	t.Cleanup(func() { close(stuck) })
	f.Cmd = stuck
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := f.runBounded(t, ctx)
	if len(results) != len(f.items()) {
		t.Fatalf("結果が %d 件", len(results))
	}
	if r := results[0]; r.Status != Unknown || r.Detail != "途中で打ち切られた" {
		t.Errorf("%s = %+v", r.ID, r)
	}
}

func TestExecCommander(t *testing.T) {
	ctx := context.Background()
	out, err := ExecCommander{}.Run(ctx, []string{"/bin/sh", "-c", `echo "$LC_ALL"; exit 3`})
	var exitErr *service.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 3 || string(out) != "C\n" {
		t.Errorf("出力 %q、誤り %v", out, err)
	}
	if _, err := (ExecCommander{}).Run(ctx, []string{"/nonexistent/pochi"}); err == nil || errors.As(err, &exitErr) {
		t.Errorf("無いコマンドの誤り = %v", err)
	}
	if _, err := (ExecCommander{}).Run(ctx, nil); err == nil {
		t.Error("空のコマンドが誤りにならない")
	}

	// 子プロセスが出力を握ったまま残っても戻る
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := (ExecCommander{}).Run(ctx, []string{"/bin/sh", "-c", "sleep 20 & sleep 20"}); err == nil {
		t.Error("打ち切ったコマンドが誤りにならない")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("戻るまで %s かかった", d)
	}
}

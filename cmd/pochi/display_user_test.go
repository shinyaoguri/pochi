package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/service"
)

// displayMac は、表示専用ユーザーまわりのマシンの偽物。dscl・dsmemberutil・launchctl・plutil と sysadminctl に答える。
type displayMac struct {
	t        *testing.T
	exists   bool
	comment  string
	admin    bool
	loggedIn bool // 表示専用ユーザーのセッションで LaunchAgent が読み込まれている
	badSign  bool // codesign の検証が通らない
	calls    []string
}

func (d *displayMac) Run(_ context.Context, argv []string) ([]byte, error) {
	line := strings.Join(argv, " ")
	d.calls = append(d.calls, line)
	fail := func(code int, out string) ([]byte, error) {
		return []byte(out), &service.ExitError{Argv: argv, Code: code, Output: out}
	}
	switch {
	case line == "/usr/bin/dscl . -list /Users":
		if d.exists {
			return []byte("_pochi\npochi-display\n"), nil
		}
		return []byte("_pochi\n"), nil
	case line == "/usr/bin/dscl -plist . -read /Users/pochi-display":
		rec := `<key>dsAttrTypeStandard:UniqueID</key><array><string>502</string></array>`
		if d.comment != "" {
			rec += `<key>dsAttrTypeStandard:Comment</key><array><string>` + d.comment + `</string></array>`
		}
		return []byte(`<?xml version="1.0"?><plist version="1.0"><dict>` + rec + `</dict></plist>`), nil
	case line == "/usr/bin/id -u pochi-display":
		if d.exists {
			return []byte("502\n"), nil
		}
		return fail(1, "id: pochi-display: no such user")
	case strings.HasPrefix(line, "/usr/bin/dscl . -create /Users/pochi-display Comment "):
		d.comment = argv[len(argv)-1]
		return nil, nil
	case line == "/usr/bin/dsmemberutil checkmembership -U pochi-display -G admin":
		if d.admin {
			return []byte("user is a member of the group\n"), nil
		}
		return []byte("user is not a member of the group\n"), nil
	case line == "/bin/launchctl print gui/502/"+service.DisplayUserLabel():
		if d.loggedIn {
			return []byte("state = running\n"), nil
		}
		return fail(113, "Could not find service")
	case line == "/bin/launchctl bootout gui/502/"+service.DisplayUserLabel():
		d.loggedIn = false
		return nil, nil
	case line == "/bin/launchctl kickstart -k gui/502/"+service.DisplayUserLabel():
		return nil, nil
	case line == "/bin/launchctl bootstrap gui/502 "+filepath.Join(filepath.Dir(argv[3]), service.DisplayUserLabel()+".plist"):
		d.loggedIn = true
		return nil, nil
	case strings.HasPrefix(line, "/usr/bin/plutil -extract ") && len(argv) == 7:
		// 偽の Info.plist は「キー=値」の行を並べたもの (writeFakeApp)
		data, err := os.ReadFile(argv[6])
		if err != nil {
			return fail(1, "file does not exist")
		}
		for _, kv := range strings.Split(string(data), "\n") {
			if k, v, ok := strings.Cut(kv, "="); ok && k == argv[2] {
				return []byte(v + "\n"), nil
			}
		}
		return fail(1, "No value at that key path")
	case strings.HasPrefix(line, "/usr/bin/codesign --verify --strict --deep "):
		if d.badSign {
			return fail(1, "a sealed resource is missing or invalid")
		}
		return nil, nil
	}
	d.t.Fatalf("偽のマシンが知らないコマンド: %s", line)
	return nil, nil
}

type displayFixture struct {
	layout  service.Layout
	mac     *displayMac
	deps    displayUserDeps
	machine *machine.Machine // nil なら初期設定されていない
	ranAs   [][]string
	asked   []string // 端末につないで実行したもの
	// fetched は、取得した表示アプリの版。取得しなければ空。release は、偽のリリースが配る表示アプリ (fakeApp)。
	fetched []string
	release fakeApp
	// fetchErr が nil でなければ、取得はその誤りで失敗する。
	fetchErr error
}

// fakeApp は、偽の表示アプリの Info.plist の中身。
type fakeApp struct {
	version string
	kiosk   bool
	id      string
}

// writeFakeApp は、app に偽の表示アプリを置く。Info.plist は偽の plutil が読む「キー=値」の行。
func writeFakeApp(t *testing.T, app string, a fakeApp) {
	t.Helper()
	bin := filepath.Join(app, "Contents", "MacOS", "PochiDisplay")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if a.id == "" {
		a.id = service.DisplayAppBundleID
	}
	info := "CFBundleIdentifier=" + a.id + "\nCFBundleShortVersionString=" + a.version + "\n"
	if a.kiosk {
		info += service.DisplayAppKioskKey + "=true\n"
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeDisplayReleases は、表示アプリを配る偽の GitHub Releases。
type fakeDisplayReleases struct {
	t *testing.T
	f *displayFixture
}

func (r fakeDisplayReleases) Tag(_ context.Context, v string) (dist.Release, error) {
	return dist.Release{Version: v}, nil
}

func (r fakeDisplayReleases) FetchApp(_ context.Context, rel dist.Release, dir string) (string, error) {
	if r.f.fetchErr != nil {
		return "", r.f.fetchErr
	}
	r.f.fetched = append(r.f.fetched, rel.Version)
	app := filepath.Join(dir, dist.AppBundleName)
	writeFakeApp(r.t, app, r.f.release)
	return app, nil
}

// installedVersion は、置き場の表示アプリの版 (無ければ空)。
func (f *displayFixture) installedVersion() string {
	data, err := os.ReadFile(filepath.Join(f.layout.DisplayApp, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	for _, kv := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(kv, "CFBundleShortVersionString="); ok {
			return v
		}
	}
	return ""
}

func newDisplayFixture(t *testing.T) *displayFixture {
	t.Helper()
	l := service.DefaultLayout()
	dir := t.TempDir()
	l.LaunchAgentsDir = filepath.Join(dir, "LaunchAgents")
	l.DisplayApp = filepath.Join(dir, "Application Support", "pochi", "pochi.app")
	l.MachineFile = filepath.Join(dir, "machine.json")
	if err := os.MkdirAll(l.LaunchAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 既定では、この pochi と同じ版の表示アプリが置いてある
	writeFakeApp(t, l.DisplayApp, fakeApp{version: "0.3.0", kiosk: true})
	f := &displayFixture{layout: l, mac: &displayMac{t: t}, machine: &machine.Machine{ID: "mac-mini-1", Org: "mylab"},
		release: fakeApp{version: "0.3.0", kiosk: true}}
	m := &service.Manager{Layout: l, Cmd: f.mac, Interactive: func(_ context.Context, argv []string) error {
		f.asked = append(f.asked, strings.Join(argv, " "))
		if argv[0] == "/usr/sbin/sysadminctl" {
			f.mac.exists = true
		}
		return nil
	}}
	f.deps = displayUserDeps{
		goos:       "darwin",
		euid:       0,
		username:   func() (string, error) { return "root", nil },
		executable: func() (string, error) { return "/usr/local/bin/pochi", nil },
		service:    m,
		loadMachine: func(string) (machine.Machine, error) {
			if f.machine == nil {
				return machine.Machine{}, machine.ErrNotInitialized
			}
			return *f.machine, nil
		},
		saveMachine: func(_ string, m machine.Machine) error {
			f.machine = &m
			return nil
		},
		version:   "0.3.0",
		stage:     m.StageDisplayApp,
		removeAll: os.RemoveAll,
	}
	f.deps.releases = fakeDisplayReleases{t: t, f: f}
	// 隠しユーザーとして同じコマンドを起こす代わりに、ユーザーだけを変えて入り直す
	f.deps.runAs = func(ctx context.Context, user string, argv []string, stdout, stderr io.Writer) error {
		f.ranAs = append(f.ranAs, append([]string{user}, argv...))
		child := f.deps
		child.euid = 250
		child.username = func() (string, error) { return user, nil }
		if code := displayUserMain(ctx, child, argv[2:], stdout, stderr); code != exitOK {
			return fmt.Errorf("exit status %d", code)
		}
		return nil
	}
	return f
}

func (f *displayFixture) run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = displayUserMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func (f *displayFixture) agent() string {
	data, err := os.ReadFile(f.layout.DisplayAgentPath())
	if err != nil {
		return ""
	}
	return string(data)
}

func TestDisplayUserOnCreatesAccountAndAgent(t *testing.T) {
	f := newDisplayFixture(t)
	code, stdout, stderr := f.run("on")
	if code != exitOK {
		t.Fatalf("code = %d\n%s\n%s", code, stdout, stderr)
	}
	if len(f.asked) != 1 || !strings.HasPrefix(f.asked[0], "/usr/sbin/sysadminctl -addUser pochi-display") {
		t.Errorf("アカウントを sysadminctl で作っていない: %v", f.asked)
	}
	if f.mac.comment != service.DisplayUserMarker {
		t.Errorf("印を付けていない: %q", f.mac.comment)
	}
	if f.agent() != string(f.layout.DisplayAgentPlist()) {
		t.Errorf("LaunchAgent を置いていない: %q", f.agent())
	}
	if f.machine == nil || !f.machine.DisplayUser {
		t.Errorf("マシン側の設定に残していない: %+v", f.machine)
	}
	if len(f.ranAs) != 1 || f.ranAs[0][0] != f.layout.User {
		t.Errorf("マシン側の設定を隠しユーザーとして書いていない: %v", f.ranAs)
	}
	if !strings.Contains(stdout, "次に pochi-display でログインすると") {
		t.Errorf("次の手順を示していない:\n%s", stdout)
	}

	// やり直しても、アカウントも LaunchAgent も作り直さない
	f.asked = nil
	if code, stdout, stderr := f.run("on"); code != exitOK || len(f.asked) != 0 || !strings.Contains(stdout, "いまのままでよい") {
		t.Errorf("やり直しで何かを変えた: code=%d asked=%v\n%s\n%s", code, f.asked, stdout, stderr)
	}
}

func TestDisplayUserOnRefusesWithoutChanging(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*displayFixture)
		want  string
	}{
		{"印の無い同名のアカウント", func(f *displayFixture) { f.mac.exists, f.mac.comment = true, "先生のアカウント" }, "pochi が作っていない"},
		{"管理者", func(f *displayFixture) {
			f.mac.exists, f.mac.comment, f.mac.admin = true, service.DisplayUserMarker, true
		}, "管理者のグループ"},
		{"手元のビルドで、古い表示アプリ", func(f *displayFixture) {
			f.deps.version = "0.0.0"
			writeFakeApp(t, f.layout.DisplayApp, fakeApp{version: "0.0.0"})
		}, "対応していない版"},
		{"手元のビルドで、表示アプリが無い", func(f *displayFixture) {
			f.deps.version = "0.0.0"
			os.RemoveAll(f.layout.DisplayAppDir())
		}, "app/build/pochi.app"},
		{"取得できない", func(f *displayFixture) {
			writeFakeApp(t, f.layout.DisplayApp, fakeApp{version: "0.2.9", kiosk: true})
			f.fetchErr = dist.ErrUnavailable
		}, "取得できません"},
		{"取得したものの署名が合わない", func(f *displayFixture) {
			os.RemoveAll(f.layout.DisplayAppDir())
			f.mac.badSign = true
		}, "確かめられません"},
		{"取得したものの版が違う", func(f *displayFixture) {
			os.RemoveAll(f.layout.DisplayAppDir())
			f.release.version = "0.2.9"
		}, "CFBundleShortVersionString"},
		{"初期設定の前", func(f *displayFixture) { f.machine = nil }, "まだ初期設定されていません"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDisplayFixture(t)
			tc.setup(f)
			before := f.mac.comment
			code, stdout, stderr := f.run("on")
			if code != exitError || !strings.Contains(stderr, tc.want) {
				t.Fatalf("止まらない・理由が違う: code=%d\n%s\n%s", code, stdout, stderr)
			}
			if len(f.asked) != 0 || f.agent() != "" || f.mac.comment != before || len(f.ranAs) != 0 {
				t.Errorf("止まったのに何かを変えた: asked=%v agent=%q comment=%q ranAs=%v", f.asked, f.agent(), f.mac.comment, f.ranAs)
			}
			if left, _ := filepath.Glob(filepath.Join(f.layout.DisplayAppDir(), ".staging-*")); len(left) != 0 {
				t.Errorf("取得の一時ディレクトリを残した: %v", left)
			}
		})
	}
}

// sysadminctl が 0 で終わってもアカウントができていなければ、印だけのレコードを作らずに止まる。
func TestDisplayUserOnStopsWhenAccountWasNotCreated(t *testing.T) {
	f := newDisplayFixture(t)
	f.deps.service.Interactive = func(context.Context, []string) error { return nil }
	code, stdout, stderr := f.run("on")
	if code != exitError || !strings.Contains(stderr, "アカウントができたことを確かめる") {
		t.Fatalf("止まらない: code=%d\n%s\n%s", code, stdout, stderr)
	}
	if f.mac.comment != "" || f.agent() != "" || f.machine.DisplayUser {
		t.Errorf("止まったのに印・LaunchAgent・設定を残した: comment=%q agent=%q setting=%v", f.mac.comment, f.agent(), f.machine.DisplayUser)
	}
}

func TestDisplayUserWithoutRootOnlyShowsPlan(t *testing.T) {
	f := newDisplayFixture(t)
	f.deps.euid = 501
	f.deps.username = func() (string, error) { return "so", nil }
	code, stdout, stderr := f.run("on")
	if code != exitError || !strings.Contains(stderr, "sudo を付けて") {
		t.Fatalf("code=%d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "sysadminctl -addUser pochi-display") || len(f.asked) != 0 || f.agent() != "" {
		t.Errorf("計画を見せるだけになっていない: asked=%v\n%s", f.asked, stdout)
	}
	f.deps.euid = 0
	if code, _, _ := f.run("on", "--dry-run"); code != exitOK || len(f.asked) != 0 || f.agent() != "" {
		t.Errorf("--dry-run で何かを変えた: code=%d asked=%v", code, f.asked)
	}
}

func TestDisplayUserOffKeepsAccount(t *testing.T) {
	f := newDisplayFixture(t)
	if code, stdout, stderr := f.run("on"); code != exitOK {
		t.Fatalf("on: %d\n%s\n%s", code, stdout, stderr)
	}
	f.mac.loggedIn = true
	f.ranAs = nil
	code, stdout, stderr := f.run("off")
	if code != exitOK {
		t.Fatalf("code = %d\n%s\n%s", code, stdout, stderr)
	}
	if f.agent() != "" || f.mac.loggedIn {
		t.Errorf("LaunchAgent を外していない: agent=%q loggedIn=%v", f.agent(), f.mac.loggedIn)
	}
	if f.machine.DisplayUser {
		t.Error("マシン側の設定を戻していない")
	}
	if !f.mac.exists || f.mac.comment != service.DisplayUserMarker {
		t.Error("アカウントに触った")
	}
	for _, call := range f.mac.calls {
		if strings.Contains(call, "-deleteUser") || strings.Contains(call, "-delete /Users") {
			t.Errorf("アカウントを消した: %s", call)
		}
	}
	if !strings.Contains(stdout, "sysadminctl -deleteUser pochi-display") {
		t.Errorf("アカウントの消し方を示していない:\n%s", stdout)
	}
	// 設定を先に戻す (途中で止まっても、setup が LaunchAgent を置き直さない)
	if i, j := strings.Index(stdout, "使う設定を消す"), strings.Index(stdout, "launchctl bootout"); i < 0 || j < 0 || i > j {
		t.Errorf("設定を戻す段が先に無い:\n%s", stdout)
	}
}

func TestDisplayUserStatus(t *testing.T) {
	f := newDisplayFixture(t)
	f.deps.euid = 501
	f.deps.username = func() (string, error) { return "so", nil }
	code, stdout, _ := f.run("status")
	if code != exitOK || !strings.Contains(stdout, "アカウント pochi-display:   無い") || !strings.Contains(stdout, "マシン側の設定:          使わない") {
		t.Errorf("code=%d\n%s", code, stdout)
	}
	f.mac.exists, f.mac.comment = true, "先生のアカウント"
	if _, stdout, _ := f.run("status"); !strings.Contains(stdout, "pochi が作っていない") {
		t.Errorf("印の無いアカウントを見分けていない:\n%s", stdout)
	}
}

func TestDisplayUserUsage(t *testing.T) {
	f := newDisplayFixture(t)
	for _, args := range [][]string{{}, {"enable"}, {"on", "extra"}, {"status", "--dry-run"}} {
		if code, _, _ := f.run(args...); code != exitUsage {
			t.Errorf("%v: code = %d", args, code)
		}
	}
	f.deps.goos = "linux"
	if code, _, stderr := f.run("status"); code != exitError || !strings.Contains(stderr, "macOS") {
		t.Errorf("macOS 以外で止まらない: %d %s", code, stderr)
	}
}

// リリースの pochi は、版の違う表示アプリを取り直して置き、ログイン中の表示専用ユーザーのセッションでは起こし直す。
func TestDisplayUserOnReplacesApp(t *testing.T) {
	f := newDisplayFixture(t)
	if code, stdout, stderr := f.run("on"); code != exitOK || len(f.fetched) != 0 {
		t.Fatalf("同じ版なのに取得した: code=%d fetched=%v\n%s\n%s", code, f.fetched, stdout, stderr)
	}
	writeFakeApp(t, f.layout.DisplayApp, fakeApp{version: "0.2.9", kiosk: true})
	f.mac.loggedIn = true
	code, stdout, stderr := f.run("on")
	if code != exitOK {
		t.Fatalf("code = %d\n%s\n%s", code, stdout, stderr)
	}
	if len(f.fetched) != 1 || f.fetched[0] != "0.3.0" || f.installedVersion() != "0.3.0" {
		t.Errorf("この pochi の版を取り直して置いていない: fetched=%v installed=%q", f.fetched, f.installedVersion())
	}
	if !slices.Contains(f.mac.calls, "/bin/launchctl kickstart -k gui/502/"+service.DisplayUserLabel()) {
		t.Errorf("ログイン中のセッションで起こし直していない: %v", f.mac.calls)
	}
	if left, _ := filepath.Glob(filepath.Join(f.layout.DisplayAppDir(), ".*")); len(left) != 0 {
		t.Errorf("一時ディレクトリか退けたものを残した: %v", left)
	}
	if !strings.Contains(stdout, "表示アプリ v0.3.0 を GitHub Releases から取得し") {
		t.Errorf("取得することを計画に見せていない:\n%s", stdout)
	}
}

// 初めての Mac では、アカウントを作る前に表示アプリを取得して確かめる。--dry-run と sudo 無しでは取得しない。
func TestDisplayUserOnFetchesBeforeCreatingAccount(t *testing.T) {
	f := newDisplayFixture(t)
	os.RemoveAll(f.layout.DisplayAppDir())
	if code, _, _ := f.run("on", "--dry-run"); code != exitOK || len(f.fetched) != 0 {
		t.Fatalf("--dry-run で取得した: code=%d fetched=%v", code, f.fetched)
	}
	f.deps.service.Interactive = func(_ context.Context, argv []string) error {
		if len(f.fetched) == 0 {
			t.Error("表示アプリを確かめる前にアカウントを作った")
		}
		f.mac.exists = true
		return nil
	}
	if code, stdout, stderr := f.run("on"); code != exitOK || f.installedVersion() != "0.3.0" {
		t.Fatalf("code=%d installed=%q\n%s\n%s", code, f.installedVersion(), stdout, stderr)
	}
}

func TestDisplayUserOffRemovesApp(t *testing.T) {
	f := newDisplayFixture(t)
	if code, stdout, stderr := f.run("on"); code != exitOK {
		t.Fatalf("on: %d\n%s\n%s", code, stdout, stderr)
	}
	if code, stdout, stderr := f.run("off"); code != exitOK {
		t.Fatalf("off: %d\n%s\n%s", code, stdout, stderr)
	}
	if _, err := os.Stat(f.layout.DisplayAppDir()); !os.IsNotExist(err) {
		t.Errorf("pochi が置いた表示アプリを消していない: %v", err)
	}
}

func TestDisplayUserRefresh(t *testing.T) {
	ready := func(f *displayFixture) {
		f.mac.exists, f.mac.comment = true, service.DisplayUserMarker
		f.machine.DisplayUser = true
		if err := os.WriteFile(f.layout.DisplayAgentPath(), f.layout.DisplayAgentPlist(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name      string
		setup     func(*displayFixture)
		code      int
		want      string
		installed string
		fetched   int
	}{
		{"root でない", func(f *displayFixture) { ready(f); f.deps.euid = 250 }, exitError, "root でだけ", "0.3.0", 0},
		{"使っていない", func(f *displayFixture) {}, exitOK, "使っていない", "0.3.0", 0},
		{"初期設定の前", func(f *displayFixture) { f.machine = nil }, exitOK, "使っていない", "0.3.0", 0},
		{"アカウントが無い (作らない)", func(f *displayFixture) {
			ready(f)
			f.mac.exists = false
			writeFakeApp(t, f.layout.DisplayApp, fakeApp{version: "0.2.9", kiosk: true})
		}, exitOK, "sudo pochi setup", "0.2.9", 0},
		{"同じ版", ready, exitOK, "いまのままでよい", "0.3.0", 0},
		{"版が違う", func(f *displayFixture) {
			ready(f)
			writeFakeApp(t, f.layout.DisplayApp, fakeApp{version: "0.2.9", kiosk: true})
		}, exitOK, "取得して確かめた表示アプリを置く", "0.3.0", 1},
		{"取得できない", func(f *displayFixture) {
			ready(f)
			writeFakeApp(t, f.layout.DisplayApp, fakeApp{version: "0.2.9", kiosk: true})
			f.fetchErr = dist.ErrBroken
		}, exitError, "何も変えていません", "0.2.9", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDisplayFixture(t)
			tc.setup(f)
			code, stdout, stderr := f.run("refresh")
			if code != tc.code || !strings.Contains(stdout+stderr, tc.want) {
				t.Fatalf("code=%d (期待は %d)、%q が無い\n%s\n%s", code, tc.code, tc.want, stdout, stderr)
			}
			if f.installedVersion() != tc.installed || len(f.fetched) != tc.fetched {
				t.Errorf("installed=%q fetched=%v (期待は %q と %d 回)", f.installedVersion(), f.fetched, tc.installed, tc.fetched)
			}
			if len(f.asked) != 0 || len(f.ranAs) != 0 {
				t.Errorf("対話した・設定に触った: asked=%v ranAs=%v", f.asked, f.ranAs)
			}
		})
	}
}

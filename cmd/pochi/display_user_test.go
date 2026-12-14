package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	kiosk    bool // 表示アプリの Info.plist に印がある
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
	case strings.HasPrefix(line, "/usr/bin/plutil -extract PochiKioskUser raw -o - "):
		if d.kiosk {
			return []byte("true\n"), nil
		}
		return fail(1, "No value at that key path")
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
}

func newDisplayFixture(t *testing.T) *displayFixture {
	t.Helper()
	l := service.DefaultLayout()
	dir := t.TempDir()
	l.LaunchAgentsDir = filepath.Join(dir, "LaunchAgents")
	l.DisplayApp = filepath.Join(dir, "pochi.app")
	l.MachineFile = filepath.Join(dir, "machine.json")
	for _, d := range []string{l.LaunchAgentsDir, filepath.Dir(l.DisplayAppBinary())} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(l.DisplayAppBinary(), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	f := &displayFixture{layout: l, mac: &displayMac{t: t, kiosk: true}, machine: &machine.Machine{ID: "mac-mini-1", Org: "mylab"}}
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
	}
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
		{"古い表示アプリ", func(f *displayFixture) { f.mac.kiosk = false }, "対応していない版"},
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

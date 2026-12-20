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

// displayMac は旧アカウントと起動状態の偽物。
type displayMac struct {
	t        *testing.T
	exists   bool
	comment  string
	loggedIn bool // 表示専用ユーザーのセッションで LaunchAgent が読み込まれている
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
	case line == "/bin/launchctl print gui/502/"+service.DisplayUserLabel():
		if d.loggedIn {
			return []byte("state = running\n"), nil
		}
		return fail(113, "Could not find service")
	case line == "/bin/launchctl bootout gui/502/"+service.DisplayUserLabel():
		d.loggedIn = false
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
	if err := os.MkdirAll(l.DisplayApp, 0755); err != nil {
		t.Fatal(err)
	}
	f := &displayFixture{layout: l, mac: &displayMac{t: t}, machine: &machine.Machine{ID: "mac-mini-1", Org: "mylab"}}
	m := &service.Manager{Layout: l, Cmd: f.mac}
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

func TestDisplayUserWithoutRootOnlyShowsPlan(t *testing.T) {
	f := newDisplayFixture(t)
	f.deps.euid = 501
	f.deps.username = func() (string, error) { return "so", nil }
	code, stdout, stderr := f.run("off")
	if code != exitError || !strings.Contains(stderr, "sudo を付けて") {
		t.Fatalf("code=%d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "使う設定を消す") || len(f.ranAs) != 0 || f.agent() != "" {
		t.Errorf("計画を見せるだけになっていない: asked=%v\n%s", f.ranAs, stdout)
	}
	f.deps.euid = 0
	if code, _, _ := f.run("off", "--dry-run"); code != exitOK || len(f.ranAs) != 0 || f.agent() != "" {
		t.Errorf("--dry-run で何かを変えた: code=%d asked=%v", code, f.ranAs)
	}
}

func TestDisplayUserOffKeepsAccount(t *testing.T) {
	f := newDisplayFixture(t)
	f.mac.exists, f.mac.comment = true, service.DisplayUserMarker
	f.machine.DisplayUser = true
	if err := os.WriteFile(f.layout.DisplayAgentPath(), []byte("legacy"), 0644); err != nil {
		t.Fatal(err)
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

func TestRetiredDisplayUser(t *testing.T) {
	f := newDisplayFixture(t)
	f.machine.DisplayUser = true
	for _, tt := range []struct {
		verb string
		want int
	}{{"on", exitUsage}, {"refresh", exitOK}} {
		code, out, errOut := f.run(tt.verb)
		if code != tt.want || !f.machine.DisplayUser || len(f.mac.calls) != 0 || len(f.ranAs) != 0 {
			t.Fatalf("%s: code=%d %s %s calls=%v", tt.verb, code, out, errOut, f.mac.calls)
		}
	}
}

func TestLegacyCleanupRetry(t *testing.T) {
	f := newDisplayFixture(t)
	f.machine.DisplayUser = true
	if err := os.WriteFile(f.layout.DisplayAgentPath(), []byte("legacy"), 0644); err != nil {
		t.Fatal(err)
	}
	manual := filepath.Join(filepath.Dir(f.layout.MachineFile), "Applications", "pochi.app")
	if err := os.MkdirAll(manual, 0755); err != nil {
		t.Fatal(err)
	}
	save := f.deps.saveMachine
	f.deps.saveMachine = func(string, machine.Machine) error { return os.ErrPermission }
	if code, _, _ := f.run("off"); code == exitOK || f.agent() == "" || !f.machine.DisplayUser {
		t.Fatal("保存失敗後に撤去した")
	}
	f.deps.saveMachine = save
	for range 2 {
		if code, _, stderr := f.run("off"); code != exitOK || f.agent() != "" || f.machine.DisplayUser {
			t.Fatalf("off: %d %s", code, stderr)
		}
		if _, err := os.Lstat(f.layout.DisplayAppDir()); !os.IsNotExist(err) {
			t.Fatalf("管理対象が残った: %v", err)
		}
		if _, err := os.Stat(manual); err != nil {
			t.Fatal(err)
		}
	}
}

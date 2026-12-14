package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os/user"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/envsetup"
)

// envMachine は、Command Line Tools と Homebrew と jq があり、gh などが無い Mac。何かを変える操作は記録するだけ。
type envMachine struct {
	files map[string]fs.FileMode
	runAs []string
}

type envInfo struct{ mode fs.FileMode }

func (i envInfo) Name() string       { return "" }
func (i envInfo) Size() int64        { return 0 }
func (i envInfo) Mode() fs.FileMode  { return i.mode }
func (i envInfo) ModTime() time.Time { return time.Time{} }
func (i envInfo) IsDir() bool        { return i.mode.IsDir() }
func (i envInfo) Sys() any           { return nil }

func newEnvMachine() *envMachine {
	return &envMachine{files: map[string]fs.FileMode{
		"/Library/Developer/CommandLineTools": fs.ModeDir | 0o755,
		"/opt/homebrew/bin/brew":              0o755,
		"/usr/bin/jq":                         0o755,
	}}
}

func (m *envMachine) Run(_ context.Context, argv []string) (string, int, error) {
	if strings.HasSuffix(strings.Join(argv, " "), "xcode-select -p") {
		return "/Library/Developer/CommandLineTools\n", 0, nil
	}
	return "", 1, nil
}

func (m *envMachine) RunAs(_ context.Context, a envsetup.Admin, argv, _ []string, _ io.Writer) error {
	m.runAs = append(m.runAs, a.Name+" "+strings.Join(argv, " "))
	if len(argv) == 3 {
		m.files["/opt/homebrew/bin/"+map[string]string{"gh": "gh", "git-lfs": "git-lfs", "gnu-tar": "gtar"}[argv[2]]] = 0o755
	}
	return nil
}

func (m *envMachine) Stat(p string) (fs.FileInfo, error) {
	if mode, ok := m.files[p]; ok {
		return envInfo{mode}, nil
	}
	return nil, fs.ErrNotExist
}

func (m *envMachine) Owner(string) (string, error) { return "alice", nil }
func (m *envMachine) Download(context.Context, string, string) error {
	return errors.New("取らない")
}
func (m *envMachine) TempDir() (string, error)                   { return "", errors.New("作らない") }
func (m *envMachine) RemoveAll(string) error                     { return nil }
func (m *envMachine) CreateExclusive(string, []byte) error       { return errors.New("作らない") }
func (m *envMachine) Now() time.Time                             { return time.Time{} }
func (m *envMachine) Sleep(context.Context, time.Duration) error { return nil }

func envDeps(m *envMachine, sudoUser string) setupEnvDeps {
	return setupEnvDeps{
		machine: m,
		getenv: func(k string) string {
			if k == "SUDO_USER" {
				return sudoUser
			}
			return ""
		},
		lookup: func(name string) (*user.User, error) {
			switch name {
			case "alice":
				return &user.User{Username: "alice", Uid: "501", HomeDir: "/Users/alice"}, nil
			case "toor":
				return &user.User{Username: "toor", Uid: "0", HomeDir: "/var/root"}, nil
			}
			return nil, user.UnknownUserError(name)
		},
	}
}

func TestSudoAdmin(t *testing.T) {
	for sudoUser, want := range map[string]string{"alice": "alice", "": "", "root": "", "toor": "", "ghost": ""} {
		if got := sudoAdmin(envDeps(newEnvMachine(), sudoUser)); got.Name != want {
			t.Errorf("SUDO_USER=%q: 管理者 = %q, want %q", sudoUser, got.Name, want)
		}
	}
}

// 計画だけなら、入っているもの・行うことを見せて、何も入れない。
func TestSetupEnvPlan(t *testing.T) {
	m := newEnvMachine()
	var out bytes.Buffer
	if err := setupEnv(context.Background(), envDeps(m, "alice"), envRequest{plan: true}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"入っているもの (そのまま使う):", "jq: /usr/bin/jq", "行うこと:", "GitHub CLI: brew install gh (alice として)"} {
		check(t, "stdout", out.String(), want)
	}
	if len(m.runAs) != 0 {
		t.Errorf("計画だけなのに入れた: %q", m.runAs)
	}
}

// 揃える: 足りないものを入れ、揃ったら nil。もう一度なら何もしない。
func TestSetupEnvApply(t *testing.T) {
	m := newEnvMachine()
	var out bytes.Buffer
	if err := setupEnv(context.Background(), envDeps(m, "alice"), envRequest{}, &out); err != nil {
		t.Fatal(err)
	}
	if len(m.runAs) != 3 {
		t.Errorf("入れたもの = %q", m.runAs)
	}
	m.runAs, out = nil, bytes.Buffer{}
	if err := setupEnv(context.Background(), envDeps(m, "alice"), envRequest{}, &out); err != nil || len(m.runAs) != 0 {
		t.Errorf("2 回目: %v, %q", err, m.runAs)
	}
	check(t, "stdout", out.String(), "揃っています")
	// SUDO_USER が無いと入れられない
	m2 := newEnvMachine()
	err := setupEnv(context.Background(), envDeps(m2, ""), envRequest{}, &out)
	if _, ok := envsetup.IsIncomplete(err); !ok || len(m2.runAs) != 0 {
		t.Errorf("SUDO_USER が無いのに: %v, %q", err, m2.runAs)
	}
	check(t, "message", envIncompleteMessage(err), "sudo した管理者が要ります")
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/user"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/envsetup"
	"github.com/shinyaoguri/pochi/internal/machine"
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

// stopEnvMachine は、標準環境の段で止まる Mac (envMachine に、止まる理由を足す)。
type stopEnvMachine struct {
	*envMachine
	// noCLT なら Command Line Tools が無い。owners は、所有者を変えるパス (/dev/console・brew)。
	noCLT  bool
	owners map[string]string
}

func (m *stopEnvMachine) Run(ctx context.Context, argv []string) (string, int, error) {
	if m.noCLT && strings.HasSuffix(strings.Join(argv, " "), "xcode-select -p") {
		return "xcode-select: error: unable to get active developer directory", 2, nil
	}
	return m.envMachine.Run(ctx, argv)
}

func (m *stopEnvMachine) Owner(path string) (string, error) {
	if o, ok := m.owners[path]; ok {
		return o, nil
	}
	return m.envMachine.Owner(path)
}

// #179: 標準環境の段で止まったときの案内どおりにやり直すと、初めての Mac でも導入済みの Mac でも、引数不足で止まらず、
// organization・マシン ID・選んだ道具を保ったまま続きから進む。
func TestSetupEnvStopResumesWithOriginalArgs(t *testing.T) {
	stops := []struct {
		name     string
		machine  func() *stopEnvMachine
		sudoUser string
		// next は案内の文 (%s にやり直しのコマンドが入る)。
		next string
	}{
		{"GUI に管理者がいない", func() *stopEnvMachine {
			return &stopEnvMachine{envMachine: newEnvMachine(), noCLT: true, owners: map[string]string{"/dev/console": "bob"}}
		}, "alice", "alice で GUI にログインし、その画面のターミナルで %s をやり直す"},
		{"SUDO_USER が無い", func() *stopEnvMachine {
			return &stopEnvMachine{envMachine: newEnvMachine()}
		}, "", "管理者のアカウントで %s を実行する"},
		{"Homebrew の持ち主が別の人", func() *stopEnvMachine {
			return &stopEnvMachine{envMachine: newEnvMachine(), owners: map[string]string{"/opt/homebrew/bin/brew": "bob"}}
		}, "alice", "Homebrew の持ち主のアカウントで %s をやり直す"},
	}
	installed := machine.Machine{ID: "mac-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "mac-1")}
	runs := []struct {
		name   string
		saved  *machine.Machine
		args   []string
		resume string
		// init は、案内どおりにやり直したときの初期設定の段。tools は、そのとき揃える道具。
		init  string
		tools []string
	}{
		{"初めての Mac", nil, []string{"--org", "mylab", "--id", "lab-1", "--tools", "ffmpeg"},
			"sudo pochi setup --id=lab-1 --org=mylab --tools=ffmpeg",
			"run /usr/local/bin/pochi init --org mylab --id=lab-1", []string{"ffmpeg"}},
		{"導入済みで道具を選び直す", &installed, []string{"--tools", "ffmpeg"},
			"sudo pochi setup --tools=ffmpeg", "run /usr/local/bin/pochi init --org mylab", []string{"ffmpeg"}},
		{"導入済み", &installed, nil, "sudo pochi setup", "run /usr/local/bin/pochi init --org mylab", nil},
	}
	for _, stop := range stops {
		for _, r := range runs {
			t.Run(stop.name+"/"+r.name, func(t *testing.T) {
				prep := func() *setupFixture {
					f := newSetupFixture()
					if r.saved != nil {
						f.saved, f.savedErr = *r.saved, nil
					}
					// 初期設定の段で、マシン側の設定ができる
					f.deps.runBinary = func(_ context.Context, argv []string, _, _ io.Writer) error {
						f.calls = append(f.calls, "run "+strings.Join(argv, " "))
						if f.savedErr != nil {
							f.saved, f.savedErr = machine.Machine{ID: "lab-1", Org: "mylab", ConfigRepo: machine.DefaultConfigRepo("mylab", "lab-1")}, nil
						}
						return nil
					}
					return f
				}
				f := prep()
				m := stop.machine()
				f.deps.environ = func(ctx context.Context, req envRequest, stdout io.Writer) error {
					d := envDeps(m.envMachine, stop.sudoUser)
					d.machine = m
					return setupEnv(ctx, d, req, stdout)
				}
				code, _, stderr := f.setup(r.args...)
				if code != exitError || !slices.Equal(f.calls, []string{"install"}) {
					t.Fatalf("終了コード = %d、段 = %q (stderr: %s)", code, f.calls, stderr)
				}
				check(t, "stderr", stderr, fmt.Sprintf(stop.next, r.resume))

				// 案内どおりにやり直す (今度は揃う)
				argv := strings.Fields(r.resume)
				if !slices.Equal(argv[:3], []string{"sudo", "pochi", "setup"}) {
					t.Fatalf("案内のコマンドが sudo pochi setup でない: %q", r.resume)
				}
				g := prep()
				code, _, stderr = g.setup(argv[3:]...)
				if code != exitOK {
					t.Fatalf("案内どおりのやり直しの終了コード = %d (stderr: %s)", code, stderr)
				}
				if !slices.Contains(g.calls, r.init) {
					t.Errorf("初期設定の段が違う: %q、want %q", g.calls, r.init)
				}
				var tools []string
				for _, id := range g.envReqs[0].tools {
					tools = append(tools, string(id))
				}
				if !slices.Equal(tools, r.tools) {
					t.Errorf("揃える道具 = %q、want %q", tools, r.tools)
				}
				if r.tools != nil && !slices.Equal(g.saved.Tools, r.tools) {
					t.Errorf("選んだ道具を残していない: %q", g.saved.Tools)
				}
			})
		}
	}
}

// やり直しのコマンドの引数は、シェルにそのまま貼れる形にする。
func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"--org=mylab":            "--org=mylab",
		"--tools=ffmpeg,tex":     "--tools=ffmpeg,tex",
		"--tools=":               "--tools=",
		"--key=/Users/a b/k.pem": `'--key=/Users/a b/k.pem'`,
		"--app-name=it's":        `'--app-name=it'\''s'`,
		"":                       "''",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s、want %s", in, got, want)
		}
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/service"
)

func svcRun(deps serviceDeps, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = serviceMain(context.Background(), deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func hasCall(calls []string, part string) bool {
	for _, call := range calls {
		if strings.Contains(call, part) {
			return true
		}
	}
	return false
}

// install agent は、エージェントのための sudoers を visudo で検査してから置く。uninstall agent で消す。
func TestServiceInstallAgentPlacesSudoers(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	sudoers := deps.manager.Layout.SudoersFile
	code, stdout, stderr := svcRun(deps, "install", "agent")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	want, _ := service.SudoersContent(deps.manager.Layout, "/opt/homebrew/bin/pochi")
	got, err := os.ReadFile(sudoers)
	if err != nil || string(got) != string(want) {
		t.Fatalf("sudoers が置かれていない: %v\n%s", err, got)
	}
	if !hasCall(cmd.calls, "/usr/sbin/visudo -cf "+sudoers+".tmp") {
		t.Errorf("visudo で検査していない: %q", cmd.calls)
	}
	// 置く文面を、実行の前にそのまま見せる
	if !strings.Contains(stdout, "| _pochi ALL = (root) NOPASSWD: /opt/homebrew/bin/pochi ^service (install|uninstall) runner/") {
		t.Errorf("計画に sudoers の文面が出ない:\n%s", stdout)
	}

	// 入れ終えたあとは何もしない (更新ジョブも一緒に入っている。docs/decisions/0045)
	cmd.loaded[agentLabel] = ""
	cmd.loaded[service.UpdateLabel()] = ""
	cmd.calls = nil
	code, stdout, _ = svcRun(deps, "install", "agent")
	if code != exitOK || !strings.Contains(stdout, "変更はありません") || len(cmd.mutations()) != 0 {
		t.Errorf("2 回目: code %d, 実行 %q\n%s", code, cmd.mutations(), stdout)
	}
	// sudoers だけが消えていたら、それだけを置き直す
	if err := os.Remove(sudoers); err != nil {
		t.Fatal(err)
	}
	cmd.calls = nil
	if code, _, stderr := svcRun(deps, "install", "agent"); code != exitOK {
		t.Fatalf("置き直し: %d (%s)", code, stderr)
	}
	if _, err := os.Stat(sudoers); err != nil {
		t.Errorf("置き直されていない: %v", err)
	}
	if hasCall(cmd.mutations(), "launchctl") {
		t.Errorf("sudoers を置き直すだけなのに launchctl を呼んだ: %q", cmd.mutations())
	}

	// uninstall agent で消す。ランナーの uninstall では消さない
	if code, _, stderr := svcRun(deps, "uninstall", "agent"); code != exitOK {
		t.Fatalf("uninstall: %d (%s)", code, stderr)
	}
	if _, err := os.Lstat(sudoers); !os.IsNotExist(err) {
		t.Errorf("uninstall agent のあとも sudoers が残っている: %v", err)
	}
}

func TestServiceUninstallRunnerKeepsSudoers(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	if code, _, stderr := svcRun(deps, "install", "agent"); code != exitOK {
		t.Fatal(stderr)
	}
	if code, _, stderr := svcRun(deps, "install", "runner/mac-mini-1-1"); code != exitOK {
		t.Fatal(stderr)
	}
	cmd.loaded["io.github.shinyaoguri.pochi.runner.mac-mini-1-1"] = ""
	if code, _, stderr := svcRun(deps, "uninstall", "runner/mac-mini-1-1"); code != exitOK {
		t.Fatal(stderr)
	}
	if _, err := os.Stat(deps.manager.Layout.SudoersFile); err != nil {
		t.Errorf("ランナーを外しただけで sudoers が消えた: %v", err)
	}
}

// 書き換えられる場所のバイナリには sudoers を置かず、理由を出して、エージェントの登録は続ける。
func TestServiceInstallAgentSkipsSudoersForUntrustedBinary(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	deps.manager.CheckBinary = func(bin string) error { return errors.New(bin + " の所有者が uid 0 でない") }
	code, _, stderr := svcRun(deps, "install", "agent")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if _, err := os.Lstat(deps.manager.Layout.SudoersFile); !os.IsNotExist(err) {
		t.Errorf("sudoers を置いた: %v", err)
	}
	if hasCall(cmd.calls, "visudo") {
		t.Errorf("置かないのに visudo を呼んだ")
	}
	for _, want := range []string{"警告", "所有者が uid 0 でない", "/usr/local/bin/pochi"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr が %q を含まない:\n%s", want, stderr)
		}
	}
	if !hasCall(cmd.mutations(), "launchctl bootstrap system") {
		t.Errorf("エージェントの登録まで止めた: %q", cmd.mutations())
	}
}

// sudoers を置かない警告の直し方は、init と同じに原因で分ける (#191)。sudo の版と置き場の上のディレクトリは、置き直しでは直らない。
func TestServiceInstallAgentSudoersHelpByCause(t *testing.T) {
	const bin = "/usr/local/bin/pochi"
	tests := []struct {
		name    string
		setup   func(deps *serviceDeps, cmd *recordingCommander)
		want    []string
		notWant string
	}{
		{"上のディレクトリを書ける", func(deps *serviceDeps, _ *recordingCommander) {
			deps.manager.CheckBinary = func(b string) error {
				return &service.UntrustedPathError{Bin: b, Path: "/usr/local/bin", Problem: service.PathWritable, Perm: 0o775}
			}
		}, []string{"上のディレクトリ /usr/local/bin", "pochi を置き直しても直りません", "sudo chmod go-w /usr/local/bin"}, "pochi install"},
		{"sudo が古い", func(deps *serviceDeps, cmd *recordingCommander) {
			deps.manager.Cmd = oldSudo{cmd}
		}, []string{"1.9.10 以降の sudo", "/usr/bin/sudo -V", "pochi を置き直しても直りません"}, "pochi install"},
		{"バイナリ自身", func(deps *serviceDeps, _ *recordingCommander) {
			deps.manager.CheckBinary = func(b string) error {
				return &service.UntrustedPathError{Bin: b, Path: b, Problem: service.PathOwner, UID: 501}
			}
		}, []string{"sudo ./pochi install で /usr/local/bin/pochi に置いた pochi"}, "上のディレクトリ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, cmd := newServiceDeps(t, 0)
			tt.setup(&deps, cmd)
			code, _, stderr := svcRun(deps, "install", "--bin", bin, "agent")
			if code != exitOK {
				t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
			}
			for _, w := range append([]string{"警告", "LaunchDaemon を自分では登録・解除できません"}, tt.want...) {
				if !strings.Contains(stderr, w) {
					t.Errorf("stderr が %q を含まない:\n%s", w, stderr)
				}
			}
			if strings.Contains(stderr, tt.notWant) {
				t.Errorf("stderr が %q を含む:\n%s", tt.notWant, stderr)
			}
		})
	}
}

type oldSudo struct{ *recordingCommander }

func (c oldSudo) Run(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 2 && argv[0] == "/usr/bin/sudo" && argv[1] == "-V" {
		return []byte("Sudo version 1.9.5p2\n"), nil
	}
	return c.recordingCommander.Run(ctx, argv)
}

// visudo の検査を通らなければ、sudoers を置かずに止まる (LaunchDaemon の登録へ進まない)。
func TestServiceInstallAgentStopsWhenVisudoFails(t *testing.T) {
	deps, cmd := newServiceDeps(t, 0)
	deps.manager.Cmd = failingVisudo{cmd}
	code, _, stderr := svcRun(deps, "install", "agent")
	if code != exitError || !strings.Contains(stderr, "visudo の検査を通らない") {
		t.Fatalf("code %d, stderr: %s", code, stderr)
	}
	if _, err := os.Lstat(deps.manager.Layout.SudoersFile); !os.IsNotExist(err) {
		t.Errorf("検査を通らない sudoers を置いた")
	}
	if hasCall(cmd.mutations(), "launchctl bootstrap") {
		t.Errorf("sudoers の失敗のあとに先へ進んだ")
	}
}

type failingVisudo struct{ *recordingCommander }

func (c failingVisudo) Run(ctx context.Context, argv []string) ([]byte, error) {
	if strings.HasSuffix(argv[0], "visudo") {
		return nil, &service.ExitError{Argv: argv, Code: 1, Output: "syntax error"}
	}
	return c.recordingCommander.Run(ctx, argv)
}

// 隠しユーザーが sudo で呼んだとき (SUDO_USER が _pochi) は、ランナーの LaunchDaemon の登録と解除だけを受け付ける。
func TestServiceRestrictedForRunnerUser(t *testing.T) {
	refused := [][]string{
		{"install", "agent"},
		{"uninstall", "agent"},
		{"install", "--bin", "/tmp/evil", "agent"},
		{"install", "--dir", "/tmp/evil", "runner/mac-mini-1-1"},
		{"install", "runner/manual"},
		{"install", "runner/Mac-1"},
		{"install", "runner/mac-mini-1-0"},
		{"uninstall", "runner/mac-mini-1-1", "runner/mac-mini-1-2"},
		{"uninstall", "runner/mac-mini-1-1", "agent"},
		{"stop", "runner/mac-mini-1-1"},
		{"start", "runner/mac-mini-1-1"},
		{"stop", "agent"},
	}
	for _, args := range refused {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			deps, cmd := newServiceDeps(t, 0)
			deps.sudoUser = "_pochi"
			cmd.loaded[agentLabel] = ""
			code, _, stderr := svcRun(deps, args...)
			if code == exitOK {
				t.Fatalf("受け付けた")
			}
			if len(cmd.mutations()) != 0 {
				t.Errorf("断ったのに実行した: %q", cmd.mutations())
			}
			if !strings.Contains(stderr, "_pochi から sudo で実行できるのは") {
				t.Errorf("stderr: %s", stderr)
			}
		})
	}

	// 許す形: 登録。隠しユーザーの置き場には触れず (dscl・install -d・chown・chmod を呼ばない)、
	// plist・名前から決まるログファイル・launchctl だけ
	deps, cmd := newServiceDeps(t, 0)
	deps.sudoUser = "_pochi"
	code, _, stderr := svcRun(deps, "install", "runner/mac-mini-1-1")
	if code != exitOK {
		t.Fatalf("install: %d (%s)", code, stderr)
	}
	label := "io.github.shinyaoguri.pochi.runner.mac-mini-1-1"
	logLine := service.Quote([]string{"/usr/bin/install", "-o", "_pochirunner", "-g", "_pochirunner", "-m", "644", "/dev/null", deps.manager.Layout.LogPath(label)})
	for _, call := range cmd.mutations() {
		if !strings.HasPrefix(call, "/bin/launchctl ") && call != logLine {
			t.Errorf("launchctl とログファイルの用意以外を実行した: %s", call)
		}
	}
	data, err := os.ReadFile(deps.manager.Layout.PlistPath(label))
	if err != nil || !strings.Contains(string(data), "<string>/var/pochi/runners/mac-mini-1-1/run.sh</string>") ||
		!strings.Contains(string(data), "<key>UserName</key>\n\t<string>_pochirunner</string>") {
		t.Errorf("plist が既定の置き場のランナーを _pochirunner として動かす形でない: %v\n%s", err, data)
	}
	// 解除
	cmd.loaded[label] = ""
	cmd.calls = nil
	if code, _, stderr := svcRun(deps, "uninstall", "runner/mac-mini-1-1"); code != exitOK {
		t.Fatalf("uninstall: %d (%s)", code, stderr)
	}
	if _, err := os.Lstat(deps.manager.Layout.PlistPath(label)); !os.IsNotExist(err) {
		t.Errorf("plist が残っている")
	}
	// --dry-run は受け付ける
	if code, _, stderr := svcRun(deps, "install", "--dry-run", "runner/mac-mini-1-1"); code != exitOK {
		t.Errorf("--dry-run: %d (%s)", code, stderr)
	}

	// 管理者が sudo で呼んだとき (SUDO_USER が管理者) は、いままでどおり
	admin, _ := newServiceDeps(t, 0)
	admin.sudoUser = "admin"
	if code, _, stderr := svcRun(admin, "install", "--dir", "/opt/runners/a", "runner/a"); code != exitOK {
		t.Errorf("管理者の install を断った: %s", stderr)
	}
}

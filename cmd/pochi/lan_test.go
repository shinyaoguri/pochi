package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/service"
)

const lanRestartLine = "/bin/launchctl kickstart -k system/" + agentLabel

// lanCmdFixture は、pochi init 済みで、エージェントが LaunchDaemon として動いている Mac。
type lanCmdFixture struct {
	layout service.Layout
	cmd    *recordingCommander
	deps   lanDeps
	ranAs  [][]string
	runErr error
}

func newLANCmdFixture(t *testing.T) *lanCmdFixture {
	t.Helper()
	base := newInstallFixture(t)
	base.initialized(t)
	if err := os.MkdirAll(base.layout.SecretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := &lanCmdFixture{layout: base.layout, cmd: base.cmd}
	f.deps = lanDeps{
		goos:       "darwin",
		euid:       0,
		username:   func() (string, error) { return "root", nil },
		executable: func() (string, error) { return "/usr/local/bin/pochi", nil },
		service:    base.deps.service,
		names:      func() []string { return []string{"mac-mini-1.local"} },
		addrs: func() ([]net.Addr, error) {
			cidr := func(s string) net.Addr {
				ip, n, err := net.ParseCIDR(s)
				if err != nil {
					t.Fatal(err)
				}
				return &net.IPNet{IP: ip, Mask: n.Mask}
			}
			return []net.Addr{cidr("127.0.0.1/8"), cidr("::1/128"), cidr("169.254.1.1/16"), cidr("fe80::1/64"), cidr("192.0.2.5/24")}, nil
		},
	}
	// 隠しユーザーとして同じコマンドを起こす代わりに、ユーザーだけを変えて入り直す
	f.deps.runAs = func(ctx context.Context, user string, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
		f.ranAs = append(f.ranAs, append([]string{user}, argv...))
		if f.runErr != nil {
			return f.runErr
		}
		child := f.deps
		child.euid = 250
		child.username = func() (string, error) { return user, nil }
		child.stdin = stdin
		if stdin == nil {
			child.stdin = strings.NewReader("")
		}
		if code := lanMain(ctx, child, argv[2:], stdout, stderr); code != exitOK {
			return fmt.Errorf("exit status %d", code)
		}
		return nil
	}
	return f
}

func (f *lanCmdFixture) run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	f.cmd.calls, f.ranAs = nil, nil
	code = lanMain(context.Background(), f.deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func (f *lanCmdFixture) machineFile(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.layout.MachineFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *lanCmdFixture) token(t *testing.T) string {
	t.Helper()
	token, err := lantoken.Load(lanTokenPath(f.layout))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// 見せる → もう一度 → 作り直す → やめる。
func TestLANOnRenewOff(t *testing.T) {
	f := newLANCmdFixture(t)
	before := f.machineFile(t)
	original, err := machine.Load(f.layout.MachineFile)
	if err != nil {
		t.Fatal(err)
	}

	code, out, errOut := f.run("on")
	if code != exitOK {
		t.Fatalf("on = %d (%s)", code, errOut)
	}
	token := f.token(t)
	checkAll(t, "stdout", out, "http://mac-mini-1.local:27625/login#"+token+"\n", "http://192.0.2.5:27625/login#"+token+"\n", "暗号化されない")
	for _, addr := range []string{"127.0.0.1", "169.254.", "fe80"} {
		if strings.Contains(out, addr) {
			t.Errorf("別の端末から開けないアドレス %s を出している:\n%s", addr, out)
		}
	}
	m, err := machine.Load(f.layout.MachineFile)
	if err != nil {
		t.Fatal(err)
	}
	if want := original; m.LANPort != 27625 {
		t.Errorf("ポート = %d", m.LANPort)
	} else if want.LANPort = 27625; !reflect.DeepEqual(m, want) {
		t.Errorf("ほかの設定が変わった: %+v", m)
	}
	// 置き場に触る段は隠しユーザーとして動かし、起こし直しだけを root が行う
	wantRan := [][]string{{"_pochi", "/usr/local/bin/pochi", "lan", "on"}, {"_pochi", "/usr/local/bin/pochi", "lan", "link"}}
	if fmt.Sprint(f.ranAs) != fmt.Sprint(wantRan) {
		t.Errorf("隠しユーザーとして起こしたコマンド = %v", f.ranAs)
	}
	if got := f.cmd.mutations(); !slices.Equal(got, []string{lanRestartLine}) {
		t.Errorf("root として行った操作 = %v", got)
	}

	// もう一度: トークンは変わらず (見ている端末を締め出さない)、ポートだけ変えられる。省けば前のポートのまま
	for _, args := range [][]string{{"on", "--port", "27700"}, {"on"}} {
		if code, _, errOut := f.run(args...); code != exitOK {
			t.Fatalf("%v = %d (%s)", args, code, errOut)
		}
		if m, _ := machine.Load(f.layout.MachineFile); m.LANPort != 27700 || f.token(t) != token {
			t.Errorf("%v のあと: ポート %d、トークンが変わった = %v", args, m.LANPort, f.token(t) != token)
		}
	}
	code, out, _ = f.run("link")
	if code != exitOK || !strings.Contains(out, "http://mac-mini-1.local:27700/login#"+token) || len(f.cmd.mutations()) != 0 {
		t.Errorf("link = %d、操作 %v\n%s", code, f.cmd.mutations(), out)
	}

	// 作り直し: 動いているエージェントが読み直すので、起こし直さない
	code, out, _ = f.run("renew")
	renewed := f.token(t)
	if code != exitOK || renewed == token || !strings.Contains(out, "#"+renewed) || strings.Contains(out, token) || len(f.cmd.mutations()) != 0 {
		t.Errorf("renew = %d、操作 %v\n%s", code, f.cmd.mutations(), out)
	}

	// やめる: 始める前の状態に戻る
	if code, _, errOut := f.run("off"); code != exitOK {
		t.Fatalf("off = %d (%s)", code, errOut)
	}
	if got := f.machineFile(t); got != before {
		t.Errorf("やめたのに、マシン側の設定が元に戻らない:\n%s", got)
	}
	if _, err := lantoken.Load(lanTokenPath(f.layout)); !errors.Is(err, lantoken.ErrNotFound) {
		t.Errorf("やめたのにトークンが残っている: %v", err)
	}
	if got := f.cmd.mutations(); !slices.Equal(got, []string{lanRestartLine}) {
		t.Errorf("root として行った操作 = %v", got)
	}
	for _, verb := range []string{"link", "renew"} {
		if code, _, errOut := f.run(verb); code != exitError || !strings.Contains(errOut, "見せていません") {
			t.Errorf("やめたあとの %s = %d %q", verb, code, errOut)
		}
	}
	if _, err := lantoken.Load(lanTokenPath(f.layout)); !errors.Is(err, lantoken.ErrNotFound) {
		t.Errorf("見せていないのに renew がトークンを作った: %v", err)
	}
}

// 見せることにしたのにトークンが無くなった・壊れたら、link は直し方を案内し、on が作り直す。
func TestLANOnRepairsToken(t *testing.T) {
	f := newLANCmdFixture(t)
	if code, _, _ := f.run("on"); code != exitOK {
		t.Fatal("on が失敗した")
	}
	old := f.token(t)
	if err := os.Chmod(lanTokenPath(f.layout), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := f.run("link"); code != exitError || !strings.Contains(errOut, "sudo pochi lan on") || strings.Contains(out, old) {
		t.Errorf("link = %d %q", code, errOut)
	}
	if code, _, _ := f.run("on"); code != exitOK || f.token(t) == old {
		t.Error("ほかの人に読めたトークンを使い続けている")
	}
}

func TestLANShowsPlanOnly(t *testing.T) {
	for _, verb := range []string{"on", "renew", "off"} {
		for name, prepare := range map[string]func(*lanCmdFixture) []string{
			"sudo なし":   func(f *lanCmdFixture) []string { f.deps.euid = 501; return nil },
			"--dry-run": func(*lanCmdFixture) []string { return []string{"--dry-run"} },
			"隠しユーザーの --dry-run": func(f *lanCmdFixture) []string {
				f.deps.username = func() (string, error) { return "_pochi", nil }
				return []string{"--dry-run"}
			},
		} {
			t.Run(verb+" "+name, func(t *testing.T) {
				f := newLANCmdFixture(t)
				extra := prepare(f)
				before := f.machineFile(t)
				code, out, _ := f.run(append([]string{verb}, extra...)...)
				if want := map[bool]int{true: exitError, false: exitOK}[extra == nil]; code != want {
					t.Errorf("終了コード = %d、want %d", code, want)
				}
				check(t, "stdout", out, lanTokenPath(f.layout))
				if f.machineFile(t) != before || len(f.ranAs) != 0 || len(f.cmd.mutations()) != 0 {
					t.Error("表示だけのはずが、何かを変えた")
				}
				if _, err := lantoken.Load(lanTokenPath(f.layout)); !errors.Is(err, lantoken.ErrNotFound) {
					t.Errorf("表示だけのはずが、トークンを作った: %v", err)
				}
			})
		}
	}
}

func TestLANStopsWhenUserStageFails(t *testing.T) {
	f := newLANCmdFixture(t)
	f.runErr = errors.New("exit status 1")
	for _, verb := range []string{"on", "off"} {
		if code, _, errOut := f.run(verb); code != exitError || !strings.Contains(errOut, "_pochi として行う段が終わりませんでした") {
			t.Errorf("%s = %d %q", verb, code, errOut)
		}
		if got := f.cmd.mutations(); len(got) != 0 || len(f.ranAs) != 1 {
			t.Errorf("%s: 失敗したのに先へ進んだ: %v %v", verb, got, f.ranAs)
		}
	}
}

func TestLANBeforeInitAndWithoutAgent(t *testing.T) {
	f := newLANCmdFixture(t)
	delete(f.cmd.loaded, agentLabel)
	if code, out, _ := f.run("on"); code != exitOK || !strings.Contains(out, "次に起動したときから効きます") || len(f.cmd.mutations()) != 0 {
		t.Errorf("エージェントが動いていないときの on = %d、操作 %v\n%s", code, f.cmd.mutations(), out)
	}
	if err := os.Remove(f.layout.MachineFile); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := f.run("on"); code != exitError || !strings.Contains(errOut, "sudo pochi init") || len(f.ranAs) != 0 {
		t.Errorf("初期設定の前の on = %d %q", code, errOut)
	}
}

func TestLANUsageErrors(t *testing.T) {
	f := newLANCmdFixture(t)
	for _, args := range [][]string{{}, {"start"}, {"on", "--nope"}, {"on", "now"}, {"link", "--port", "1"}, {"off", "--port", "27625"},
		{"on", "--port", "0"}, {"on", "--port", "80"}, {"on", "--port", "65536"}, {"on", "--port", "27624"}} {
		if code, _, errOut := f.run(args...); code != exitUsage || errOut == "" || len(f.ranAs) != 0 {
			t.Errorf("%v = %d %q", args, code, errOut)
		}
	}
	if code, out, _ := f.run("--help"); code != exitOK || !strings.Contains(out, "sudo pochi lan on") {
		t.Errorf("--help = %d %q", code, out)
	}
	f.deps.goos = "linux"
	if code, _, errOut := f.run("on"); code != exitError || !strings.Contains(errOut, "macOS") {
		t.Errorf("linux = %d %q", code, errOut)
	}
}

// 見せることにしたマシンで pochi init をやり直しても、その設定は変わらない。
func TestInitKeepsLANSetting(t *testing.T) {
	f := newInitFixture(t)
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("pochi init = %d (%s)", code, errOut)
	}
	m := f.machine()
	m.LANPort = 27700
	if err := machine.Save(f.layout.MachineFile, m); err != nil {
		t.Fatal(err)
	}
	f.markLoaded()
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("やり直しの pochi init = %d (%s)", code, errOut)
	}
	if got := f.machine(); !reflect.DeepEqual(got, m) {
		t.Errorf("machine.json = %+v、want %+v", got, m)
	}
}

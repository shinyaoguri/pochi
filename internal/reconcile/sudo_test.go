package reconcile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/service"
)

const testPochi = "/usr/local/bin/pochi"

// fakeCommander は、実行されたコマンドを記録するだけの Commander。sudo も launchctl も実際には打たない。
type fakeCommander struct {
	mu    sync.Mutex
	calls []string
	// respond はコマンド (空白でつないだもの) を受けて結果を返す。nil なら成功。mu を持ったまま呼ぶ。
	respond func(line string) error
	// loaded は launchd に読み込まれているラベル。無いラベルは、読み込まれていない (plist の有無と無効の印で決まる)。
	loaded map[string]bool
	// disabled は launchd の無効の印が付いているラベル (`pochi service stop` で止めたもの)。
	disabled map[string]bool
	// printDisabledErr が nil でなければ、print-disabled はこれで失敗する。
	printDisabledErr error
}

func (c *fakeCommander) Run(ctx context.Context, argv []string) ([]byte, error) {
	line := strings.Join(argv, " ")
	c.mu.Lock()
	defer c.mu.Unlock()
	// 読むだけのコマンドは記録しない
	if strings.HasPrefix(line, "/bin/launchctl print system/") {
		if c.loaded[strings.TrimPrefix(argv[2], "system/")] {
			return []byte("system/x = {\n\tstate = running\n}\n"), nil
		}
		return nil, &service.ExitError{Argv: argv, Code: 113}
	}
	if line == "/bin/launchctl print-disabled system" {
		if c.printDisabledErr != nil {
			return nil, c.printDisabledErr
		}
		out := "disabled services = {\n"
		for label, disabled := range c.disabled {
			if disabled {
				out += "\t\"" + label + "\" => disabled\n"
			}
		}
		return []byte(out + "}\n"), nil
	}
	c.calls = append(c.calls, line)
	if c.respond != nil {
		if err := c.respond(line); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (c *fakeCommander) took() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls := c.calls
	c.calls = nil
	if calls == nil {
		calls = []string{}
	}
	return calls
}

// denied は、sudoers が許していないときの sudo の終わり方。
func denied(line string) error {
	return &service.ExitError{Argv: strings.Fields(line), Code: 1, Output: "sudo: a password is required\n"}
}

func newSudoServices(t *testing.T) (*SudoServices, *fakeCommander) {
	t.Helper()
	cmd := &fakeCommander{}
	layout := service.DefaultLayout()
	layout.RunnersDir = "/runners"
	layout.LaunchDaemonsDir = t.TempDir()
	return &SudoServices{Manager: &service.Manager{Layout: layout, Cmd: cmd}, Pochi: testPochi}, cmd
}

func TestSudoServicesRunsAllowedCommands(t *testing.T) {
	s, cmd := newSudoServices(t)
	ctx := context.Background()
	if err := s.Install(ctx, "mac-1", "/runners/mac-1"); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, cmd.took(),
		"/usr/bin/sudo -n -l /usr/local/bin/pochi service install runner/mac-1",
		"/usr/bin/sudo -n /usr/local/bin/pochi service install runner/mac-1")
	if err := s.Uninstall(ctx, "mac-1"); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, cmd.took(),
		"/usr/bin/sudo -n -l /usr/local/bin/pochi service uninstall runner/mac-1",
		"/usr/bin/sudo -n /usr/local/bin/pochi service uninstall runner/mac-1")
}

// sudoers が許していなければ、コマンドは実行せず ErrNeedsAdmin を返す。
func TestSudoServicesNotAllowed(t *testing.T) {
	s, cmd := newSudoServices(t)
	cmd.respond = denied
	for name, op := range map[string]func() error{
		"install":   func() error { return s.Install(context.Background(), "mac-1", "/runners/mac-1") },
		"uninstall": func() error { return s.Uninstall(context.Background(), "mac-1") },
	} {
		err := op()
		if !errors.Is(err, ErrNeedsAdmin) {
			t.Errorf("%s: err = %v, want ErrNeedsAdmin", name, err)
		}
		wantCalls(t, cmd.took(), "/usr/bin/sudo -n -l /usr/local/bin/pochi service "+name+" runner/mac-1")
	}

	// sudo を起動できない (無い) ときも同じ
	cmd.respond = func(string) error { return os.ErrNotExist }
	if err := s.Uninstall(context.Background(), "mac-1"); !errors.Is(err, ErrNeedsAdmin) {
		t.Errorf("sudo が無い: err = %v, want ErrNeedsAdmin", err)
	}
}

// 許されたコマンドが失敗したのは、権限の問題ではない (やり直せば直るかもしれない失敗として扱う)。
func TestSudoServicesCommandFails(t *testing.T) {
	s, cmd := newSudoServices(t)
	cmd.respond = func(line string) error {
		if strings.Contains(line, " -l ") {
			return nil
		}
		return &service.ExitError{Argv: strings.Fields(line), Code: 1, Output: "bootstrap に失敗"}
	}
	err := s.Install(context.Background(), "mac-1", "/runners/mac-1")
	if err == nil || errors.Is(err, ErrNeedsAdmin) || !strings.Contains(err.Error(), "bootstrap に失敗") {
		t.Errorf("err = %v, want ErrNeedsAdmin でない、出力を含む誤り", err)
	}
}

// 止められたときは、権限の問題にしない。
func TestSudoServicesCancelled(t *testing.T) {
	s, cmd := newSudoServices(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd.respond = func(string) error { return context.Canceled }
	if err := s.Uninstall(ctx, "mac-1"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrNeedsAdmin) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// <マシン ID>-<連番> の形でない名前は、sudo に渡さない。
func TestSudoServicesRejectsOtherNames(t *testing.T) {
	s, cmd := newSudoServices(t)
	id24 := strings.Repeat("a", config.MaxIDLength)
	for _, name := range []string{id24 + "-1", "mac-mini-1-12", "a-999", "0-1"} {
		if err := s.Uninstall(context.Background(), name); err != nil {
			t.Errorf("%q を断った: %v", name, err)
		}
	}
	cmd.took()
	for _, name := range []string{
		"", "mac", "mac-0", "mac-01", "mac-1000", "Mac-1", "mac_mini-1", "-1", "mac--1x", "-mac-1",
		"mac-1 --dir /tmp/x", "mac-1\n", "../mac-1", "mac-1/..", "mac.mini-1", "agent", id24 + "a-1",
	} {
		err := s.Uninstall(context.Background(), name)
		if err == nil || errors.Is(err, ErrNeedsAdmin) {
			t.Errorf("%q: err = %v, want 名前の誤り", name, err)
		}
		if err := s.Install(context.Background(), name, "/runners/"+name); err == nil {
			t.Errorf("%q を Install が通した", name)
		}
	}
	wantCalls(t, cmd.took())
}

// 通す名前の形は、設定のマシン ID の規則 + 連番と同じ。
func TestRunnerNamePatternMatchesConfigRule(t *testing.T) {
	for _, id := range []string{"a", "mac", "mac-mini-1", "0", "a--b", strings.Repeat("a", 24), "Mac", "-a", "a-", "a_b", "", strings.Repeat("a", 25)} {
		cfg := cfgOf()
		cfg.ID = id
		valid := len(cfg.Validate()) == 0
		if got := sudoRunnerNameRE.MatchString(id + "-1"); got != valid {
			t.Errorf("マシン ID %q: 設定の検査は %v、名前の形は %v", id, valid, got)
		}
	}
}

// sudoers の規則の案 (ADR) が、コードと同じ形を許している。
func TestRunnerNamePatternIsInADR(t *testing.T) {
	adr, err := os.ReadFile(filepath.Join("..", "..", "docs", "decisions", "0024-reconcile.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := "^service (install|uninstall) runner/" + RunnerNamePattern + "$"
	if !strings.Contains(string(adr), want) {
		t.Errorf("docs/decisions/0024-reconcile.md に sudoers の引数の規則 %q が無い (RunnerNamePattern と一緒に直す)", want)
	}
}

func TestSudoServicesRejectsBadPaths(t *testing.T) {
	s, cmd := newSudoServices(t)
	// 既定の置き場でないディレクトリ
	if err := s.Install(context.Background(), "mac-1", "/elsewhere/mac-1"); err == nil {
		t.Error("置き場の外のディレクトリを通した")
	}
	for _, pochi := range []string{"", "pochi", "./pochi", "/usr/local/bin/../bin/pochi"} {
		s.Pochi = pochi
		if err := s.Uninstall(context.Background(), "mac-1"); err == nil || errors.Is(err, ErrNeedsAdmin) {
			t.Errorf("Pochi = %q: err = %v", pochi, err)
		}
	}
	wantCalls(t, cmd.took())

	s.Pochi, s.Sudo = testPochi, "/opt/sudo"
	if err := s.Uninstall(context.Background(), "mac-1"); err != nil {
		t.Fatal(err)
	}
	if calls := cmd.took(); !strings.HasPrefix(calls[0], "/opt/sudo -n -l ") {
		t.Errorf("Sudo を差し替えたのに使われていない: %q", calls)
	}
}

// State は読むだけで、sudo を使わない。plist があって読み込まれていないものは、launchd の無効の印で
// 止めてあるもの (stopped) と起動していないもの (not-started) を見分ける (#145)。
func TestSudoServicesState(t *testing.T) {
	s, cmd := newSudoServices(t)
	ctx := context.Background()
	label, _ := service.RunnerLabel("mac-1")
	want := func(want ServiceState) {
		t.Helper()
		if got, err := s.State(ctx, "mac-1"); err != nil || got != want {
			t.Fatalf("State = %v, %v; want %v", got, err, want)
		}
	}
	want(ServiceNotInstalled)
	if err := os.WriteFile(s.Manager.Layout.PlistPath(label), []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	want(ServiceNotStarted)
	cmd.disabled = map[string]bool{label: true}
	want(ServiceStopped)
	cmd.loaded = map[string]bool{label: true}
	want(ServiceLoaded)

	// 無効の印を読めなければ、止めてあるとも起動していないとも決めつけない
	cmd.loaded = nil
	cmd.printDisabledErr = &service.ExitError{Argv: []string{"/bin/launchctl", "print-disabled", "system"}, Code: 1}
	if got, err := s.State(ctx, "mac-1"); err == nil {
		t.Errorf("無効の印を読めないのに State = %v", got)
	}
	if _, err := s.State(ctx, "bad/name"); err == nil {
		t.Error("使えない名前を通した")
	}
	wantCalls(t, cmd.took())
}

// sudoers がまだ置かれていないマシンでの Reconciler: 登録は済ませ、error にして人の操作を待つ。
func TestReconcilerWithSudoServicesNotAllowed(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	s, cmd := newSudoServices(t)
	cmd.respond = denied
	opts := f.r.opts
	opts.Services = s
	r, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(context.Background()); !errors.Is(err, ErrNeedsAdmin) {
		t.Fatalf("err = %v, want ErrNeedsAdmin", err)
	}
	wantCalls(t, f.m.took(), "register mac-1 org:lab/Default[]")
	st := r.Status()
	if st.State != StateError || len(st.Failures) != 1 || !st.Failures[0].NeedsAdmin ||
		st.Failures[0].Step != StepServiceInstall || st.Failures[0].Name != "mac-1" {
		t.Errorf("Status = %+v", st)
	}
	if got := describeAll(st.Pending); !reflect.DeepEqual(got, []string{"start mac-1"}) {
		t.Errorf("Pending = %q", got)
	}

	// sudoers が置かれたら、次の周期で LaunchDaemon を登録して ok になる
	label, _ := service.RunnerLabel("mac-1")
	cmd.respond = func(line string) error {
		if !strings.Contains(line, " -l ") {
			cmd.loaded = map[string]bool{label: true}
			return os.WriteFile(s.Manager.Layout.PlistPath(label), []byte("plist"), 0o644)
		}
		return nil
	}
	if err := r.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := r.Status(); st.State != StateOK {
		t.Errorf("State = %q, want ok", st.State)
	}
}

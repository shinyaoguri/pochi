package reconcile

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeExec は SudoRunnerUser の実行先。argv と標準入力を記録し、respond の結果を返す。
type fakeExec struct {
	argv  [][]string
	stdin [][]byte
	// respond は argv を受けて、標準出力・標準エラー・誤りを返す。nil なら "ok\n" を返して成功する。
	respond func(argv []string) ([]byte, []byte, error)
}

func (f *fakeExec) run(_ context.Context, argv []string, stdin []byte) ([]byte, []byte, error) {
	f.argv = append(f.argv, argv)
	f.stdin = append(f.stdin, stdin)
	if f.respond != nil {
		return f.respond(argv)
	}
	return []byte("ok\n"), nil, nil
}

func newSudoRunnerUser() (*SudoRunnerUser, *fakeExec) {
	f := &fakeExec{}
	return &SudoRunnerUser{RunnerUser: "_pochirunner", Pochi: testPochi, Exec: f.run}, f
}

// 許されているかを -l で確かめてから、標準入力を渡して実行する。確かめる側には標準入力を渡さない。
func TestSudoRunnerUserRuns(t *testing.T) {
	s, f := newSudoRunnerUser()
	out, err := s.Run(context.Background(), []string{"runner-user", "remove", "mac-1-2"}, []byte("TOKEN\n"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "ok\n" {
		t.Errorf("出力 = %q", out)
	}
	want := [][]string{
		{"/usr/bin/sudo", "-n", "-u", "_pochirunner", "-l", testPochi, "runner-user", "remove", "mac-1-2"},
		{"/usr/bin/sudo", "-n", "-u", "_pochirunner", testPochi, "runner-user", "remove", "mac-1-2"},
	}
	if !slices.EqualFunc(f.argv, want, slices.Equal) {
		t.Errorf("argv = %q\nwant   %q", f.argv, want)
	}
	if len(f.stdin[0]) != 0 || string(f.stdin[1]) != "TOKEN\n" {
		t.Errorf("標準入力 = %q", f.stdin)
	}
	for _, argv := range f.argv {
		if slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "TOKEN") }) {
			t.Errorf("トークンが argv に出ている: %q", argv)
		}
	}
}

// sudoers が許していなければ、実行せずに ErrNeedsAdmin を返す。
func TestSudoRunnerUserNotAllowed(t *testing.T) {
	s, f := newSudoRunnerUser()
	f.respond = func([]string) ([]byte, []byte, error) {
		return nil, []byte("sudo: a password is required\n"), &exec.ExitError{}
	}
	_, err := s.Run(context.Background(), []string{"runner-user", "add"}, []byte("{}"))
	if !errors.Is(err, ErrNeedsAdmin) || !strings.Contains(err.Error(), "password is required") {
		t.Errorf("err = %v, want ErrNeedsAdmin", err)
	}
	if len(f.argv) != 1 {
		t.Errorf("許されていないのに実行した: %q", f.argv)
	}

	// sudo が無いときも同じ
	f.argv = nil
	f.respond = func([]string) ([]byte, []byte, error) { return nil, nil, os.ErrNotExist }
	if _, err := s.Run(context.Background(), []string{"runner-user", "add"}, nil); !errors.Is(err, ErrNeedsAdmin) {
		t.Errorf("sudo が無い: err = %v", err)
	}
}

// 許されたコマンドの失敗は権限の問題にしない。子の標準エラーを誤りに含める。止められたときは止められたことを返す。
func TestSudoRunnerUserCommandFails(t *testing.T) {
	s, f := newSudoRunnerUser()
	f.respond = func(argv []string) ([]byte, []byte, error) {
		if slices.Contains(argv, "-l") {
			return nil, nil, nil
		}
		return nil, []byte("config.sh が失敗した\n"), errors.New("exit status 1")
	}
	_, err := s.Run(context.Background(), []string{"runner-user", "add"}, nil)
	if err == nil || errors.Is(err, ErrNeedsAdmin) || !strings.Contains(err.Error(), "config.sh が失敗した") {
		t.Errorf("err = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.respond = func([]string) ([]byte, []byte, error) { return nil, nil, context.Canceled }
	if _, err := s.Run(ctx, []string{"runner-user", "add"}, nil); !errors.Is(err, context.Canceled) || errors.Is(err, ErrNeedsAdmin) {
		t.Errorf("止めたとき: err = %v", err)
	}
}

// sudoers の規則が許す形でない引数・パス・ユーザーは、sudo に渡さない。
func TestSudoRunnerUserRejects(t *testing.T) {
	for name, tt := range map[string]struct {
		user, pochi string
		args        []string
	}{
		"知らない操作":        {"_pochirunner", testPochi, []string{"runner-user", "list"}},
		"add に名前":       {"_pochirunner", testPochi, []string{"runner-user", "add", "mac-1-1"}},
		"remove に名前が無い": {"_pochirunner", testPochi, []string{"runner-user", "remove"}},
		"名前の形が違う":       {"_pochirunner", testPochi, []string{"runner-user", "remove", "../x"}},
		"余計な引数":         {"_pochirunner", testPochi, []string{"runner-user", "forget", "mac-1-1", "--force"}},
		"別のサブコマンド":      {"_pochirunner", testPochi, []string{"service", "install", "runner/mac-1-1"}},
		"相対パス":          {"_pochirunner", "pochi", []string{"runner-user", "add"}},
		"正規化されていないパス":   {"_pochirunner", "/usr/local/bin/../bin/pochi", []string{"runner-user", "add"}},
		"root へ切り替える":   {"root", testPochi, []string{"runner-user", "add"}},
		"ユーザーが空":        {"", testPochi, []string{"runner-user", "add"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeExec{}
			s := &SudoRunnerUser{RunnerUser: tt.user, Pochi: tt.pochi, Exec: f.run}
			if _, err := s.Run(context.Background(), tt.args, nil); err == nil || errors.Is(err, ErrNeedsAdmin) {
				t.Errorf("err = %v", err)
			}
			if len(f.argv) != 0 {
				t.Errorf("sudo に渡した: %q", f.argv)
			}
		})
	}
}

// ExecRunnerUser は標準入力を渡し、標準出力と標準エラーを分けて返す。呼んだプロセスの環境は渡さない。
func TestExecRunnerUser(t *testing.T) {
	t.Setenv("POCHI_TEST_SECRET", "leak")
	out, errOut, err := ExecRunnerUser(context.Background(),
		[]string{"/bin/sh", "-c", `cat; echo "[$POCHI_TEST_SECRET]"; echo err >&2`}, []byte("in\n"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "in\n[]\n" || string(errOut) != "err\n" {
		t.Errorf("stdout = %q, stderr = %q", out, errOut)
	}
	if _, _, err := ExecRunnerUser(context.Background(), []string{"/bin/sh", "-c", "exit 3"}, nil); err == nil {
		t.Error("0 以外で終わったのに誤りにならない")
	}
	if _, _, err := ExecRunnerUser(context.Background(), nil, nil); err == nil {
		t.Error("空の argv を受け付けた")
	}
}

// execRunnerUserWithin は、ready ができたら ctx を取り消して ExecRunnerUser を走らせ、limit のうちに戻らなければ失敗にする。
func execRunnerUserWithin(t *testing.T, script string, limit time.Duration) (stdout []byte, err error) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
		}
		cancel()
	}()
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, _, err := ExecRunnerUser(ctx, []string{"/bin/sh", "-c", script, "sh", ready}, nil)
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-time.After(limit):
		t.Fatalf("取り消してから %s のうちに戻らない", limit)
		return nil, nil
	}
}

// 取り消したら SIGKILL ではなく SIGTERM を送る。sudo は SIGTERM を子 (runner-user) へ中継するので、
// 子が取得を取り消して一時ファイルを片付けられる (#147)。
func TestExecRunnerUserCancelSendsSIGTERM(t *testing.T) {
	out, err := execRunnerUserWithin(t, `trap 'echo term; exit 0' TERM; : > "$1"; while :; do /bin/sleep 0.05; done`, 5*time.Second)
	if err == nil {
		t.Error("取り消したのに誤りにならない")
	}
	if !strings.Contains(string(out), "term") {
		t.Errorf("SIGTERM を受けていない (stdout = %q, err = %v)", out, err)
	}
}

// SIGTERM で終わらない子が出力を握っていても、runnerUserWaitDelay の後に戻る (構成の反映を止めない)。
func TestExecRunnerUserWaitDelay(t *testing.T) {
	old := runnerUserWaitDelay
	runnerUserWaitDelay = 100 * time.Millisecond
	t.Cleanup(func() { runnerUserWaitDelay = old })
	if _, err := execRunnerUserWithin(t, `trap '' TERM; : > "$1"; /bin/sleep 5`, 3*time.Second); err == nil {
		t.Error("打ち切ったのに誤りにならない")
	}
}

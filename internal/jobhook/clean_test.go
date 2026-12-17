package jobhook

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeCleaner は、hook から呼ばれる pochi の代わり。引数と、呼ばれた時点で受け口に何行あったかを log に書き、
// FAKE_OUT を出力して FAKE_EXIT で終わる。
const fakeCleaner = `#!/bin/sh
inbox="$FAKE_INBOX/$RUNNER_NAME.jsonl"
lines=0
[ -f "$inbox" ] && lines=$(wc -l <"$inbox" | tr -d ' ')
printf '%s %s lines=%s\n' "$1" "$2" "$lines" >>"$FAKE_LOG"
[ -z "$FAKE_OUT" ] || printf '%s\n' "$FAKE_OUT"
exit "${FAKE_EXIT:-0}"
`

type cleanFixture struct {
	inbox, log, cleaner string
	scripts             Scripts
}

func newCleanFixture(t *testing.T, cleanerExists bool) cleanFixture {
	t.Helper()
	root := t.TempDir()
	f := cleanFixture{
		inbox:   filepath.Join(root, "inbox"),
		log:     filepath.Join(root, "cleaner.log"),
		cleaner: filepath.Join(root, "bin", "pochi"),
	}
	if err := EnsureInbox(f.inbox, -1); err != nil {
		t.Fatal(err)
	}
	if cleanerExists {
		if err := os.MkdirAll(filepath.Dir(f.cleaner), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.cleaner, []byte(fakeCleaner), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scripts, err := Install(filepath.Join(root, "hooks"), f.inbox, f.cleaner)
	if err != nil {
		t.Fatal(err)
	}
	f.scripts = scripts
	return f
}

// run は hook を走らせ、出力と終了コードを返す。
func (f cleanFixture) run(t *testing.T, shell []string, script string, env map[string]string) (string, int) {
	t.Helper()
	cmd := exec.Command(shell[0], append(shell[1:], script)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"RUNNER_NAME=mac-1-1",
		"GITHUB_REPOSITORY=mylab/paper",
		"FAKE_INBOX=" + f.inbox,
		"FAKE_LOG=" + f.log,
		// ジョブの環境に同じ名前の変数があっても、配置時の値が勝つ
		"POCHI_JOBHOOK_CLEANER=/bin/false",
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	default:
		t.Fatal(err)
		return "", -1
	}
}

func (f cleanFixture) calls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestHookCleansAfterRecording(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			f := newCleanFixture(t, true)
			for _, script := range []string{f.scripts.Started, f.scripts.Completed} {
				out, code := f.run(t, shell, script, nil)
				if code != 0 || out != "" {
					t.Errorf("%s: 片付けがうまくいったのに exit %d・出力 %q", filepath.Base(script), code, out)
				}
			}
			// 受け口へ書いてから片付ける (状態の通知は片付けに左右されない)
			if got, want := f.calls(t), "job-clean started lines=1\njob-clean completed lines=2\n"; got != want {
				t.Errorf("片付けの呼び出し:\n got  %q\n want %q", got, want)
			}
		})
	}
}

func TestHookStartedStopsJobWhenCleaningFails(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			f := newCleanFixture(t, true)
			env := map[string]string{"FAKE_EXIT": "1", "FAKE_OUT": "::error::片付けられない"}
			out, code := f.run(t, shell, f.scripts.Started, env)
			if code == 0 || !strings.Contains(out, "::error::片付けられない") {
				t.Errorf("開始 hook: exit %d・出力 %q (0 以外で終わり、原因を出すはず)", code, out)
			}
			// 終了 hook は、片付けられなくてもジョブを失敗にしない
			out, code = f.run(t, shell, f.scripts.Completed, env)
			if code != 0 || !strings.Contains(out, "片付けられない") {
				t.Errorf("終了 hook: exit %d・出力 %q (0 で終わり、原因を出すはず)", code, out)
			}
			if lines := strings.Count(f.calls(t), "\n"); lines != 2 {
				t.Errorf("片付けを %d 回呼んだ、want 2", lines)
			}
		})
	}
}

func TestHookReportsVersionMismatch(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			f := newCleanFixture(t, true)
			// job-clean を知らない古い pochi は、使い方の誤り (2) で終わる
			out, code := f.run(t, shell, f.scripts.Started, map[string]string{"FAKE_EXIT": "2"})
			if code == 0 || !strings.Contains(out, "::error::hook と pochi") {
				t.Errorf("exit %d・出力 %q", code, out)
			}
		})
	}
}

func TestHookWithoutCleanerBinary(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			f := newCleanFixture(t, false)
			out, code := f.run(t, shell, f.scripts.Started, nil)
			if code == 0 || !strings.Contains(out, "::error::pochi ("+f.cleaner+") が無い") {
				t.Errorf("開始 hook: exit %d・出力 %q", code, out)
			}
			out, code = f.run(t, shell, f.scripts.Completed, nil)
			if code != 0 || !strings.Contains(out, "::warning::pochi") {
				t.Errorf("終了 hook: exit %d・出力 %q", code, out)
			}
			// 受け口への追記は、片付けられなくても届いている
			data, err := os.ReadFile(filepath.Join(f.inbox, "mac-1-1.jsonl"))
			if err != nil || strings.Count(string(data), "\n") != 2 {
				t.Errorf("受け口: %q (%v)", data, err)
			}
		})
	}
}

// ジョブの途中で pochi 本体が入れ替わっても、hook は書き直さずに、終了の hook が新しい版を同じ形で呼ぶ (docs/decisions/0061)。
// hook は pochi のパスだけを持ち、実体を覚えない。置き換えは一時ファイルからの名前の付け替え (install -S と同じ)。
func TestHookCallsCleanerReplacedDuringJob(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			f := newCleanFixture(t, true)
			if out, code := f.run(t, shell, f.scripts.Started, nil); code != 0 || out != "" {
				t.Fatalf("開始 hook: exit %d・出力 %q", code, out)
			}
			next := f.cleaner + ".tmp"
			newer := strings.Replace(fakeCleaner, `printf '%s %s`, `printf 'new %s %s`, 1)
			if err := os.WriteFile(next, []byte(newer), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(next, f.cleaner); err != nil {
				t.Fatal(err)
			}
			if out, code := f.run(t, shell, f.scripts.Completed, nil); code != 0 || out != "" {
				t.Fatalf("終了 hook: exit %d・出力 %q", code, out)
			}
			if got, want := f.calls(t), "job-clean started lines=1\nnew job-clean completed lines=2\n"; got != want {
				t.Errorf("片付けの呼び出し:\n got  %q\n want %q", got, want)
			}
		})
	}
}

// hook が使う呼び出しの形は、この版の job-clean が受け付ける (docs/decisions/0061)。
func TestAcceptedContractsIncludeHookContract(t *testing.T) {
	if !slices.Contains(AcceptedContracts, Contract) {
		t.Fatalf("hook の呼び出しの形 %d を受け付けていない: %v", Contract, AcceptedContracts)
	}
	// 形 1 の呼び出しの行。変えるなら Contract を上げる
	if !strings.Contains(hookBody, `"$POCHI_JOBHOOK_CLEANER" job-clean "$POCHI_JOBHOOK_KIND" </dev/null 2>&1`) {
		t.Error("hook.sh の job-clean の呼び出しの形が、Contract 1 と違う")
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/envprobe"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// fakeLocalOps は、ランナーのユーザーとして行う操作を記録する。
type fakeLocalOps struct {
	added   []runner.Spec
	tokens  []string
	removed []string
	fail    error
}

func (o *fakeLocalOps) AddLocal(_ context.Context, spec runner.Spec, token string, _ []string) (runner.Instance, error) {
	o.added = append(o.added, spec)
	o.tokens = append(o.tokens, token)
	return runner.Instance{Name: spec.MachineID + "-1"}, o.fail
}

func (o *fakeLocalOps) RemoveLocal(ctx context.Context, name string, unregister bool, token func(context.Context) (string, error)) error {
	entry := name + " forget"
	if unregister {
		t, err := token(ctx)
		if err != nil {
			return err
		}
		entry = name + " remove " + t
	}
	o.removed = append(o.removed, entry)
	return o.fail
}

const testRunnerUID = 451

func newRunnerUserDeps(euid int) (runnerUserDeps, *fakeLocalOps) {
	ops := &fakeLocalOps{}
	return runnerUserDeps{
		euid: euid,
		lookupUID: func(name string) (int, error) {
			if name != "_pochirunner" {
				return 0, errors.New("unknown user")
			}
			return testRunnerUID, nil
		},
		layout: service.DefaultLayout(),
		ops:    ops,
	}, ops
}

func runnerUserRun(deps runnerUserDeps, stdin string, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runnerUserMain(context.Background(), deps, args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRunnerUserAdd(t *testing.T) {
	deps, ops := newRunnerUserDeps(testRunnerUID)
	code, out, errOut := runnerUserRun(deps,
		`{"machine_id":"mac-mini","scope":"org:mylab","group":"lab","labels":["gpu"],"token":"REG"}`, "add")
	if code != exitOK {
		t.Fatalf("終了コード = %d (%s)", code, errOut)
	}
	if out != "mac-mini-1\n" {
		t.Errorf("stdout = %q", out)
	}
	if len(ops.added) != 1 || ops.added[0].Scope != "org:mylab" || ops.added[0].Group != "lab" || ops.tokens[0] != "REG" {
		t.Errorf("AddLocal = %+v %q", ops.added, ops.tokens)
	}
}

func TestRunnerUserRemoveAndForget(t *testing.T) {
	deps, ops := newRunnerUserDeps(testRunnerUID)
	if code, _, errOut := runnerUserRun(deps, "DEL\n", "remove", "mac-mini-1"); code != exitOK {
		t.Fatalf("remove: %d (%s)", code, errOut)
	}
	if code, _, errOut := runnerUserRun(deps, "", "forget", "mac-mini-2"); code != exitOK {
		t.Fatalf("forget: %d (%s)", code, errOut)
	}
	want := []string{"mac-mini-1 remove DEL", "mac-mini-2 forget"}
	if strings.Join(ops.removed, ",") != strings.Join(want, ",") {
		t.Errorf("RemoveLocal = %q, want %q", ops.removed, want)
	}
	// remove はトークンが無ければ何もしない
	ops.removed = nil
	if code, _, _ := runnerUserRun(deps, "", "remove", "mac-mini-1"); code != exitError || len(ops.removed) != 0 {
		t.Errorf("トークン無しの remove: %d %q", code, ops.removed)
	}
}

// ランナーのユーザーのほか (root・エージェントのユーザー) では動かない。ランナーのディレクトリの持ち主が変わるため。
func TestRunnerUserRequiresRunnerUser(t *testing.T) {
	for _, euid := range []int{0, 450, 501} {
		deps, ops := newRunnerUserDeps(euid)
		code, _, errOut := runnerUserRun(deps, `{"token":"REG"}`, "add")
		if code != exitError || !strings.Contains(errOut, "_pochirunner として実行する") {
			t.Errorf("euid %d: 終了コード = %d (%s)", euid, code, errOut)
		}
		if len(ops.added) != 0 {
			t.Errorf("euid %d: 実行した", euid)
		}
	}
	// ユーザーが無い
	deps, _ := newRunnerUserDeps(testRunnerUID)
	deps.layout.RunnerUser = "_missing"
	if code, _, errOut := runnerUserRun(deps, "", "forget", "mac-mini-1"); code != exitError || !strings.Contains(errOut, "見つからない") {
		t.Errorf("ユーザーが無い: %d (%s)", code, errOut)
	}
}

func TestRunnerUserRejectsArgs(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"add", "mac-mini-1"},
		{"remove"},
		{"remove", "../secrets"},
		{"forget", "mac-mini-1", "extra"},
		{"list"},
	} {
		deps, ops := newRunnerUserDeps(testRunnerUID)
		if code, _, _ := runnerUserRun(deps, "TOKEN\n", args...); code != exitUsage {
			t.Errorf("%q: 終了コード = %d", args, code)
		}
		if len(ops.added)+len(ops.removed) != 0 {
			t.Errorf("%q: 実行した", args)
		}
	}
	// 標準入力の指定が読めなければ何もしない
	deps, ops := newRunnerUserDeps(testRunnerUID)
	if code, _, _ := runnerUserRun(deps, `{"machine_id":"mac-mini"}`, "add"); code != exitError || len(ops.added) != 0 {
		t.Errorf("トークン無しの add: %d", code)
	}
}

// 失敗は標準エラーに出し、0 以外で終わる。
func TestRunnerUserFailure(t *testing.T) {
	deps, ops := newRunnerUserDeps(testRunnerUID)
	ops.fail = errors.New("config.sh が失敗した")
	code, out, errOut := runnerUserRun(deps, `{"token":"REG","machine_id":"mac-mini","scope":"org:mylab"}`, "add")
	if code != exitError || !strings.Contains(errOut, "config.sh が失敗した") || out != "" {
		t.Errorf("終了コード = %d, stdout = %q, stderr = %q", code, out, errOut)
	}
}

// probe: ランナーのユーザーとして、名前と選んだ道具を渡して確かめ、結果を表示する。通らなければ失敗で終わる。
func TestRunnerUserProbe(t *testing.T) {
	type call struct {
		name  string
		tools []string
	}
	for _, tc := range []struct {
		name     string
		result   envprobe.Result
		err      error
		wantCode int
		wantOut  string
		wantErr  string
	}{
		{name: "通る", result: envprobe.Result{{Name: "git", State: envprobe.OK, Detail: "git 2.50"}},
			wantCode: exitOK, wantOut: "✓ git"},
		{name: "失敗がある", result: envprobe.Result{{Name: "git", State: envprobe.Failed, Detail: "無い"}},
			wantCode: exitError, wantOut: "× git", wantErr: "確認に通らない"},
		{name: "未確認がある", result: envprobe.Result{{Name: "ffmpeg", State: envprobe.Unknown}},
			wantCode: exitError, wantOut: "? ffmpeg", wantErr: "確認に通らない"},
		{name: "確かめられない", err: errors.New("ランナー mac-1-1 のディレクトリが無い"),
			wantCode: exitError, wantErr: "ディレクトリが無い"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, _ := newRunnerUserDeps(testRunnerUID)
			var calls []call
			deps.probe = func(_ context.Context, name string, tools []string) (envprobe.Result, error) {
				calls = append(calls, call{name, tools})
				return tc.result, tc.err
			}
			code, out, errOut := runnerUserRun(deps, "", "probe", "mac-1-1", "ffmpeg", "tex")
			if code != tc.wantCode {
				t.Fatalf("終了コード = %d (%s)", code, errOut)
			}
			if len(calls) != 1 || calls[0].name != "mac-1-1" || strings.Join(calls[0].tools, ",") != "ffmpeg,tex" {
				t.Errorf("確かめたもの = %+v", calls)
			}
			if !strings.Contains(out, tc.wantOut) {
				t.Errorf("stdout = %q (want %q)", out, tc.wantOut)
			}
			if !strings.Contains(errOut, tc.wantErr) {
				t.Errorf("stderr = %q (want %q)", errOut, tc.wantErr)
			}
		})
	}
}

// probe は、ランナーのユーザーのほかでは動かず、pochi が付ける名前のランナーだけを確かめる。
func TestRunnerUserProbeRefuses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		euid     int
		args     []string
		wantCode int
	}{
		{"root で動かす", 0, []string{"probe", "mac-1-1"}, exitError},
		{"名前が無い", testRunnerUID, []string{"probe"}, exitUsage},
		{"名前の形が違う", testRunnerUID, []string{"probe", "../etc"}, exitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, _ := newRunnerUserDeps(tc.euid)
			deps.probe = func(context.Context, string, []string) (envprobe.Result, error) {
				t.Error("確かめてはいけない")
				return nil, nil
			}
			if code, _, errOut := runnerUserRun(deps, "", tc.args...); code != tc.wantCode {
				t.Errorf("終了コード = %d (%s)", code, errOut)
			}
		})
	}
}

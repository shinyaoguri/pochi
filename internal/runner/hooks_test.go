package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Add は、job hooks のスクリプトをランナーのディレクトリの外に置き、ランナーの .env からそれを指す。
func TestAddInstallsJobHooks(t *testing.T) {
	m, _, cmd := newTestManager(t)
	dir := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")
	started := filepath.Join(m.Layout.HooksDir, "job-started.sh")
	completed := filepath.Join(m.Layout.HooksDir, "job-completed.sh")
	wantEnv := "ACTIONS_RUNNER_HOOK_JOB_STARTED=" + started + "\nACTIONS_RUNNER_HOOK_JOB_COMPLETED=" + completed + "\n"
	// config.sh (が呼ぶ env.sh) は既にある .env に足すだけなので、config.sh の前に置いてあること
	cmd.onRun = func(Command) {
		env, err := os.ReadFile(filepath.Join(dir, ".env"))
		if err != nil || string(env) != wantEnv {
			t.Errorf("config.sh の実行の時点の .env = %q, %v\nwant %q", env, err, wantEnv)
		}
	}
	inst := mustAdd(t, m, testSpec())

	for _, script := range []string{started, completed} {
		body, err := os.ReadFile(script)
		if err != nil {
			t.Fatalf("hook のスクリプトが無い: %v", err)
		}
		// 受け口の場所は、スクリプトの先頭に書き込まれる
		if !strings.Contains(string(body), "POCHI_JOBHOOK_INBOX='"+m.Layout.HookInboxDir+"'") {
			t.Errorf("%s が受け口 %s を指していない", script, m.Layout.HookInboxDir)
		}
		// 片付けには、置いた pochi を呼ぶ (docs/decisions/0040)
		if !strings.Contains(string(body), "POCHI_JOBHOOK_CLEANER='"+m.Layout.BinPath+"'") {
			t.Errorf("%s が片付けに %s を呼ばない", script, m.Layout.BinPath)
		}
		// 公式の文書が、ランナーのディレクトリの中に置かないよう求めている
		for _, parent := range []string{inst.Dir, m.Layout.RunnersDir} {
			if rel, err := filepath.Rel(parent, script); err != nil || !strings.HasPrefix(rel, "..") {
				t.Errorf("%s が %s の中にある", script, parent)
			}
		}
	}

	// 2 つ目のインスタンスも同じスクリプトを指す (書き先は RUNNER_NAME で分かれる)
	cmd.onRun = nil
	second := mustAdd(t, m, testSpec())
	env, err := os.ReadFile(filepath.Join(second.Dir, ".env"))
	if err != nil || string(env) != wantEnv {
		t.Errorf("2 つ目の .env = %q, %v", env, err)
	}
}

// hook を置けなければ登録しない (hook の無いランナーを黙って動かさない)。作りかけも残さない。
func TestAddHookFailureCleansUp(t *testing.T) {
	m, _, cmd := newTestManager(t)
	// スクリプトの置き場の名前を、ファイルでふさぐ
	if err := os.WriteFile(m.Layout.HooksDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := m.Add(context.Background(), testSpec())
	mustContain(t, err, "job hooks を置けない")
	if len(cmd.calls) != 0 {
		t.Errorf("hook を置けないのに config.sh を実行した")
	}
	mustNotExist(t, filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1"))
}

// Remove と Forget は、消したランナーの受け口のファイル (本体と 1 世代) を片付け、ほかのランナーのものには触れない。
func TestRemoveCleansInbox(t *testing.T) {
	removers := map[string]func(m *Manager, name string) error{
		"Remove": func(m *Manager, name string) error { return m.Remove(context.Background(), name) },
		"Forget": func(m *Manager, name string) error { return m.Forget(name) },
	}
	for label, remove := range removers {
		t.Run(label, func(t *testing.T) { testRemoveCleansInbox(t, remove) })
	}
}

func testRemoveCleansInbox(t *testing.T, remove func(m *Manager, name string) error) {
	m, _, _ := newTestManager(t)
	inst := mustAdd(t, m, testSpec())
	keep := mustAdd(t, m, testSpec())
	if err := os.MkdirAll(m.Layout.HookInboxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	inbox := func(name string) string { return filepath.Join(m.Layout.HookInboxDir, name) }
	for _, name := range []string{inst.Name + ".jsonl", inst.Name + ".jsonl.1", keep.Name + ".jsonl", keep.Name + ".jsonl.1"} {
		if err := os.WriteFile(inbox(name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := remove(m, inst.Name); err != nil {
		t.Fatalf("消せない: %v", err)
	}
	mustNotExist(t, inbox(inst.Name+".jsonl"))
	mustNotExist(t, inbox(inst.Name+".jsonl.1"))
	for _, name := range []string{keep.Name + ".jsonl", keep.Name + ".jsonl.1"} {
		if _, err := os.Stat(inbox(name)); err != nil {
			t.Errorf("ほかのランナーの受け口に触れた: %v", err)
		}
	}
	// hook のスクリプトは共有なので残す
	if _, err := os.Stat(filepath.Join(m.Layout.HooksDir, "job-started.sh")); err != nil {
		t.Errorf("共有のスクリプトが消えた: %v", err)
	}

	// 受け口のファイルが無くても (1 度もジョブを受けていない・受け口がまだ無い) 失敗しない
	if err := os.RemoveAll(m.Layout.HookInboxDir); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background(), keep.Name); err != nil {
		t.Errorf("受け口が無いときの Remove: %v", err)
	}
}

// 登録の途中で止まった作りかけを片付けるときも、受け口のファイルを残さない。
func TestRemoveLeftoverCleansInbox(t *testing.T) {
	m, _, _ := newTestManager(t)
	dir := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.provision(Instance{Name: "mac-mini-1-1", MachineID: "mac-mini-1", Scope: "org:mylab", Group: "Default", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.Layout.HookInboxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(m.Layout.HookInboxDir, "mac-mini-1-1.jsonl")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background(), "mac-mini-1-1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	mustNotExist(t, file)
}

// 登録の解除に失敗したら、受け口のファイルも残す (ランナーはまだ動かせる状態にある)。
func TestRemoveKeepsInboxWhenUnregisterFails(t *testing.T) {
	m, _, cmd := newTestManager(t)
	inst := mustAdd(t, m, testSpec())
	if err := os.MkdirAll(m.Layout.HookInboxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(m.Layout.HookInboxDir, inst.Name+".jsonl")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd.fail = &ExitError{Program: "config.sh", Code: 1}
	if err := m.Remove(context.Background(), inst.Name); err == nil {
		t.Fatal("解除の失敗がエラーにならない")
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("解除に失敗したのに受け口のファイルが消えた: %v", err)
	}
}

// 受け口のファイルを消せなかったときは、ランナーは消えたうえで、残ったものが分かる誤りを返す。
func TestRemoveReportsInboxFailure(t *testing.T) {
	m, _, _ := newTestManager(t)
	inst := mustAdd(t, m, testSpec())
	// 受け口のファイルの名前を、空でないディレクトリでふさぐ (os.Remove が失敗する)
	blocked := filepath.Join(m.Layout.HookInboxDir, inst.Name+".jsonl")
	if err := os.MkdirAll(filepath.Join(blocked, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := m.Remove(context.Background(), inst.Name)
	mustContain(t, err, inst.Name+" は消したが", "受け口")
	mustNotExist(t, inst.Dir)
}

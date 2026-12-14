package jobhook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstall(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "new", "hooks")
	inbox := filepath.Join(root, "inbox")

	cleaner := "/usr/local/bin/pochi"
	scripts, err := Install(dir, inbox, cleaner)
	if err != nil {
		t.Fatal(err)
	}
	want := Scripts{Started: filepath.Join(dir, "job-started.sh"), Completed: filepath.Join(dir, "job-completed.sh")}
	if scripts != want {
		t.Errorf("Install = %+v、want %+v", scripts, want)
	}
	for path, kind := range map[string]string{scripts.Started: "started", scripts.Completed: "completed"} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o755 {
			t.Errorf("%s の権限 = %o、want 755", path, st.Mode().Perm())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got := string(data)
		if !strings.HasPrefix(got, "#!/bin/sh\n") ||
			!strings.Contains(got, "\nPOCHI_JOBHOOK_KIND='"+kind+"'\n") ||
			!strings.Contains(got, "\nPOCHI_JOBHOOK_INBOX='"+inbox+"'\n") ||
			!strings.Contains(got, "\nPOCHI_JOBHOOK_CLEANER='"+cleaner+"'\n") ||
			!strings.HasSuffix(got, hookBody) {
			t.Errorf("%s の中身が想定と違う:\n%s", path, got[:min(len(got), 300)])
		}
	}

	// 何度配置しても同じ。手で書き換えられていても戻し、一時ファイルを残さない
	if err := os.WriteFile(scripts.Started, []byte("exit 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(dir, inbox, cleaner); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(scripts.Started)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != render(Started, inbox, cleaner) {
		t.Error("配置し直しても中身が戻っていない")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("置き場に %d 個のファイルがある、want 2", len(entries))
	}
}

func TestInstallRejectsBadPaths(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, dir, inbox, cleaner string
	}{
		{"片付けの pochi が相対パス", filepath.Join(root, "hooks"), filepath.Join(root, "events.jsonl"), "pochi"},
		{"片付けの pochi に改行", filepath.Join(root, "hooks"), filepath.Join(root, "events.jsonl"), "/usr/local/bin/po\nchi"},
		{"置き場が相対パス", "hooks", filepath.Join(root, "events.jsonl"), ""},
		{"受け口が相対パス", filepath.Join(root, "hooks"), "events.jsonl", ""},
		{"受け口が空", filepath.Join(root, "hooks"), "", ""},
		{"置き場に改行", filepath.Join(root, "ho\noks"), filepath.Join(root, "events.jsonl"), ""},
		{"受け口に改行", filepath.Join(root, "hooks"), filepath.Join(root, "events\n.jsonl"), ""},
		{"置き場を作れない", filepath.Join(file, "hooks"), filepath.Join(root, "events.jsonl"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Install(tt.dir, tt.inbox, tt.cleaner); err == nil {
				t.Error("エラーにならない")
			}
		})
	}
}

// 受け口のパスに引用符や空白があっても、スクリプトはそのパスへ書く (ほかのコマンドとして解釈されない)。
func TestInstallQuotesInboxPath(t *testing.T) {
	root := t.TempDir()
	inboxDir := filepath.Join(root, `it's "my" $(touch pwned) inbox; \`)
	if err := EnsureInbox(inboxDir, -1); err != nil {
		t.Fatal(err)
	}
	scripts, err := Install(filepath.Join(root, "hooks dir"), inboxDir, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range shells(t) {
		runHook(t, shell, scripts.Started, map[string]string{
			"GITHUB_REPOSITORY": "mylab/paper",
			// ジョブの環境に同じ名前の変数があっても、配置時の値が勝つ
			"POCHI_JOBHOOK_INBOX": filepath.Join(root, "elsewhere.jsonl"),
			"POCHI_JOBHOOK_KIND":  "completed",
		})
	}
	events, err := NewReader(inboxDir).Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != len(shells(t)) {
		t.Fatalf("イベントが %d 件、want %d", len(events), len(shells(t)))
	}
	for _, ev := range events {
		if ev.Kind != Started || ev.Repo != "mylab/paper" {
			t.Errorf("イベントが想定と違う: %+v", ev)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("受け口と置き場のほかにファイルができた: %v", entries)
	}
}

func TestWriteEnv(t *testing.T) {
	scripts := Scripts{Started: "/opt/pochi/hooks/job-started.sh", Completed: "/opt/pochi/hooks/job-completed.sh"}
	hookLines := "ACTIONS_RUNNER_HOOK_JOB_STARTED=/opt/pochi/hooks/job-started.sh\n" +
		"ACTIONS_RUNNER_HOOK_JOB_COMPLETED=/opt/pochi/hooks/job-completed.sh\n"

	tests := []struct {
		name string
		old  *string // nil はファイルが無い
		want string
	}{
		{"ファイルが無い", nil, hookLines},
		{"空のファイル", ptr(""), hookLines},
		{"ほかの行は残す", ptr("LANG=ja_JP.UTF-8\nFOO=a=b\n"), "LANG=ja_JP.UTF-8\nFOO=a=b\n" + hookLines},
		{"末尾に改行が無い", ptr("LANG=C"), "LANG=C\n" + hookLines},
		{
			"古い値は置き換える",
			ptr("ACTIONS_RUNNER_HOOK_JOB_STARTED=/old/a.sh\nLANG=C\n ACTIONS_RUNNER_HOOK_JOB_COMPLETED = /old/b.sh\n\n\n"),
			"LANG=C\n" + hookLines,
		},
		{
			"名前が似ているだけの変数とコメントは残す",
			ptr("ACTIONS_RUNNER_HOOK_JOB_STARTED_X=1\n# ACTIONS_RUNNER_HOOK_JOB_STARTED=/x\r\n"),
			"ACTIONS_RUNNER_HOOK_JOB_STARTED_X=1\n# ACTIONS_RUNNER_HOOK_JOB_STARTED=/x\n" + hookLines,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			envFile := filepath.Join(t.TempDir(), ".env")
			if tt.old != nil {
				if err := os.WriteFile(envFile, []byte(*tt.old), 0o640); err != nil {
					t.Fatal(err)
				}
			}
			changed, err := WriteEnv(envFile, scripts)
			if err != nil {
				t.Fatal(err)
			}
			if !changed {
				t.Error("changed = false、want true")
			}
			got, err := os.ReadFile(envFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf(".env =\n%q\nwant\n%q", got, tt.want)
			}
			st, err := os.Stat(envFile)
			if err != nil {
				t.Fatal(err)
			}
			if want := os.FileMode(0o644); tt.old != nil && st.Mode().Perm() != 0o640 || tt.old == nil && st.Mode().Perm() != want {
				t.Errorf("権限 = %o", st.Mode().Perm())
			}

			// もう一度反映しても変わらない (ランナーの再起動が要らない)
			changed, err = WriteEnv(envFile, scripts)
			if err != nil {
				t.Fatal(err)
			}
			again, err := os.ReadFile(envFile)
			if err != nil {
				t.Fatal(err)
			}
			if changed || string(again) != tt.want {
				t.Errorf("2 回目: changed = %v, .env = %q", changed, again)
			}
		})
	}
}

func TestWriteEnvFailures(t *testing.T) {
	good := Scripts{Started: "/opt/pochi/job-started.sh", Completed: "/opt/pochi/job-completed.sh"}
	dir := t.TempDir()

	for name, s := range map[string]Scripts{
		"相対パス":  {Started: "job-started.sh", Completed: good.Completed},
		"空":     {Started: good.Started},
		"改行を含む": {Started: good.Started, Completed: "/opt/pochi/a\nEVIL=1"},
	} {
		t.Run(name, func(t *testing.T) {
			envFile := filepath.Join(dir, name+".env")
			if _, err := WriteEnv(envFile, s); err == nil {
				t.Error("エラーにならない")
			}
			if _, err := os.Stat(envFile); err == nil {
				t.Error("エラーなのに .env を書いた")
			}
		})
	}

	t.Run(".env を置くディレクトリが無い", func(t *testing.T) {
		if _, err := WriteEnv(filepath.Join(dir, "missing", ".env"), good); err == nil {
			t.Error("エラーにならない")
		}
	})
	t.Run(".env がディレクトリ", func(t *testing.T) {
		envFile := filepath.Join(dir, "dir.env")
		if err := os.Mkdir(envFile, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteEnv(envFile, good); err == nil {
			t.Error("エラーにならない")
		}
	})
}

func ptr(s string) *string { return &s }

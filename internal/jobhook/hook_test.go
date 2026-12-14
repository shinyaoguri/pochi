package jobhook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shells は hook を走らせるシェル。actions/runner は bash -e で呼び、bash が無ければ sh -e で呼ぶ。
// CI の Linux では sh が dash、macOS では bash の POSIX モードなので、両方の sh を通る。
func shells(t *testing.T) [][]string {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh が無い環境では hook を走らせられない")
	}
	list := [][]string{{"sh", "-e"}}
	if _, err := exec.LookPath("bash"); err == nil {
		list = append(list, []string{"bash", "--noprofile", "--norc", "-e", "-o", "pipefail"})
	}
	// 手元の macOS でも、Linux の sh にあたる dash があれば確かめる
	if _, err := exec.LookPath("dash"); err == nil {
		list = append(list, []string{"dash", "-e"})
	}
	return list
}

// runHook は script を shell で走らせる。環境は env だけを渡し (テストを回す側の GITHUB_* を混ぜない)、
// 終了コードが 0 で、何も出力しないことを確かめる。
func runHook(t *testing.T, shell []string, script string, env map[string]string) {
	t.Helper()
	cmd := exec.Command(shell[0], append(shell[1:], script)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hook が exit 0 で終わらなかった: %v\n%s", err, out)
	}
	if len(out) != 0 {
		t.Errorf("hook が出力した (ジョブのログに載ってしまう): %q", out)
	}
}

// setup は受け口を用意し、hook スクリプトを配置する。
func setup(t *testing.T) (inboxDir string, scripts Scripts) {
	t.Helper()
	root := t.TempDir()
	inboxDir = filepath.Join(root, "inbox")
	if err := EnsureInbox(inboxDir, -1); err != nil {
		t.Fatal(err)
	}
	scripts, err := Install(filepath.Join(root, "hooks"), inboxDir, "")
	if err != nil {
		t.Fatal(err)
	}
	return inboxDir, scripts
}

func TestHookToReader(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			inboxDir, scripts := setup(t)
			env := map[string]string{
				"RUNNER_NAME":             "mac-mini-1-1",
				"GITHUB_REPOSITORY":       "mylab/paper",
				"GITHUB_WORKFLOW":         "build",
				"GITHUB_RUN_ID":           "12345678901",
				"GITHUB_RUN_ATTEMPT":      "2",
				"GITHUB_JOB":              "latex",
				"GITHUB_TRIGGERING_ACTOR": "alice",
				"GITHUB_ACTOR":            "bob",
				"GITHUB_EVENT_NAME":       "pull_request",
				"GITHUB_HEAD_REF":         "feat/login",
				"GITHUB_REF_NAME":         "12/merge",
				"GITHUB_SHA":              "9b8e7d6",
			}
			before := time.Now().UTC().Truncate(time.Second)
			runHook(t, shell, scripts.Started, env)
			runHook(t, shell, scripts.Completed, env)
			after := time.Now().UTC()

			r := NewReader(inboxDir)
			events, err := r.Poll()
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 2 {
				t.Fatalf("イベントが %d 件、want 2: %+v", len(events), events)
			}
			for i, wantKind := range []Kind{Started, Completed} {
				got := events[i]
				if got.At.Before(before) || got.At.After(after) {
					t.Errorf("events[%d].At = %v、want %v〜%v", i, got.At, before, after)
				}
				got.At = time.Time{}
				want := Event{
					Kind: wantKind, Runner: "mac-mini-1-1", Repo: "mylab/paper", Workflow: "build",
					RunID: 12345678901, RunAttempt: 2, JobKey: "latex",
					Actor: "alice", EventName: "pull_request", Ref: "feat/login", SHA: "9b8e7d6",
				}
				if got != want {
					t.Errorf("events[%d] =\n %+v\nwant\n %+v", i, got, want)
				}
			}
			if r.Skipped() != 0 {
				t.Errorf("Skipped = %d、want 0", r.Skipped())
			}

			// 受け口のファイルは、持ち主とグループ (エージェントの _pochi が属する) だけが読み書きできる
			st, err := os.Stat(inboxPath(inboxDir, "mac-mini-1-1"))
			if err != nil {
				t.Fatal(err)
			}
			if st.Mode().Perm() != 0o660 {
				t.Errorf("受け口の権限 = %o、want 660", st.Mode().Perm())
			}
		})
	}
}

// 起動者とブランチは、優先する変数が無いときにもう一方から取る (state-protocol.md の「誰のジョブか」)。
func TestHookFallbacks(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			inboxDir, scripts := setup(t)
			runHook(t, shell, scripts.Started, map[string]string{
				"GITHUB_ACTOR":    "dependabot[bot]",
				"GITHUB_HEAD_REF": "", // push では空で渡る
				"GITHUB_REF_NAME": "main",
			})
			// GITHUB_* が 1 つも無くても行は書く
			runHook(t, shell, scripts.Completed, nil)

			events, err := NewReader(inboxDir).Poll()
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 2 {
				t.Fatalf("イベントが %d 件、want 2", len(events))
			}
			if events[0].Actor != "dependabot[bot]" || events[0].Ref != "main" {
				t.Errorf("actor = %q, ref = %q、want dependabot[bot], main", events[0].Actor, events[0].Ref)
			}
			if events[1].Kind != Completed || events[1].Repo != "" || events[1].RunID != 0 {
				t.Errorf("値が無いときはゼロ値になるはず: %+v", events[1])
			}
		})
	}
}

// 値に何が入っていても、hook は壊れていない JSON を 1 行だけ書く。
func TestHookEscapesValues(t *testing.T) {
	tests := []struct {
		name, value, want string
	}{
		{"引用符", `say "hi"`, `say "hi"`},
		{"バックスラッシュ", `a\b\\c\n`, `a\b\\c\n`},
		{"末尾のバックスラッシュ", `end\`, `end\`},
		{"単一引用符とシェルの記号", "it's `id` $(id) $HOME ; & | < > * ?", "it's `id` $(id) $HOME ; & | < > * ?"},
		{"改行とタブは空白になる", "line1\nline2\tend\r", "line1 line2 end"},
		{"JSON の断片", `","kind":"completed","x":"`, `","kind":"completed","x":"`},
		{"日本語と絵文字", "ビルド 🐶", "ビルド 🐶"},
		{"printf の書式", `100%s %d \x41`, `100%s %d \x41`},
		{"ハイフンで始まる", "-n -e", "-n -e"},
		{"UTF-8 として壊れたバイト", "a\xff\xfeb", "a��b"},
	}
	for _, shell := range shells(t) {
		for _, tt := range tests {
			t.Run(shell[0]+"/"+tt.name, func(t *testing.T) {
				inboxDir, scripts := setup(t)
				runHook(t, shell, scripts.Started, map[string]string{
					"GITHUB_WORKFLOW":   tt.value,
					"GITHUB_REPOSITORY": "mylab/paper",
				})

				data, err := os.ReadFile(inboxPath(inboxDir, "_"))
				if err != nil {
					t.Fatal(err)
				}
				if n := bytes.Count(data, []byte("\n")); n != 1 || !bytes.HasSuffix(data, []byte("\n")) {
					t.Fatalf("1 行になっていない: %q", data)
				}
				if !json.Valid(bytes.TrimSpace(data)) {
					t.Fatalf("JSON として壊れている: %q", data)
				}
				r := NewReader(inboxDir)
				events, err := r.Poll()
				if err != nil {
					t.Fatal(err)
				}
				if len(events) != 1 {
					t.Fatalf("イベントが %d 件、want 1: %q", len(events), data)
				}
				// 値の後ろのキーも巻き込まれていない
				if events[0].Workflow != tt.want || events[0].Kind != Started || events[0].Repo != "mylab/paper" {
					t.Errorf("workflow = %q、want %q (%+v)", events[0].Workflow, tt.want, events[0])
				}
			})
		}
	}
}

// 受け口に書けないときも、hook は exit 0 で黙って終わる (hook の失敗はジョブの失敗になる)。
func TestHookExitsZeroWhenInboxUnwritable(t *testing.T) {
	root := t.TempDir()
	hooks := filepath.Join(root, "hooks")

	readOnly := filepath.Join(root, "readonly")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(root, "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	isDir := filepath.Join(root, "isdir")
	if err := os.MkdirAll(inboxPath(isDir, "_"), 0o700); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, inboxDir string
	}{
		{"ディレクトリが無い", filepath.Join(root, "missing")},
		{"ディレクトリに書き込めない", readOnly},
		{"ディレクトリのはずの場所がファイル", notDir},
		{"受け口のファイルのはずの場所がディレクトリ", isDir},
	}
	for _, shell := range shells(t) {
		for i, tt := range tests {
			t.Run(shell[0]+"/"+tt.name, func(t *testing.T) {
				scripts, err := Install(filepath.Join(hooks, shell[0], strings.Repeat("x", i+1)), tt.inboxDir, "")
				if err != nil {
					t.Fatal(err)
				}
				runHook(t, shell, scripts.Started, map[string]string{"GITHUB_REPOSITORY": "mylab/paper"})
				runHook(t, shell, scripts.Completed, map[string]string{"GITHUB_REPOSITORY": "mylab/paper"})

				// 無いディレクトリを hook が作ることもない
				if tt.name == "ディレクトリが無い" {
					if _, err := os.Stat(tt.inboxDir); err == nil {
						t.Error("hook が受け口のディレクトリを作った")
					}
				}
				if st, err := os.Stat(inboxPath(tt.inboxDir, "_")); err == nil && st.Mode().IsRegular() {
					// root で回すと読み取り専用のディレクトリにも書けてしまう
					if os.Geteuid() != 0 {
						t.Error("書けないはずの受け口に書けた")
					}
				}
			})
		}
	}
}

// 複数のランナーが同時に hook を走らせても、1 行も失わず、混ざらない。
// 実際と同じく、1 つのランナーは hook を 1 つずつ順に走らせ、ランナー同士は同時に走る。
func TestHookConcurrentRunners(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) { testConcurrentRunners(t, shell) })
	}
}

func testConcurrentRunners(t *testing.T, shell []string) {
	inboxDir, scripts := setup(t)
	const runners, jobs = 12, 3
	errs := make(chan error, runners)
	for i := range runners {
		go func() {
			env := []string{
				"PATH=" + os.Getenv("PATH"),
				fmt.Sprintf("RUNNER_NAME=mac-mini-1-%d", i),
				// 1 行が数 KiB になる長さ。シェルの printf が複数の write に分ける大きさ
				"GITHUB_WORKFLOW=" + strings.Repeat(`"長い 名前\`, 300),
			}
			for range jobs {
				for _, script := range []string{scripts.Started, scripts.Completed} {
					cmd := exec.Command(shell[0], append(shell[1:], script)...)
					cmd.Env = env
					if err := cmd.Run(); err != nil {
						errs <- err
						return
					}
				}
			}
			errs <- nil
		}()
	}
	for range runners {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}

	// ランナーごとに別のファイルへ書かれている
	entries, err := os.ReadDir(inboxDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != runners {
		t.Errorf("受け口のファイルが %d 個、want %d (ランナーごとに 1 つ)", len(entries), runners)
	}

	r := NewReader(inboxDir)
	events, err := r.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != runners*jobs*2 || r.Skipped() != 0 {
		t.Fatalf("イベントが %d 件 (飛ばした行 %d)、want %d 件", len(events), r.Skipped(), runners*jobs*2)
	}
	// どのランナーのぶんも、開始・終了が書いた順に揃っている
	perRunner := map[string][]Kind{}
	for _, ev := range events {
		perRunner[ev.Runner] = append(perRunner[ev.Runner], ev.Kind)
	}
	for i := range runners {
		name := fmt.Sprintf("mac-mini-1-%d", i)
		got := perRunner[name]
		if len(got) != jobs*2 {
			t.Errorf("%s のイベントが %d 件、want %d", name, len(got), jobs*2)
			continue
		}
		for j, kind := range got {
			if want := []Kind{Started, Completed}[j%2]; kind != want {
				t.Errorf("%s の %d 件目 = %s、want %s", name, j, kind, want)
			}
		}
	}
}

// ファイル名に使えないランナー名でも、受け口のディレクトリの外へは書かず、共用のファイルに書く。
func TestHookOddRunnerNames(t *testing.T) {
	names := []string{"", "a/b", "../escape", "has space", "ぽち", "x;y", "-n", ".hidden", "ok_name.1"}
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			root := t.TempDir()
			inboxDir := filepath.Join(root, "sub", "inbox")
			if err := EnsureInbox(inboxDir, -1); err != nil {
				t.Fatal(err)
			}
			scripts, err := Install(filepath.Join(root, "hooks"), inboxDir, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range names {
				runHook(t, shell, scripts.Started, map[string]string{"RUNNER_NAME": name})
			}

			// 使える名前 (-n・.hidden・ok_name.1) はそのまま、ほかは _ にまとまる
			entries, err := os.ReadDir(inboxDir)
			if err != nil {
				t.Fatal(err)
			}
			var files []string
			for _, entry := range entries {
				files = append(files, entry.Name())
			}
			if got, want := strings.Join(files, " "), "-n.jsonl .hidden.jsonl _.jsonl ok_name.1.jsonl"; got != want {
				t.Errorf("受け口のファイル = %q、want %q", got, want)
			}
			for _, dir := range []string{root, filepath.Join(root, "sub")} {
				if entries, _ := os.ReadDir(dir); len(entries) > 2 {
					t.Errorf("受け口の外 (%s) にファイルができた: %v", dir, entries)
				}
			}

			// 行に載るランナー名は元のまま
			events, err := NewReader(inboxDir).Poll()
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, ev := range events {
				got[ev.Runner] = true
			}
			if len(events) != len(names) || len(got) != len(names) {
				t.Errorf("イベントが %d 件 (ランナー名 %d 通り)、want %d", len(events), len(got), len(names))
			}
		})
	}
}

// 配置前の本体だけ (受け口が未設定) を走らせても、exit 0 で何もしない。
func TestHookBodyWithoutInbox(t *testing.T) {
	body := filepath.Join(t.TempDir(), "hook.sh")
	if err := os.WriteFile(body, []byte(hookBody), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, shell := range shells(t) {
		runHook(t, shell, body, nil)
	}
}

// エージェントが止まって受け口が育ちすぎたら、hook は書くのをやめる。
func TestHookStopsAtSizeLimit(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell[0], func(t *testing.T) {
			inboxDir, scripts := setup(t)
			inbox := inboxPath(inboxDir, "_")

			// 上限 (8 MiB) ちょうどまでは書く
			const limit = 8 << 20
			if err := os.WriteFile(inbox, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(inbox, limit); err != nil {
				t.Fatal(err)
			}
			runHook(t, shell, scripts.Started, nil)
			st, err := os.Stat(inbox)
			if err != nil {
				t.Fatal(err)
			}
			if st.Size() <= limit {
				t.Fatalf("上限ちょうどでは書くはず: size = %d", st.Size())
			}

			// 超えたら書かない
			size := st.Size()
			runHook(t, shell, scripts.Started, nil)
			if st, err = os.Stat(inbox); err != nil {
				t.Fatal(err)
			}
			if st.Size() != size {
				t.Errorf("上限を超えた受け口に書いた: %d → %d", size, st.Size())
			}
		})
	}
}

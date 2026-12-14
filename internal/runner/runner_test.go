package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/config"
)

const (
	regTokenPath    = "/orgs/mylab/actions/runners/registration-token"
	removeTokenPath = "/orgs/mylab/actions/runners/remove-token"
)

func testSpec() Spec {
	return Spec{MachineID: "mac-mini-1", Scope: "org:mylab", Group: "lab-default", Labels: []string{"macos", "gpu"}}
}

func mustAdd(t *testing.T, m *Manager, spec Spec) Instance {
	t.Helper()
	inst, err := m.Add(context.Background(), spec)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	return inst
}

func names(list []Instance) []string {
	out := make([]string, len(list))
	for i, inst := range list {
		out[i] = inst.Name
	}
	return out
}

func mustList(t *testing.T, m *Manager) []Instance {
	t.Helper()
	list, err := m.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return list
}

func TestAddRegistersRunner(t *testing.T) {
	m, _, cmd := newTestManager(t)
	dir := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")
	area := m.Layout.JobArea("mac-mini-1-1")
	// config.sh が呼ばれる時点で、展開と印と作業領域が済んでいること (印は「登録はまだ」になっている)
	cmd.onRun = func(Command) {
		for _, p := range m.Layout.JobAreaDirs("mac-mini-1-1") {
			info, err := os.Lstat(p.Path)
			if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Errorf("config.sh の実行の時点で %s が 0700 のディレクトリでない (%v, %v)", p.Path, info, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "config.sh")); err != nil {
			t.Errorf("config.sh の実行の時点で展開されていない: %v", err)
		}
		inst, err := readMarker(dir)
		if err != nil {
			t.Errorf("config.sh の実行の時点で印が無い: %v", err)
		}
		if inst.Registered {
			t.Errorf("登録の前なのに、印が登録済みになっている")
		}
	}

	inst := mustAdd(t, m, testSpec())
	want := Instance{
		Name:          "mac-mini-1-1",
		MachineID:     "mac-mini-1",
		Scope:         "org:mylab",
		Group:         "lab-default",
		Labels:        []string{"macos", "gpu"},
		RunnerVersion: testVersion,
		Registered:    true,
		Dir:           dir,
	}
	if !reflect.DeepEqual(inst, want) {
		t.Errorf("Add = %+v\nwant  %+v", inst, want)
	}

	if len(cmd.calls) != 1 {
		t.Fatalf("コマンドの実行が %d 回。config.sh の 1 回のはず", len(cmd.calls))
	}
	call := cmd.calls[0]
	wantArgv := []string{
		filepath.Join(dir, "config.sh"), "--unattended",
		"--url", "https://github.com/mylab",
		"--token", testRegToken,
		"--name", "mac-mini-1-1",
		"--runnergroup", "lab-default",
		"--replace",
		"--labels", "macos,gpu",
	}
	if !slices.Equal(call.Argv, wantArgv) {
		t.Errorf("argv = %q\nwant   %q", call.Argv, wantArgv)
	}
	if call.Dir != dir {
		t.Errorf("作業ディレクトリ = %s, want %s", call.Dir, dir)
	}
	// 環境は LaunchDaemon に渡すものにそろえる (config.sh が PATH を写し取るため)
	wantEnv := []string{
		"CFFIXED_USER_HOME=" + area.Home,
		"HOME=" + area.Home,
		"LOGNAME=_pochirunner",
		"PATH=/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		"TMPDIR=" + area.Tmp,
		"USER=_pochirunner",
	}
	if !slices.Equal(call.Env, wantEnv) {
		t.Errorf("env = %q\nwant  %q", call.Env, wantEnv)
	}

	// 印はファイルとして残り、一覧から同じ値が読める
	raw, err := os.ReadFile(filepath.Join(dir, MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	var mk map[string]any
	if err := json.Unmarshal(raw, &mk); err != nil {
		t.Fatalf("印が JSON でない: %v", err)
	}
	if mk["scope"] != "org:mylab" || mk["registered"] != true || mk["version"] != float64(1) {
		t.Errorf("印の中身 = %v", mk)
	}
	if strings.Contains(string(raw), testRegToken) {
		t.Errorf("印に登録トークンが入っている")
	}
	if list := mustList(t, m); !reflect.DeepEqual(list, []Instance{want}) {
		t.Errorf("List = %+v", list)
	}
}

func TestAddDefaultsGroupAndOmitsEmptyLabels(t *testing.T) {
	m, _, cmd := newTestManager(t)
	inst := mustAdd(t, m, Spec{MachineID: "mac-mini-1", Scope: "org:mylab"})
	if inst.Group != config.DefaultRunnerGroup {
		t.Errorf("Group = %q, want %q", inst.Group, config.DefaultRunnerGroup)
	}
	argv := cmd.calls[0].Argv
	if i := slices.Index(argv, "--runnergroup"); i < 0 || argv[i+1] != "Default" {
		t.Errorf("--runnergroup Default が無い: %q", argv)
	}
	if slices.Contains(argv, "--labels") {
		t.Errorf("ラベルが無いのに --labels がある: %q", argv)
	}
	// labels は印に空の列として残る (null にしない)
	raw, _ := os.ReadFile(filepath.Join(inst.Dir, MarkerName))
	if !strings.Contains(string(raw), `"labels": []`) {
		t.Errorf("印の labels が空の列でない:\n%s", raw)
	}
}

// 連番は、空いている最小の番号を使う。
func TestAddPicksLowestFreeIndex(t *testing.T) {
	m, gh, _ := newTestManager(t)
	ctx := context.Background()
	spec := testSpec()
	for _, want := range []string{"mac-mini-1-1", "mac-mini-1-2", "mac-mini-1-3"} {
		if inst := mustAdd(t, m, spec); inst.Name != want {
			t.Errorf("名前 = %s, want %s", inst.Name, want)
		}
	}
	// 2 つ以上のインスタンスは、別々のディレクトリに置かれる
	for _, name := range []string{"mac-mini-1-1", "mac-mini-1-2", "mac-mini-1-3"} {
		if _, err := os.Stat(filepath.Join(m.Layout.RunnersDir, name, "run.sh")); err != nil {
			t.Errorf("%s に run.sh が無い: %v", name, err)
		}
	}
	// 配布物を取るのは 1 回だけ
	if n := gh.hit("/download"); n != 1 {
		t.Errorf("取得が %d 回。3 インスタンスで 1 回のはず", n)
	}

	// 間を消すと、次はその番号を使う
	if err := m.Remove(ctx, "mac-mini-1-2"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if inst := mustAdd(t, m, spec); inst.Name != "mac-mini-1-2" {
		t.Errorf("空いた番号を使わない: %s", inst.Name)
	}
	// 埋まっていれば末尾の次
	if inst := mustAdd(t, m, spec); inst.Name != "mac-mini-1-4" {
		t.Errorf("末尾の次を使わない: %s", inst.Name)
	}
	// 別のマシン ID は、別に数える
	other := spec
	other.MachineID = "mac-mini-2"
	if inst := mustAdd(t, m, other); inst.Name != "mac-mini-2-1" {
		t.Errorf("別のマシン ID の名前 = %s", inst.Name)
	}
}

// 手で置かれた (印の無い) ディレクトリには重ねず、次の番号を使う。
func TestAddSkipsUnmanagedDirectory(t *testing.T) {
	m, _, _ := newTestManager(t)
	manual := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")
	if err := os.Mkdir(manual, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(manual, "keep")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if inst := mustAdd(t, m, testSpec()); inst.Name != "mac-mini-1-2" {
		t.Errorf("名前 = %s, want mac-mini-1-2", inst.Name)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "mine" {
		t.Errorf("手で置かれたディレクトリに触れた: %q, %v", got, err)
	}
	// 一覧にも出ない
	if got := names(mustList(t, m)); !slices.Equal(got, []string{"mac-mini-1-2"}) {
		t.Errorf("List = %v", got)
	}
}

func TestAddConfigFailureCleansUp(t *testing.T) {
	m, _, cmd := newTestManager(t)
	cmd.fail = &ExitError{Program: "config.sh", Code: 1}
	cmd.output = "Could not find any self-hosted runner group named \"nope\".\n(token was " + testRegToken + ")\n"
	_, err := m.Add(context.Background(), testSpec())
	mustContain(t, err, "mac-mini-1-1 を登録できない", "終了コード 1", "runner group named")
	// config.sh の出力にトークンが混ざっていても、エラーには出さない
	if strings.Contains(err.Error(), testRegToken) {
		t.Errorf("エラーに登録トークンが出ている: %v", err)
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Errorf("エラーから ExitError を取り出せない: %v", err)
	}
	// 作りかけを残さないので、やり直すと同じ名前になる
	mustNotExist(t, filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1"))
	mustNotExist(t, m.Layout.JobArea("mac-mini-1-1").Root)
	cmd.fail, cmd.output = nil, ""
	if inst := mustAdd(t, m, testSpec()); inst.Name != "mac-mini-1-1" {
		t.Errorf("やり直した名前 = %s", inst.Name)
	}
}

// 登録トークンを取れなければ、配布物を取りに行く前に止まる。
func TestAddTokenForbidden(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		m, gh, cmd := newTestManager(t)
		gh.set(func(g *fakeGitHub) { g.tokenStatus = status })
		_, err := m.Add(context.Background(), testSpec())
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("状態 %d: エラーが ErrForbidden でない: %v", status, err)
		}
		mustContain(t, err, "Self-hosted runners: write", "Resource not accessible by integration")
		if gh.hit("/release") != 0 || gh.hit("/download") != 0 {
			t.Errorf("状態 %d: 権限が無いのに配布物を取りに行った", status)
		}
		if len(cmd.calls) != 0 {
			t.Errorf("状態 %d: 権限が無いのに config.sh を実行した", status)
		}
		if list := mustList(t, m); len(list) != 0 {
			t.Errorf("状態 %d: ディレクトリが残った: %v", status, names(list))
		}
	}
}

func TestRunnerTokenErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"サーバーの不調", http.StatusInternalServerError, "", "500"},
		{"JSON でない", 0, `{"token":"` + testRegToken, "応答を解釈できない"},
		{"token が無い", 0, `{"expires_at":"2026-12-04T10:00:00Z"}`, "token が無い"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, gh, _ := newTestManager(t)
			gh.set(func(g *fakeGitHub) { g.tokenStatus, g.tokenBody = tt.status, tt.body })
			_, err := m.runnerToken(context.Background(), "mylab", registrationToken)
			mustContain(t, err, tt.want)
			if strings.Contains(err.Error(), testRegToken) {
				t.Errorf("エラーに応答の本文 (トークン) が出ている: %v", err)
			}
		})
	}
}

func TestAddChecksumMismatchLeavesNothing(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	gh.set(func(g *fakeGitHub) { g.digest = "sha256:" + strings.Repeat("0", 64) })
	_, err := m.Add(context.Background(), testSpec())
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("エラーが ErrChecksum でない: %v", err)
	}
	if len(cmd.calls) != 0 {
		t.Errorf("チェックサムが合わないのに config.sh を実行した")
	}
	mustNotExist(t, filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1"))
}

// 壊れた tar は展開の途中で止まり、作りかけのディレクトリを残さない。
func TestAddBrokenArchiveCleansUp(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	gh.set(func(g *fakeGitHub) { g.tarball = g.tarball[:len(g.tarball)/2] })
	_, err := m.Add(context.Background(), testSpec())
	mustContain(t, err, "tar として読めない")
	if len(cmd.calls) != 0 {
		t.Errorf("展開できないのに config.sh を実行した")
	}
	mustNotExist(t, filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1"))
}

func TestAddRejectsInvalidSpec(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(s *Spec)
		want   string
	}{
		{"マシン ID が無い", func(s *Spec) { s.MachineID = "" }, "id"},
		{"マシン ID に使えない文字", func(s *Spec) { s.MachineID = "Mac/../x" }, "id"},
		{"repo 単位", func(s *Spec) { s.Scope = "repo:mylab/app" }, "scope"},
		{"scope が無い", func(s *Spec) { s.Scope = "" }, "scope"},
		{"ラベルに空白", func(s *Spec) { s.Labels = []string{"a b"} }, "labels[0]"},
		{"ラベルにカンマ", func(s *Spec) { s.Labels = []string{"a,b"} }, "labels[0]"},
		{"group に改行", func(s *Spec) { s.Group = "a\nb" }, "group"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, gh, _ := newTestManager(t)
			spec := testSpec()
			tt.mutate(&spec)
			_, err := m.Add(context.Background(), spec)
			if !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("エラーが ErrInvalidSpec でない: %v", err)
			}
			mustContain(t, err, tt.want)
			if gh.hit(regTokenPath) != 0 {
				t.Errorf("指定が使えないのに GitHub へ問い合わせた")
			}
		})
	}
}

func TestAddRequiresRunnersDir(t *testing.T) {
	m, gh, _ := newTestManager(t)
	m.Layout.RunnersDir = filepath.Join(m.Layout.RunnersDir, "missing")
	_, err := m.Add(context.Background(), testSpec())
	mustContain(t, err, "置き場", "pochi init")
	if gh.hit(regTokenPath) != 0 {
		t.Errorf("置き場が無いのに GitHub へ問い合わせた")
	}
}

func TestRemoveUnregistersAndDeletes(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	inst := mustAdd(t, m, testSpec())
	keep := mustAdd(t, m, testSpec())
	cmd.calls = nil

	if err := m.Remove(context.Background(), inst.Name); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(cmd.calls) != 1 {
		t.Fatalf("コマンドの実行が %d 回。config.sh remove の 1 回のはず", len(cmd.calls))
	}
	wantArgv := []string{filepath.Join(inst.Dir, "config.sh"), "remove", "--token", testRemoveToken}
	if !slices.Equal(cmd.calls[0].Argv, wantArgv) {
		t.Errorf("argv = %q\nwant   %q", cmd.calls[0].Argv, wantArgv)
	}
	if cmd.calls[0].Dir != inst.Dir {
		t.Errorf("作業ディレクトリ = %s", cmd.calls[0].Dir)
	}
	if n := gh.hit(removeTokenPath); n != 1 {
		t.Errorf("remove-token の取得が %d 回", n)
	}
	mustNotExist(t, inst.Dir)
	mustNotExist(t, m.Layout.JobArea(inst.Name).Root)
	// ほかのインスタンスには触れない
	if got := names(mustList(t, m)); !slices.Equal(got, []string{keep.Name}) {
		t.Errorf("List = %v", got)
	}
	if _, err := os.Stat(m.Layout.JobArea(keep.Name).Home); err != nil {
		t.Errorf("残すランナーの作業領域が消えた: %v", err)
	}
}

// 作業領域はランナーごとに分かれ、同じ名前を使い直しても、前のランナーのジョブが残したものを引き継がない (docs/decisions/0040)。
func TestAddJobAreaPerRunner(t *testing.T) {
	m, _, _ := newTestManager(t)
	first := mustAdd(t, m, testSpec())
	second := mustAdd(t, m, testSpec())
	a, b := m.Layout.JobArea(first.Name), m.Layout.JobArea(second.Name)
	if a.Home == b.Home || a.Tmp == b.Tmp {
		t.Fatalf("2 つのランナーの作業領域が重なる: %+v %+v", a, b)
	}

	// 前のランナーのジョブが書いたものと、消し残しの領域
	if err := os.WriteFile(filepath.Join(a.Home, ".gitconfig"), []byte("[user]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Forget(first.Name); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, a.Root)
	if err := os.MkdirAll(filepath.Join(a.Home, "Library"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Home, "leftover"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	again := mustAdd(t, m, testSpec())
	if again.Name != first.Name {
		t.Fatalf("空いた名前を使い直していない: %s", again.Name)
	}
	mustNotExist(t, filepath.Join(a.Home, "leftover"))
	for _, p := range m.Layout.JobAreaDirs(again.Name) {
		if info, err := os.Stat(p.Path); err != nil || !info.IsDir() {
			t.Errorf("%s が作り直されていない: %v", p.Path, err)
		}
	}
	// ほかのランナーの作業領域には触れない
	if _, err := os.Stat(b.Tmp); err != nil {
		t.Errorf("ほかのランナーの作業領域が消えた: %v", err)
	}
}

// 作業領域の置き場が無い (init をやり直していない) ときは、登録の前に止まり、作りかけを残さない。
func TestAddRequiresJobsDir(t *testing.T) {
	m, _, cmd := newTestManager(t)
	if err := os.Remove(m.Layout.JobsDir); err != nil {
		t.Fatal(err)
	}
	_, err := m.Add(context.Background(), testSpec())
	mustContain(t, err, "作業領域の置き場", "pochi setup")
	if len(cmd.calls) != 0 {
		t.Errorf("置き場が無いのに config.sh を実行した")
	}
	mustNotExist(t, filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1"))
}

// Forget は GitHub に触れずに、ディレクトリだけを消す (登録が GitHub の側で既に消えたランナー)。
func TestForgetDeletesWithoutUnregistering(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	inst := mustAdd(t, m, testSpec())
	keep := mustAdd(t, m, testSpec())
	cmd.calls = nil
	before := gh.hit(removeTokenPath)

	if err := m.Forget(inst.Name); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if len(cmd.calls) != 0 || gh.hit(removeTokenPath) != before {
		t.Errorf("登録を解除しようとした (コマンド %d 回)", len(cmd.calls))
	}
	mustNotExist(t, inst.Dir)
	if got := names(mustList(t, m)); !slices.Equal(got, []string{keep.Name}) {
		t.Errorf("List = %v", got)
	}

	// 印の無いディレクトリには触れない
	dir := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-9")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.Forget("mac-mini-1-9"); !errors.Is(err, ErrNotManaged) {
		t.Errorf("印の無いディレクトリ: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("印の無いディレクトリが消えた: %v", err)
	}
}

// 登録の解除に失敗したら、ディレクトリを残す (やり直せるように)。
func TestRemoveKeepsDirectoryWhenUnregisterFails(t *testing.T) {
	t.Run("config.sh が失敗", func(t *testing.T) {
		m, _, cmd := newTestManager(t)
		inst := mustAdd(t, m, testSpec())
		cmd.fail = &ExitError{Program: "config.sh", Code: 1}
		cmd.output = "Failed: Removing runner from the server"
		err := m.Remove(context.Background(), inst.Name)
		mustContain(t, err, "登録を解除できない", "Removing runner from the server")
		if _, err := os.Stat(filepath.Join(inst.Dir, MarkerName)); err != nil {
			t.Errorf("解除に失敗したのにディレクトリが消えた: %v", err)
		}
	})
	t.Run("remove-token を取れない", func(t *testing.T) {
		m, gh, cmd := newTestManager(t)
		inst := mustAdd(t, m, testSpec())
		cmd.calls = nil
		gh.set(func(g *fakeGitHub) { g.tokenStatus = http.StatusForbidden })
		err := m.Remove(context.Background(), inst.Name)
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("エラーが ErrForbidden でない: %v", err)
		}
		if len(cmd.calls) != 0 {
			t.Errorf("トークンが無いのに config.sh を実行した")
		}
		if _, err := os.Stat(inst.Dir); err != nil {
			t.Errorf("ディレクトリが消えた: %v", err)
		}
	})
}

// 印の無いディレクトリ (手で登録したランナー) には触れない。
func TestRemoveRefusesUnmanagedDirectory(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	manual := filepath.Join(m.Layout.RunnersDir, "manual-1")
	if err := os.Mkdir(manual, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manual, "config.sh"), []byte("#!/bin/bash\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manual-1", "missing-1"} {
		err := m.Remove(context.Background(), name)
		if !errors.Is(err, ErrNotManaged) {
			t.Errorf("%s: エラーが ErrNotManaged でない: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(manual, "config.sh")); err != nil {
		t.Errorf("手で置かれたディレクトリに触れた: %v", err)
	}
	if len(cmd.calls) != 0 || gh.hit(removeTokenPath) != 0 {
		t.Errorf("pochi のランナーでないのに、解除しようとした")
	}
}

func TestRemoveRejectsBadName(t *testing.T) {
	m, _, _ := newTestManager(t)
	// 置き場の外に、印のあるディレクトリを用意する。名前で外を指しても届かないこと
	outside := filepath.Join(filepath.Dir(m.Layout.RunnersDir), "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(Instance{Name: "outside", Scope: "org:mylab", Dir: outside}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../outside", "", ".cache", "a/b", "."} {
		if err := m.Remove(context.Background(), name); err == nil {
			t.Errorf("名前 %q を受け付けた", name)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("置き場の外のディレクトリが消えた: %v", err)
	}
}

// 登録の途中で止まった作りかけ (印が「登録はまだ」) は、GitHub に問い合わせずに片付ける。
func TestRemoveUnregisteredLeftover(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	dir := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.provision(Instance{Name: "mac-mini-1-1", MachineID: "mac-mini-1", Scope: "org:mylab", Group: "Default", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	list := mustList(t, m)
	if len(list) != 1 || list[0].Registered {
		t.Fatalf("作りかけが一覧に「登録はまだ」として出ない: %+v", list)
	}
	if err := m.Remove(context.Background(), "mac-mini-1-1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	mustNotExist(t, dir)
	if len(cmd.calls) != 0 || gh.hit(removeTokenPath) != 0 {
		t.Errorf("登録していないのに、解除しようとした")
	}
}

func TestListIgnoresCacheAndFiles(t *testing.T) {
	m, _, _ := newTestManager(t)
	mustAdd(t, m, testSpec()) // .cache ができる
	if err := os.WriteFile(filepath.Join(m.Layout.RunnersDir, "stray-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// 実機の .cache はランナーのユーザーの 0700 で、エージェントのユーザーからは中を覗けない
	cache := filepath.Join(m.Layout.RunnersDir, ".cache")
	if err := os.Chmod(cache, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(cache, 0o700) })
	if got := names(mustList(t, m)); !slices.Equal(got, []string{"mac-mini-1-1"}) {
		t.Errorf("List = %v", got)
	}
}

func TestListMissingRunnersDir(t *testing.T) {
	m, _, _ := newTestManager(t)
	m.Layout.RunnersDir = filepath.Join(m.Layout.RunnersDir, "missing")
	if list, err := m.List(); err != nil || len(list) != 0 {
		t.Errorf("List = %v, %v。置き場が無ければ空のはず", list, err)
	}
}

// 壊れた印・名前の合わない印は、黙って飛ばさずに誤りにする。
func TestListRejectsBrokenMarker(t *testing.T) {
	tests := []struct {
		name, marker, want string
	}{
		{"JSON でない", `{"version":1,`, "解釈できない"},
		{"知らない版", `{"version":2,"name":"mac-mini-1-1"}`, "版 2"},
		{"名前がディレクトリと違う", `{"version":1,"name":"mac-mini-1-9"}`, "ディレクトリの名前と違う"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _, _ := newTestManager(t)
			dir := filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte(tt.marker), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := m.List()
			mustContain(t, err, tt.want)
			// 壊れた印のディレクトリは、Remove でも消さない
			if err := m.Remove(context.Background(), "mac-mini-1-1"); err == nil {
				t.Errorf("壊れた印のディレクトリを消した")
			}
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("ディレクトリが消えた: %v", err)
			}
		})
	}
}

func TestExecCommander(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNNER_TEST_LEAK", "leaked")
	out, err := ExecCommander{}.Run(context.Background(), Command{
		Argv: []string{"/bin/sh", "-c", `pwd; echo "leak=${RUNNER_TEST_LEAK:-none} given=$GIVEN"`},
		Dir:  dir,
		Env:  []string{"GIVEN=yes"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// 作業ディレクトリと環境は渡したものだけ (呼んだプロセスの環境は引き継がない)
	if want := dir + "\nleak=none given=yes\n"; string(out) != want {
		t.Errorf("出力 = %q, want %q", out, want)
	}

	out, err = ExecCommander{}.Run(context.Background(), Command{Argv: []string{"/bin/sh", "-c", "echo oops; exit 3"}, Dir: dir})
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 3 {
		t.Errorf("終了コード 3 が ExitError にならない: %v", err)
	}
	if string(out) != "oops\n" {
		t.Errorf("失敗したときの出力 = %q", out)
	}
	// 引数 (トークンが入る) はエラーに出さない
	if strings.Contains(err.Error(), "oops") || strings.Contains(err.Error(), "exit 3") {
		t.Errorf("エラーに引数が出ている: %v", err)
	}

	if _, err := (ExecCommander{}).Run(context.Background(), Command{}); err == nil {
		t.Errorf("空のコマンドが誤りにならない")
	}
}

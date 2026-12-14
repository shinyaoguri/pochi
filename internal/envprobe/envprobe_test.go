package envprobe

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// fakeRunner は git と道具の結果を返す偽物。
type fakeRunner struct {
	gitVersion string
	gitMissing bool
	diffCode   int
	diffOut    string
	// fail は終了コード 1 で終わる道具の名前。
	fail  string
	calls []string
	envs  [][]string
	dirs  []string
}

func newRunner() *fakeRunner {
	return &fakeRunner{gitVersion: "git version 2.50.1 (Apple Git-155)\n", diffCode: 1,
		diffOut: "diff --git a/probe.txt b/probe.txt\n-before\n+after\n"}
}

func (f *fakeRunner) Run(ctx context.Context, dir string, env, argv []string) (string, int, error) {
	f.calls = append(f.calls, filepath.Base(argv[0])+" "+strings.Join(argv[1:], " "))
	f.envs = append(f.envs, env)
	f.dirs = append(f.dirs, dir)
	if err := ctx.Err(); err != nil {
		return "", -1, err
	}
	base := filepath.Base(argv[0])
	if base == "git" {
		if f.gitMissing {
			return "", -1, exec.ErrNotFound
		}
		switch argv[1] {
		case "--version":
			return f.gitVersion, 0, nil
		case "diff":
			return f.diffOut, f.diffCode, nil
		}
		return "", 0, nil
	}
	if base == f.fail {
		return "error: something\n", 1, nil
	}
	return base + " 1.0\n", 0, nil
}

// jobEnv は、一時ディレクトリにジョブの HOME・TMPDIR・作業ディレクトリと、道具を置いた PATH を作る。
func jobEnv(t *testing.T, tools ...string) Env {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	for _, d := range []string{"home/Documents", "home/Library", "tmp", "runner", "bin"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range tools {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Env{
		Environ: []string{"HOME=" + filepath.Join(root, "home"), "TMPDIR=" + filepath.Join(root, "tmp"),
			"PATH=" + bin + ":/nonexistent", "USER=_pochirunner"},
		Work: filepath.Join(root, "runner", "_work"),
	}
}

var testItems = []runnerenv.Item{
	{ID: "command-line-tools", Name: "Command Line Tools", Commands: []string{"git", "clang"}},
	{ID: "gh", Name: "GitHub CLI", Commands: []string{"gh"}},
}

func stateOf(t *testing.T, res Result, prefix string) Check {
	t.Helper()
	for _, c := range res {
		if strings.HasPrefix(c.Name, prefix) {
			return c
		}
	}
	t.Fatalf("項目 %q が無い:\n%s", prefix, res)
	return Check{}
}

func TestProbeAllGood(t *testing.T) {
	env := jobEnv(t, "git", "clang", "gh")
	r := newRunner()
	res := Probe(context.Background(), env, testItems, r)
	if !res.OK() || res.Err() != nil {
		t.Fatalf("合格しない:\n%s", res)
	}
	if len(res) != 5+1+3 {
		t.Errorf("項目の数 = %d:\n%s", len(res), res)
	}
	// 書き込みの確認で作った場所は残してよいが、試しのファイルは残さない
	for _, dir := range []string{filepath.Join(env.get("HOME"), "Library", "Caches"), filepath.Join(env.Work, "_tool")} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("%s: %v %v", dir, entries, err)
		}
	}
	// Git の一時リポジトリは TMPDIR に作って消す
	if entries, _ := os.ReadDir(env.get("TMPDIR")); len(entries) != 0 {
		t.Errorf("TMPDIR に残っている: %v", entries)
	}
	// 子プロセスには、ジョブの環境をそのまま渡す
	for i, e := range r.envs {
		if strings.Join(e, " ") != strings.Join(env.Environ, " ") {
			t.Errorf("%s の環境 = %v", r.calls[i], e)
		}
	}
	if !strings.Contains(res.String(), "✓ GitHub CLI を起動できる (gh): gh 1.0") {
		t.Errorf("表示:\n%s", res)
	}
}

func TestProbeFailures(t *testing.T) {
	tests := []struct {
		name   string
		prep   func(env *Env, r *fakeRunner)
		check  string
		state  State
		detail string
	}{
		{"git が無い", func(_ *Env, r *fakeRunner) { r.gitMissing = true }, "Git", Failed, "起動できない"},
		{"git が古い", func(_ *Env, r *fakeRunner) { r.gitVersion = "git version 2.17.9\n" }, "Git", Failed, "古い"},
		{"git の代わりのもの (Command Line Tools が無い)", func(_ *Env, r *fakeRunner) {
			r.gitVersion = "xcrun: error: invalid active developer path (/Library/Developer/CommandLineTools)\n"
		}, "Git", Failed, "想定と違う"},
		{"差分が出ない", func(_ *Env, r *fakeRunner) { r.diffCode, r.diffOut = 0, "" }, "Git", Failed, "差分を返さない"},
		{"道具が PATH に無い", func(env *Env, _ *fakeRunner) {
			os.Remove(filepath.Join(strings.TrimPrefix(strings.Split(env.Environ[2], ":")[0], "PATH="), "gh"))
		}, "GitHub CLI", Failed, "ジョブの PATH"},
		{"道具が失敗する", func(_ *Env, r *fakeRunner) { r.fail = "clang" }, "Command Line Tools を起動できる (clang)", Failed, "終了コード 1"},
		{"TMPDIR が無い場所", func(env *Env, _ *fakeRunner) { env.Environ[1] = "TMPDIR=" }, "TMPDIR", Unknown, "絶対パスでない"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := jobEnv(t, "git", "clang", "gh")
			r := newRunner()
			tt.prep(&env, r)
			res := Probe(context.Background(), env, testItems, r)
			c := stateOf(t, res, tt.check)
			if c.State != tt.state || !strings.Contains(c.Detail, tt.detail) {
				t.Errorf("%s = %+v, want state %d で %q を含む", tt.check, c, tt.state, tt.detail)
			}
			if res.OK() || res.Err() == nil {
				t.Error("失敗があるのに合格した")
			}
		})
	}
}

// 作業領域に書けない (権限の不足) ときは失敗にする。
func TestProbeNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root は権限に関係なく書ける")
	}
	env := jobEnv(t, "git", "clang", "gh")
	home := env.get("HOME")
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(home, 0o700) })
	res := Probe(context.Background(), env, testItems, newRunner())
	if c := stateOf(t, res, "HOME に書ける"); c.State != Failed {
		t.Errorf("HOME = %+v", c)
	}
	if res.OK() {
		t.Error("書けないのに合格した")
	}
}

// 止められたら、未確認にする (合格にしない)。
func TestProbeCanceled(t *testing.T) {
	env := jobEnv(t, "git", "clang", "gh")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := Probe(ctx, env, testItems, newRunner())
	if c := stateOf(t, res, "Git"); c.State != Unknown {
		t.Errorf("Git = %+v", c)
	}
	if res.OK() {
		t.Error("止められたのに合格した")
	}
}

func TestResultEmptyIsNotOK(t *testing.T) {
	if Result(nil).OK() || Result(nil).Err() == nil {
		t.Error("何も確かめていないのに合格した")
	}
}

// 「標準で提供」と選べる項目の実行ファイルは、どれも版を出す引数が分かる。
func TestVersionArgsCoverTargets(t *testing.T) {
	for _, it := range runnerenv.Items {
		if it.Class != runnerenv.Standard && !it.Selectable() {
			continue
		}
		for _, c := range it.Commands {
			if _, ok := VersionArgs[c]; !ok {
				t.Errorf("%s の %s の版を出す引数が無い", it.ID, c)
			}
		}
	}
}

// 本物の git で、init・add・diff の流れが通ることを確かめる (git が無い環境では飛ばす)。
func TestProbeRealGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git が無い")
	}
	env := jobEnv(t)
	env.Environ[2] = "PATH=" + filepath.Dir(git) + ":/usr/bin:/bin"
	res := Probe(context.Background(), env, nil, ExecRunner{})
	if c := stateOf(t, res, "Git"); c.State != OK {
		t.Errorf("本物の git で確かめられない: %+v", c)
	}
	// 起動できないものは失敗にする
	if _, _, err := (ExecRunner{}).Run(context.Background(), "/", nil, []string{"/nonexistent/tool"}); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("無いコマンドを起動できた: %v", err)
	}
}

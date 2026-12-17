package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobclean"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/service"
)

const runnerUID = 260

var jobCleanNow = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// jobCleanStats は、片付けの所要時間と件数の例。jobCleanStatsLine はその ::debug:: の行。
var (
	jobCleanStats = jobclean.Stats{
		Area:      jobclean.StageStats{Elapsed: 1234 * time.Microsecond, Removed: 2},
		Work:      jobclean.StageStats{Elapsed: 2*time.Second + 345678*time.Microsecond, Removed: 10002},
		ToolCache: jobclean.StageStats{Elapsed: 15 * time.Millisecond, Removed: 4, Scanned: 1156},
	}
	jobCleanStatsLine = "area=1.23ms,removed=2 work=2345.68ms,removed=10002 toolcache=15.00ms,removed=4,scanned=1156\n"
)

type jobCleanFixture struct {
	t      *testing.T
	deps   jobCleanDeps
	env    map[string]string
	resets []jobclean.Target
}

// newJobCleanFixture は、置き場を一時ディレクトリに向けた `pochi job-clean` を用意する。
// ランナーの置き場は、macOS の /var → /private/var と同じく、リンクを通した名前で持つ。
func newJobCleanFixture(t *testing.T) *jobCleanFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(real, "runners", "mac-mini-1", "_work", "paper", "paper"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "var")); err != nil {
		t.Fatal(err)
	}
	layout := service.DefaultLayout()
	layout.RunnersDir = filepath.Join(root, "var", "runners")
	layout.JobsDir = filepath.Join(root, "var", "jobs")
	f := &jobCleanFixture{
		t: t,
		env: map[string]string{
			"RUNNER_NAME": "mac-mini-1",
			// ランナーはリンクを解いた形で持つ
			"GITHUB_WORKSPACE": filepath.Join(real, "runners", "mac-mini-1", "_work", "paper", "paper"),
		},
	}
	f.deps = jobCleanDeps{
		euid: runnerUID,
		lookupUID: func(name string) (int, error) {
			if name != layout.RunnerUser {
				t.Errorf("lookupUID(%q)", name)
			}
			return runnerUID, nil
		},
		layout:  layout,
		getenv:  func(key string) string { return f.env[key] },
		managed: func(string) error { return nil },
		reset: func(tg jobclean.Target) (jobclean.Stats, error) {
			f.resets = append(f.resets, tg)
			return jobCleanStats, nil
		},
		now: func() time.Time { return jobCleanNow },
	}
	return f
}

func (f *jobCleanFixture) run(args ...string) (int, string) {
	f.t.Helper()
	var out bytes.Buffer
	code := jobCleanMain(f.deps, args, &out)
	return code, out.String()
}

func TestJobCleanTargets(t *testing.T) {
	for _, tt := range []struct {
		kind, workspace string
	}{
		{"started", "paper/paper"},
		// 終わったジョブの作業ディレクトリは丸ごと消す
		{"completed", ""},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			f := newJobCleanFixture(t)
			code, out := f.run(tt.kind)
			// うまくいけば、所要時間の ::debug:: の 1 行だけを出す
			if want := "::debug::pochi job-clean " + tt.kind + " " + jobCleanStatsLine; code != exitOK || out != want {
				t.Fatalf("exit %d・出力 %q (%q のはず)", code, out, want)
			}
			l := f.deps.layout
			work := filepath.Join(l.RunnersDir, "mac-mini-1", "_work")
			want := jobclean.Target{
				Root:     filepath.Join(l.JobsDir, "mac-mini-1"),
				Home:     filepath.Join(l.JobsDir, "mac-mini-1", "home"),
				Tmp:      filepath.Join(l.JobsDir, "mac-mini-1", "tmp"),
				HomeDirs: []string{"Documents", "Library"},
				Work:     work,
				// 道具のキャッシュは、開始・終了のどちらでも既定の上限に収める
				ToolCache: &jobclean.CachePolicy{
					MaxBytes: jobclean.DefaultToolCacheMaxBytes, MaxAge: jobclean.DefaultToolCacheMaxAge, Now: jobCleanNow,
				},
			}
			if tt.workspace != "" {
				want.Workspace = filepath.Join(work, tt.workspace)
			}
			if len(f.resets) != 1 || !targetEqual(f.resets[0], want) {
				t.Errorf("片付ける場所:\n got  %+v\n want %+v", f.resets, want)
			}
		})
	}
}

func targetEqual(a, b jobclean.Target) bool {
	return a.Root == b.Root && a.Home == b.Home && a.Tmp == b.Tmp && a.Work == b.Work && a.Workspace == b.Workspace &&
		slices.Equal(a.HomeDirs, b.HomeDirs) &&
		(a.ToolCache == nil) == (b.ToolCache == nil) && (a.ToolCache == nil || *a.ToolCache == *b.ToolCache)
}

// 何を片付けるか確かめられないときは、何も消さずに止まる。開始 hook ではジョブのステップを始めさせない。
func TestJobCleanRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		mutate func(f *jobCleanFixture)
		want   string
	}{
		"ジョブのユーザーでない": {func(f *jobCleanFixture) { f.deps.euid = 0 }, "_pochirunner として実行していない"},
		"ユーザーがいない": {func(f *jobCleanFixture) {
			f.deps.lookupUID = func(string) (int, error) { return 0, errors.New("unknown user") }
		}, "見つからない"},
		"名前が無い":       {func(f *jobCleanFixture) { delete(f.env, "RUNNER_NAME") }, "pochi が付ける名前のランナーでない"},
		"名前にパス":       {func(f *jobCleanFixture) { f.env["RUNNER_NAME"] = "../mac-mini-1" }, "pochi が付ける名前のランナーでない"},
		"印が無い":        {func(f *jobCleanFixture) { f.deps.managed = func(string) error { return errors.New("印が無い") } }, "印が無い"},
		"作業ディレクトリが無い": {func(f *jobCleanFixture) { delete(f.env, "GITHUB_WORKSPACE") }, "GITHUB_WORKSPACE"},
		"別のランナーの作業ディレクトリ": {func(f *jobCleanFixture) {
			f.env["GITHUB_WORKSPACE"] = filepath.Join(f.deps.layout.RunnersDir, "mac-mini-2", "_work", "paper", "paper")
		}, "GITHUB_WORKSPACE"},
		"作業ディレクトリが 1 段": {func(f *jobCleanFixture) {
			f.env["GITHUB_WORKSPACE"] = filepath.Join(f.deps.layout.RunnersDir, "mac-mini-1", "_work", "paper")
		}, "GITHUB_WORKSPACE"},
		"作業ディレクトリが正規化されていない": {func(f *jobCleanFixture) {
			f.env["GITHUB_WORKSPACE"] = filepath.Join(f.deps.layout.RunnersDir, "mac-mini-1", "_work") + "/x/../paper/paper"
		}, "GITHUB_WORKSPACE"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, kind := range []string{"started", "completed"} {
				f := newJobCleanFixture(t)
				tt.mutate(f)
				code, out := f.run(kind)
				if code != exitError || !strings.Contains(out, tt.want) {
					t.Errorf("%s: exit %d・出力:\n%s", kind, code, out)
				}
				level := map[string]string{"started": "::error ", "completed": "::warning "}[kind]
				if !strings.HasPrefix(out, level) {
					t.Errorf("%s: 1 行目が %s でない:\n%s", kind, level, out)
				}
				if len(f.resets) != 0 {
					t.Errorf("%s: 確かめられないのに片付けた: %+v", kind, f.resets)
				}
			}
		})
	}
}

func TestJobCleanUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"done"}, {"started", "x"}} {
		f := newJobCleanFixture(t)
		if code, _ := f.run(args...); code != exitUsage || len(f.resets) != 0 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}

func TestJobCleanReportsFailure(t *testing.T) {
	f := newJobCleanFixture(t)
	f.deps.reset = func(jobclean.Target) (jobclean.Stats, error) {
		return jobCleanStats, errors.Join(errors.New("jobclean: /x/home/a を消せない: operation not permitted"), errors.New("jobclean: /x/tmp/b を消せない"))
	}
	code, out := f.run("started")
	if code != exitError {
		t.Fatalf("exit %d", code)
	}
	// 1 行目は ::error のまま。測れた分は、原因と直し方のあとに ::debug:: で出す
	if !strings.HasPrefix(out, "::error ") || !strings.HasSuffix(out, "\n::debug::pochi job-clean started "+jobCleanStatsLine) {
		t.Errorf("::error で始まり ::debug:: の行で終わっていない:\n%s", out)
	}
	for _, want := range []string{
		"::error title=pochi::ランナー mac-mini-1 のジョブの作業領域を片付けられませんでした。このランナーでは、このジョブのステップを始めません",
		"  jobclean: /x/home/a を消せない", "  jobclean: /x/tmp/b を消せない",
		"sudo chflags -R nouchg", "作業領域 (" + filepath.Join(f.deps.layout.JobsDir, "mac-mini-1") + ") ごと消したとき",
		"sudo pochi setup --org", "ジョブを再実行する",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("出力に %q が無い:\n%s", want, out)
		}
	}
}

// 実物の片付けにつないでも、置き場の中だけを戻す。
func TestJobCleanResetsArea(t *testing.T) {
	f := newJobCleanFixture(t)
	f.deps.reset = jobclean.ResetWithStats
	l := f.deps.layout
	leftovers := []string{
		filepath.Join(l.JobsDir, "mac-mini-1", "home", ".gitconfig"),
		filepath.Join(l.JobsDir, "mac-mini-1", "tmp", "x"),
		filepath.Join(l.RunnersDir, "mac-mini-1", "_work", "paper", "paper", "main.tex"),
	}
	other := filepath.Join(l.JobsDir, "mac-mini-2", "home", ".gitconfig")
	for _, p := range append(leftovers, other) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 道具のキャッシュ: 入れて 8 日の node/20 は消え、1 日の node/24 は残る
	tool := filepath.Join(l.RunnersDir, "mac-mini-1", "_work", "_tool", "node")
	for v, age := range map[string]time.Duration{"20.0.0": 8 * 24 * time.Hour, "24.1.0": 24 * time.Hour} {
		if err := os.MkdirAll(filepath.Join(tool, v, "arm64"), 0o700); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(tool, v, "arm64.complete")
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(marker, jobCleanNow.Add(-age), jobCleanNow.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	leftovers = append(leftovers, filepath.Join(tool, "20.0.0"))
	code, out := f.run("started")
	if code != exitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// 出すのは段ごとの時間と件数だけで、パスやランナー名は出さない。tool cache は node/20.0.0 の印・arm64・空になった 20.0.0 を消す
	line := regexp.MustCompile(`^::debug::pochi job-clean started area=\d+\.\d{2}ms,removed=\d+ work=\d+\.\d{2}ms,removed=1 ` +
		`toolcache=\d+\.\d{2}ms,removed=3,scanned=\d+\n$`)
	if !line.MatchString(out) || strings.Contains(out, "mac-mini") || strings.Contains(out, "paper") || strings.Contains(out, "/") {
		t.Errorf("::debug:: の行: %q", out)
	}
	for _, p := range leftovers {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s が残った (%v)", p, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(tool, "24.1.0", "arm64.complete")); err != nil {
		t.Errorf("期限内の道具を消した: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Errorf("別のランナーの作業領域に触った: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(l.RunnersDir, "mac-mini-1", "_work", "paper", "paper")); err != nil {
		t.Errorf("いまのジョブの作業ディレクトリを消した: %v", err)
	}
}

// hook の呼び出しの形 1 (jobhook.Contract) の約束を固定する (docs/decisions/0061)。
// 置いてある hook は、本体の更新では書き直されず、新しい版の pochi を同じ形で呼び続ける。ここを変えるテストの直し方をした版は、
// ジョブの実行中に入れられなくなる (jobhook.AcceptedContracts から 1 を外すことになる)。
func TestJobCleanContract(t *testing.T) {
	if jobCleanCommand != "job-clean" || !slices.Contains(jobhook.AcceptedContracts, 1) {
		t.Fatalf("呼び出しの形 1 を受け付けていない (コマンド %q, 形 %v)", jobCleanCommand, jobhook.AcceptedContracts)
	}
	for _, tc := range []struct {
		args []string
		fail bool
		code int
	}{
		{[]string{"started"}, false, 0},
		{[]string{"completed"}, false, 0},
		{[]string{"started"}, true, 1},
		{[]string{"completed"}, true, 1},
		{nil, false, 2},
		{[]string{"done"}, false, 2},
		{[]string{"started", "x"}, false, 2},
		{[]string{"--help"}, false, 2},
	} {
		f := newJobCleanFixture(t)
		var read []string
		getenv := f.deps.getenv
		f.deps.getenv = func(key string) string { read = append(read, key); return getenv(key) }
		if tc.fail {
			f.deps.reset = func(jobclean.Target) (jobclean.Stats, error) { return jobclean.Stats{}, errors.New("消せない") }
		}
		code, out := f.run(tc.args...)
		if code != tc.code {
			t.Errorf("%q (片付けの失敗 %v): exit %d、約束は %d\n%s", tc.args, tc.fail, code, tc.code, out)
		}
		slices.Sort(read)
		if read = slices.Compact(read); len(read) > 0 && !slices.Equal(read, []string{"GITHUB_WORKSPACE", "RUNNER_NAME"}) {
			t.Errorf("%q: 約束にない環境変数を読んだ: %q", tc.args, read)
		}
	}
}

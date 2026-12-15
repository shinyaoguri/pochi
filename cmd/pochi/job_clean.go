package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobclean"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// jobCleanCommand は、job hooks がジョブの作業領域を片付けるのに呼ぶ隠しサブコマンドの名前 (docs/decisions/0040)。
// internal/jobhook の hook.sh が `<pochi> job-clean started|completed` の形で呼ぶ。
const jobCleanCommand = "job-clean"

// jobCleanDeps は `pochi job-clean` がマシンに触るところ。テストで差し替える。
type jobCleanDeps struct {
	euid      int
	lookupUID func(name string) (int, error)
	layout    service.Layout
	getenv    func(key string) string
	// managed は、name が pochi の作ったランナー (印がある) かを確かめる。
	managed func(name string) error
	reset   func(jobclean.Target) (jobclean.Stats, error)
	// now は、道具のキャッシュの期限を判断する時刻。
	now func() time.Time
}

// runJobClean は隠しサブコマンド `pochi job-clean` の入口。job hooks (hook.sh) が、ジョブのユーザーとして、
// ジョブの終了時 (completed) と、次のジョブの最初のステップの前 (started) に呼ぶ。人が直接使うものではない。
//
// 出力はジョブのログに載る。うまくいけば、所要時間の `::debug::` の 1 行 (デバッグログを有効にした再実行でだけ見える) のほかは何も出さない。
// 片付けられなければ原因と直し方を出して 1 で終わる。開始 hook はそれを受けて 0 以外で終わり、そのジョブのステップを始めさせない。
func runJobClean(args []string, stdout io.Writer) int {
	layout := service.DefaultLayout()
	m := &runner.Manager{Layout: layout}
	deps := jobCleanDeps{
		euid:      os.Geteuid(),
		lookupUID: lookupUserID,
		layout:    layout,
		getenv:    os.Getenv,
		managed: func(name string) error {
			_, err := m.Get(name)
			return err
		},
		reset: jobclean.ResetWithStats,
		now:   time.Now,
	}
	return jobCleanMain(deps, args, stdout)
}

func jobCleanMain(deps jobCleanDeps, args []string, out io.Writer) int {
	if len(args) != 1 || (args[0] != "started" && args[0] != "completed") {
		fmt.Fprintf(out, "pochi %s: 引数 %q が分からない (job hooks が内部で使うコマンド。started か completed)\n", jobCleanCommand, args)
		return exitUsage
	}
	started := args[0] == "started"
	l := deps.layout
	name := deps.getenv("RUNNER_NAME")
	fail := func(root string, err error) int {
		printJobCleanFailure(out, started, name, root, err)
		return exitError
	}

	// ジョブのユーザーのほかで動かすと、作業領域の持ち主が変わる。root なら、ジョブが置いたリンクの先も消せてしまう
	uid, err := deps.lookupUID(l.RunnerUser)
	if err != nil {
		return fail("", fmt.Errorf("ユーザー %s が見つからない: %w", l.RunnerUser, err))
	}
	if deps.euid != uid {
		return fail("", fmt.Errorf("%s として実行していない (いまの uid は %d)。job hooks からだけ呼ぶ", l.RunnerUser, deps.euid))
	}
	// どのランナーを片付けるか。hook の RUNNER_NAME と GITHUB_WORKSPACE はランナーが入れ、ジョブは変えられない (docs/decisions/0040)
	if !service.ManagedRunnerName(name) {
		return fail("", fmt.Errorf("RUNNER_NAME %q は pochi が付ける名前のランナーでない", name))
	}
	if err := deps.managed(name); err != nil {
		return fail("", err)
	}
	target, err := jobCleanTarget(l, name, deps.getenv("GITHUB_WORKSPACE"), started)
	if err != nil {
		return fail("", err)
	}
	// 道具のキャッシュ (_work/_tool) は、開始・終了のどちらでも上限に収める (docs/decisions/0040)
	policy := jobclean.DefaultToolCache(deps.now())
	target.ToolCache = &policy
	stats, err := deps.reset(target)
	code := exitOK
	if err != nil {
		code = fail(target.Root, err)
	}
	// 失敗のときも、1 行目 (::error・::warning) の約束を保つため、原因と直し方のあとに出す
	printJobCleanStats(out, args[0], stats)
	return code
}

// printJobCleanStats は、片付けの段ごとの所要時間と消した件数を、ワークフローコマンドの `::debug::` の 1 行でジョブのログに出す
// (#254・docs/decisions/0040)。デバッグログを有効にした再実行でだけ見える。パス・ランナー名・リポジトリ名は出さない。
func printJobCleanStats(out io.Writer, kind string, s jobclean.Stats) {
	stage := func(st jobclean.StageStats) string {
		return fmt.Sprintf("%.2fms,removed=%d", float64(st.Elapsed)/float64(time.Millisecond), st.Removed)
	}
	fmt.Fprintf(out, "::debug::pochi %s %s area=%s work=%s toolcache=%s,scanned=%d\n",
		jobCleanCommand, kind, stage(s.Area), stage(s.Work), stage(s.ToolCache), s.ToolCache.Scanned)
}

// jobCleanTarget は、name のランナーの片付ける場所を返す。workspace (GITHUB_WORKSPACE) がそのランナーの作業ディレクトリの
// 2 段下にあることを確かめる (どのランナーの hook かの照合)。started なら、そのジョブの作業ディレクトリの枠を残す。
func jobCleanTarget(l service.Layout, name, workspace string, started bool) (jobclean.Target, error) {
	area := l.JobArea(name)
	t := jobclean.Target{Root: area.Root, Home: area.Home, Tmp: area.Tmp, Work: runner.WorkDir(l, name)}
	for _, p := range l.JobAreaDirs(name) {
		if filepath.Dir(p.Path) == area.Home {
			t.HomeDirs = append(t.HomeDirs, filepath.Base(p.Path))
		}
	}
	bad := fmt.Errorf("GITHUB_WORKSPACE %q が、ランナー %s の作業ディレクトリ %s の 2 段下 (<リポジトリ>/<リポジトリ>) でない", workspace, name, t.Work)
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return jobclean.Target{}, bad
	}
	// ランナーは自分の場所を、リンクを解いた形 (/var → /private/var) で持つことがある。作業ディレクトリ同士を、リンクを解いて比べる。
	// 中の 2 段 (リポジトリの名前) は解かない。ジョブがリンクに差し替えていても、片付けがリンクごと消す
	pipeline, ws := filepath.Base(filepath.Dir(workspace)), filepath.Base(workspace)
	if !sameDir(filepath.Dir(filepath.Dir(workspace)), t.Work) {
		return jobclean.Target{}, bad
	}
	t.Workspace = filepath.Join(t.Work, pipeline, ws)
	if err := t.Validate(); err != nil {
		return jobclean.Target{}, fmt.Errorf("%w (%v)", bad, err)
	}
	if !started {
		// ジョブは終わった。作業ディレクトリは丸ごと消し、ランナーが次のジョブで作り直す
		t.Workspace = ""
	}
	return t, nil
}

// sameDir は、a と b が同じディレクトリを指すかを返す。同じ文字列か、リンクを解いて同じ。
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// printJobCleanFailure は、片付けられなかった原因と直し方を、ジョブのログに出す。1 行目はワークフローコマンドで、
// 実行の画面に注釈として出る (開始 hook では error、終了 hook では warning)。root は作業領域の根 (分かれば)。
func printJobCleanFailure(out io.Writer, started bool, name, root string, cause error) {
	level, effect := "warning", "次のジョブの最初のステップの前に、もう一度片付けます"
	if started {
		level, effect = "error", "このランナーでは、このジョブのステップを始めません"
	}
	who := "ランナー"
	if service.ManagedRunnerName(name) {
		who = "ランナー " + name
	}
	fmt.Fprintf(out, "::%s title=pochi::%s のジョブの作業領域を片付けられませんでした。%s (docs/decisions/0040)\n", level, who, effect)
	fmt.Fprintln(out, "原因:")
	for _, line := range strings.Split(strings.TrimRight(cause.Error(), "\n"), "\n") {
		fmt.Fprintf(out, "  %s\n", line)
	}
	fmt.Fprintln(out, "直し方 (この Mac の管理者):")
	fmt.Fprintln(out, "  1. 原因に出たパスを確かめる。消せない印 (chflags uchg) なら sudo chflags -R nouchg <パス>、")
	fmt.Fprintln(out, "     別のボリュームの mount 先なら diskutil unmount <パス> で外す")
	if root != "" {
		fmt.Fprintf(out, "  2. それでも消せなければ sudo rm -rf <パス> で消す。作業領域 (%s) ごと消したときは、\n", root)
		fmt.Fprintln(out, "     sudo pochi setup --org <organization> で作り直す")
	} else {
		fmt.Fprintln(out, "  2. pochi の置き方が崩れているなら、sudo pochi setup --org <organization> をやり直す")
	}
	fmt.Fprintln(out, "  3. ジョブを再実行する。片付けは、次のジョブの最初のステップの前にもう一度行われる")
}

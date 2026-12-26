package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/selfupdate"
	"github.com/shinyaoguri/pochi/internal/service"
)

// 設定リポジトリから pochi 本体を更新する仕組みの root の側 (docs/decisions/0045)。
//
//   - `pochi update start v<版>`: エージェントが sudoers の規則で root として呼ぶ。要求を書いて更新ジョブの開始まで確かめる
//   - `pochi update run`: 更新ジョブ (root の LaunchDaemon) の中身。取得・署名と照合の確認・install --dry-run・
//     (ジョブの実行中に入れてよい版でなければ) busy の確認・install
//   - `pochi update status`: 最後の結果を表示する。sudo は要らない
//   - `pochi update compat`: 隠しサブコマンド。この版がジョブの実行中に入れ替えてよい版かの手がかりを出す (docs/decisions/0061)

const updateUsage = `pochi update — 設定リポジトリで選んだ版へ、pochi 本体を更新する仕組みの root の側 (docs/decisions/0045)

使い方:
  pochi update status

  sudo pochi update start v<版>   … 更新を要求する (ふつうはエージェントが呼ぶ。人が打ってもよい)
  sudo pochi update run           … 更新ジョブの中身 (LaunchDaemon が動かす)

どの版にするかは、この Mac の設定リポジトリの pochi.yaml の update.version に書く。
取得元は pochi のリリースに固定で、署名と SHA256SUMS を確かめた版だけを置く。
結果は /Library/Logs/pochi/update-result.json に、更新ジョブの出力は /Library/Logs/pochi/update.log に残る。
`

// updateDetailMax は、結果の detail に残す文字数の上限。
const updateDetailMax = 300

// updateDeps は `pochi update` がマシンに触るところ。テストで差し替える。
type updateDeps struct {
	goos    string
	euid    int
	layout  service.Layout
	version string
	now     func() time.Time
	// releases は取得元 (dist.Client。取得元のリポジトリは dist が固定で持つ)。
	releases    setupReleases
	busyRunners func(ctx context.Context) ([]string, error)
	mkdirTemp   func() (string, error)
	removeAll   func(path string) error
	// output は argv を実行し、標準出力を返す (取り出した版の --version と update --help)。
	output func(ctx context.Context, argv []string) (string, error)
	// runStep は argv を実行し、出力を stdout・stderr へつなぐ (install --dry-run・install)。
	runStep func(ctx context.Context, argv []string, stdout, stderr io.Writer) error
	// kickstart は、更新ジョブの LaunchDaemon を起こす (動いていれば何もしない)。
	kickstart func(ctx context.Context) error
	jobStatus func(ctx context.Context) (service.Status, error)
	// reregister は、更新ジョブの LaunchDaemon を launchd に登録し直す (起こさない。動いていれば止まる)。
	reregister func(ctx context.Context) error
	// lock は、更新ジョブが重ならないよう握る。握れなければ ok が false。
	lock func(path string) (unlock func(), ok bool, err error)
	// exists は、path にファイルがあるかを返す (更新中の印)。
	exists func(path string) (bool, error)
	// compat は、この版が名乗る、ジョブの実行中に入れ替えてよいかの手がかり (docs/decisions/0061)。
	// 取り出した版の手がかりが、これを全部含むときだけ、ジョブの実行中でも置く。
	compat selfupdate.Compat
	// agentUpdate は、エージェントの状態の配信 (/v1/state) の agent.update を読む (pochi update status)。
	// 起動直後などで更新情報が無ければ nil で、誤りも nil。
	agentUpdate func(ctx context.Context) (*protocol.Update, error)
}

func newUpdateDeps() updateDeps {
	manager := service.Manager{Layout: service.DefaultLayout(), Cmd: service.ExecCommander{}}
	return updateDeps{
		goos:        runtime.GOOS,
		euid:        os.Geteuid(),
		layout:      manager.Layout,
		version:     version,
		now:         time.Now,
		releases:    &dist.Client{},
		busyRunners: agentBusyRunners,
		mkdirTemp:   func() (string, error) { return os.MkdirTemp("", "pochi-update-") },
		removeAll:   os.RemoveAll,
		output: func(ctx context.Context, argv []string) (string, error) {
			out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
			return string(out), err
		},
		runStep: func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.Stdout, cmd.Stderr = stdout, stderr
			return cmd.Run()
		},
		kickstart: func(ctx context.Context) error {
			out, err := exec.CommandContext(ctx, "/bin/launchctl", "kickstart", "system/"+service.UpdateLabel()).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		},
		jobStatus: func(ctx context.Context) (service.Status, error) {
			return manager.Status(ctx, service.UpdateLabel())
		},
		reregister: func(ctx context.Context) error {
			steps, err := manager.PlanReregister(ctx, service.UpdateLabel())
			if err != nil {
				return err
			}
			return manager.Apply(ctx, steps, io.Discard)
		},
		compat:      selfCompat(),
		lock:        flockFile,
		exists:      fileExists,
		agentUpdate: agentUpdateAt("http://" + defaultListen + "/v1/state"),
	}
}

// runUpdate は `pochi update` の入口。
func runUpdate(args []string, stdout, stderr io.Writer) int {
	return updateMain(context.Background(), newUpdateDeps(), args, stdout, stderr)
}

func updateMain(ctx context.Context, deps updateDeps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		w := stdout
		if len(args) == 0 {
			w = stderr
		}
		fmt.Fprint(w, updateUsage)
		if len(args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	sub, rest := args[0], args[1:]
	flags := flag.NewFlagSet("pochi update "+sub, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	if err := flags.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, updateUsage)
			return exitOK
		}
		return exitUsage
	}
	switch sub {
	case "status":
		if flags.NArg() > 0 {
			fmt.Fprintf(stderr, "pochi update status: 余分な引数 %q\n", flags.Args())
			return exitUsage
		}
		return updateStatus(ctx, deps, stdout, stderr)
	case "start":
		if flags.NArg() != 1 {
			fmt.Fprintf(stderr, "pochi update start: 版を 1 つ渡してください (例: v0.3.1)\n\n%s", updateUsage)
			return exitUsage
		}
		return updateStart(ctx, deps, flags.Arg(0), stdout, stderr)
	case "run":
		if flags.NArg() > 0 {
			fmt.Fprintf(stderr, "pochi update run: 余分な引数 %q\n", flags.Args())
			return exitUsage
		}
		return updateRun(ctx, deps, stdout, stderr)
	case "compat":
		// 隠しサブコマンド。新しい版へ移る前の版 (更新ジョブ・pochi setup) が、取り出したこの版に聞く (docs/decisions/0061)
		if flags.NArg() > 0 {
			fmt.Fprintf(stderr, "pochi update compat: 余分な引数 %q\n", flags.Args())
			return exitUsage
		}
		fmt.Fprintln(stdout, deps.compat)
		return exitOK
	}
	fmt.Fprintf(stderr, "pochi update: 未知のサブコマンド %q\n\n%s", sub, updateUsage)
	return exitUsage
}

// selfCompat は、この版が `pochi update compat` で名乗る手がかり (docs/decisions/0061)。
func selfCompat() selfupdate.Compat {
	return selfupdate.Compat{JobClean: slices.Clone(jobhook.AcceptedContracts)}
}

// safeDuringJobs は、取り出した版 bin が、ジョブの実行中に入れ替えてよい版かを聞く (docs/decisions/0061)。
// `update compat` を持たない版・読めない出力は、入れ替えてよいと名乗らない版として扱う。why は人が読む理由。
func safeDuringJobs(ctx context.Context, output func(context.Context, []string) (string, error), bin string, cur selfupdate.Compat) (safe bool, why string) {
	out, err := output(ctx, []string{bin, "update", "compat"})
	if err != nil {
		return false, "ジョブの実行中に入れてよいかを名乗らない版"
	}
	next, err := selfupdate.ParseCompat(out)
	if err != nil {
		return false, "ジョブの実行中に入れてよいかの名乗りを読めない版"
	}
	if !next.SafeDuringJobs(cur) {
		return false, fmt.Sprintf("job hooks の呼び出しの形が合わない版 (いまの版 %v、その版 %v)", cur.JobClean, next.JobClean)
	}
	return true, ""
}

// parseStartVersion は、`update start` の版を読む。sudoers の規則 (service.UpdateStartPattern) と同じく、v を付けた 3 桁だけを受け付ける。
func parseStartVersion(s string) (string, error) {
	v, ok := strings.CutPrefix(s, "v")
	if !ok || !dist.IsRelease(v) {
		return "", fmt.Errorf("版 %q を読めません (v を付けた 3 桁にする。例: v0.3.1)", s)
	}
	return v, nil
}

// updateStart は、要求を書いて更新ジョブの開始まで確かめる。取得も検証もしない (更新ジョブが行う)。
func updateStart(ctx context.Context, deps updateDeps, arg string, stdout, stderr io.Writer) int {
	target, err := parseStartVersion(arg)
	if err != nil {
		fmt.Fprintf(stderr, "pochi update start: %v\n", err)
		return exitUsage
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi update start: macOS でだけ使えます")
		return exitError
	}
	if deps.euid != 0 {
		fmt.Fprintln(stderr, "pochi update start: root で実行してください (sudo pochi update start …)")
		return exitError
	}
	req := selfupdate.Request{Version: target, RequestedAt: deps.now().UTC()}
	if err := selfupdate.WriteRequest(deps.layout.UpdateRequestPath(), req); err != nil {
		fmt.Fprintf(stderr, "pochi update start: %v\n", err)
		return exitError
	}
	kickErr := deps.kickstart(ctx)
	if kickErr == nil {
		err = waitUpdateStart(ctx, deps.layout.UpdateResultPath(), req)
	}
	if (kickErr != nil || err != nil) && ctx.Err() == nil && needsReregister(ctx, deps) {
		// launchd の登録が置き換える前の pochi を覚えていると、起動を拒まれ、起こし直すだけでは直らないことがある (#404・#427)。
		// 同じ要求のまま、登録を作り直して 1 回だけ起こす
		fmt.Fprintln(stderr, "更新ジョブが起動できなかったようなので、launchd に登録し直して 1 回だけ起こし直します")
		if regErr := reregisterUpdateJob(ctx, deps); regErr != nil {
			fmt.Fprintf(stderr, "更新ジョブを登録し直せません: %v\n", regErr)
		} else if kickErr = deps.kickstart(ctx); kickErr == nil {
			err = waitUpdateStart(ctx, deps.layout.UpdateResultPath(), req)
		}
	}
	if kickErr != nil {
		fmt.Fprintf(stderr, "pochi update start: 更新ジョブ (%s) を起こせません: %v\n更新ジョブが入っていなければ、sudo pochi setup で入れ直してください\n", service.UpdateLabel(), kickErr)
		return exitError
	}
	if err != nil {
		fmt.Fprintf(stderr, "pochi update start: v%s の更新ジョブの開始を確認できません: %v\n", target, err)
		if ctx.Err() == nil {
			showUpdateLaunchHint(ctx, deps, stderr)
		}
		fmt.Fprintln(stderr, "遅れて始まることがあります。pochi update status で今回の要求と最後の結果を確かめてください")
		return exitError
	}
	fmt.Fprintf(stdout, "v%s への更新ジョブが始まりました。結果は pochi update status で確かめられます\n", target)
	return exitOK
}

const updateStartTimeout = 5 * time.Second

// kickstart が成功しても、macOS が実行前に起動を拒むことがある (#372)。
// running を見逃すほど早く終わっても、今回の要求を読んだ記録があればよい。
func waitUpdateStart(ctx context.Context, path string, req selfupdate.Request) error {
	deadline := time.Now().Add(updateStartTimeout)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		res, ok, err := selfupdate.ReadResult(path)
		if err == nil && ok && !res.RequestedAt.IsZero() && res.Started(req) {
			return nil
		}
		if !time.Now().Before(deadline) {
			if err != nil {
				return err
			}
			return fmt.Errorf("%s 以内に今回の開始記録がありません", updateStartTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// needsReregister は、更新ジョブの launchd の登録を作り直すかを返す。起こせずに止まっているときと、
// 作り直しの途中で失敗して登録が外れたままのとき。動いているもの・起動の途中・管理者が止めたもの・分からないものには触らない。
func needsReregister(ctx context.Context, deps updateDeps) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	st, err := deps.jobStatus(ctx)
	return err == nil && (st.SpawnFailed || st.State == service.StateNotStarted)
}

// reregisterUpdateJob は、更新ジョブの登録を作り直す。登録を外すと動いているジョブも止まるので、
// その間は更新ジョブと同じ鍵を握り、遅れて始まった更新を途中で止めない。
func reregisterUpdateJob(ctx context.Context, deps updateDeps) error {
	unlock, ok, err := deps.lock(deps.layout.UpdateLockPath())
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("更新ジョブが動いています")
	}
	defer unlock()
	return deps.reregister(ctx)
}

// launchConstraintRejected は、launchd の前回の起動失敗が起動制約 (コード署名) によるものかを返す。
// 前回の終了理由は今回の要求と結び付けられないので、診断の補助にだけ使う。
func launchConstraintRejected(ctx context.Context, deps updateDeps) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	st, err := deps.jobStatus(ctx)
	return err == nil && st.SpawnFailure == "OS_REASON_CODESIGNING"
}

func showUpdateLaunchHint(ctx context.Context, deps updateDeps, w io.Writer) {
	if launchConstraintRejected(ctx, deps) {
		fmt.Fprintf(w, "  launchd の前回の起動失敗: OS_REASON_CODESIGNING (コード署名・起動制約)。今回の原因とは限りません。codesign --verify --strict %s と要求時刻のシステムログを確認してください\n", deps.layout.BinPath)
	}
}

// updateRun は更新ジョブの中身 (docs/decisions/0045 の「更新ジョブが行うこと」)。
// 結果は結果のファイルに書く。Applied・Deferred なら 0、Failed なら 1 で終わる (終了コードはログのためだけのもの)。
func updateRun(ctx context.Context, deps updateDeps, stdout, stderr io.Writer) int {
	if deps.euid != 0 {
		fmt.Fprintln(stderr, "pochi update run: root で実行してください")
		return exitError
	}
	l := deps.layout
	unlock, ok, err := deps.lock(l.UpdateLockPath())
	if err != nil {
		fmt.Fprintf(stderr, "pochi update run: %v\n", err)
		return exitError
	}
	if !ok {
		fmt.Fprintln(stdout, "pochi update run: 別の更新ジョブが動いているので、何もせずに終わります")
		return exitOK
	}
	defer unlock()

	req, err := selfupdate.ReadRequest(l.UpdateRequestPath())
	if err != nil {
		fmt.Fprintf(stderr, "pochi update run: 要求を読めません: %v\n", err)
		return exitError
	}
	prev, _, err := selfupdate.ReadResult(l.UpdateResultPath())
	if err != nil {
		// 壊れた結果は、無いものとして上書きする (回数は数え直しになる)
		fmt.Fprintf(stderr, "pochi update run: 前の結果を読めません (上書きします): %v\n", err)
	}
	res := selfupdate.Result{
		Target: req.Version, From: deps.version, Outcome: selfupdate.Running,
		RequestedAt: req.RequestedAt, StartedAt: deps.now().UTC(),
	}
	write := func() {
		if err := selfupdate.WriteResult(l.UpdateResultPath(), res); err != nil {
			fmt.Fprintf(stderr, "pochi update run: 結果を書けません: %v\n", err)
		}
	}
	// 回数は、同じ版で続けて失敗・見送りになった数。running のまま止まったものも 1 回と数える
	attempts := 0
	if prev.Target == req.Version && prev.Outcome != selfupdate.Applied {
		attempts = prev.Attempts
	}
	res.Attempts = attempts
	write()

	fmt.Fprintf(stdout, "== pochi update run: v%s へ (いまは %s) %s\n", req.Version, displayVersion(deps.version), res.StartedAt.Format(time.RFC3339))
	outcome, reason, detail := applyUpdate(ctx, deps, req.Version, stdout, stderr)
	res.Outcome, res.Reason, res.Detail = outcome, reason, oneLine(detail)
	res.FinishedAt = deps.now().UTC()
	if outcome == selfupdate.Applied {
		res.Attempts = 0
	} else {
		res.Attempts = attempts + 1
	}
	write()
	switch outcome {
	case selfupdate.Applied:
		fmt.Fprintf(stdout, "v%s が動いています\n", req.Version)
		return exitOK
	case selfupdate.Deferred:
		fmt.Fprintf(stdout, "見送りました (%s): %s\n", reason, res.Detail)
		return exitOK
	}
	fmt.Fprintf(stderr, "更新できませんでした (%s): %s\n", reason, res.Detail)
	return exitError
}

// applyUpdate は、target を取得して確かめ、置く。何を返しても、置かなかったか戻したなら、動いている版は変わっていない。
func applyUpdate(ctx context.Context, deps updateDeps, target string, stdout, stderr io.Writer) (selfupdate.Outcome, selfupdate.Reason, string) {
	failed := func(reason selfupdate.Reason, format string, a ...any) (selfupdate.Outcome, selfupdate.Reason, string) {
		return selfupdate.Failed, reason, fmt.Sprintf(format, a...)
	}
	if target == deps.version {
		return selfupdate.Applied, "", "もともとその版"
	}

	// 1. 取得元は dist が固定で持つ pochi のリリース。署名と SHA256SUMS を確かめてから取り出す
	// 配布物がそろっているか (Release.Check) は、Fetch が最初に確かめる
	rel, err := deps.releases.Tag(ctx, target)
	var bin string
	if err == nil {
		var dir string
		if dir, err = deps.mkdirTemp(); err != nil {
			return failed(selfupdate.ReasonUnavailable, "配布物を置く一時ディレクトリを作れない: %v", err)
		}
		defer deps.removeAll(dir)
		fmt.Fprintf(stdout, "v%s の配布物を取り、署名と %s を確かめます\n", target, dist.SumsName)
		bin, err = deps.releases.Fetch(ctx, rel, dir)
	}
	if err != nil {
		return failed(fetchReason(err), "%v", err)
	}

	// 2. 取り出したものが求めた版で、この Mac で動き、update を持つこと (持たない版へ移ると、自動更新で戻れなくなる)
	out, err := deps.output(ctx, []string{bin, "--version"})
	if err != nil {
		return failed(selfupdate.ReasonUnsupported, "取り出した v%s の pochi をこの Mac で起動できない: %v", target, err)
	}
	if got := strings.TrimSpace(out); got != "pochi "+target {
		return failed(selfupdate.ReasonBroken, "取り出した pochi の版が %q で、v%s ではない (配布物の取り違え)", got, target)
	}
	if _, err := deps.output(ctx, []string{bin, "update", "--help"}); err != nil {
		return failed(selfupdate.ReasonUnsupported, "v%s の pochi は自動更新 (pochi update) を持たないので移らない (移ると、この Mac は手でしか戻せない)", target)
	}

	// 3. install でできない移行が要る版 (旧構成など) は、ここで止まる (docs/decisions/0028)
	var errBuf bytes.Buffer
	if err := deps.runStep(ctx, []string{bin, "install", "--dry-run"}, stdout, io.MultiWriter(stderr, &errBuf)); err != nil {
		return failed(selfupdate.ReasonNeedsSetup, "v%s の pochi install --dry-run が止まった (この Mac で sudo pochi setup が要る): %s", target, lastLine(errBuf.String(), err))
	}

	// 4. ジョブの実行中に入れてよい版なら、ランナーが空くのを待たない (docs/decisions/0061)。
	// そうでない版は、置き換える直前に、ジョブを実行中のランナーが無いことを確かめ直す。確かめられなければ見送る
	if safe, why := safeDuringJobs(ctx, deps.output, bin, deps.compat); safe {
		fmt.Fprintf(stdout, "v%s は、ジョブの実行中でも止めずに入れられる版です (ランナーが空くのを待ちません)\n", target)
	} else {
		busy, err := deps.busyRunners(ctx)
		switch {
		case err != nil:
			return selfupdate.Deferred, selfupdate.ReasonBusy, fmt.Sprintf("%s で、エージェントの状態を読めないので、ジョブを実行中か確かめられない: %v", why, err)
		case len(busy) > 0:
			return selfupdate.Deferred, selfupdate.ReasonBusy, why + " で、ジョブを実行中のランナーがある: " + strings.Join(busy, ", ")
		}
	}

	// 5. 取り出した版の install が、置く・エージェントを起こし直す・確かめる・だめなら戻す (#124)
	fmt.Fprintf(stdout, "\n確かめました。v%s の pochi install で置きます\n", target)
	errBuf.Reset()
	installErr := deps.runStep(ctx, []string{bin, "install"}, stdout, io.MultiWriter(stderr, &errBuf))

	// 6. 置いた結果を、置き場のバイナリの版と更新中の印で見分ける
	l := deps.layout
	pending, perr := deps.exists(installPendingPath(l))
	now, verr := deps.output(ctx, []string{l.BinPath, "--version"})
	now = strings.TrimPrefix(strings.TrimSpace(now), "pochi ")
	switch {
	case installErr == nil && verr == nil && now == target && perr == nil && !pending:
		return selfupdate.Applied, "", ""
	case perr != nil || pending:
		return failed(selfupdate.ReasonStuck, "更新中の印 %s が残っている (エージェントが止まっていることがある。sudo pochi setup で直す): %s", installPendingPath(l), lastLine(errBuf.String(), installErr))
	case verr == nil && now == deps.version:
		return failed(selfupdate.ReasonRolledBack, "v%s のエージェントが動かず、v%s に戻した: %s", target, deps.version, lastLine(errBuf.String(), installErr))
	}
	return failed(selfupdate.ReasonStuck, "置いたあとの版が分からない (%q, %v): %s", now, verr, lastLine(errBuf.String(), installErr))
}

// fetchReason は、取得の誤りを結果の理由にする。
func fetchReason(err error) selfupdate.Reason {
	switch {
	case errors.Is(err, dist.ErrNotFound):
		return selfupdate.ReasonNotFound
	case errors.Is(err, dist.ErrBroken):
		return selfupdate.ReasonBroken
	}
	// GitHub に届かない・想定外の応答は、待てば通りうるものとして扱う
	return selfupdate.ReasonUnavailable
}

// lastLine は、出力の最後の空でない行を返す。無ければ err を文にする。
func lastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// oneLine は、結果に残す detail を 1 行の、長さの上限までの文にする (制御文字は空白に替える)。
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > updateDetailMax {
		s = string(r[:updateDetailMax]) + "…"
	}
	return s
}

// updateStatus は、最後の要求と結果を表示する。
func updateStatus(ctx context.Context, deps updateDeps, stdout, stderr io.Writer) int {
	l := deps.layout
	fmt.Fprintf(stdout, "この pochi の版: %s\n", displayVersion(deps.version))
	u, agentErr := deps.agentUpdate(ctx)
	switch {
	case agentErr != nil:
		fmt.Fprintf(stdout, "エージェント: 状態を読めません (動いていないかもしれません): %v\n", agentErr)
	case u == nil:
		fmt.Fprintln(stdout, "エージェント: 更新情報がありません。起動直後なら、少し待ってからもう一度確認してください")
	default:
		fmt.Fprintf(stdout, "エージェント: %s。%s\n", updateModeText(u), updateStatusText(u.Status))
	}
	res, ok, err := selfupdate.ReadResult(l.UpdateResultPath())
	if err != nil {
		fmt.Fprintf(stderr, "pochi update status: %v\n", err)
		return exitError
	}
	if req, err := selfupdate.ReadRequest(l.UpdateRequestPath()); err == nil && (!ok || !res.Started(req)) {
		fmt.Fprintf(stdout, "要求: v%s (%s。更新ジョブがまだ結果を書いていない)\n", req.Version, req.RequestedAt.Local().Format(time.DateTime))
		if deps.now().Sub(req.RequestedAt) >= updateStartTimeout {
			showUpdateLaunchHint(ctx, deps, stdout)
		}
	}
	if !ok {
		fmt.Fprintln(stdout, "結果: まだ更新したことがありません (設定リポジトリの pochi.yaml の update.version で版を選ぶ)")
		return exitOK
	}
	fmt.Fprintf(stdout, "最後の結果: v%s へ %s", res.Target, outcomeText(res.Outcome))
	if res.Reason != "" {
		fmt.Fprintf(stdout, " (%s)", res.Reason)
	}
	fmt.Fprintf(stdout, "。%s から。開始 %s", displayVersion(res.From), res.StartedAt.Local().Format(time.DateTime))
	if !res.FinishedAt.IsZero() {
		fmt.Fprintf(stdout, "、終了 %s", res.FinishedAt.Local().Format(time.DateTime))
	}
	fmt.Fprintln(stdout)
	if res.Detail != "" {
		fmt.Fprintf(stdout, "  %s\n", res.Detail)
	}
	if res.Attempts > 0 {
		fmt.Fprintf(stdout, "  同じ版で続けて %d 回\n", res.Attempts)
	}
	if res.Outcome != selfupdate.Failed && res.Outcome != selfupdate.Deferred {
		return exitOK
	}
	if agentErr != nil {
		u = nil
	}
	switch superseded := supersededText(u, res.Target); {
	case superseded != "":
		fmt.Fprintln(stdout, superseded)
	case res.Outcome == selfupdate.Failed && !res.Reason.Retryable():
		fmt.Fprintf(stdout, "この版はもう自動では試しません。設定で別の版を選ぶか、この Mac で sudo pochi setup を実行してください。ログ: %s\n", l.LogPath(service.UpdateLabel()))
	// 手動で要求した版の失敗も残るので、結果だけでは再要求するか分からない (#349)。
	case u != nil && u.Target != nil && *u.Target == res.Target && u.Status == protocol.UpdateWaiting:
		fmt.Fprintln(stdout, "時間をおいて、エージェントがもう一度要求します")
	}
	return exitOK
}

// supersededText は、手動設定か、結果の版がいまの対象と違うときに、その版をもう要求しないことを案内する (#297)。
func supersededText(u *protocol.Update, target string) string {
	switch {
	case u == nil:
		return ""
	case u.Mode == protocol.UpdateManual:
		return "設定で自動の更新をやめたので、この結果の版はもう要求しません"
	case u.Target != nil && *u.Target != target:
		return "いまの対象は v" + *u.Target + " なので、この結果の版はもう要求しません"
	}
	return ""
}

// updateModeText は、設定で選んだ更新のしかたを人が読む形にする。
func updateModeText(u *protocol.Update) string {
	switch u.Mode {
	case protocol.UpdatePinned:
		if u.Target != nil {
			return "設定で v" + *u.Target + " に固定"
		}
	case protocol.UpdateLatest:
		if u.Target != nil {
			return "設定で最新に追従 (いまの最新は v" + *u.Target + ")"
		}
		return "設定で最新に追従 (最新の版をまだ調べられていない)"
	case protocol.UpdateManual:
		return "手動 (設定リポジトリの pochi.yaml に update.version が無いか manual)"
	}
	return string(u.Mode)
}

// updateStatusText は、エージェントがいま更新をどう扱っているかを人が読む形にする。
func updateStatusText(s protocol.UpdateStatus) string {
	switch s {
	case protocol.UpdateIdle:
		return "することはありません"
	case protocol.UpdateWaiting:
		return "ジョブを実行中のランナーが空くか、やり直しの待ち時間が過ぎるのを待っています"
	case protocol.UpdateApplying:
		return "更新を要求しました。更新ジョブの結果を待っています"
	case protocol.UpdateHeld:
		return "この版では自動で更新しません (下の結果か、適用したあと手で前の版に戻したこと、手元でビルドした pochi であることのどれかが理由です)"
	case protocol.UpdateUnknown:
		return "適用する版か前の結果がまだ分かりません"
	}
	return string(s)
}

func outcomeText(o selfupdate.Outcome) string {
	switch o {
	case selfupdate.Running:
		return "更新中"
	case selfupdate.Applied:
		return "適用済み"
	case selfupdate.Deferred:
		return "見送り"
	case selfupdate.Failed:
		return "失敗"
	}
	return string(o)
}

// flockFile は path を作って排他ロックを握る。ほかが握っていれば ok が false。
func flockFile(path string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, fmt.Errorf("ロック %s を開けない: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("ロック %s を握れない: %w", path, err)
	}
	return func() { f.Close() }, true, nil
}

// fileExists は path があるかを返す。確かめられなければ誤り。
func fileExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, err
}

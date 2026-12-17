package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/selfupdate"
	"github.com/shinyaoguri/pochi/internal/server"
)

// setupReleases は、`pochi setup` が GitHub Releases の配布物を調べて取るところ (dist.Client)。テストで差し替える。
type setupReleases interface {
	Latest(ctx context.Context) (dist.Release, error)
	Tag(ctx context.Context, version string) (dist.Release, error)
	Fetch(ctx context.Context, rel dist.Release, dir string) (string, error)
}

// setupFetchDeps は、取得の段 (setup 0) がマシンに触るところ。
type setupFetchDeps struct {
	// version は、いま動いている pochi の版 (main.version)。
	version  string
	releases setupReleases
	// busyRunners は、エージェントの状態でジョブを実行しているランナーの名前を返す。読めなければ誤り。
	busyRunners func(ctx context.Context) ([]string, error)
	// compat は、この版が名乗る、ジョブの実行中に入れ替えてよいかの手がかり (updateDeps の同名のもの。docs/decisions/0061)。
	compat selfupdate.Compat
	// mkdirTemp は、取得した配布物を置く、ほかのユーザーが書けない空のディレクトリを作る。
	mkdirTemp func() (string, error)
	removeAll func(path string) error
	// output は argv を実行し、標準出力を返す (取り出した pochi の版と、setup があるかを確かめる)。
	output func(ctx context.Context, argv []string) (string, error)
	// runBinary は argv を root のまま子プロセスとして実行し、入出力をつなぐ (引き継いだ版の setup を起こす)。
	runBinary func(ctx context.Context, argv []string, stdout, stderr io.Writer) error
}

func newSetupFetchDeps() setupFetchDeps {
	return setupFetchDeps{
		version:     version,
		releases:    &dist.Client{},
		busyRunners: agentBusyRunners,
		compat:      selfCompat(),
		mkdirTemp:   func() (string, error) { return os.MkdirTemp("", "pochi-setup-") },
		removeAll:   os.RemoveAll,
		output: func(ctx context.Context, argv []string) (string, error) {
			out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
			return string(out), err
		},
		runBinary: runInteractive,
	}
}

// agentBusyRunners は、この Mac のエージェントの状態 (/v1/state) で、ジョブを実行しているランナーの名前を返す。
// エージェントに届かない・読めないときは誤り (ジョブを実行中かは分からない)。
// 取得の段 (setupFetch) の早めの確認と、更新ジョブ (pochi update run) が使う。ランナーを入れ直す直前 (init の 6 の段) は、
// 表示の busy だけでは足りないので agentRunnerActivity を使う (#248)。
func agentBusyRunners(ctx context.Context) ([]string, error) {
	return agentBusyRunnersAt("http://" + defaultListen + "/v1/state")(ctx)
}

// agentBusyRunnersAt は、url の状態の配信 (/v1/state) を読み、ジョブを実行しているランナーの名前を返す関数を作る。
// テストは、偽の配信を指して、応答のデコードから名前の抽出までを通す (#173)。
func agentBusyRunnersAt(url string) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		client := &http.Client{Timeout: 2 * time.Second}
		snap, err := fetchSnapshot(ctx, client, url)
		if err != nil {
			return nil, err
		}
		return busyRunnerNames(snap), nil
	}
}

// errActivityUnsupported は、エージェントがランナーの判定 (server.ActivityPath) を返さないこと (判定を知らない古い版)。
// 配線の無いエージェントは、判定を返さずに unknown と答える。
var errActivityUnsupported = errors.New("エージェントがランナーの判定を返さない (判定を知らない古い版)")

// agentRunnerActivity は、この Mac のエージェントに、names のランナーがジョブを実行中かを問い合わせる (#248)。
// 返す判定は設定の同期がランナーを外すときと同じもの ("busy"・"idle"・"unknown")。応答に無い名前は map に入らない。
// エージェントに届かない・読めないときは誤り。判定を返さない版なら errActivityUnsupported を包んだ誤り。
func agentRunnerActivity(ctx context.Context, names []string) (map[string]string, error) {
	return agentRunnerActivityAt("http://"+defaultListen+server.ActivityPath)(ctx, names)
}

// agentRunnerActivityAt は、base (server.ActivityPath を指す URL) に問い合わせる関数を作る。テストは偽の配信と本物の配信を指す。
func agentRunnerActivityAt(base string) func(ctx context.Context, names []string) (map[string]string, error) {
	return func(ctx context.Context, names []string) (map[string]string, error) {
		q := url.Values{"runner": names}
		target := base + "?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errActivityUnsupported
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s が %s を返した", base, resp.Status)
		}
		var body server.ActivityResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
			return nil, fmt.Errorf("%s の本文を読めない: %w", base, err)
		}
		got := map[string]string{}
		for _, r := range body.Runners {
			got[r.Name] = r.Activity
		}
		return got, nil
	}
}

// busyRunnerNames は、snapshot でジョブを実行しているランナーの名前を返す。
func busyRunnerNames(snap *protocol.Snapshot) []string {
	var names []string
	for _, r := range snap.Runners {
		if r.Status == protocol.RunnerBusy {
			names = append(names, r.Name)
		}
	}
	return names
}

// setupFetchRequest は、取得の段が受け取るもの。
type setupFetchRequest struct {
	// pin は --version (空なら最新)。allowDowngrade は --allow-downgrade。
	pin            string
	allowDowngrade bool
	// apply は、実際に変えるか (false なら --dry-run か sudo なしで、計画を見せるだけ)。dryRun は --dry-run が付いたか。
	apply  bool
	dryRun bool
	// initialized は、マシン側の設定があるか (導入済みか)。
	initialized bool
	// flags は、setup が受け取ったフラグ (引き継ぐときに、そのまま渡す)。
	flags *flag.FlagSet
	// admin は、sudo を付けずに打たれたときの案内に使う (setupDeps.admin)。
	admin adminCheck
}

// setupFetch は取得の段 (docs/decisions/0039 の「版の選び方」)。何かを変える前に行う。
//
// 適用する版がいまの版と同じなら done = false を返し、呼ぶ側は続けて 1/3 からを行う。
// 違う版なら、その版の配布物を取って確かめ、その版の `pochi setup` に引き継いで、done = true とその終了コードを返す。
// 止まるとき (下げる操作・ジョブ中・取得の失敗) も done = true で、動いている版と設定は変えていない。
func setupFetch(ctx context.Context, deps setupFetchDeps, req setupFetchRequest, stdout, stderr io.Writer) (done bool, code int) {
	fail := func(format string, a ...any) (bool, int) {
		fmt.Fprintf(stderr, "pochi setup: "+format+"\n", a...)
		return true, exitError
	}
	current := deps.version
	release := dist.IsRelease(current)

	var target string
	if req.pin != "" {
		v, err := dist.ParseVersion(req.pin)
		if err != nil {
			fmt.Fprintf(stderr, "pochi setup: --version: %v\n", err)
			return true, exitUsage
		}
		target = v
	} else if !release {
		fmt.Fprintf(stdout, "== setup 0. 版を確かめる\nこの pochi は手元でビルドした版 (%s) なので、配布物を取らずにこの版を置きます (リリースの版にするなら --version を付ける)\n\n", current)
		return false, exitOK
	}
	if target == current {
		return false, exitOK
	}

	fmt.Fprintln(stdout, "== setup 0. 版を確かめる")
	var rel dist.Release
	var err error
	if target == "" {
		rel, err = deps.releases.Latest(ctx)
	} else {
		rel, err = deps.releases.Tag(ctx, target)
	}
	if err != nil {
		return fail("%s", fetchFailure(err, current, release))
	}
	target = rel.Version
	if target == current {
		fmt.Fprintf(stdout, "いまの版 v%s が最新です\n\n", current)
		return false, exitOK
	}
	if release {
		older, err := dist.Older(target, current)
		if err != nil {
			return fail("%v", err)
		}
		if older && !req.allowDowngrade {
			return fail("v%s はいまの版 v%s より古いので止めました。何も変えていません。古い版へ戻すなら --allow-downgrade を付けてください", target, current)
		}
	}
	if err := rel.Check(); err != nil {
		return fail("%s", fetchFailure(err, current, release))
	}
	fmt.Fprintf(stdout, "いまの版は %s、適用する版は v%s です\n", displayVersion(current), target)

	if !req.apply {
		fmt.Fprintf(stdout, "v%s の配布物と %s を GitHub Releases から取って確かめ、その版の pochi setup に引き継ぎます。\n続きの計画は、引き継いだ版が表示します\n", target, dist.SumsName)
		if req.dryRun {
			return true, exitOK
		}
		printNeedRoot(stderr, "pochi setup", "上の内容", req.admin)
		return true, exitError
	}

	dir, err := deps.mkdirTemp()
	if err != nil {
		return fail("配布物を置く一時ディレクトリを作れません: %v", err)
	}
	defer deps.removeAll(dir)
	fmt.Fprintf(stdout, "v%s の配布物を取得して、%s と照合します\n", target, dist.SumsName)
	bin, err := deps.releases.Fetch(ctx, rel, dir)
	if err != nil {
		return fail("%s", fetchFailure(err, current, release))
	}
	// 取り出したものが求めた版で、この Mac で動き、setup を持つかを確かめる (起動できないのは GitHub の障害ではない)
	out, err := deps.output(ctx, []string{bin, "--version"})
	if err != nil {
		return fail("取り出した v%s の pochi をこの Mac で起動できません (%v)。何も変えていません", target, err)
	}
	if got := strings.TrimSpace(out); got != "pochi "+target {
		return fail("取り出した pochi の版が %q で、v%s ではありません (配布物の取り違え)。何も変えていません", got, target)
	}
	if _, err := deps.output(ctx, []string{bin, "setup", "--help"}); err != nil {
		return fail(`v%s の pochi には setup が無いので、setup では移れません。何も変えていません。
その版へ戻すなら、その版の配布物を展開して sudo ./pochi install で置き、sudo pochi init --org <org> をやり直してください`, target)
	}

	// ジョブの実行中に入れてよい版なら、ランナーが空くのを待たない (docs/decisions/0061)。ランナーの LaunchDaemon の入れ直しが要るときは、
	// 引き継いだ版の init の 6 の段が、ジョブを実行中のランナーだけ入れ直しを見送る (同じ版の setup と同じ。#152)。
	// 入れてよいと名乗らない版は、今までどおり、ジョブを実行中のランナーがあれば何も変えずに止まる
	if safe, why := safeDuringJobs(ctx, deps.output, bin, deps.compat); safe {
		fmt.Fprintf(stdout, "v%s は、ジョブの実行中でも止めずに入れられる版です (ランナーを入れ直すときは、ジョブを実行中のものを見送ります)\n", target)
	} else if busy, err := deps.busyRunners(ctx); err != nil {
		if req.initialized {
			fmt.Fprintf(stdout, "エージェントの状態を読めないので、ジョブを実行中のランナーがあるかは確かめていません (%v)\n", err)
		}
	} else if len(busy) > 0 {
		return fail("v%s は%sで、ジョブを実行中のランナーがあるので、更新を止めました (%s)。何も変えていません。ジョブが終わってから、同じコマンドをやり直してください", target, why, strings.Join(busy, ", "))
	}

	argv := append([]string{bin}, handoffArgs(req.flags, target)...)
	fmt.Fprintf(stdout, "確かめました。v%s の pochi setup に引き継ぎます\n\n", target)
	if err := deps.runBinary(ctx, argv, stdout, stderr); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return true, exit.ExitCode()
		}
		return fail("v%s の pochi setup を起こせません: %v", target, err)
	}
	return true, exitOK
}

// handoffArgs は、引き継ぐ版の pochi setup に渡す引数を返す。受け取ったフラグをそのまま渡し、--version だけを決めた版にする。
// 引き継いだ版は「自分と同じ版」になるので、もう一度取りには行かない。
func handoffArgs(flags *flag.FlagSet, target string) []string {
	args := []string{"setup"}
	flags.Visit(func(f *flag.Flag) {
		if f.Name != "version" {
			args = append(args, "--"+f.Name+"="+f.Value.String())
		}
	})
	return append(args, "--version=v"+target)
}

// fetchFailure は、取得の失敗を、利用者が次に何をすればよいかの分かる文にする。
func fetchFailure(err error, current string, release bool) string {
	keep := ""
	if release {
		keep = fmt.Sprintf("いまの版のまま直す・確かめるなら --version v%s を付けてください (GitHub から取りません)。", current)
	}
	switch {
	case errors.Is(err, dist.ErrUnavailable):
		return fmt.Sprintf("GitHub に届かないか、GitHub が一時的に応答しません (%v)。何も変えていません。\n時間をおいて同じコマンドをやり直してください。%s", err, keep)
	case errors.Is(err, dist.ErrNotFound):
		return fmt.Sprintf("求めた版のリリースか配布物がありません (%v)。何も変えていません。\n版は https://github.com/%s/releases で確かめられます (setup より前の古いリリースには、この Mac 向けの %s がありません)", err, dist.Repo, dist.ArchiveName)
	case errors.Is(err, dist.ErrBroken):
		return fmt.Sprintf("取得した配布物を確かめられません (%v)。何も変えていません。\n転送で壊れたか、配布物が取り違えられているか、署名がこの pochi の信頼する鍵のものではありません。やり直しても同じなら、リリースを確かめてください。%s", err, keep)
	default:
		return fmt.Sprintf("配布物を取得できません (%v)。何も変えていません。%s", err, keep)
	}
}

// displayVersion は、版を表示用にする (リリースの版には v を付ける)。
func displayVersion(v string) string {
	if dist.IsRelease(v) {
		return "v" + v
	}
	return v + " (手元でビルドした版)"
}

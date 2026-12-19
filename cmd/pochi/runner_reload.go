package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/maintenance"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// LaunchDaemon の定義が変わったランナーを、実行中のジョブを止めずに入れ直す (docs/decisions/0314)。
//
// `pochi init` の 6 の段 (root) が、ランナーを半数以下の組に分け、組ごとに「受付を止めて空くのを待つ → 入れ直す →
// つながったら受付を戻す」を進める。GitHub と記録に触る部分は、隠しサブコマンド runner-reload を _pochi として起こす。

// runnerReloadCommand は、隠しサブコマンドの名前。root の init だけが起こす。sudoers には載せない (エージェントからは呼べない)。
const runnerReloadCommand = "runner-reload"

const (
	// reloadOnlineTimeout は、入れ直したランナーが GitHub につながるのを待つ上限。
	reloadOnlineTimeout = 2 * time.Minute
	// reloadResumeTimeout は、つながるのを待って受付を戻す段の上限。reloadOnlineTimeout に、group を戻す問い合わせの分を足す。
	reloadResumeTimeout = reloadOnlineTimeout + 2*time.Minute
)

// minDrainTimeout は、空いたと確かめるのに最低限かかる時間。これより短い期限では、いつまでも入れ直せない。
const minDrainTimeout = maintenance.Quiet + 2*maintenance.PollInterval

// runRunnerReload は `pochi runner-reload` の入口。
func runRunnerReload(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return runnerReloadMain(ctx, newMaintenanceDeps(), args, stdout, stderr)
}

// runnerReloadMain は、隠しユーザーとして行う段。
//
//	prepare <名前>...                  受付を止められるかを確かめる (group が無ければ作る)
//	drain --timeout <時間> <名前>...   受付を止め、空くのを待つ
//	resume                             つながるのを待って、受付を戻す (つながらなくても戻す)
//	restore                            受付を戻す
func runnerReloadMain(ctx context.Context, deps maintenanceDeps, args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi %s: %v\n", runnerReloadCommand, err)
		return exitError
	}
	if len(args) == 0 {
		return exitUsage
	}
	verb := args[0]
	flags := flag.NewFlagSet("pochi "+runnerReloadCommand+" "+verb, flag.ContinueOnError)
	flags.SetOutput(stderr)
	var timeout time.Duration
	named := false
	switch verb {
	case "prepare":
		named = true
	case "drain":
		named = true
		flags.DurationVar(&timeout, "timeout", defaultMaintenanceTimeout, "")
	case "resume", "restore":
	default:
		fmt.Fprintf(stderr, "pochi %s: 未知の操作 %q\n", runnerReloadCommand, verb)
		return exitUsage
	}
	if err := flags.Parse(args[1:]); err != nil {
		return exitUsage
	}
	// 名前が無いと「全部」の意味になるので、省かせない
	if named != (flags.NArg() > 0) {
		fmt.Fprintf(stderr, "pochi %s %s: ランナーの名前の渡し方が違います\n", runnerReloadCommand, verb)
		return exitUsage
	}
	c := &maintenanceCmd{deps: deps, verb: verb, layout: deps.service.Layout, stdout: stdout, stderr: stderr}
	who, err := deps.username()
	if err != nil {
		return fail(err)
	}
	if who != c.layout.User {
		return fail(fmt.Errorf("%s としてだけ動きます (sudo pochi setup が起こします)", c.layout.User))
	}
	release, err := deps.lock(c.layout.InitStageLockFile)
	if errors.Is(err, errInitBusy) {
		return fail(fmt.Errorf("前に始めた pochi setup・init・maintenance の段が、%s としてまだ動いています。終わるのを待ってください", c.layout.User))
	}
	if err != nil {
		return fail(err)
	}
	defer release()

	names := flags.Args()
	s, err := c.session(ctx, c.layout.ReloadFile, names)
	if err != nil {
		return fail(err)
	}
	if len(names) > 0 {
		// ほかの枠はジョブを続けているので、対象のランナーのプロセスだけを見る
		s.Working = func(ctx context.Context) (bool, error) {
			all, err := deps.local()
			if err != nil {
				return false, err
			}
			return runnerJobProcess(ctx, deps.service.Cmd, c.layout.RunnerUser, all, names)
		}
	}
	switch verb {
	case "prepare":
		err = s.Prepare(ctx)
	case "drain":
		err = s.Drain(ctx, timeout)
	case "resume":
		err = s.WaitOnline(ctx, reloadOnlineTimeout)
		// つながらなくても、途中で止められても、受付は戻す。止めたままにすると、あとでつながってもジョブが来ない
		err = errors.Join(err, s.Restore(context.WithoutCancel(ctx)))
	case "restore":
		err = s.Restore(ctx)
	}
	if err != nil {
		return fail(err)
	}
	return exitOK
}

// psPath は、ジョブのプロセスがどのランナーのものかを調べるコマンド。
const psPath = "/bin/ps"

// runnerJobProcess は、names のランナーのどれかで、ジョブを動かすプロセス (Runner.Worker) が動いているかを返す。
// all は、この Mac のランナー全部。
//
// ランナーは、自分のディレクトリの下の Runner.Worker を起こすので、コマンドラインの場所で見分ける。
// names に無いランナーのものだと分かったプロセスだけを除き、どのランナーのものか分からなければ「動いている」とする
// (見落とすと、実行中のジョブを止めてしまうため)。
func runnerJobProcess(ctx context.Context, cmd service.Commander, username string, all []runner.Instance, names []string) (bool, error) {
	working, err := jobProcess(ctx, cmd, username)
	if err != nil || !working {
		return false, err
	}
	out, err := cmd.Run(ctx, []string{psPath, "-ww", "-U", username, "-o", "ucomm=,args="})
	if err != nil {
		return false, fmt.Errorf("ジョブのプロセスがどのランナーのものかを確かめられない: %w", err)
	}
	for line := range strings.Lines(string(out)) {
		comm, args, _ := strings.Cut(strings.TrimSpace(line), " ")
		if comm != "Runner.Worker" {
			continue
		}
		path := strings.TrimPrefix(strings.TrimSpace(args), "/private") // /var は /private/var へのリンク
		other := slices.ContainsFunc(all, func(inst runner.Instance) bool {
			return !containsName(names, inst.Name) && inst.Dir != "" && strings.HasPrefix(path, strings.TrimPrefix(inst.Dir, "/private")+"/")
		})
		if !other {
			return true, nil
		}
	}
	return false, nil
}

func containsName(names []string, name string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

// maxReloading は、同時に受付を止めてよいランナーの数を返す。total は登録済みの枠の数、down はそのうち、すでに動いていないもの。
// 受け付ける枠を半数以上残す。1 枠しか無い (か、すでに半数が動いていない) ときも、1 つずつ進める。
func maxReloading(total, down int) int {
	return max(1, total/2-down)
}

// asReloadUser は、runner-reload の段を隠しユーザーとして起こす。
func (c *initCmd) asReloadUser(ctx context.Context, args ...string) error {
	bin, err := c.deps.executable()
	if err != nil {
		return fmt.Errorf("pochi 自身の場所が分からない: %w", err)
	}
	return c.deps.runAs(ctx, c.layout.User, append([]string{bin, runnerReloadCommand}, args...), c.stdout, c.stderr)
}

// restoreReload は、入れ直しの途中で止まった前の setup が、受付を止めたままにしたランナーを戻す。記録が無ければ何もしない。
func (c *initCmd) restoreReload(ctx context.Context) error {
	active, err := maintenance.Active(c.layout.ReloadFile)
	switch {
	case err != nil:
		return fmt.Errorf("%w。\nsudo rm %s で消し、sudo pochi maintenance off で受付を戻してから、やり直してください", err, c.layout.ReloadFile)
	case !active:
		return nil
	}
	fmt.Fprintln(c.stdout, "\n== 前の入れ直しが途中で止まっているので、止めたままの受付を元に戻す")
	if err := c.asReloadUser(ctx, "restore"); err != nil {
		return fmt.Errorf("受付を元に戻せませんでした (%w)。上の表示に従って直してから、同じコマンドをやり直してください", err)
	}
	return nil
}

// canDrain は、names のランナーの受付を止めてから入れ直せるかを確かめる。使えない organization (runner group を足せない
// プランなど) では false を返し、呼んだ側は、いま空いているランナーだけを入れ直す。
func (c *initCmd) canDrain(ctx context.Context, names []string) bool {
	if len(names) == 0 || c.o.wait == 0 {
		return false
	}
	if err := c.asReloadUser(ctx, append([]string{"prepare"}, names...)...); err != nil {
		fmt.Fprintf(c.stderr, "注意: 新しいジョブの受付を止められない (%v) ので、完走を待てません。いまジョブを実行していないランナーだけを入れ直します\n", err)
		return false
	}
	return true
}

// idleFirst は、names を、エージェントがジョブを実行していないと答えたものから並べる。早く済む組を先に進めるためだけに使うので、
// 問い合わせられなければ元の順のまま (空いているかは、受付を止めてから確かめる)。
func (c *initCmd) idleFirst(ctx context.Context, names []string) []string {
	holds := askActivity(ctx, c.deps.runnerActivity, names)
	var idle, rest []string
	for _, name := range names {
		if slices.Contains(holds.busy, name) || slices.Contains(holds.unknown, name) {
			rest = append(rest, name)
		} else {
			idle = append(idle, name)
		}
	}
	return append(idle, rest...)
}

// rollRunners は、names のランナーを、受付を止めて空いたものから組ごとに入れ直す。実行中のジョブは止めない。
// 途中で進めなくなれば、止めていた受付を戻し、残ったランナーを示して終わる。
func (c *initCmd) rollRunners(ctx context.Context, names []string) int {
	total, limit, err := c.batchLimit(ctx)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "\n== 実行中のジョブを止めずに、ランナーを %d 台ずつ入れ直す (%s)\n", limit, strings.Join(names, ", "))
	if total == 1 {
		fmt.Fprintln(c.stdout, "枠が 1 つなので、受付を再開するまで、この Mac は新しいジョブを受け取りません")
	}
	deadline := c.deps.now().Add(c.o.wait)
	for len(names) > 0 {
		batch := names[:min(limit, len(names))]
		err := ctx.Err() // 前の組を済ませる間に止められていれば、次の組の受付は止めない
		if err == nil {
			err = c.reloadBatch(ctx, batch, deadline)
		}
		if err != nil {
			fmt.Fprintf(c.stderr, `
pochi init: ランナーの入れ直しを途中で止めました: %v
まだ済んでいないか、確かめられていないランナー: %s
実行中のジョブは止めていません。ほかの段は済んでいます。sudo pochi setup をやり直すと、残りから続けます。
`, err, strings.Join(names, ", "))
			if active, _ := maintenance.Active(c.layout.ReloadFile); active {
				fmt.Fprintln(c.stderr, "受付を止めたままのランナーがあります。sudo pochi setup のやり直しが、最初に元へ戻します")
			}
			return exitError
		}
		names = names[len(batch):]
	}
	return exitOK
}

// batchLimit は、登録済みの枠の数と、動いていない枠の数から決めた 1 組の上限を返す。
func (c *initCmd) batchLimit(ctx context.Context) (total, limit int, err error) {
	list, err := c.deps.local.List()
	if err != nil {
		return 0, 0, err
	}
	down := 0
	for _, inst := range list {
		if !inst.Registered {
			continue
		}
		total++
		label, err := service.RunnerLabel(inst.Name)
		if err != nil {
			return 0, 0, err
		}
		st, err := c.deps.service.Status(ctx, label)
		if err != nil {
			return 0, 0, err
		}
		switch st.State {
		case service.StateStopped, service.StateNotStarted, service.StateNotInstalled:
			down++
		}
	}
	return total, maxReloading(total, down), nil
}

// reloadBatch は、1 組の受付を止め、空いたら入れ直し、つながったら受付を戻す。
// 誤りで戻るときも、受付は戻してある (戻せなければ記録が残る)。
func (c *initCmd) reloadBatch(ctx context.Context, batch []string, deadline time.Time) error {
	left := deadline.Sub(c.deps.now()).Truncate(time.Second)
	if left < minDrainTimeout {
		return fmt.Errorf("待つ上限 (--wait %s) に達しました", c.o.wait)
	}
	// 受付を止めたあとは、Ctrl-C でも元に戻してから終わる
	release := func(cause error) error {
		if active, _ := maintenance.Active(c.layout.ReloadFile); !active {
			return cause
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reloadResumeTimeout)
		defer cancel()
		return errors.Join(cause, c.asReloadUser(ctx, "restore"))
	}
	if err := c.asReloadUser(ctx, append([]string{"drain", "--timeout", left.String()}, batch...)...); err != nil {
		return release(fmt.Errorf("%s が空いたと確かめられませんでした (%w)", strings.Join(batch, ", "), err))
	}
	// 止める直前に、ジョブのプロセスが無いことをもう一度見る
	all, err := c.deps.local.List()
	if err != nil {
		return release(err)
	}
	working, err := runnerJobProcess(ctx, c.deps.service.Cmd, c.layout.RunnerUser, all, batch)
	if err != nil {
		return release(err)
	}
	if working {
		return release(errors.New("ジョブのプロセス (Runner.Worker) が動いています"))
	}
	// 待っている間に変わったことがあるので、操作は入れ直す直前に組み立てる
	plan, err := c.planServices(ctx, io.Discard)
	if err != nil {
		return release(err)
	}
	if err := ctx.Err(); err != nil {
		return release(err)
	}
	// launchd から外して登録し直すまでの間で、止めない
	apply := context.WithoutCancel(ctx)
	for _, r := range plan.runners {
		if !r.reload || !containsName(batch, r.name) {
			continue
		}
		if err := c.deps.service.Apply(apply, r.steps, c.stdout); err != nil {
			return release(fmt.Errorf("%s を入れ直せませんでした: %w", r.name, err))
		}
	}
	resume, cancel := context.WithTimeout(apply, reloadResumeTimeout)
	defer cancel()
	if err := c.asReloadUser(resume, "resume"); err != nil {
		return release(fmt.Errorf("入れ直した %s が受付を再開したと確かめられませんでした (%w)", strings.Join(batch, ", "), err))
	}
	fmt.Fprintf(c.stdout, "%s を入れ直し、受付を再開しました\n", strings.Join(batch, ", "))
	return nil
}

// session は、隠しユーザーとして、休止の Session を開く。names が空なら、この Mac のランナー全部。
func (c *maintenanceCmd) session(ctx context.Context, path string, names []string) (*maintenance.Session, error) {
	m, err := machine.Load(c.layout.MachineFile)
	if err != nil {
		return nil, err
	}
	gh, err := c.deps.github(ctx, m)
	if err != nil {
		return nil, fmt.Errorf("GitHub に問い合わせられない: %w", err)
	}
	return &maintenance.Session{
		Path: path, Names: names, Org: m.Org, GitHub: gh, Local: c.deps.local,
		Stopped: func(ctx context.Context, name string) (bool, error) {
			st, err := c.serviceState(ctx, name)
			return st == service.StateStopped, err
		},
		Working: func(ctx context.Context) (bool, error) {
			return jobProcess(ctx, c.deps.service.Cmd, c.layout.RunnerUser)
		},
		Now: c.deps.now, Sleep: c.deps.sleep,
		Printf: func(format string, args ...any) {
			fmt.Fprintf(c.stdout, "%s  %s\n", c.deps.now().Local().Format("15:04:05"), fmt.Sprintf(format, args...))
		},
	}, nil
}

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"

	"github.com/shinyaoguri/pochi/internal/envprobe"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// runnerLocalOps は、ランナーのユーザーとして行うランナーの操作。*runner.Manager が満たす。テストで差し替える。
type runnerLocalOps interface {
	AddLocal(ctx context.Context, spec runner.Spec, token string, tools []string) (runner.Instance, error)
	RemoveLocal(ctx context.Context, name string, unregister bool, token func(context.Context) (string, error)) error
}

// runnerUserDeps は `pochi runner-user` がマシンに触るところ。テストで差し替える。
type runnerUserDeps struct {
	euid int
	// lookupUID は、ユーザーの uid を返す。
	lookupUID func(name string) (int, error)
	layout    service.Layout
	ops       runnerLocalOps
	// probe は、name のランナーのジョブの環境を確かめる (runner-user probe)。
	probe func(ctx context.Context, name string, tools []string) (envprobe.Result, error)
}

// probeRunner は、置き場の name のランナーを、ジョブと同じ環境で確かめる。
func probeRunner(layout service.Layout) func(ctx context.Context, name string, tools []string) (envprobe.Result, error) {
	return func(ctx context.Context, name string, tools []string) (envprobe.Result, error) {
		items, err := runner.ProbeTargets(tools)
		if err != nil {
			return nil, err
		}
		dir := layout.RunnerDir(name)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("ランナー %s のディレクトリ %s が無い", name, dir)
		}
		env, err := runner.ProbeEnv(layout, name, dir)
		if err != nil {
			return nil, err
		}
		return runner.LiveProbe(ctx, env, items), nil
	}
}

// runRunnerUser は隠しサブコマンド `pochi runner-user` の入口 (docs/decisions/0036)。
//
// エージェントのユーザーが、sudoers の規則で、ランナーのユーザーとして呼ぶ。ランナーのディレクトリを触る操作だけを行い、
// トークンは標準入力で受け取る (App の秘密鍵は読まない。読めない)。人が直接使うものではないので、使い方は表示しない。
// SIGINT・SIGTERM で終わる。
func runRunnerUser(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	deps := runnerUserDeps{
		euid:      os.Geteuid(),
		lookupUID: lookupUserID,
		layout:    layout,
		ops:       &runner.Manager{Layout: layout, Cmd: runner.ExecCommander{}, Probe: runner.LiveProbe},
		probe:     probeRunner(layout),
	}
	// エージェントは取り消すときに SIGTERM を送り、sudo がここへ中継する (internal/reconcile の ExecRunnerUser)。
	// 受けたら ctx を取り消し、取得の一時ファイルを片付けて終わる
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runnerUserMain(ctx, deps, args, stdin, stdout, stderr)
}

// lookupUserID は、ユーザー name の uid を返す。
func lookupUserID(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

func runnerUserMain(ctx context.Context, deps runnerUserDeps, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "pochi %s: %s\n", service.RunnerUserCommand, fmt.Sprintf(format, a...))
		return exitError
	}
	var verb, name string
	var tools []string
	switch {
	case len(args) == 1 && args[0] == runner.SwitchAdd:
		verb = args[0]
	case len(args) >= 2 && args[0] == runner.SwitchProbe:
		verb, name, tools = args[0], args[1], args[2:]
		if !service.ManagedRunnerName(name) {
			fmt.Fprintf(stderr, "pochi %s: %q は pochi が付ける名前のランナーでない\n", service.RunnerUserCommand, name)
			return exitUsage
		}
	case len(args) == 2 && (args[0] == runner.SwitchRemove || args[0] == runner.SwitchForget):
		verb, name = args[0], args[1]
		if !service.ManagedRunnerName(name) {
			fmt.Fprintf(stderr, "pochi %s: %q は pochi が付ける名前のランナーでない\n", service.RunnerUserCommand, name)
			return exitUsage
		}
	default:
		fmt.Fprintf(stderr, "pochi %s: 引数 %q が分からない (エージェントが内部で使うコマンド)\n", service.RunnerUserCommand, args)
		return exitUsage
	}

	// ランナーのユーザーのほか (root やエージェントのユーザー) で動かすと、ランナーのディレクトリの持ち主が変わる
	uid, err := deps.lookupUID(deps.layout.RunnerUser)
	if err != nil {
		return fail("ユーザー %s が見つからない: %v", deps.layout.RunnerUser, err)
	}
	if deps.euid != uid {
		return fail("%s として実行する (sudo -u %s)。いまの uid は %d", deps.layout.RunnerUser, deps.layout.RunnerUser, deps.euid)
	}

	switch verb {
	case runner.SwitchAdd:
		req, err := runner.ReadAddRequest(stdin)
		if err != nil {
			return fail("%v", err)
		}
		inst, err := deps.ops.AddLocal(ctx, req.Spec(), req.Token, req.Tools)
		if err != nil {
			return fail("%v", err)
		}
		// 呼んだ側は、名前から印を読み直す
		fmt.Fprintln(stdout, inst.Name)
	case runner.SwitchRemove:
		token, err := runner.ReadToken(stdin)
		if err != nil {
			return fail("%v", err)
		}
		if err := deps.ops.RemoveLocal(ctx, name, true, func(context.Context) (string, error) { return token, nil }); err != nil {
			return fail("%v", err)
		}
	case runner.SwitchProbe:
		res, err := deps.probe(ctx, name, tools)
		if err != nil {
			return fail("%v", err)
		}
		fmt.Fprintf(stdout, "%s (%s として、ジョブと同じ HOME・PATH・TMPDIR で):\n%s", name, deps.layout.RunnerUser, res)
		if !res.OK() {
			return fail("%s はジョブの環境の確認に通らない", name)
		}
	case runner.SwitchForget:
		if err := deps.ops.RemoveLocal(ctx, name, false, func(context.Context) (string, error) {
			return "", fmt.Errorf("runner: %s の登録は解除しない", name)
		}); err != nil {
			return fail("%v", err)
		}
	}
	return exitOK
}

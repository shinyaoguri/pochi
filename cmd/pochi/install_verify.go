package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/service"
)

// 更新したあと、エージェントが動き始めたかを確かめる間隔と期限 (docs/decisions/0028)。
const (
	agentVerifyInterval = time.Second
	agentVerifyTimeout  = 60 * time.Second
)

// verifyDeps は、更新したエージェントを確かめて、だめなら戻すところがマシンに触る部分。テストで差し替える。
type verifyDeps struct {
	// fetchAgent は、エージェントの状態 (/v1/state) の agent を読む。応答したが agent が無い (古い版) ときは nil, nil。
	fetchAgent func(ctx context.Context) (*protocol.Agent, error)
	// runBinary は argv を (root のまま) 実行する。戻したバイナリにエージェントを入れ直させるのに使う。
	runBinary func(ctx context.Context, argv []string, stdout, stderr io.Writer) error
	now       func() time.Time
	sleep     func(time.Duration)
	timeout   time.Duration
}

func newVerifyDeps() verifyDeps {
	client := &http.Client{Timeout: 2 * time.Second}
	return verifyDeps{
		fetchAgent: func(ctx context.Context) (*protocol.Agent, error) {
			return fetchAgentState(ctx, client, "http://"+defaultListen+"/v1/state")
		},
		runBinary: func(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.Stdout, cmd.Stderr = stdout, stderr
			return cmd.Run()
		},
		now:     time.Now,
		sleep:   time.Sleep,
		timeout: agentVerifyTimeout,
	}
}

// fetchAgentState は、状態の配信 (url) から snapshot を読み、agent を返す。
func fetchAgentState(ctx context.Context, client *http.Client, url string) (*protocol.Agent, error) {
	var snap struct {
		Agent *protocol.Agent `json:"agent"`
	}
	if err := getState(ctx, client, url, &snap); err != nil {
		return nil, err
	}
	return snap.Agent, nil
}

// fetchSnapshot は、状態の配信 (url) から snapshot 全体を読む (`pochi setup` の確かめる段)。
func fetchSnapshot(ctx context.Context, client *http.Client, url string) (*protocol.Snapshot, error) {
	var snap protocol.Snapshot
	if err := getState(ctx, client, url, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// getState は、状態の配信 (url) を GET し、本文の JSON を v に読む。
func getState(ctx context.Context, client *http.Client, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s が %s を返した", url, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v); err != nil {
		return fmt.Errorf("%s の本文を読めない: %w", url, err)
	}
	return nil
}

// waitAgent は、エージェントが応答し、accept が受け入れるまで待つ。期限を過ぎたら、最後に見たものを誤りにして返す。
// 受け入れたときは、そのときの agent (古い版なら nil) を返す。
func (d verifyDeps) waitAgent(ctx context.Context, accept func(*protocol.Agent) error) (*protocol.Agent, error) {
	timeout := d.timeoutOrDefault()
	deadline := d.now().Add(timeout)
	for {
		agent, err := d.fetchAgent(ctx)
		if err == nil {
			if err = accept(agent); err == nil {
				return agent, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !d.now().Before(deadline) {
			return nil, fmt.Errorf("%s 待っても確かめられない: %w", timeout, err)
		}
		d.sleep(agentVerifyInterval)
	}
}

func (d verifyDeps) timeoutOrDefault() time.Duration {
	if d.timeout <= 0 {
		return agentVerifyTimeout
	}
	return d.timeout
}

// startedSince は、agent が since 以降に動き始めたプロセスかを確かめる。snapshot の時刻は秒単位なので、since も秒にそろえる。
func startedSince(agent *protocol.Agent, since time.Time) error {
	if s := since.UTC().Truncate(time.Second); agent.StartedAt.Before(s) {
		return fmt.Errorf("応答したのは起こし直す前のプロセス (版 %s、%s に起動)", agent.Version, agent.StartedAt.Format(time.RFC3339))
	}
	return nil
}

// acceptUpdated は、更新した版 (want) が since 以降に動き始めたことを確かめる。古いプロセスの応答は成功にしない。
func acceptUpdated(want string, since time.Time) func(*protocol.Agent) error {
	return func(agent *protocol.Agent) error {
		if agent == nil {
			return errors.New("応答したエージェントが版を名乗らない (更新する前の版が動いている)")
		}
		if err := startedSince(agent, since); err != nil {
			return err
		}
		if agent.Version != want {
			return fmt.Errorf("動いている版が %s (更新した版は %s)", agent.Version, want)
		}
		return nil
	}
}

// acceptRestored は、戻した版が since 以降に動き始めたことを確かめる。
// #124 より前の版は agent を載せないので、応答があれば動いているとする (版は確かめられない)。
func acceptRestored(since time.Time) func(*protocol.Agent) error {
	return func(agent *protocol.Agent) error {
		if agent == nil {
			return nil
		}
		return startedSince(agent, since)
	}
}

// restarts は、steps にエージェントを動かし直す操作 (bootstrap か kickstart) があるかを返す。
func restarts(steps []service.Step) bool {
	return slices.ContainsFunc(steps, func(s service.Step) bool {
		return len(s.Argv) >= 2 && (s.Argv[1] == "bootstrap" || s.Argv[1] == "kickstart")
	})
}

// rollbackAgent は、更新した版が動かなかったときに、直前の版へ戻してエージェントを動かし直す (docs/decisions/0028)。
// 戻せても更新は失敗なので、いつも exitError を返す。戻せたら更新中の印を消す。戻せなければ印を残し、同じコマンドでやり直せるようにする。
// fromSetup は、`pochi setup` の段として呼ばれたか。戻せたあとにやり直すコマンドの案内を、呼んだ入口に合わせる (#225)。
func rollbackAgent(ctx context.Context, m *service.Manager, d verifyDeps, cause error, clearMarker service.Step, fromSetup bool, stdout, stderr io.Writer) int {
	dst := m.Layout.BinPath
	logPath := m.Layout.LogPath(service.AgentLabel())
	fmt.Fprintf(stderr, "\npochi install: 更新した版のエージェントが動いていません: %v\n", cause)
	giveUp := func(what string, err error) int {
		fmt.Fprintf(stderr, `pochi install: %s: %v
エージェントは動いていない可能性があります。ログ (%s) で原因を確かめてください。
直してから同じコマンドをやり直すと、更新中の印が残っているので、エージェントの起こし直しから続けます
`, what, err, logPath)
		return exitError
	}

	restore, err := m.PlanRestorePrevious()
	if err != nil {
		return giveUp("直前の版に戻せません", err)
	}
	if len(restore) == 0 {
		return giveUp("直前の版に戻せません", fmt.Errorf("%s が無い (初めて置いたとき・%s が別の手段で入れたものだったとき)", m.Layout.PreviousBinPath(), dst))
	}
	fmt.Fprintln(stdout, "\n直前の版に戻します")
	if err := m.Apply(ctx, restore, stdout); err != nil {
		return giveUp("直前の版に戻せません", err)
	}
	// 戻した版に、その版の形で plist と sudoers を作り直させる (新しい版は、古い版の書式を知らなくてよい)
	since := d.now()
	argv := []string{dst, "service", "install", "agent"}
	fmt.Fprintf(stdout, "\n戻した版でエージェントを入れ直します: %s\n", service.Quote(argv))
	if err := d.runBinary(ctx, argv, stdout, stderr); err != nil {
		return giveUp("戻した版でエージェントを入れ直せません", err)
	}
	// 入れ直しは plist が同じなら起こし直さない。動いているのは更新した版のプロセスなので、ここで起こし直す
	restart, err := m.PlanRestart(ctx, service.AgentLabel())
	if err != nil {
		return giveUp("エージェントを起こし直せません", err)
	}
	if err := m.Apply(ctx, restart, stdout); err != nil {
		return giveUp("エージェントを起こし直せません", err)
	}
	agent, err := d.waitAgent(ctx, acceptRestored(since))
	if err != nil {
		return giveUp("戻した版のエージェントも確かめられません", err)
	}
	if err := m.Apply(ctx, []service.Step{clearMarker}, stdout); err != nil {
		return giveUp("更新中の印を消せません", err)
	}
	running := "版は確かめられない (この版は状態に版を載せない)"
	if agent != nil {
		running = agent.Version
	}
	fmt.Fprintf(stderr, `
pochi install: 更新に失敗したので、直前の版に戻しました。いま動いているエージェント: %s
更新した版が動かなかった理由はログ (%s) で確かめられます。直してから、%s
`, running, logPath, rollbackRetryHint(fromSetup))
	return exitError
}

// rollbackRetryHint は、直前の版に戻せたあとに、新しい版でやり直すコマンドの案内を返す。
// setup の段なら、直後に setup が出す「同じコマンドをやり直す」と食い違わないよう、setup をやり直させる。
func rollbackRetryHint(fromSetup bool) string {
	if fromSetup {
		return "新しい版の pochi で、同じ sudo ./pochi setup のコマンドをやり直してください"
	}
	return "新しい版でもう一度 sudo ./pochi install を実行してください"
}

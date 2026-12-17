package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/jobinfo"
	"github.com/shinyaoguri/pochi/internal/jobstats"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
)

// startAgentWith は、deps で `pochi agent` を動かし、待ち受けを始めるまで待つ。テストが終わると止める。
func startAgentWith(t *testing.T, deps agentDeps, inbox string, extra ...string) *testAgent {
	t.Helper()
	a := &testAgent{t: t, inbox: inbox, stderr: &lockedBuffer{}, code: make(chan int, 1)}
	args := append([]string{"--listen", "127.0.0.1:0", "--hook-inbox", inbox}, extra...)
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	stdoutR, stdoutW := io.Pipe()
	go func() {
		a.code <- agentMain(ctx, deps, args, stdoutW, a.stderr)
		stdoutW.Close()
	}()
	t.Cleanup(func() {
		stop()
		_, _ = io.Copy(io.Discard, stdoutR)
	})
	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil {
		t.Fatalf("待ち受けを始めなかった: %v (stderr: %s)", err, a.stderr.String())
	}
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[2], "http://127.0.0.1:") {
		t.Fatalf("待ち受けの表示を読めない: %q", line)
	}
	a.url = fields[2]
	return a
}

// getStats は、期間 [from, to) の集計を読む。応答が 200 でなければ ok が false。
func (a *testAgent) getStats(from, to time.Time) (s jobstats.Summary, ok bool) {
	a.t.Helper()
	q := url.Values{"from": {from.UTC().Format(time.RFC3339)}, "to": {to.UTC().Format(time.RFC3339)}}
	resp, err := http.Get(a.url + server.StatsPath + "?" + q.Encode())
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return s, false
	}
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		a.t.Fatal(err)
	}
	return s, true
}

// statsUntil は、cond を満たす集計が返るまで読み直す。
func (a *testAgent) statsUntil(what string, from, to func() time.Time, cond func(jobstats.Summary) bool) jobstats.Summary {
	a.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last jobstats.Summary
	for time.Now().Before(deadline) {
		s, ok := a.getStats(from(), to())
		if !ok {
			a.t.Fatalf("集計を返さない (stderr: %s)", a.stderr.String())
		}
		if cond(s) {
			return s
		}
		last = s
		time.Sleep(10 * time.Millisecond)
	}
	a.t.Fatalf("%s にならない: %+v (stderr: %s)", what, last, a.stderr.String())
	return last
}

// マシン側の設定があると、hook・API の補完の最終結果・設定の構成・ランナーの状態を記録し、この Mac の中の待ち受けで集計を返す。
// 記録にはリポジトリ名・起こした人・ref・コミット・ジョブ名・URL を残さない。
func TestAgentRecordsStats(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(2)))
	deps := f.deps()
	deps.statsDir = filepath.Join(t.TempDir(), "stats")
	a := startAgentWith(t, deps, filepath.Join(f.layout.DataDir, "hooks", "inbox"))
	s := a.events()
	s.until("同期して構成が揃う", synced(commitSHA("a"), 2))

	const jobURL = "https://github.example/mylab/paper/actions/runs/1/job/11"
	// 時計は早送りなので、ジョブは過去に置く (いまの近くに置くと、終わりが集計した時刻より後になり、実行中に数えられることがある)
	started := f.clock.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	apiStarted, apiCompleted := started.Add(3*time.Second), started.Add(93*time.Second)
	f.gh.set(func() {
		f.gh.jobs["mylab/paper/1/1"] = []map[string]any{{
			"id": 11, "run_id": 1, "name": "latex (a4)", "html_url": jobURL, "status": "completed", "conclusion": "success",
			"started_at": apiStarted.Format(time.RFC3339), "completed_at": apiCompleted.Format(time.RFC3339), "runner_name": "mac-mini-1-1",
		}}
	})
	a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, started))
	a.appendHook("mac-mini-1-1", hookLine("completed", "mac-mini-1-1", 1, started.Add(100*time.Second)))

	from := func() time.Time { return started.Add(-time.Hour) }
	to := func() time.Time { return f.clock.Now().Add(time.Hour) }
	got := a.statsUntil("API の結果と構成が載る", from, to, func(s jobstats.Summary) bool {
		return s.Jobs.Success == 1 && s.Config.AtStart == nil && len(s.Config.Changes) == 1 && s.Runners.Measured > 0
	})
	// 実行時間は API の終了 − 開始 (hook の 100 秒ではない)
	if got.Jobs.Completed != 1 || got.Duration.FromAPI != 1 || got.Duration.Min == nil || *got.Duration.Min != 90 {
		t.Errorf("Jobs = %+v, Duration = %+v", got.Jobs, got.Duration)
	}
	if c := got.Config.Changes[0]; c.Revision != commitSHA("a") || c.Slots != 2 {
		t.Errorf("Config = %+v", got.Config)
	}

	// pochi stats が同じ集計を文にする
	var out, errOut bytes.Buffer
	cdeps := statsDeps{url: a.url + server.StatsPath, now: f.clock.Now, loc: time.UTC}
	if code := statsMain(context.Background(), cdeps, []string{"--since", "2h"}, &out, &errOut); code != exitOK {
		t.Fatalf("pochi stats = %d: %s", code, errOut.String())
	}
	for _, want := range []string{"終わったジョブ: 1 件", "成功 1・失敗 0", "GitHub の記録 1", "枠 2 (リビジョン aaaaaaa)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("pochi stats の出力に %q が無い:\n%s", want, out.String())
		}
	}

	a.stopped()
	data, err := os.ReadFile(filepath.Join(deps.statsDir, jobstats.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"mylab", "paper", "alice", "feat/login", "9b8e7d6", "latex", "github.example", wiredToken} {
		if strings.Contains(string(data), secret) {
			t.Errorf("記録に %q が残った:\n%s", secret, data)
		}
	}
	// 止めるときに、積算中の 10 分を書く
	if !strings.Contains(string(data), `"k":"slots"`) {
		t.Errorf("止めたときにランナーの状態の積算を書いていない:\n%s", data)
	}
	if info, err := os.Stat(filepath.Join(deps.statsDir, jobstats.FileName)); err != nil || info.Mode().Perm() != jobstats.FileMode {
		t.Errorf("記録のファイルの権限 = %v (%v)", info.Mode().Perm(), err)
	}
}

// マシン側の設定が無くても、hook とランナーの状態と負荷は記録する。実行時間は hook の時刻から出す。
func TestAgentRecordsStatsWithoutWiring(t *testing.T) {
	dir := t.TempDir()
	configDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	yaml := "version: 1\nid: mac-mini-1\ngithub:\n  app_id: 1\nrunners: []\n"
	if err := os.WriteFile(filepath.Join(configDir, config.FileName), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := agentDeps{
		pollInterval:   5 * time.Millisecond,
		samplerOptions: []host.Option{host.WithReader(fakeLoad()), host.WithInterval(5 * time.Millisecond)},
		statsDir:       filepath.Join(dir, "stats"),
	}
	a := startAgentWith(t, deps, filepath.Join(dir, "inbox"), "--config-dir", configDir)
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, start))
	a.appendHook("mac-mini-1-1", hookLine("completed", "mac-mini-1-1", 1, start.Add(42*time.Second)))
	from := func() time.Time { return start.Add(-time.Hour) }
	to := func() time.Time { return time.Now().Add(time.Hour) }
	got := a.statsUntil("hook のジョブと負荷が載る", from, to, func(s jobstats.Summary) bool {
		return s.Jobs.Completed == 1 && s.Runners.Measured > 0 && s.Load.Measured >= 0.5
	})
	// 負荷は snapshot の host (fakeLoad は CPU 25%・メモリ 50%) を写したもの。記録の秒数はミリ秒で丸めるので、平均は近ければよい
	if l := got.Load; l.CPUMean == nil || *l.CPUMean < 0.24 || *l.CPUMean > 0.26 || l.MemMax == nil || *l.MemMax != 0.5 ||
		len(l.ByBusy) != 1 || l.ByBusy[0].Busy != 0 {
		t.Errorf("Load = %+v", l)
	}
	if got.Jobs.Unknown != 1 || got.Duration.FromHook != 1 || got.Duration.Min == nil || *got.Duration.Min != 42 {
		t.Errorf("Jobs = %+v, Duration = %+v", got.Jobs, got.Duration)
	}
	if got.Config.AtStart != nil || len(got.Config.Changes) != 0 {
		t.Errorf("同期していないのに構成を記録した: %+v", got.Config)
	}
	a.stopped()
}

// 記録しない動かし方 (テストの既定) では、集計を返さない。pochi stats は理由を案内する。
func TestAgentWithoutStats(t *testing.T) {
	a := startAgent(t)
	if _, ok := a.getStats(time.Now().Add(-time.Hour), time.Now()); ok {
		t.Error("記録していないのに集計を返した")
	}
	var out, errOut bytes.Buffer
	cdeps := statsDeps{url: a.url + server.StatsPath, now: time.Now, loc: time.UTC}
	if code := statsMain(context.Background(), cdeps, nil, &out, &errOut); code != exitError {
		t.Errorf("pochi stats = %d", code)
	}
	check(t, "stderr", errOut.String(), "エージェントが集計を返しません")
}

// 記録の置き場を開けなければ、1 行記録して、記録せずに動き続ける。
func TestAgentStatsDirUnusable(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deps := agentDeps{
		pollInterval:   5 * time.Millisecond,
		samplerOptions: []host.Option{host.WithReader(fakeLoad()), host.WithInterval(5 * time.Millisecond)},
		statsDir:       filepath.Join(blocker, "stats"),
	}
	a := startAgentWith(t, deps, filepath.Join(dir, "inbox"))
	if _, ok := a.getStats(time.Now().Add(-time.Hour), time.Now()); ok {
		t.Error("記録できないのに集計を返した")
	}
	check(t, "stderr", a.stderr.String(), "ジョブの集計を記録できません")
	a.stopped()
}

func TestAPIResults(t *testing.T) {
	at := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	jobs := []jobinfo.Job{
		{Runner: "r1", Repo: "o/a", RunID: 1, RunAttempt: 1, HookStartedAt: at, State: jobinfo.StatePending},
		{Runner: "r1", Repo: "o/a", RunID: 2, RunAttempt: 1, HookStartedAt: at, State: jobinfo.StateDone, Conclusion: "success",
			StartedAt: at.Add(time.Second), CompletedAt: at.Add(time.Minute)},
		{Runner: "r1", Repo: "o/a", RunID: 3, RunAttempt: 2, HookCompletedAt: at, State: jobinfo.StateUnavailable, Reason: jobinfo.ReasonTimeout},
		// 諦めたあとに結果が出た
		{Runner: "r1", Repo: "o/a", RunID: 4, RunAttempt: 1, HookStartedAt: at, State: jobinfo.StateUnavailable, Reason: jobinfo.ReasonTimeout, Conclusion: "failure"},
	}
	got := apiResults(jobs)
	want := []jobstats.APIResult{
		{Runner: "r1", Repo: "o/a", RunID: 2, Attempt: 1, HookStartedAt: at, StartedAt: at.Add(time.Second), CompletedAt: at.Add(time.Minute), Conclusion: "success"},
		{Runner: "r1", Repo: "o/a", RunID: 3, Attempt: 2, HookCompletedAt: at, GaveUp: "timeout"},
		{Runner: "r1", Repo: "o/a", RunID: 4, Attempt: 1, HookStartedAt: at, Conclusion: "failure", GaveUp: "timeout"},
	}
	if len(got) != len(want) {
		t.Fatalf("apiResults = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// hostLoad は snapshot の負荷を写す。swap・work が無ければ未確認のまま、host が無ければ nil (測れていない)。
func TestHostLoad(t *testing.T) {
	if got := hostLoad(nil); got != nil {
		t.Errorf("hostLoad(nil) = %+v", got)
	}
	h := &protocol.Host{CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalSerious}
	if got := *hostLoad(h); got != (jobstats.Load{CPU: 0.5, Mem: 0.25, Thermal: "serious"}) {
		t.Errorf("hostLoad = %+v", got)
	}
	h.Swap = &protocol.HostSwap{UsedBytes: 10, InBytesPerSec: 1, OutBytesPerSec: 2}
	h.Work = &protocol.HostWork{AvailBytes: 30, TotalBytes: 40}
	want := jobstats.Load{CPU: 0.5, Mem: 0.25, Thermal: "serious",
		SwapMeasured: true, SwapUsedBytes: 10, SwapOutBytesPerSec: 2, WorkMeasured: true, WorkAvailBytes: 30}
	if got := *hostLoad(h); got != want {
		t.Errorf("hostLoad = %+v, want %+v", got, want)
	}
}

func TestSlotCount(t *testing.T) {
	cfg := &config.Config{Runners: []config.Runner{{Count: 2}, {Count: 3}}}
	if got := slotCount(cfg); got != 5 {
		t.Errorf("slotCount = %d", got)
	}
	if got := slotCount(&config.Config{}); got != 0 {
		t.Errorf("slotCount (空) = %d", got)
	}
}

func TestDefaultStatsDir(t *testing.T) {
	if got := defaultStatsDir(service.DefaultLayout()); got != "/var/pochi/home/stats" {
		t.Errorf("defaultStatsDir = %q", got)
	}
}

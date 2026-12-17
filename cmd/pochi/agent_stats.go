package main

import (
	"context"
	"log"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/jobinfo"
	"github.com/shinyaoguri/pochi/internal/jobstats"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// defaultStatsDir は、ジョブと稼働の記録 (docs/decisions/0052) の置き場。エージェントのユーザーのホームの下に置く。
func defaultStatsDir(l service.Layout) string {
	return filepath.Join(l.HomeDir, "stats")
}

// agentStats は、hook・API の補完・状態モデル (ランナーの状態と負荷)・設定の同期の値を、ジョブと稼働の記録 (internal/jobstats) へ写す (docs/decisions/0052)。
// 部品は jobstats を知らず、jobstats も部品を知らない。値を写すのはここだけ (docs/decisions/0026)。
type agentStats struct {
	rec      *jobstats.Recorder
	clock    agentClock
	interval time.Duration
}

// openStats は、deps.statsDir に記録を開く。statsDir が空なら記録しない (nil を返す)。
// 開けなければ 1 行記録して、記録せずに動き続ける (集計が無いだけで、ジョブとランナーの管理は止めない)。
func openStats(deps agentDeps, boot time.Time, logger *log.Logger) *agentStats {
	if deps.statsDir == "" {
		return nil
	}
	rec, err := jobstats.Open(jobstats.Options{
		Dir: deps.statsDir, Now: deps.clock.now, BootTime: boot,
		Logf: func(format string, args ...any) { logger.Printf("ジョブの集計の記録: "+format, args...) },
	})
	if err != nil {
		logger.Printf("ジョブの集計を記録できません。記録せずに動き続けます (pochi stats は使えません): %v", err)
		return nil
	}
	interval := deps.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	return &agentStats{rec: rec, clock: deps.clock, interval: interval}
}

// handler は server.Options.Stats に渡す。記録していなければ nil (StatsPath は 404)。
func (s *agentStats) handler() func(from, to time.Time) (any, error) {
	if s == nil {
		return nil
	}
	return func(from, to time.Time) (any, error) {
		return s.rec.Summarize(from, to)
	}
}

// hooks は、受け口から読んだ hook のイベントを記録へ写す。記録していなければ何もしない。
func (s *agentStats) hooks(events []jobhook.Event) {
	if s == nil || len(events) == 0 {
		return
	}
	out := make([]jobstats.Hook, 0, len(events))
	for _, ev := range events {
		out = append(out, jobstats.Hook{
			Started: ev.Kind == jobhook.Started, At: ev.At, Runner: ev.Runner,
			Repo: ev.Repo, RunID: ev.RunID, Attempt: ev.RunAttempt,
		})
	}
	s.rec.Hook(out...)
}

// run は、ctx が終わるまで、interval ごとにランナーの状態・API の補完の最終結果・設定の構成を写す。
// 終わるときに積算中の 10 分を書いて閉じる。
func (s *agentStats) run(ctx context.Context, model *state.Model, wire *atomic.Pointer[wiring]) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	defer s.rec.Close()
	for {
		s.sample(model, wire.Load())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sample は、いまの値を 1 回写す。w は配線 (無ければ nil で、hook とランナーの状態と負荷だけを写す)。
func (s *agentStats) sample(model *state.Model, w *wiring) {
	snap := model.Snapshot()
	runners := make([]jobstats.RunnerState, 0, len(snap.Runners))
	for _, r := range snap.Runners {
		runners = append(runners, jobstats.RunnerState{Name: r.Name, Status: string(r.Status)})
	}
	s.rec.Observe(s.clock.now(), runners, hostLoad(snap.Host))
	if w == nil {
		return
	}
	s.rec.API(apiResults(w.tracker.Jobs())...)
	if a := w.adopt(); a.cfg != nil {
		s.rec.Config(a.sha, slotCount(a.cfg))
	}
}

// hostLoad は、snapshot の負荷を記録の形にする。負荷が無ければ nil (測れていない)。
// swap・work が無いときは「未確認」のまま渡す (0 や余裕があるとはみなさない。docs/decisions/0051)。
func hostLoad(h *protocol.Host) *jobstats.Load {
	if h == nil {
		return nil
	}
	l := &jobstats.Load{CPU: h.CPU, Mem: h.Mem, Thermal: string(h.Thermal)}
	if h.Swap != nil {
		l.SwapMeasured, l.SwapUsedBytes, l.SwapOutBytesPerSec = true, h.Swap.UsedBytes, h.Swap.OutBytesPerSec
	}
	if h.Work != nil {
		l.WorkMeasured, l.WorkAvailBytes = true, h.Work.AvailBytes
	}
	return l
}

// apiResults は、API の補完のうち、終わったもの (結果が出た・諦めた) を記録の形にする。
// 諦めたあとに結果が出たもの (状態は unavailable のまま、結果が入る) も、結果ごと渡す。
func apiResults(jobs []jobinfo.Job) []jobstats.APIResult {
	var out []jobstats.APIResult
	for _, j := range jobs {
		gaveUp := ""
		if j.State == jobinfo.StateUnavailable {
			gaveUp = string(j.Reason)
		}
		if j.Conclusion == "" && gaveUp == "" {
			continue
		}
		out = append(out, jobstats.APIResult{
			Runner: j.Runner, Repo: j.Repo, RunID: j.RunID, Attempt: j.RunAttempt,
			HookStartedAt: j.HookStartedAt, HookCompletedAt: j.HookCompletedAt,
			StartedAt: j.StartedAt, CompletedAt: j.CompletedAt,
			Conclusion: j.Conclusion, GaveUp: gaveUp,
		})
	}
	return out
}

// slotCount は、設定の枠数 (runners[].count の合計)。
func slotCount(cfg *config.Config) int {
	n := 0
	for _, r := range cfg.Runners {
		n += r.Count
	}
	return n
}

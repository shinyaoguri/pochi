package jobinfo

import (
	"slices"
	"time"
)

// assign は、1 つの試行で追っているジョブ (entries) に、API が返したその試行のジョブ (jobs) を当てる。
//
// hook は API のジョブの ID を知らず、JobKey (YAML のキー) は matrix の組み合わせを区別できないので、
// 「どのランナーで・いつ走ったか」で突き合わせる (docs/decisions/0022)。
//
//   - 1 度突き合わせたジョブは、以後 ID で引く (あとから別のジョブに付け替えない)
//   - まだのものは、runner_name が同じで、ほかに取られていないジョブの中から、時刻の合うものを選ぶ。
//     開始の早いものから順に選ぶので、同じランナーが同じ試行のジョブを続けて走らせても入れ違わない
//
// 当たらなかったものは、そのまま残る (API の側がまだ追い付いていないことがあるので、呼ぶ側がやり直す)。
func assign(entries []*entry, jobs []apiJob) {
	byID := make(map[int64]*apiJob, len(jobs))
	for i := range jobs {
		byID[jobs[i].ID] = &jobs[i]
	}
	claimed := make(map[int64]bool, len(entries))
	var open []*entry
	for _, e := range entries {
		if e.job.ID != 0 {
			claimed[e.job.ID] = true
		}
		if e.phase != phaseFinal {
			open = append(open, e)
		}
	}
	slices.SortStableFunc(open, func(a, b *entry) int {
		return a.hookTime().Compare(b.hookTime())
	})
	for _, e := range open {
		j := byID[e.job.ID]
		if e.job.ID == 0 {
			if j = pick(e, jobs, claimed); j == nil {
				continue
			}
			claimed[j.ID] = true
		}
		if j == nil {
			continue // 突き合わせたジョブが応答から消えた。分かっている値のままにする
		}
		e.job.ID = j.ID
		e.job.Name = j.Name
		e.job.URL = j.HTMLURL
		e.job.Status = j.Status
		e.job.Conclusion = j.Conclusion
		e.job.StartedAt = j.StartedAt
		e.job.CompletedAt = j.CompletedAt
	}
}

// hookTime は、突き合わせの基準にする hook の時刻。開始を受けていればその時刻、無ければ終わりの時刻。
func (e *entry) hookTime() time.Time {
	if !e.job.HookStartedAt.IsZero() {
		return e.job.HookStartedAt
	}
	return e.job.HookCompletedAt
}

// pick は、e に当たる API のジョブを選ぶ。無ければ nil。
//
// ランナーは 1 度に 1 つのジョブしか動かさないので、同じランナーのジョブの区間 (started_at 〜 completed_at) は重ならない。
// hook はその区間の中で走るので、hook の時刻を含む区間のジョブが相手になる。時計のずれを clockSlack だけ見込み、
// それでも複数残ったら、時刻のいちばん近いものにする。
func pick(e *entry, jobs []apiJob, claimed map[int64]bool) *apiJob {
	at := e.hookTime()
	var best *apiJob
	var bestGap time.Duration
	for i := range jobs {
		j := &jobs[i]
		if j.RunnerName != e.job.Runner || claimed[j.ID] || j.StartedAt.IsZero() {
			continue
		}
		if j.StartedAt.After(at.Add(clockSlack)) {
			continue // hook より後に始まったジョブ
		}
		if !j.CompletedAt.IsZero() && j.CompletedAt.Before(at.Add(-clockSlack)) {
			continue // hook より前に終わったジョブ
		}
		// 開始を受けていれば開始どうし、終わりだけなら終わりどうしを比べる (実行中のジョブは、終わりの hook の直後とみなす)
		gap := j.StartedAt.Sub(at)
		if e.job.HookStartedAt.IsZero() {
			gap = 0
			if !j.CompletedAt.IsZero() {
				gap = j.CompletedAt.Sub(at)
			}
		}
		if gap < 0 {
			gap = -gap
		}
		if best == nil || gap < bestGap {
			best, bestGap = j, gap
		}
	}
	return best
}

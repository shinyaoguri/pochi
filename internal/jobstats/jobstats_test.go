package jobstats

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// t0 は試験の時計の始まり (10 分の区切り)。
var t0 = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

func mins(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
func sec(m, s int) time.Time {
	return t0.Add(time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
}

// env は、疑似の時計で動かす Recorder。
type env struct {
	t     *testing.T
	dir   string
	now   time.Time
	rec   *Recorder
	logs  []string
	opts  Options
	extra func(*Options)
	// load は observe が渡す負荷 (nil なら測れていない)
	load *Load
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "stats"), now: t0}
	e.open(time.Time{})
	return e
}

func (e *env) options(boot time.Time) Options {
	opts := Options{
		Dir: e.dir, Now: func() time.Time { return e.now }, BootTime: boot,
		Logf: func(format string, args ...any) {
			e.logs = append(e.logs, fmt.Sprintf(format, args...))
		},
	}
	if e.extra != nil {
		e.extra(&opts)
	}
	return opts
}

func (e *env) open(boot time.Time) {
	e.t.Helper()
	rec, err := Open(e.options(boot))
	if err != nil {
		e.t.Fatal(err)
	}
	e.rec = rec
}

// restart はエージェントを止めて (積算中の 10 分を書いて)、at に起こし直す。boot は OS の起動時刻。
func (e *env) restart(at, boot time.Time) {
	e.t.Helper()
	if err := e.rec.Close(); err != nil {
		e.t.Fatal(err)
	}
	e.now = at
	e.open(boot)
}

// observe は from から to まで 1 秒ごとに状態 states (ランナー名 → 状態) を観測する (from と to を含む)。
func (e *env) observe(from, to time.Time, states map[string]string) {
	var runners []RunnerState
	for name, st := range states {
		runners = append(runners, RunnerState{Name: name, Status: st})
	}
	for at := from; !at.After(to); at = at.Add(time.Second) {
		e.now = at
		e.rec.Observe(at, runners, e.load)
	}
}

func (e *env) hook(started bool, runner string, runID int64, attempt int, at time.Time) {
	if e.now.Before(at) {
		e.now = at
	}
	e.rec.Hook(Hook{Started: started, At: at, Runner: runner, Repo: "mylab/paper", RunID: runID, Attempt: attempt})
}

// job は開始と終了の hook を書く。
func (e *env) job(runner string, runID int64, attempt int, start, end time.Time) {
	e.hook(true, runner, runID, attempt, start)
	e.hook(false, runner, runID, attempt, end)
}

func (e *env) api(res APIResult) {
	if res.Repo == "" {
		res.Repo = "mylab/paper"
	}
	e.rec.API(res)
}

func (e *env) summarize(from, to time.Time) Summary {
	e.t.Helper()
	s, err := e.rec.Summarize(from, to)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// lines は記録のファイル (いまの世代) の、種類 kind の行を数える。
func (e *env) lines(kind string) int {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, FileName))
	if err != nil {
		e.t.Fatal(err)
	}
	n := 0
	for _, rec := range parseRecords(data) {
		if rec.K == kind {
			n++
		}
	}
	return n
}

func f(v float64) *float64 { return &v }

func eqPtr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func show(p *float64) string {
	if p == nil {
		return "null"
	}
	b, _ := json.Marshal(*p)
	return string(b)
}

func hasNote(s Summary, note string) bool {
	for _, n := range s.Notes {
		if n == note {
			return true
		}
	}
	return false
}

// TestSummarize は、Issue #256 の完了条件の場合を、疑似の時計と疑似の入力で確かめる。
func TestSummarize(t *testing.T) {
	idle1 := map[string]string{"mac-1": StatusIdle}
	busy1 := map[string]string{"mac-1": StatusBusy}
	tests := []struct {
		name     string
		run      func(e *env)
		from, to time.Time
		// now は集計する時刻。ゼロ値なら run のあとの時計のまま
		now   time.Time
		check func(t *testing.T, e *env, s Summary)
	}{
		{
			name: "1 つのジョブ: 実行時間は API の終了 − 開始。結果判明の遅れを足さない",
			run: func(e *env) {
				e.observe(mins(0), mins(1), idle1)
				e.job("mac-1", 100, 1, mins(1), mins(4))
				e.observe(mins(1), mins(4), busy1)
				e.observe(mins(4), mins(60), idle1)
				// 結果が判明したのは終了の 2 分後。実行時間には入れない
				e.now = mins(60)
				e.api(APIResult{Runner: "mac-1", RunID: 100, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(4),
					StartedAt: sec(1, 5), CompletedAt: sec(3, 55), Conclusion: "success"})
			},
			from: mins(0), to: mins(60),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 1 || s.Jobs.Success != 1 || s.Jobs.Unknown != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if !eqPtr(s.Jobs.PerHour, f(1)) {
					t.Errorf("PerHour = %s, want 1", show(s.Jobs.PerHour))
				}
				d := s.Duration
				if d.N != 1 || d.FromAPI != 1 || d.FromHook != 0 || !eqPtr(d.Min, f(170)) || !eqPtr(d.Max, f(170)) || d.Median != nil || d.P90 != nil {
					t.Errorf("Duration = %+v (min %s)", d, show(d.Min))
				}
				// 3 分 busy、57 分 idle
				if s.Runners.Busy != 180 || s.Runners.Idle != 3420 || !eqPtr(s.Runners.Utilization, f(0.05)) {
					t.Errorf("Runners = %+v (utilization %s)", s.Runners, show(s.Runners.Utilization))
				}
				if s.Runners.Measured != 3600 || s.Runners.Unmeasured != 0 {
					t.Errorf("Measured = %v, Unmeasured = %v", s.Runners.Measured, s.Runners.Unmeasured)
				}
				if hasNote(s, NoteNoJobs) || !hasNote(s, NoteFewSamples) {
					t.Errorf("Notes = %v", s.Notes)
				}
			},
		},
		{
			name: "API の時刻が無ければ hook の終了 − 開始。出どころを混ぜない",
			run: func(e *env) {
				e.job("mac-1", 100, 1, mins(1), mins(4))
				// 開始だけ API の時刻がある。hook の開始と API の終了は混ぜない
				e.api(APIResult{Runner: "mac-1", RunID: 100, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(4),
					StartedAt: sec(1, 30), Conclusion: "failure"})
				e.job("mac-1", 101, 1, mins(5), mins(7))
				e.api(APIResult{Runner: "mac-1", RunID: 101, Attempt: 1, HookStartedAt: mins(5), HookCompletedAt: mins(7),
					StartedAt: sec(5, 2), CompletedAt: sec(6, 50), Conclusion: "timed_out"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				d := s.Duration
				if d.N != 2 || d.FromAPI != 1 || d.FromHook != 1 || !eqPtr(d.Min, f(108)) || !eqPtr(d.Max, f(180)) {
					t.Errorf("Duration = %+v (min %s, max %s)", d, show(d.Min), show(d.Max))
				}
				if s.Jobs.Failure != 2 {
					t.Errorf("failure と timed_out は失敗に数える: %+v", s.Jobs)
				}
			},
		},
		{
			name: "複数枠の同時実行: 稼働率はランナーの秒数を足して割り、同時に busy の数ごとの秒数も出す",
			run: func(e *env) {
				e.observe(mins(0), mins(10), map[string]string{"mac-1": StatusIdle, "mac-2": StatusIdle})
				e.observe(mins(10), mins(20), map[string]string{"mac-1": StatusBusy, "mac-2": StatusBusy})
				e.observe(mins(20), mins(30), map[string]string{"mac-1": StatusBusy, "mac-2": StatusIdle})
				e.job("mac-1", 1, 1, mins(10), mins(29))
				e.job("mac-2", 2, 1, mins(10), mins(20))
			},
			from: mins(0), to: mins(30),
			check: func(t *testing.T, e *env, s Summary) {
				u := s.Runners
				if u.Busy != 1800 || u.Idle != 1800 || !eqPtr(u.Utilization, f(0.5)) {
					t.Errorf("Runners = %+v", u)
				}
				if !reflect.DeepEqual(u.Concurrency, []float64{600, 600, 600}) {
					t.Errorf("Concurrency = %v", u.Concurrency)
				}
				if len(u.PerRunner) != 2 || !eqPtr(u.PerRunner[0].Utilization, f(0.6667)) || !eqPtr(u.PerRunner[1].Utilization, f(0.3333)) {
					t.Errorf("PerRunner = %+v", u.PerRunner)
				}
				// マシン全体の観測は 1 本 (ランナーの数を掛けない)
				if u.Measured != 1800 {
					t.Errorf("Measured = %v", u.Measured)
				}
				if s.Jobs.Completed != 2 || s.Jobs.Unknown != 2 {
					t.Errorf("結果を確かめられていないジョブは結果不明: %+v", s.Jobs)
				}
			},
		},
		{
			name: "期間をまたぐジョブ: 終わった時刻の期間に数え、前の期間では実行中に出す",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(50), mins(70))
			},
			from: mins(0), to: mins(60), now: mins(120),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 0 || s.Jobs.RunningAtEnd != 1 {
					t.Errorf("前の期間: %+v", s.Jobs)
				}
				next := e.summarize(mins(60), mins(120))
				if next.Jobs.Completed != 1 || next.Jobs.StartedBefore != 1 || next.Jobs.RunningAtEnd != 0 {
					t.Errorf("後の期間: %+v", next.Jobs)
				}
			},
		},
		{
			name: "まだ終わっていないジョブは、期間の終わりに実行中",
			run: func(e *env) {
				e.hook(true, "mac-1", 1, 1, mins(5))
				e.now = mins(8)
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 0 || s.Jobs.RunningAtEnd != 1 || s.Jobs.EndUnknown != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
			},
		},
		{
			name: "再試行: 試行ごとに別のジョブとして数え、2 回目以降を Retried に出す",
			run: func(e *env) {
				e.job("mac-1", 7, 1, mins(1), mins(2))
				e.api(APIResult{Runner: "mac-1", RunID: 7, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), Conclusion: "failure"})
				e.job("mac-1", 7, 2, mins(3), mins(5))
				e.api(APIResult{Runner: "mac-1", RunID: 7, Attempt: 2, HookStartedAt: mins(3), HookCompletedAt: mins(5), Conclusion: "success"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 2 || s.Jobs.Failure != 1 || s.Jobs.Success != 1 || s.Jobs.Retried != 1 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
			},
		},
		{
			name: "同じ試行の別のジョブ (matrix) が同じランナーで続いても、hook の時刻で見分ける",
			run: func(e *env) {
				e.job("mac-1", 7, 1, mins(1), mins(2))
				e.job("mac-1", 7, 1, mins(3), mins(6))
				e.api(APIResult{Runner: "mac-1", RunID: 7, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), Conclusion: "success"})
				e.api(APIResult{Runner: "mac-1", RunID: 7, Attempt: 1, HookStartedAt: mins(3), HookCompletedAt: mins(6), Conclusion: "cancelled"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 2 || s.Jobs.Success != 1 || s.Jobs.Cancelled != 1 || s.Jobs.Retried != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if e.lines(kindAPI) != 2 {
					t.Errorf("api の行 = %d, want 2", e.lines(kindAPI))
				}
			},
		},
		{
			name: "hook の重複: 同じイベントを何度受けても 1 回だけ書き、1 件に数える",
			run: func(e *env) {
				for range 3 {
					e.job("mac-1", 1, 1, mins(1), mins(2))
				}
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), Conclusion: "success"})
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), Conclusion: "success"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 1 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if e.lines(kindStart) != 1 || e.lines(kindEnd) != 1 || e.lines(kindAPI) != 1 {
					t.Errorf("行の数 start %d end %d api %d, want 1 ずつ", e.lines(kindStart), e.lines(kindEnd), e.lines(kindAPI))
				}
			},
		},
		{
			name: "再起動: 受け口の読み直しと補完のやり直しで、二度書かない",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(1), mins(2))
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), Conclusion: "success"})
				e.restart(mins(5), time.Time{})
				e.job("mac-1", 1, 1, mins(1), mins(2))
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), Conclusion: "success"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 1 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if e.lines(kindStart) != 1 || e.lines(kindAPI) != 1 || e.lines(kindBoot) != 2 {
					t.Errorf("行の数 start %d api %d boot %d", e.lines(kindStart), e.lines(kindAPI), e.lines(kindBoot))
				}
			},
		},
		{
			name: "再起動: 止まっていた間は計測不能で、稼働率の分母に入れない",
			run: func(e *env) {
				e.observe(mins(0), mins(5), busy1)
				e.restart(mins(7), time.Time{})
				e.observe(mins(7), mins(10), idle1)
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				u := s.Runners
				if u.Measured != 480 || u.Unmeasured != 120 || u.Busy != 300 || u.Idle != 180 || !eqPtr(u.Utilization, f(0.625)) {
					t.Errorf("Runners = %+v", u)
				}
				if !hasNote(s, NotePartialMeasurement) {
					t.Errorf("Notes = %v", s.Notes)
				}
				// 同じ 10 分が 2 行に分かれる (止めたときと、起こし直したあとに区切りを過ぎたとき)。集計では足す
				if e.lines(kindSlots) != 2 {
					t.Errorf("slots の行 = %d, want 2 (止めたときと、区切りを過ぎたとき)", e.lines(kindSlots))
				}
			},
		},
		{
			name: "hook の欠落 (終了): 次の開始で終わったと分かる。API の終了時刻があればそれで数え、無ければ終了時刻不明",
			run: func(e *env) {
				e.hook(true, "mac-1", 1, 1, mins(1))
				e.hook(true, "mac-1", 2, 1, mins(3))
				e.hook(true, "mac-1", 3, 1, mins(5))
				e.hook(false, "mac-1", 3, 1, mins(6))
				// 1 つ目は API が終了を知っている
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1),
					StartedAt: sec(1, 2), CompletedAt: sec(2, 40), Conclusion: "success"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 2 || s.Jobs.EndUnknown != 1 || s.Jobs.RunningAtEnd != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if s.Duration.FromAPI != 1 || s.Duration.FromHook != 1 {
					t.Errorf("Duration = %+v", s.Duration)
				}
				if !hasNote(s, NoteEndUnknown) {
					t.Errorf("Notes = %v", s.Notes)
				}
			},
		},
		{
			name: "hook の欠落 (開始): 終了だけのジョブも数える。実行時間は API があれば出す",
			run: func(e *env) {
				e.hook(false, "mac-1", 1, 1, mins(2))
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookCompletedAt: mins(2),
					StartedAt: sec(0, 30), CompletedAt: sec(1, 55), Conclusion: "success"})
				e.hook(false, "mac-1", 2, 1, mins(4))
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 2 || s.Jobs.Success != 1 || s.Jobs.Unknown != 1 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if s.Duration.N != 1 || s.Duration.FromAPI != 1 || s.Duration.Missing != 1 || !eqPtr(s.Duration.Min, f(85)) {
					t.Errorf("Duration = %+v", s.Duration)
				}
			},
		},
		{
			name: "OS の再起動: 終わりを見ていないジョブは、起動時刻で終わったと分かる",
			run: func(e *env) {
				e.hook(true, "mac-1", 1, 1, mins(1))
				e.restart(mins(20), mins(15))
			},
			from: mins(0), to: mins(30),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.RunningAtEnd != 0 || s.Jobs.EndUnknown != 1 || s.Jobs.Completed != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
			},
		},
		{
			name: "エージェントだけの再起動では、実行中のジョブを終わらせない",
			run: func(e *env) {
				e.hook(true, "mac-1", 1, 1, mins(1))
				e.restart(mins(20), t0.Add(-time.Hour))
			},
			from: mins(0), to: mins(30),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.RunningAtEnd != 1 || s.Jobs.EndUnknown != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
			},
		},
		{
			name: "遅い結果補完: 諦めたあとに結果が出たら書き足し、そちらを使う",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(1), mins(2))
				e.now = mins(7)
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), GaveUp: "timeout"})
				e.now = mins(30)
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), GaveUp: "timeout",
					StartedAt: sec(1, 1), CompletedAt: sec(1, 59), Conclusion: "success"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Completed != 1 || s.Jobs.Success != 1 || s.Jobs.Unknown != 0 {
					t.Errorf("Jobs = %+v", s.Jobs)
				}
				if s.Duration.FromAPI != 1 || !eqPtr(s.Duration.Min, f(58)) {
					t.Errorf("Duration = %+v", s.Duration)
				}
				if e.lines(kindAPI) != 2 {
					t.Errorf("api の行 = %d, want 2", e.lines(kindAPI))
				}
			},
		},
		{
			name: "諦めたまま結果が出なければ結果不明。途中の補完は書かない",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(1), mins(2))
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), StartedAt: sec(1, 1)})
				e.api(APIResult{Runner: "mac-1", RunID: 1, Attempt: 1, HookStartedAt: mins(1), HookCompletedAt: mins(2), GaveUp: "no_access"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Jobs.Unknown != 1 || s.Duration.FromHook != 1 {
					t.Errorf("Jobs = %+v, Duration = %+v", s.Jobs, s.Duration)
				}
				if e.lines(kindAPI) != 1 {
					t.Errorf("api の行 = %d, want 1 (途中の補完は書かない)", e.lines(kindAPI))
				}
			},
		},
		{
			name: "少数のとき: 5 件未満は数と範囲だけ",
			run: func(e *env) {
				for i := range 4 {
					e.job("mac-1", int64(i+1), 1, mins(i*2), mins(i*2).Add(time.Duration(i+1)*10*time.Second))
				}
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				d := s.Duration
				if d.N != 4 || !eqPtr(d.Min, f(10)) || !eqPtr(d.Max, f(40)) || d.Median != nil || d.P90 != nil {
					t.Errorf("Duration = %+v", d)
				}
				if !hasNote(s, NoteFewSamples) {
					t.Errorf("Notes = %v", s.Notes)
				}
			},
		},
		{
			name: "少数のとき: 5 件以上 20 件未満は中央値まで",
			run: func(e *env) {
				for i := range 5 {
					e.job("mac-1", int64(i+1), 1, mins(i*2), mins(i*2).Add(time.Duration(i+1)*10*time.Second))
				}
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				d := s.Duration
				if d.N != 5 || !eqPtr(d.Median, f(30)) || d.P90 != nil {
					t.Errorf("Duration = %+v (median %s)", d, show(d.Median))
				}
			},
		},
		{
			name: "20 件以上なら p90 も出す",
			run: func(e *env) {
				for i := range 20 {
					e.job(fmt.Sprintf("mac-%d", i%4), int64(i+1), 1, mins(i), mins(i).Add(time.Duration(i+1)*time.Second))
				}
			},
			from: mins(0), to: mins(30),
			check: func(t *testing.T, e *env, s Summary) {
				d := s.Duration
				if d.N != 20 || !eqPtr(d.Median, f(10)) || !eqPtr(d.P90, f(18)) || !eqPtr(d.Min, f(1)) || !eqPtr(d.Max, f(20)) {
					t.Errorf("Duration = %+v (median %s p90 %s)", d, show(d.Median), show(d.P90))
				}
				if hasNote(s, NoteFewSamples) {
					t.Errorf("Notes = %v", s.Notes)
				}
			},
		},
		{
			name: "計測不能: 観測が無ければ稼働率を 0 % にしない",
			run: func(e *env) {
				e.now = mins(30)
			},
			from: mins(0), to: mins(30),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Runners.Utilization != nil || s.Runners.Measured != 0 || s.Runners.Unmeasured != 1800 {
					t.Errorf("Runners = %+v", s.Runners)
				}
				if !hasNote(s, NoteNoMeasurement) || hasNote(s, NoteNoJobs) {
					t.Errorf("Notes = %v (計測できない期間を「需要が無い」と言わない)", s.Notes)
				}
			},
		},
		{
			name: "計測不能: 観測の間が 5 秒より空いたら、その間を積算しない",
			run: func(e *env) {
				e.observe(mins(0), mins(1), busy1)
				// スリープなどで 2 分空く
				e.observe(mins(3), mins(4), busy1)
			},
			from: mins(0), to: mins(10), now: mins(4),
			check: func(t *testing.T, e *env, s Summary) {
				if s.Runners.Measured != 120 || s.Runners.Busy != 120 || s.Runners.Unmeasured != 120 || s.Runners.Span != 240 {
					t.Errorf("Runners = %+v", s.Runners)
				}
			},
		},
		{
			name: "未接続と状態不明は分母に入れない。接続していたランナーが無ければ稼働率は出さない",
			run: func(e *env) {
				e.observe(mins(0), mins(5), map[string]string{"mac-1": StatusOffline})
				e.observe(mins(5), mins(10), map[string]string{"mac-1": "starting"})
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				u := s.Runners
				if u.Offline != 300 || u.Unknown != 300 || u.Utilization != nil {
					t.Errorf("Runners = %+v", u)
				}
				if !hasNote(s, NoteNoConnectedRunner) {
					t.Errorf("Notes = %v", s.Notes)
				}
			},
		},
		{
			name: "需要が無い: 観測できていて、終わったジョブが無い。稼働率は 0",
			run: func(e *env) {
				e.observe(mins(0), mins(10), idle1)
			},
			from: mins(0), to: mins(10),
			check: func(t *testing.T, e *env, s Summary) {
				if !eqPtr(s.Runners.Utilization, f(0)) || !hasNote(s, NoteNoJobs) || hasNote(s, NoteNoMeasurement) {
					t.Errorf("Runners = %+v, Notes = %v", s.Runners, s.Notes)
				}
			},
		},
		{
			name: "構成の変化: 期間の中で変われば並べて警告する。同じ構成は書き直さない",
			run: func(e *env) {
				e.rec.Config("aaa", 2)
				e.now = mins(30)
				e.rec.Config("aaa", 2)
				e.now = mins(40)
				e.rec.Config("bbb", 3)
			},
			from: mins(10), to: mins(60),
			check: func(t *testing.T, e *env, s Summary) {
				c := s.Config
				if c.AtStart == nil || c.AtStart.Revision != "aaa" || c.AtStart.Slots != 2 || len(c.Changes) != 1 || c.Changes[0].Slots != 3 || !c.Mixed {
					t.Errorf("Config = %+v", c)
				}
				if !hasNote(s, NoteConfigChanged) || e.lines(kindRev) != 2 {
					t.Errorf("Notes = %v, rev の行 = %d", s.Notes, e.lines(kindRev))
				}
				before := e.summarize(t0.Add(-time.Hour), mins(40))
				if before.Config.Mixed || len(before.Config.Changes) != 1 || before.Config.AtStart != nil {
					t.Errorf("記録を始めたときの構成は変化に数えない: %+v", before.Config)
				}
			},
		},
		{
			name: "期間の端は 10 分の区切りへ広げる。記録より前の期間は注意を出す",
			run: func(e *env) {
				e.now = mins(25)
			},
			from: sec(3, 30), to: sec(21, 1),
			check: func(t *testing.T, e *env, s Summary) {
				if !s.From.Equal(mins(0)) || !s.To.Equal(mins(30)) {
					t.Errorf("期間 = %v 〜 %v", s.From, s.To)
				}
				if s.Runners.Span != 1500 {
					t.Errorf("Span = %v (集計した時刻まで)", s.Runners.Span)
				}
				early := e.summarize(t0.Add(-time.Hour), mins(10))
				if !hasNote(early, NoteBeforeRecords) {
					t.Errorf("Notes = %v", early.Notes)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.run(e)
			if !tt.now.IsZero() {
				e.now = tt.now
			}
			tt.check(t, e, e.summarize(tt.from, tt.to))
			if len(e.logs) > 0 {
				t.Errorf("失敗を記録した: %v", e.logs)
			}
		})
	}
}

// TestRecordsNoIdentifyingValues は、記録にリポジトリ・run の ID が残らないことを確かめる。
func TestRecordsNoIdentifyingValues(t *testing.T) {
	e := newEnv(t)
	e.rec.Hook(Hook{Started: true, At: mins(1), Runner: "mac-1", Repo: "secret-org/secret-repo", RunID: 987654321, Attempt: 1})
	e.rec.API(APIResult{Runner: "mac-1", Repo: "secret-org/secret-repo", RunID: 987654321, Attempt: 1, HookStartedAt: mins(1), Conclusion: "success"})
	data, err := os.ReadFile(filepath.Join(e.dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"secret", "987654321"} {
		if strings.Contains(string(data), s) {
			t.Errorf("記録に %q が残った:\n%s", s, data)
		}
	}
}

// TestRotationAndRetention は、世代を回すこと・回したあとも構成を知っていること・保持の長さより古い記録を使わないことを確かめる。
func TestRotationAndRetention(t *testing.T) {
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "stats"), now: t0}
	e.extra = func(o *Options) { o.MaxFileSize = 2048; o.Retention = 24 * time.Hour }
	e.open(time.Time{})
	e.rec.Config("aaa", 2)
	for i := range 40 {
		e.job("mac-1", int64(i+1), 1, mins(i), mins(i).Add(30*time.Second))
	}
	if _, err := os.Stat(filepath.Join(e.dir, FileName+prevSuffix)); err != nil {
		t.Fatalf("世代を回していない: %v", err)
	}
	for _, name := range []string{FileName, FileName + prevSuffix} {
		info, err := os.Stat(filepath.Join(e.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > 2048 {
			t.Errorf("%s の大きさ %d が上限を超えた", name, info.Size())
		}
		if info.Mode().Perm() != FileMode {
			t.Errorf("%s の権限 = %v", name, info.Mode().Perm())
		}
	}
	if info, err := os.Stat(e.dir); err != nil || info.Mode().Perm() != DirMode {
		t.Errorf("置き場の権限 = %v (%v)", info.Mode().Perm(), err)
	}
	s := e.summarize(mins(0), mins(60))
	if s.Config.AtStart == nil && len(s.Config.Changes) == 0 {
		t.Errorf("世代を回したあとに構成が分からない: %+v", s.Config)
	}
	if s.Jobs.Completed == 0 || s.Jobs.Completed >= 40 {
		t.Errorf("Completed = %d (古い世代は消える)", s.Jobs.Completed)
	}
	if !hasNote(s, NoteBeforeRecords) {
		t.Errorf("Notes = %v", s.Notes)
	}

	// 保持の長さを過ぎたら集計に使わない
	e.now = mins(60).Add(25 * time.Hour)
	later := e.summarize(mins(0), mins(60))
	if later.Jobs.Completed != 0 {
		t.Errorf("保持の長さを過ぎた記録を使った: %+v", later.Jobs)
	}
}

// TestOpenRejectsLinks は、記録のファイルがリンクなら開かないことを確かめる。
func TestOpenRejectsLinks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Dir: dir}); err == nil {
		t.Fatal("リンクの先へ書く Recorder を開いた")
	}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Dir: link}); err == nil {
		t.Fatal("リンクの置き場を使った")
	}
}

// TestBrokenLinesAreSkipped は、壊れた行・版の違う行を飛ばして集計することを確かめる。
func TestBrokenLinesAreSkipped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	h := JobHash("mylab/paper", 1, 1)
	content := strings.Join([]string{
		`{"v":1,"k":"start","t":"2026-12-15T00:01:00Z","r":"mac-1","j":"` + h + `","at":"2026-12-15T00:01:00Z","a":1}`,
		`{"v":1,"k":"end","t":"2026-12-15T00:02:00Z","r":"mac-1","j":"` + h + `","at":"2026-12-15T00:02:00Z","a":1`,
		`{"v":2,"k":"end","t":"2026-12-15T00:02:00Z","r":"mac-1","j":"` + h + `","at":"2026-12-15T00:02:00Z","a":1}`,
		`{"v":1,"k":"mystery","t":"2026-12-15T00:02:00Z"}`,
		`not json`,
		`{"v":1,"k":"end","t":"2026-12-15T00:03:00Z","r":"mac-1","j":"` + h + `","at":"2026-12-15T00:03:00Z","a":1}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	now := mins(10)
	rec, err := Open(Options{Dir: dir, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := rec.Summarize(mins(0), mins(10))
	if err != nil {
		t.Fatal(err)
	}
	if s.Jobs.Completed != 1 || s.Duration.N != 1 || !eqPtr(s.Duration.Min, f(120)) {
		t.Errorf("Jobs = %+v, Duration = %+v", s.Jobs, s.Duration)
	}
	// 再起動のあとに同じ hook を受けても書かない
	rec.Hook(Hook{Started: false, At: mins(3), Runner: "mac-1", Repo: "mylab/paper", RunID: 1, Attempt: 1})
	data, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Count(string(data), `"k":"end"`) != 3 {
		t.Errorf("読み直した hook を書き直した:\n%s", data)
	}
}

// TestOldHooksAreNotWritten は、覚えておく長さより古い hook (受け口の古い行) を書かないことを確かめる。
func TestOldHooksAreNotWritten(t *testing.T) {
	e := newEnv(t)
	e.now = t0.Add(dedupWindow + time.Hour)
	e.rec.Hook(Hook{Started: true, At: t0, Runner: "mac-1", RunID: 1, Attempt: 1})
	e.rec.Hook(Hook{Started: true, At: e.now, Runner: "", RunID: 1, Attempt: 1})
	if e.lines(kindStart) != 0 {
		t.Errorf("start の行 = %d", e.lines(kindStart))
	}
}

// TestClosedRecorderIgnoresWrites は、閉じたあとの記録を捨て、集計は続けられることを確かめる。
func TestClosedRecorderIgnoresWrites(t *testing.T) {
	e := newEnv(t)
	e.observe(mins(0), mins(2), map[string]string{"mac-1": StatusBusy})
	if err := e.rec.Close(); err != nil {
		t.Fatal(err)
	}
	e.rec.Hook(Hook{Started: true, At: mins(2), Runner: "mac-1"})
	e.rec.Observe(mins(3), nil, nil)
	e.rec.Config("x", 1)
	e.rec.API(APIResult{Runner: "mac-1", HookStartedAt: mins(2), Conclusion: "success"})
	if err := e.rec.Close(); err != nil {
		t.Fatal(err)
	}
	s := e.summarize(mins(0), mins(10))
	if s.Runners.Busy != 120 || e.lines(kindStart) != 0 || e.lines(kindRev) != 0 {
		t.Errorf("Runners = %+v, start %d rev %d", s.Runners, e.lines(kindStart), e.lines(kindRev))
	}
}

// templates/update-probe/observe.sh は、同じ式をシェルで計算して hook の記録を探す。値は
// scripts/test/probe-collect.test.mjs と揃えてあり、式を変えるとどちらかが落ちる (#330)。
func TestJobHashFixed(t *testing.T) {
	for run, want := range map[int64]string{11: "82033f9a9ad4", 12: "45b9af44a8ac"} {
		if got := JobHash("example/probe", run, 1); got != want {
			t.Errorf("JobHash(run %d) = %s、期待は %s", run, got, want)
		}
	}
}

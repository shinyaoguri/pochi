package jobstats

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// 観測の間隔は壁時計で測る。darwin の単調時計はスリープ中に進まないので、単調時計で測ると、
// 8 時間のスリープの前後の観測が 1 秒しか空いていないように見え、スリープ中を直前の状態 (busy など) で積算してしまう。
// 単調時計の値を持つ時刻 (time.Now() からの Add) と持たない時刻で、積算が変わらないことと、
// 覚えておく観測の時刻が単調時計の値を持たないことを確かめる。
func TestObserveIgnoresMonotonicClock(t *testing.T) {
	base := time.Now() // 単調時計の値を持つ
	observe := func(start time.Time) (*Recorder, Summary) {
		t.Helper()
		now := start
		rec, err := Open(Options{Dir: filepath.Join(t.TempDir(), "stats"), Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		busy := []RunnerState{{Name: "mac-1", Status: StatusBusy}}
		for i := range 61 {
			now = start.Add(time.Duration(i) * time.Second)
			rec.Observe(now, busy, nil)
		}
		s, err := rec.Summarize(start.Add(-time.Hour), start.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return rec, s
	}
	withMono, a := observe(base)
	_, b := observe(base.Round(0))
	if !reflect.DeepEqual(a.Runners, b.Runners) || a.Runners.Busy != 60 {
		t.Errorf("単調時計の有無で積算が変わった:\n  あり %+v\n  なし %+v", a.Runners, b.Runners)
	}
	if last := withMono.last.at; last != last.Round(0) {
		t.Errorf("観測の時刻に単調時計の値を残した: %v", last)
	}
}

// hook の時刻は秒単位なので、同じランナーで前のジョブの終了と次のジョブの開始が同じ秒になる。
// 記録した順 (受け口の順) で組にし、前のジョブを「終わった時刻が分からない」にしない。
// 同じ秒に始まって終わる短いジョブと、同じ run・試行の matrix のジョブも確かめる。
func TestHooksInTheSameSecond(t *testing.T) {
	tests := []struct {
		name string
		run  func(e *env)
		// 終わったジョブ・hook の時刻の実行時間 (秒、短い順)
		completed int
		durations []float64
	}{
		{
			name: "前のジョブの終了と次のジョブの開始が同じ秒",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(1), mins(2))
				e.job("mac-1", 2, 1, mins(2), mins(4))
			},
			completed: 2, durations: []float64{60, 120},
		},
		{
			name: "同じ run・試行の matrix のジョブが同じ秒で続く",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(1), mins(2))
				e.job("mac-1", 1, 1, mins(2), mins(5))
			},
			completed: 2, durations: []float64{60, 180},
		},
		{
			name: "同じ秒に始まって終わる短いジョブ",
			run: func(e *env) {
				e.job("mac-1", 1, 1, mins(1), mins(1))
				e.job("mac-1", 2, 1, mins(1), mins(3))
			},
			completed: 2, durations: []float64{0, 120},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.run(e)
			s := e.summarize(mins(0), mins(10))
			if s.Jobs.Completed != tt.completed || s.Jobs.EndUnknown != 0 || s.Duration.Missing != 0 || s.Duration.N != len(tt.durations) {
				t.Fatalf("Jobs = %+v, Duration = %+v", s.Jobs, s.Duration)
			}
			if !eqPtr(s.Duration.Min, f(tt.durations[0])) || !eqPtr(s.Duration.Max, f(tt.durations[len(tt.durations)-1])) {
				t.Errorf("実行時間 = %s 〜 %s, want %v", show(s.Duration.Min), show(s.Duration.Max), tt.durations)
			}
		})
	}
}

// 期間の全体で長いジョブが動いていたら、終わったジョブが無くても「ジョブが無かった」と言わない。
func TestNoJobsNoteWithLongJob(t *testing.T) {
	e := newEnv(t)
	e.hook(true, "mac-1", 1, 1, mins(0))
	e.observe(mins(0), mins(10), map[string]string{"mac-1": StatusBusy})
	s := e.summarize(mins(0), mins(10))
	if s.Jobs.RunningAtEnd != 1 || !eqPtr(s.Runners.Utilization, f(1)) {
		t.Fatalf("Jobs = %+v, Runners = %+v", s.Jobs, s.Runners)
	}
	if hasNote(s, NoteNoJobs) {
		t.Errorf("Notes = %v", s.Notes)
	}

	// 終わりの hook を取りこぼしたジョブで busy だった時間がある期間も同じ
	e2 := newEnv(t)
	e2.observe(mins(0), mins(10), map[string]string{"mac-1": StatusBusy})
	if s := e2.summarize(mins(0), mins(10)); hasNote(s, NoteNoJobs) {
		t.Errorf("busy の時間があるのに「ジョブが無かった」: %v", s.Notes)
	}
}

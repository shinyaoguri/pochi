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
			rec.Observe(now, busy)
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

package jobstats

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	gib = 1 << 30
	mib = 1 << 20
)

func u64(v uint64) *uint64 { return &v }

func eqU64(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// loadLines は記録のファイル (いまの世代) の load の行を読む。
func (e *env) loadLines() []record {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, FileName))
	if err != nil {
		e.t.Fatal(err)
	}
	var out []record
	for _, rec := range parseRecords(data) {
		if rec.K == kindLoad {
			out = append(out, rec)
		}
	}
	return out
}

// TestLoadByBusy は、負荷を同時に busy だった数ごとに積算し、期間の集計で平均・割合・最大・最小を出すことを確かめる。
// スワップと作業先の空きが無い間は未確認 (0 ではない)、負荷が無い間は測れていない (集計の分母に入れない)。
func TestLoadByBusy(t *testing.T) {
	e := newEnv(t)
	idle := map[string]string{"mac-1": StatusIdle, "mac-2": StatusIdle}
	one := map[string]string{"mac-1": StatusBusy, "mac-2": StatusIdle}
	two := map[string]string{"mac-1": StatusBusy, "mac-2": StatusBusy}

	e.load = &Load{CPU: 0.1, Mem: 0.5, Thermal: "nominal",
		SwapMeasured: true, SwapUsedBytes: 1 * gib, WorkMeasured: true, WorkAvailBytes: 100e9}
	e.observe(mins(0), mins(10), idle)
	e.load = &Load{CPU: 0.95, Mem: 0.92, Thermal: "fair",
		SwapMeasured: true, SwapUsedBytes: 2 * gib, SwapOutBytesPerSec: 1 * mib, SwapInBytesPerSec: 2 * mib, WorkMeasured: true, WorkAvailBytes: 90e9}
	e.observe(mins(10), mins(20), one)
	// スワップと作業先の空きは測れていない
	e.load = &Load{CPU: 1, Mem: 0.8, Thermal: "serious"}
	e.observe(mins(20), mins(30), two)
	// 負荷を測れていない (ランナーの状態は観測できている)
	e.load = nil
	e.observe(mins(30), mins(40), idle)

	s := e.summarize(mins(0), mins(40))
	l := s.Load
	if l.Measured != 1800 || l.Unmeasured != 600 || s.Runners.Measured != 2400 {
		t.Errorf("Measured = %v, Unmeasured = %v (runners %v)", l.Measured, l.Unmeasured, s.Runners.Measured)
	}
	want := LoadFigures{
		CPUMean: f(0.6833), CPUHigh: f(0.6667), MemMean: f(0.74), MemMax: f(0.92), MemHigh: f(0.3333),
		SwapOut: f(600 * mib), SwapOutPerHour: f(600 * mib * 3), SwapIn: f(1200 * mib), SwapInPerHour: f(1200 * mib * 3),
		ThermalElevated: f(0.6667), ThermalSerious: f(0.3333),
	}
	if !reflect.DeepEqual(l.LoadFigures, want) {
		t.Errorf("LoadFigures = %s, want %s", showJSON(l.LoadFigures), showJSON(want))
	}
	if l.SwapMeasured != 1200 || l.SwapInMeasured != 1200 || !eqU64(l.SwapUsedMax, u64(2*gib)) || l.WorkMeasured != 1200 || !eqU64(l.WorkAvailMin, u64(90e9)) {
		t.Errorf("swap %v %v, work %v %v", l.SwapMeasured, l.SwapUsedMax, l.WorkMeasured, l.WorkAvailMin)
	}
	wantBusy := []LoadByBusy{
		{Busy: 0, Measured: 600, SwapMeasured: 600, SwapInMeasured: 600, LoadFigures: LoadFigures{
			CPUMean: f(0.1), CPUHigh: f(0), MemMean: f(0.5), MemMax: f(0.5), MemHigh: f(0),
			SwapOut: f(0), SwapOutPerHour: f(0), SwapIn: f(0), SwapInPerHour: f(0), ThermalElevated: f(0), ThermalSerious: f(0)}},
		{Busy: 1, Measured: 600, SwapMeasured: 600, SwapInMeasured: 600, LoadFigures: LoadFigures{
			CPUMean: f(0.95), CPUHigh: f(1), MemMean: f(0.92), MemMax: f(0.92), MemHigh: f(1),
			SwapOut: f(600 * mib), SwapOutPerHour: f(600 * mib * 6), SwapIn: f(1200 * mib), SwapInPerHour: f(1200 * mib * 6), ThermalElevated: f(1), ThermalSerious: f(0)}},
		// スワップを測れていないので、書き出しと読み込みは null (0 ではない)
		{Busy: 2, Measured: 600, LoadFigures: LoadFigures{
			CPUMean: f(1), CPUHigh: f(1), MemMean: f(0.8), MemMax: f(0.8), MemHigh: f(0),
			ThermalElevated: f(1), ThermalSerious: f(1)}},
	}
	if !reflect.DeepEqual(l.ByBusy, wantBusy) {
		t.Errorf("ByBusy = %s,\nwant %s", showJSON(l.ByBusy), showJSON(wantBusy))
	}
	if !hasNote(s, NotePartialLoad) || hasNote(s, NoteNoLoad) {
		t.Errorf("Notes = %v", s.Notes)
	}

	// 積算中の 10 分 (負荷が無い) の行はまだ無い。負荷の無い 10 分は、閉じても負荷の行を書かない
	if n := len(e.loadLines()); n != 3 {
		t.Errorf("load の行 = %d, want 3", n)
	}
	if err := e.rec.Close(); err != nil {
		t.Fatal(err)
	}
	lines := e.loadLines()
	if len(lines) != 3 || e.lines(kindSlots) != 4 {
		t.Fatalf("load の行 = %d, slots の行 = %d", len(lines), e.lines(kindSlots))
	}
	if got := lines[1]; !got.T.Equal(mins(10)) || len(got.L) != 2 || got.L[0] != (loadBin{}) || got.SX != 2*gib || got.WS != 600 || got.WM != 90e9 {
		t.Errorf("10 分目の load の行 = %+v", got)
	}
	if got := lines[2]; got.SX != 0 || got.WS != 0 || got.WM != 0 || got.L[2].SS != 0 || got.L[2].IS != 0 || got.L[2].TS != 600 {
		t.Errorf("20 分目の load の行 = %+v (スワップと作業先の空きは書かない)", got)
	}
	// 0 の項目は書かない
	data, _ := os.ReadFile(filepath.Join(e.dir, FileName))
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(line, `"k":"load"`) && (strings.Contains(line, `:0,`) || strings.Contains(line, `:0}`)) {
			t.Errorf("0 の項目を書いた: %s", line)
		}
	}

	// 閉じたあとも同じ集計になる (積算中の 10 分を書いたものと、集計で足したものが同じ)
	if again := e.summarize(mins(0), mins(40)); !reflect.DeepEqual(again.Load, l) {
		t.Errorf("閉じたあとの Load = %s,\nwant %s", showJSON(again.Load), showJSON(l))
	}
}

// TestLoadPending は、積算中の 10 分の負荷も集計に入ることを確かめる。
func TestLoadPending(t *testing.T) {
	e := newEnv(t)
	e.load = &Load{CPU: 0.5, Mem: 0.5, Thermal: "nominal"}
	e.observe(mins(0), mins(5), map[string]string{"mac-1": StatusBusy})
	if n := len(e.loadLines()); n != 0 {
		t.Fatalf("load の行 = %d (まだ 10 分の途中)", n)
	}
	l := e.summarize(mins(0), mins(10)).Load
	if l.Measured != 300 || len(l.ByBusy) != 1 || l.ByBusy[0].Busy != 1 || !eqPtr(l.CPUMean, f(0.5)) {
		t.Errorf("Load = %s", showJSON(l))
	}
	if l.SwapOut != nil || l.SwapOutPerHour != nil || l.SwapIn != nil || l.SwapInPerHour != nil || l.SwapUsedMax != nil || l.WorkAvailMin != nil {
		t.Errorf("測れていないスワップと作業先の空きを出した: %s", showJSON(l))
	}
}

// TestLoadGap は、観測の間が MaxGap より空いたら (スリープ)、負荷もその間を積算しないことを確かめる。
func TestLoadGap(t *testing.T) {
	e := newEnv(t)
	e.load = &Load{CPU: 1, Mem: 1, Thermal: "critical", SwapMeasured: true, SwapOutBytesPerSec: mib}
	runners := []RunnerState{{Name: "mac-1", Status: StatusIdle}}
	e.rec.Observe(mins(0), runners, e.load)
	e.rec.Observe(sec(0, 4), runners, e.load)
	// 5 秒より空いた
	e.rec.Observe(sec(1, 0), runners, e.load)
	e.now = sec(1, 0)
	l := e.summarize(mins(0), mins(10)).Load
	if l.Measured != 4 || !eqPtr(l.SwapOut, f(4*mib)) || !eqPtr(l.ThermalSerious, f(1)) {
		t.Errorf("Load = %s", showJSON(l))
	}
}

// TestLoadMissing は、負荷を記録していない記録 (この機能より前の版) と、負荷を 1 秒も測れていない期間を、0 にせず null で出すことを確かめる。
func TestLoadMissing(t *testing.T) {
	e := newEnv(t)
	e.observe(mins(0), mins(10), map[string]string{"mac-1": StatusIdle})
	s := e.summarize(mins(0), mins(10))
	l := s.Load
	if l.Measured != 0 || l.Unmeasured != 600 || l.CPUMean != nil || l.MemMax != nil || l.ThermalElevated != nil || l.SwapOut != nil ||
		len(l.ByBusy) != 0 || l.ByBusy == nil {
		t.Errorf("Load = %s", showJSON(l))
	}
	if !hasNote(s, NoteNoLoad) || hasNote(s, NotePartialLoad) {
		t.Errorf("Notes = %v", s.Notes)
	}
	// ランナーの状態も観測できていなければ、負荷の注意は出さない (計測できていないの注意に任せる)
	e.now = mins(70)
	empty := e.summarize(mins(60), mins(70))
	if hasNote(empty, NoteNoLoad) || hasNote(empty, NotePartialLoad) || !hasNote(empty, NoteNoMeasurement) {
		t.Errorf("Notes = %v", empty.Notes)
	}
	b, _ := json.Marshal(l)
	for _, key := range []string{`"cpuMean":null`, `"swapUsedMaxBytes":null`, `"workAvailMinBytes":null`, `"byBusy":[]`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("JSON に %s が無い: %s", key, b)
		}
	}
}

// TestLoadSwapInOldRecords は、読み込みを記録しない版の行 (is が無い) を、読み込みが 0 ではなく未確認として読むことを確かめる。
// 新しい版の行と混ざった期間では、1 時間あたりの読み込みを、読み込みを測れた秒だけで割る。
func TestLoadSwapInOldRecords(t *testing.T) {
	old := parseRecords([]byte(`{"v":1,"k":"load","t":"2026-12-01T00:00:00Z","l":[{"s":600,"c":300,"m":300,"ss":600,"so":1048576}]}` + "\n"))
	if len(old) != 1 {
		t.Fatalf("古い行を %d 行読んだ", len(old))
	}
	from := old[0].T
	l := sumLoad(old, from, from.Add(BucketSize), BucketSize)
	if l.SwapInMeasured != 0 || l.SwapIn != nil || l.SwapInPerHour != nil || !eqPtr(l.SwapOut, f(mib)) || l.ByBusy[0].SwapIn != nil {
		t.Errorf("Load = %s", showJSON(l))
	}
	if b, _ := json.Marshal(l); !strings.Contains(string(b), `"swapInBytesPerHour":null`) {
		t.Errorf("JSON = %s", b)
	}

	mixed := append(old, record{K: kindLoad, T: from.Add(BucketSize), L: []loadBin{{S: 600, SS: 600, IS: 600, SI: 6 * mib}}})
	l = sumLoad(mixed, from, from.Add(2*BucketSize), 2*BucketSize)
	if l.SwapMeasured != 1200 || l.SwapInMeasured != 600 || !eqPtr(l.SwapIn, f(6*mib)) || !eqPtr(l.SwapInPerHour, f(36*mib)) {
		t.Errorf("Load = %s", showJSON(l))
	}
}

// TestLoadLineSize は、負荷の行が小さいこと (記録の大きさの見積もり。docs/decisions/0052 の追記) を確かめる。
func TestLoadLineSize(t *testing.T) {
	e := newEnv(t)
	states := []map[string]string{
		{"mac-1": StatusIdle, "mac-2": StatusIdle, "mac-3": StatusIdle},
		{"mac-1": StatusBusy, "mac-2": StatusIdle, "mac-3": StatusIdle},
		{"mac-1": StatusBusy, "mac-2": StatusBusy, "mac-3": StatusIdle},
		{"mac-1": StatusBusy, "mac-2": StatusBusy, "mac-3": StatusBusy},
	}
	for i, st := range states {
		e.load = &Load{CPU: 0.123456 * float64(i+1), Mem: 0.654321, Thermal: "fair",
			SwapMeasured: true, SwapUsedBytes: 3*gib + 12345, SwapOutBytesPerSec: 1234567, SwapInBytesPerSec: 7654321, WorkMeasured: true, WorkAvailBytes: 123456789012}
		e.observe(sec(2*i, 30), sec(2*i+2, 30), st)
	}
	if err := e.rec.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(e.dir, FileName))
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(line, `"k":"load"`) {
			t.Logf("%d バイト: %s", len(line)+1, line)
		}
		if strings.Contains(line, `"k":"load"`) && len(line) > 600 {
			t.Errorf("load の行が %d バイト: %s", len(line), line)
		}
	}
}

func showJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

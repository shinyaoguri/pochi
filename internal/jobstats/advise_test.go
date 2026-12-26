package jobstats

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// adviceBase は増枠になる集計 (2 枠・24 時間・全部の枠が busy だった割合 50%・余力あり)。各試験はここから 1 つずつ変える。
func adviceBase() Summary {
	return Summary{
		Jobs:    Jobs{Completed: 100},
		Runners: Usage{Measured: 86400, Concurrency: []float64{36000, 7200, 43200}},
		Load: LoadSummary{
			Measured: 86400, WorkMeasured: 86400, WorkAvailMin: u64(100 * gib),
			ByBusy: []LoadByBusy{
				{Busy: 0, Measured: 36000, SwapMeasured: 36000, SwapInMeasured: 36000, LoadFigures: LoadFigures{CPUMean: f(0.05), SwapOut: f(0), SwapOutPerHour: f(0), SwapIn: f(0), SwapInPerHour: f(0)}},
				{Busy: 2, Measured: 43200, SwapMeasured: 43200, SwapInMeasured: 43200, LoadFigures: LoadFigures{
					CPUMean: f(0.5), CPUHigh: f(0.05), MemMean: f(0.6), MemMax: f(0.8), MemHigh: f(0.05),
					SwapOut: f(0), SwapOutPerHour: f(0), SwapIn: f(0), SwapInPerHour: f(0), ThermalElevated: f(0.01), ThermalSerious: f(0)}},
			},
		},
		Config: Config{AtStart: &ConfigState{At: t0, Revision: "abc", Slots: 2}, Changes: []ConfigState{}},
	}
}

// full は adviceBase の、全部の枠 (2 台) が busy だった行。
func full(s *Summary) *LoadByBusy { return &s.Load.ByBusy[len(s.Load.ByBusy)-1] }

// swapRates は、全部の枠が busy だった間のスワップの書き出しと読み込み (バイト/時) を決める。
func swapRates(s *Summary, out, in float64) {
	full(s).SwapOutPerHour, full(s).SwapInPerHour = f(out), f(in)
}

func TestAdvise(t *testing.T) {
	increase := []string{ReasonSaturated, ReasonHeadroom, ReasonQueueUnobserved, ReasonReregisters}
	tests := []struct {
		name    string
		change  func(s *Summary)
		verdict string
		// current・suggested は -1 で null。
		current, suggested int
		reasons            []string
	}{
		{"余力があり、枠がいっぱいの時間が長い", func(*Summary) {}, VerdictIncrease, 2, 3, increase},

		// 保留: 材料が足りない
		{"初めて動かしたばかり (何も無い)", func(s *Summary) { *s = Summary{Config: Config{Changes: []ConfigState{}}} }, VerdictHold, -1, -1,
			[]string{ReasonSlotsUnknown, ReasonShortObservation, ReasonNoLoad, ReasonFewJobs}},
		{"枠数の記録が無い", func(s *Summary) { s.Config.AtStart = nil }, VerdictHold, -1, -1, []string{ReasonSlotsUnknown}},
		{"枠数が 0", func(s *Summary) { s.Config.AtStart.Slots = 0 }, VerdictHold, 0, -1, []string{ReasonNoSlots}},
		{"設定のリビジョンが変わっても、枠数が同じなら保留にしない", func(s *Summary) {
			s.Config.Changes = []ConfigState{{At: t0.Add(time.Hour), Revision: "def", Slots: 2}, {At: t0.Add(2 * time.Hour), Revision: "ghi", Slots: 2}}
			s.Config.Mixed = true
		}, VerdictIncrease, 2, 3, increase},
		{"枠数を変えて元に戻した", func(s *Summary) {
			s.Config.Changes = []ConfigState{{At: t0.Add(time.Hour), Revision: "def", Slots: 3}, {At: t0.Add(2 * time.Hour), Revision: "ghi", Slots: 2}}
			s.Config.Mixed = true
		}, VerdictHold, 2, -1, []string{ReasonConfigChanged}},
		{"期間の途中で枠数が変わった", func(s *Summary) {
			s.Config.Changes = []ConfigState{{At: t0.Add(time.Hour), Revision: "def", Slots: 3}}
			s.Config.Mixed = true
		}, VerdictHold, 3, -1, []string{ReasonConfigChanged}},
		{"記録を始めたのが期間の途中 (構成は 1 つ)", func(s *Summary) {
			s.Config.Changes = []ConfigState{*s.Config.AtStart}
			s.Config.AtStart = nil
		}, VerdictIncrease, 2, 3, increase},
		{"状態を計測できたのが 6 時間に足りない", func(s *Summary) { s.Runners.Measured = 6*3600 - 1 }, VerdictHold, 2, -1, []string{ReasonShortObservation}},
		{"状態を計測できたのが 6 時間ちょうど", func(s *Summary) { s.Runners.Measured = 6 * 3600 }, VerdictIncrease, 2, 3, increase},
		{"負荷を計測できていない", func(s *Summary) { s.Load.Measured = 0 }, VerdictHold, 2, -1, []string{ReasonNoLoad}},
		{"負荷を計測できたのが 6 時間に足りない", func(s *Summary) { s.Load.Measured = 6*3600 - 1 }, VerdictHold, 2, -1, []string{ReasonShortLoad}},
		{"負荷を計測できたのが 6 時間ちょうど", func(s *Summary) { s.Load.Measured = 6 * 3600 }, VerdictIncrease, 2, 3, increase},
		{"終わったジョブが 20 件に足りない", func(s *Summary) { s.Jobs.Completed = 19 }, VerdictHold, 2, -1, []string{ReasonFewJobs}},
		{"終わったジョブが 20 件ちょうど", func(s *Summary) { s.Jobs.Completed = 20 }, VerdictIncrease, 2, 3, increase},
		{"材料が足りなければ、逼迫していても保留", func(s *Summary) {
			s.Jobs.Completed = 5
			swapRates(s, 100*gib, 100*gib)
		}, VerdictHold, 2, -1, []string{ReasonFewJobs}},
		{"全部の枠が busy だった間の負荷が 1 時間に足りない", func(s *Summary) { full(s).Measured = 3599 }, VerdictHold, 2, -1, []string{ReasonShortAllBusyLoad}},
		{"全部の枠が busy だった間の負荷が 1 時間ちょうど", func(s *Summary) { full(s).Measured = 3600 }, VerdictIncrease, 2, 3, increase},
		{"全部の枠が busy だった間の負荷が無い", func(s *Summary) { s.Load.ByBusy = s.Load.ByBusy[:1] }, VerdictHold, 2, -1, []string{ReasonShortAllBusyLoad}},

		// 減枠: 逼迫が続いた
		{"スワップへの書き出しと読み込みが、どちらも 32 GiB/時", func(s *Summary) { swapRates(s, 32*gib, 32*gib) }, VerdictDecrease, 2, 1,
			[]string{ReasonSwapPressure, ReasonReregisters}},
		{"実機で遅くなった 3 枠 (書き出し 158・読み込み 156 MiB/秒)", func(s *Summary) { swapRates(s, 158*3600*mib, 156*3600*mib) }, VerdictDecrease, 2, 1,
			[]string{ReasonSwapPressure, ReasonReregisters}},
		{"実機で遅くならなかった 2 枠 (書き出し 28.6・読み込み 4.2 MiB/秒) では減らさない", func(s *Summary) { swapRates(s, 28.6*3600*mib, 4.2*3600*mib) }, VerdictKeep, 2, 2,
			[]string{ReasonSaturated, ReasonSwapActive}},
		{"実機でふだんのジョブが出している書き出し (2.8 GiB/時) では減らさない", func(s *Summary) { swapRates(s, 2.8*gib, 32*gib) }, VerdictKeep, 2, 2,
			[]string{ReasonSaturated, ReasonSwapActive}},
		{"スワップへの書き出しが 32 GiB/時 に少し足りない", func(s *Summary) { swapRates(s, 32*gib-1, 32*gib) }, VerdictKeep, 2, 2,
			[]string{ReasonSaturated, ReasonSwapActive}},
		{"スワップからの読み込みが 32 GiB/時 に少し足りない", func(s *Summary) { swapRates(s, 32*gib, 32*gib-1) }, VerdictKeep, 2, 2,
			[]string{ReasonSaturated, ReasonSwapActive}},
		{"読み込みを計測していない古い記録では、書き出しだけで減らさず、増やしもしない", func(s *Summary) {
			swapRates(s, 200*gib, 0)
			r := full(s)
			r.SwapInMeasured, r.SwapIn, r.SwapInPerHour = 0, nil, nil
		}, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonSwapActive}},
		{"読み込みを計測できたのが 30 分に足りなければ、逼迫に数えない", func(s *Summary) {
			swapRates(s, 200*gib, 200*gib)
			full(s).SwapInMeasured = 1799
		}, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonSwapActive}},
		{"読み込みを計測できたのが 30 分ちょうど", func(s *Summary) {
			swapRates(s, 200*gib, 200*gib)
			full(s).SwapInMeasured = 1800
		}, VerdictDecrease, 2, 1, []string{ReasonSwapPressure, ReasonReregisters}},
		{"読み込みだけでは、増やさない理由にしない", func(s *Summary) { swapRates(s, 0, 40*gib) }, VerdictIncrease, 2, 3, increase},
		{"熱状態が serious 以上の割合が 10%", func(s *Summary) { full(s).ThermalSerious, full(s).ThermalElevated = f(0.10), f(0.10) }, VerdictDecrease, 2, 1,
			[]string{ReasonThermalPressure, ReasonReregisters}},
		{"熱状態が serious 以上の割合が 10% に足りない", func(s *Summary) { full(s).ThermalSerious, full(s).ThermalElevated = f(0.0999), f(0.0999) }, VerdictKeep, 2, 2,
			[]string{ReasonSaturated, ReasonThermalElevated}},
		{"メモリが 90% 以上の割合が 50% で、書き出しもある", func(s *Summary) { full(s).MemHigh, full(s).SwapOut = f(0.5), f(1) }, VerdictDecrease, 2, 1,
			[]string{ReasonMemoryPressure, ReasonReregisters}},
		{"メモリが 90% 以上の割合が 50% でも、書き出しが無い", func(s *Summary) { full(s).MemHigh = f(0.5) }, VerdictKeep, 2, 2,
			[]string{ReasonSaturated, ReasonMemoryHigh}},
		{"作業先の空きが 10 GiB に足りない", func(s *Summary) { s.Load.WorkAvailMin = u64(10*gib - 1) }, VerdictDecrease, 2, 1,
			[]string{ReasonDiskPressure, ReasonReregisters}},
		{"作業先の空きが 10 GiB ちょうど", func(s *Summary) { s.Load.WorkAvailMin = u64(10 * gib) }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonWorkLow}},
		{"作業先の空きが 20 GiB ちょうど", func(s *Summary) { s.Load.WorkAvailMin = u64(20 * gib) }, VerdictIncrease, 2, 3, increase},
		{"逼迫が重なった (続く逼迫)", func(s *Summary) {
			r := full(s)
			swapRates(s, 40*gib, 40*gib)
			r.SwapOut, r.MemHigh, r.ThermalSerious, r.ThermalElevated = f(480*gib), f(0.8), f(0.4), f(0.9)
			s.Load.WorkAvailMin = u64(5 * gib)
		}, VerdictDecrease, 2, 1, []string{ReasonSwapPressure, ReasonThermalPressure, ReasonMemoryPressure, ReasonDiskPressure, ReasonReregisters}},
		{"枠がいっぱいでなくても、逼迫していれば減枠 (増枠より先)", func(s *Summary) {
			s.Runners.Concurrency = []float64{70000, 10000, 6400}
			swapRates(s, 40*gib, 40*gib)
			full(s).Measured, full(s).SwapMeasured, full(s).SwapInMeasured = 6400, 6400, 6400
		}, VerdictDecrease, 2, 1, []string{ReasonSwapPressure, ReasonReregisters}},
		{"枠が 1 つで逼迫している", func(s *Summary) {
			s.Config.AtStart.Slots = 1
			s.Runners.Concurrency = []float64{36000, 50400}
			full(s).Busy = 1
			swapRates(s, 40*gib, 40*gib)
		}, VerdictKeep, 1, 1, []string{ReasonSwapPressure, ReasonAtMinimum}},
		{"枠が 1 つで作業先の空きが足りない", func(s *Summary) {
			s.Config.AtStart.Slots = 1
			s.Runners.Concurrency = []float64{36000, 50400}
			full(s).Busy = 1
			s.Load.WorkAvailMin = u64(gib)
		}, VerdictKeep, 1, 1, []string{ReasonDiskPressure, ReasonAtMinimum}},

		// 短い山では減らさない
		{"全部の枠が busy だった間の負荷が 30 分に足りなければ、山を逼迫に数えない", func(s *Summary) {
			s.Runners.Concurrency = []float64{80000, 5000, 1400}
			r := full(s)
			swapRates(s, 200*gib, 200*gib)
			r.Measured, r.SwapMeasured, r.SwapInMeasured, r.ThermalSerious, r.MemHigh, r.SwapOut = 1799, 1799, 1799, f(1), f(1), f(gib)
		}, VerdictKeep, 2, 2, []string{ReasonNotSaturated}},
		{"スワップを計測できたのが 30 分に足りなければ、書き出しを逼迫に数えない", func(s *Summary) {
			swapRates(s, 200*gib, 200*gib)
			full(s).SwapMeasured = 1799
		}, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonSwapUnmeasured}},

		// 維持
		{"需要が少ない (空きがあっても減らさない)", func(s *Summary) {
			s.Runners.Concurrency = []float64{80000, 6000, 400}
			s.Load.ByBusy = s.Load.ByBusy[:1]
		}, VerdictKeep, 2, 2, []string{ReasonNotSaturated}},
		{"全部の枠が busy だった割合が 50% に少し足りない", func(s *Summary) { s.Runners.Concurrency[2] = 43195 }, VerdictKeep, 2, 2, []string{ReasonNotSaturated}},
		{"CPU の平均が 60%", func(s *Summary) { full(s).CPUMean = f(0.6) }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonCPUBusy}},
		{"CPU の平均が 60% に少し足りない", func(s *Summary) { full(s).CPUMean = f(0.5999) }, VerdictIncrease, 2, 3, increase},
		{"CPU が 90% 以上の割合が 10%", func(s *Summary) { full(s).CPUHigh = f(0.10) }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonCPUBusy}},
		{"スワップへの書き出しが 256 MiB/時", func(s *Summary) { full(s).SwapOutPerHour = f(256 * mib) }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonSwapActive}},
		{"スワップへの書き出しが 256 MiB/時 に少し足りない", func(s *Summary) { full(s).SwapOutPerHour = f(256*mib - 1) }, VerdictIncrease, 2, 3, increase},
		{"スワップを計測できていない", func(s *Summary) {
			r := full(s)
			r.SwapMeasured, r.SwapOut, r.SwapOutPerHour = 0, nil, nil
		}, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonSwapUnmeasured}},
		{"熱状態が fair 以上の割合が 5%", func(s *Summary) { full(s).ThermalElevated = f(0.05) }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonThermalElevated}},
		{"熱状態が fair 以上の割合が 5% に少し足りない", func(s *Summary) { full(s).ThermalElevated = f(0.0499) }, VerdictIncrease, 2, 3, increase},
		{"メモリが 90% 以上の割合が 10%", func(s *Summary) { full(s).MemHigh = f(0.10) }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonMemoryHigh}},
		{"メモリが 90% 以上の割合が 10% に少し足りない", func(s *Summary) { full(s).MemHigh = f(0.0999) }, VerdictIncrease, 2, 3, increase},
		{"作業先の空きを計測できていない", func(s *Summary) { s.Load.WorkAvailMin = nil }, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonWorkUnmeasured}},
		{"余力が無いものが重なった", func(s *Summary) {
			r := full(s)
			r.CPUMean, r.ThermalElevated, r.MemHigh, r.SwapOutPerHour = f(0.95), f(0.3), f(0.2), f(512*mib)
			s.Load.WorkAvailMin = u64(15 * gib)
		}, VerdictKeep, 2, 2, []string{ReasonSaturated, ReasonCPUBusy, ReasonSwapActive, ReasonThermalElevated, ReasonMemoryHigh, ReasonWorkLow}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := adviceBase()
			tt.change(&s)
			a := Advise(s)
			if a.Verdict != tt.verdict || !reflect.DeepEqual(a.Reasons, tt.reasons) {
				t.Errorf("Advise = %s %v, want %s %v", a.Verdict, a.Reasons, tt.verdict, tt.reasons)
			}
			if !eqInt(a.CurrentSlots, tt.current) || !eqInt(a.SuggestedSlots, tt.suggested) {
				t.Errorf("枠数 = %s → %s, want %d → %d", showJSON(a.CurrentSlots), showJSON(a.SuggestedSlots), tt.current, tt.suggested)
			}
			// 動かすのは 1 つだけ
			if a.CurrentSlots != nil && a.SuggestedSlots != nil {
				if d := *a.SuggestedSlots - *a.CurrentSlots; d < -1 || d > 1 || *a.SuggestedSlots < 1 {
					t.Errorf("枠数 = %d → %d", *a.CurrentSlots, *a.SuggestedSlots)
				}
			}
		})
	}
}

func eqInt(p *int, want int) bool {
	if want < 0 {
		return p == nil
	}
	return p != nil && *p == want
}

// TestAdviseBasis は、推奨のもとにした数字を出すことを確かめる。全部の枠が busy だった間は、枠数より多く busy だった間も合わせる。
func TestAdviseBasis(t *testing.T) {
	s := adviceBase()
	s.Runners.Concurrency = []float64{36000, 7200, 36000, 7200}
	s.Load.ByBusy = append(s.Load.ByBusy, LoadByBusy{Busy: 3, Measured: 7200, SwapMeasured: 3600, SwapInMeasured: 1800, LoadFigures: LoadFigures{
		CPUMean: f(0.2), CPUHigh: f(0.35), MemMean: f(0.6), MemMax: f(0.9), MemHigh: f(0.4),
		SwapOut: f(512 * mib), SwapOutPerHour: f(512 * mib), SwapIn: f(256 * mib), SwapInPerHour: f(512 * mib), ThermalElevated: f(0.08), ThermalSerious: f(0.01)}})
	a := Advise(s)
	want := AdviceBasis{
		RunnerMeasured: 86400, LoadMeasured: 86400, CompletedJobs: 100, AllBusy: 43200, AllBusyShare: f(0.5), WorkAvailMin: u64(100 * gib),
		AllBusyLoad: &LoadByBusy{Busy: 2, Measured: 50400, SwapMeasured: 46800, SwapInMeasured: 45000, LoadFigures: LoadFigures{
			CPUMean: f(0.4571), CPUHigh: f(0.0929), MemMean: f(0.6), MemMax: f(0.9), MemHigh: f(0.1),
			SwapOut: f(512 * mib), SwapOutPerHour: f(41297762), SwapIn: f(256 * mib), SwapInPerHour: f(21474836), ThermalElevated: f(0.02), ThermalSerious: f(0.0014)}},
	}
	if !reflect.DeepEqual(a.Basis, want) {
		t.Errorf("Basis = %s,\nwant %s", showJSON(a.Basis), showJSON(want))
	}
	if a.Verdict != VerdictKeep || !reflect.DeepEqual(a.Reasons, []string{ReasonSaturated, ReasonMemoryHigh}) {
		t.Errorf("Advise = %s %v", a.Verdict, a.Reasons)
	}

	// 合わせる行が 1 つなら、そのままの値 (Busy だけ枠数にする)
	one := adviceBase()
	one.Load.ByBusy[1].Busy = 4
	if got := Advise(one).Basis.AllBusyLoad; got == nil || got.Busy != 2 || !reflect.DeepEqual(got.LoadFigures, full(&one).LoadFigures) {
		t.Errorf("AllBusyLoad = %s", showJSON(got))
	}

	// 枠数が分からなければ、全部の枠が busy だった間は出さない
	unknown := adviceBase()
	unknown.Config.AtStart = nil
	if b := Advise(unknown).Basis; b.AllBusy != 0 || b.AllBusyShare != nil || b.AllBusyLoad != nil || b.RunnerMeasured != 86400 {
		t.Errorf("Basis = %s", showJSON(b))
	}

	// JSON の形
	data, _ := json.Marshal(Advise(Summary{}))
	for _, key := range []string{`"verdict":"hold"`, `"currentSlots":null`, `"suggestedSlots":null`, `"reasons":["slots_unknown"`,
		`"allBusyShare":null`, `"allBusyLoad":null`, `"workAvailMinBytes":null`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("JSON に %s が無い: %s", key, data)
		}
	}
}

// adviceRecords は、2 枠が hours 時間ずっと busy で、余力がある記録と、終わったジョブ jobs 件。
func adviceRecords(hours, jobs int) []record {
	two := 2
	recs := []record{{K: kindRev, T: t0.Add(-time.Hour), Rev: "abc", N: &two}}
	for m := 0; m < hours*60; m += 10 {
		at := mins(m)
		recs = append(recs,
			record{K: kindSlots, T: at, M: 600, RS: map[string][4]float64{"mac-1": {0, 600}, "mac-2": {0, 600}}, CC: []float64{0, 0, 600}},
			record{K: kindLoad, T: at, L: []loadBin{{}, {}, {S: 600, C: 300, M: 360, MX: 0.7, SS: 600}}, WS: 600, WM: 100 * gib})
	}
	for i := range jobs {
		start, end := mins(i*10), mins(i*10).Add(9*time.Minute)
		hash := "job" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		recs = append(recs,
			record{K: kindStart, T: start, R: "mac-1", J: hash, At: &start, A: 1},
			record{K: kindEnd, T: end, R: "mac-1", J: hash, At: &end, A: 1})
	}
	return recs
}

// TestAdviseFromRecords は、記録から集計したもの (summarize) に推奨が入ることを確かめる。
func TestAdviseFromRecords(t *testing.T) {
	now := mins(8 * 60)
	s := summarize(adviceRecords(8, 30), mins(0), now, now, DefaultRetention)
	if a := s.Advice; a.Verdict != VerdictIncrease || !eqInt(a.SuggestedSlots, 3) || !eqPtr(a.Basis.AllBusyShare, f(1)) ||
		a.Basis.AllBusyLoad == nil || !eqPtr(a.Basis.AllBusyLoad.CPUMean, f(0.5)) || a.Basis.CompletedJobs != 30 {
		t.Errorf("Advice = %s", showJSON(a))
	}

	// 始めたばかり (1 時間・5 件) なら保留
	early := summarize(adviceRecords(1, 5), mins(0), mins(60), mins(60), DefaultRetention)
	if a := early.Advice; a.Verdict != VerdictHold ||
		!reflect.DeepEqual(a.Reasons, []string{ReasonShortObservation, ReasonShortLoad, ReasonFewJobs}) || !eqInt(a.CurrentSlots, 2) {
		t.Errorf("Advice = %s", showJSON(a))
	}

	// 途中で枠数を変えたら保留
	three := 3
	now = mins(16 * 60)
	recs := append(adviceRecords(16, 96), record{K: kindRev, T: mins(4 * 60), Rev: "def", N: &three})
	changed := summarize(recs, mins(0), now, now, DefaultRetention)
	if a := changed.Advice; a.Verdict != VerdictHold || !reflect.DeepEqual(a.Reasons, []string{ReasonConfigChanged}) || !eqInt(a.CurrentSlots, 3) {
		t.Errorf("Advice = %s", showJSON(a))
	}
	// 変えたあとの期間だけなら、変えたあとの枠数で判断する (3 枠のうち 2 台しか busy でないので維持)
	after := summarize(recs, mins(4*60), now, now, DefaultRetention)
	if a := after.Advice; a.Verdict != VerdictKeep || !reflect.DeepEqual(a.Reasons, []string{ReasonNotSaturated}) || !eqInt(a.SuggestedSlots, 3) ||
		!eqPtr(a.Basis.AllBusyShare, f(0)) || a.Basis.AllBusyLoad != nil {
		t.Errorf("Advice = %s", showJSON(a))
	}
	data, _ := json.Marshal(s)
	if !strings.Contains(string(data), `"advice":{"verdict":"increase"`) {
		t.Errorf("集計の JSON に advice が無い: %s", data)
	}
}

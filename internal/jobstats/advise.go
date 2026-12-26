package jobstats

import (
	"slices"
	"time"
)

// Advice は、期間の集計から出す枠数 (runners[].count の合計) の推奨 (docs/decisions/0062)。
// 推奨を見せるだけで、枠数を変えるのは人 (設定リポジトリの pochi.yaml)。pochi は自動では変えない。
type Advice struct {
	// Verdict は Verdict* の値。
	Verdict string `json:"verdict"`
	// CurrentSlots は期間の終わりの枠数。分からなければ null。
	CurrentSlots *int `json:"currentSlots"`
	// SuggestedSlots は勧める枠数。増枠・減枠は CurrentSlots から 1 つだけ動かし、維持は CurrentSlots と同じ。保留なら null。
	SuggestedSlots *int `json:"suggestedSlots"`
	// Reasons は理由 (Reason* の値)。決め手を先に、添え書き (待ち時間を見ていない・登録し直し) を後に並べる。
	Reasons []string    `json:"reasons"`
	Basis   AdviceBasis `json:"basis"`
}

// AdviceBasis は推奨のもとにした数字。
type AdviceBasis struct {
	// RunnerMeasured・LoadMeasured はランナーの状態と負荷を計測できた長さ。CompletedJobs は終わったジョブの数。
	RunnerMeasured float64 `json:"runnerMeasuredSeconds"`
	LoadMeasured   float64 `json:"loadMeasuredSeconds"`
	CompletedJobs  int     `json:"completedJobs"`
	// AllBusy は、同時に busy だった数が CurrentSlots 以上だった (全部の枠が busy だった) 長さ。AllBusyShare は RunnerMeasured に占める割合 (分母が 0・枠数が分からない・構成が混ざるなら null)。
	AllBusy      float64  `json:"allBusySeconds"`
	AllBusyShare *float64 `json:"allBusyShare"`
	// AllBusyLoad は、全部の枠が busy だった間の負荷 (Load.ByBusy のうち CurrentSlots 以上を合わせたもの。Busy は CurrentSlots)。測れていない・構成が混ざるなら null。
	AllBusyLoad *LoadByBusy `json:"allBusyLoad"`
	// WorkAvailMin は期間の作業先の空きの最小 (Load.WorkAvailMin と同じ)。
	WorkAvailMin *uint64 `json:"workAvailMinBytes"`
}

// 推奨 (Advice.Verdict)。
const (
	VerdictIncrease = "increase"
	VerdictKeep     = "keep"
	VerdictDecrease = "decrease"
	VerdictHold     = "hold"
)

// 推奨の理由 (Advice.Reasons)。値は変えない約束 (JSON を読むものが見分ける)。
const (
	// 保留の理由。当てはまるものを全部並べる。

	// ReasonSlotsUnknown は、期間の枠数の記録が無い (設定の同期をしない動かし方・記録より前)。
	ReasonSlotsUnknown = "slots_unknown"
	// ReasonNoSlots は、枠数が 0。
	ReasonNoSlots = "no_slots"
	// ReasonConfigChanged は、期間の中で枠数が変わった。前後の数字が混ざる。
	ReasonConfigChanged = "config_changed"
	// ReasonShortObservation は、ランナーの状態を計測できた長さが AdviceMinObserved に足りない。
	ReasonShortObservation = "short_observation"
	// ReasonNoLoad は、負荷を 1 秒も計測できていない。
	ReasonNoLoad = "no_load"
	// ReasonShortLoad は、負荷を計測できた長さが AdviceMinLoad に足りない。
	ReasonShortLoad = "short_load"
	// ReasonFewJobs は、終わったジョブが AdviceMinJobs に足りない。
	ReasonFewJobs = "few_jobs"
	// ReasonShortAllBusyLoad は、全部の枠が busy だった時間は長いが、その間に負荷を計測できた長さが AdviceMinAllBusyLoad に足りない。
	ReasonShortAllBusyLoad = "short_all_busy_load"

	// 逼迫 (減枠の理由。枠が 1 つなら維持の理由)。

	// ReasonSwapPressure は、全部の枠が busy だった間のスワップへの書き出しが 1 時間あたり AdvicePressureSwapOut 以上で、
	// 読み込みも AdvicePressureSwapIn 以上。書き出しだけなら、使っていないページの 1 度だけの追い出しかもしれない。
	ReasonSwapPressure = "swap_pressure"
	// ReasonThermalPressure は、全部の枠が busy だった間、熱状態が serious 以上だった割合が AdvicePressureThermal 以上。
	ReasonThermalPressure = "thermal_pressure"
	// ReasonMemoryPressure は、全部の枠が busy だった間、メモリの使用率が HighLoad 以上だった割合が AdvicePressureMemHigh 以上で、スワップへの書き出しもあった。
	ReasonMemoryPressure = "memory_pressure"
	// ReasonDiskPressure は、期間の作業先の空きの最小が AdvicePressureWork 未満。
	ReasonDiskPressure = "disk_pressure"
	// ReasonAtMinimum は、逼迫しているが枠は 1 つで、減らせない。
	ReasonAtMinimum = "at_minimum"

	// 維持・増枠の理由。

	// ReasonNotSaturated は、全部の枠が busy だった割合が AdviceSaturatedShare に届かない (空きがあることは減らす理由にもしない)。
	ReasonNotSaturated = "not_saturated"
	// ReasonSaturated は、全部の枠が busy だった割合が AdviceSaturatedShare 以上。
	ReasonSaturated = "saturated"
	// ReasonHeadroom は、全部の枠が busy だった間の負荷に余力があり、作業先の空きも足りる (増枠の決め手)。
	ReasonHeadroom = "headroom"
	// ReasonCPUBusy は、全部の枠が busy だった間の CPU の平均が AdviceCPUMean 以上か、HighLoad 以上だった割合が AdviceCPUHigh 以上。
	ReasonCPUBusy = "cpu_busy"
	// ReasonSwapActive は、全部の枠が busy だった間のスワップへの書き出しが、1 時間あたり AdviceSwapOut 以上。
	ReasonSwapActive = "swap_active"
	// ReasonSwapUnmeasured は、全部の枠が busy だった間にスワップを計測できた長さが AdvicePressureMin に足りない (未確認を余力とみなさない)。
	ReasonSwapUnmeasured = "swap_unmeasured"
	// ReasonThermalElevated は、全部の枠が busy だった間、熱状態が fair 以上だった割合が AdviceThermalElevated 以上。
	ReasonThermalElevated = "thermal_elevated"
	// ReasonMemoryHigh は、全部の枠が busy だった間、メモリの使用率が HighLoad 以上だった割合が AdviceMemHigh 以上。
	ReasonMemoryHigh = "memory_high"
	// ReasonWorkUnmeasured は、作業先の空きを計測できていない。
	ReasonWorkUnmeasured = "work_unmeasured"
	// ReasonWorkLow は、作業先の空きの最小が AdviceWork 未満。
	ReasonWorkLow = "work_low"

	// 添え書き。

	// ReasonQueueUnobserved は、割り当てを待った時間を見ていない。全部の枠が busy だったことは、待ちがあった「かもしれない」ことしか示さない。
	ReasonQueueUnobserved = "queue_unobserved"
	// ReasonReregisters は、枠数を変えるとランナーが登録し直される。
	ReasonReregisters = "reregisters"
)

// 推奨の数字。根拠は docs/decisions/0062 の表。変えるときは ADR と docs/guide/stats.md と一緒に直す。
const (
	// AdviceMinObserved・AdviceMinLoad は、ランナーの状態と負荷を計測できた長さの下限。足りなければ保留。
	AdviceMinObserved = 6 * time.Hour
	AdviceMinLoad     = 6 * time.Hour
	// AdviceMinJobs は、終わったジョブの数の下限。足りなければ保留。
	AdviceMinJobs = 20
	// AdvicePressureMin は、逼迫を読むのに、全部の枠が busy だった間に負荷を (スワップの書き出しと読み込みはそれぞれを) 計測できた長さの下限。
	// 増枠でも、スワップを計測できた長さがこれに足りなければ余力とみなさない。
	AdvicePressureMin = 30 * time.Minute
	// AdviceMinAllBusyLoad は、増枠を判断するのに、全部の枠が busy だった間に負荷を計測できた長さの下限。
	AdviceMinAllBusyLoad = time.Hour

	// 減枠 (逼迫)。どれか 1 つで減らす。枠が AdviceMinSlots なら減らさない。
	AdvicePressureSwapOut = 32 << 30 // スワップへの書き出し (バイト/時) がこれ以上 (読み込みも AdvicePressureSwapIn 以上のとき)
	AdvicePressureSwapIn  = 32 << 30 // スワップからの読み込み (バイト/時) がこれ以上 (書き出しも AdvicePressureSwapOut 以上のとき)
	AdvicePressureThermal = 0.10     // 熱状態が serious 以上の割合がこれ以上
	AdvicePressureMemHigh = 0.5      // メモリが HighLoad 以上の割合がこれ以上 (スワップへの書き出しもあるとき)
	AdvicePressureWork    = 10 << 30 // 作業先の空きの最小 (バイト) がこれ未満
	AdviceMinSlots        = 1

	// 増枠。全部の枠が busy だった割合が AdviceSaturatedShare 以上で、その間の負荷が全部の上限を下回り、作業先の空きが AdviceWork 以上のときだけ。
	AdviceSaturatedShare  = 0.5
	AdviceCPUMean         = 0.6       // CPU の平均がこれ未満
	AdviceCPUHigh         = 0.10      // CPU が HighLoad 以上の割合がこれ未満
	AdviceSwapOut         = 256 << 20 // スワップへの書き出し (バイト/時) がこれ未満
	AdviceThermalElevated = 0.05      // 熱状態が fair 以上の割合がこれ未満
	AdviceMemHigh         = 0.10      // メモリが HighLoad 以上の割合がこれ未満
	AdviceWork            = 20 << 30  // 作業先の空きの最小 (バイト) がこれ以上
)

// Advise は集計 s から、枠数の推奨を出す (純粋な関数。決め方は docs/decisions/0062)。
//
//  1. 材料が足りなければ保留 (枠数が分からない・期間の中で枠数が変わった・計測が短い・ジョブが少ない)
//  2. 全部の枠が busy だった間に逼迫していれば (か作業先の空きが足りなければ) 減枠。枠が 1 つなら維持
//  3. 全部の枠が busy だった割合が半分に届かなければ維持 (空きを減らす理由にしない)
//  4. 全部の枠が busy だった間の負荷に余力があり、作業先の空きも足りれば増枠。確かめられなければ維持
func Advise(s Summary) Advice {
	a := Advice{Reasons: []string{}, Basis: AdviceBasis{
		RunnerMeasured: s.Runners.Measured, LoadMeasured: s.Load.Measured, CompletedJobs: s.Jobs.Completed, WorkAvailMin: s.Load.WorkAvailMin,
	}}
	hold := func(reasons ...string) Advice {
		a.Verdict, a.SuggestedSlots = VerdictHold, nil
		a.Reasons = append(a.Reasons, reasons...)
		return a
	}

	slots, known := currentSlots(s.Config)
	if known {
		a.CurrentSlots = ptr(slots)
	}
	mixed := slotsChanged(s.Config)
	if known && slots > 0 && !mixed {
		for i, secs := range s.Runners.Concurrency {
			if i >= slots {
				a.Basis.AllBusy += secs
			}
		}
		a.Basis.AllBusy = roundMilli(a.Basis.AllBusy)
		if s.Runners.Measured > 0 {
			a.Basis.AllBusyShare = ptr(round(a.Basis.AllBusy/s.Runners.Measured, 4))
		}
		a.Basis.AllBusyLoad = mergeByBusy(s.Load.ByBusy, slots)
	}

	var holds []string
	switch {
	case !known:
		holds = append(holds, ReasonSlotsUnknown)
	case slots <= 0:
		holds = append(holds, ReasonNoSlots)
	}
	if mixed {
		holds = append(holds, ReasonConfigChanged)
	}
	if s.Runners.Measured < AdviceMinObserved.Seconds() {
		holds = append(holds, ReasonShortObservation)
	}
	switch {
	case s.Load.Measured <= 0:
		holds = append(holds, ReasonNoLoad)
	case s.Load.Measured < AdviceMinLoad.Seconds():
		holds = append(holds, ReasonShortLoad)
	}
	if s.Jobs.Completed < AdviceMinJobs {
		holds = append(holds, ReasonFewJobs)
	}
	if len(holds) > 0 {
		return hold(holds...)
	}

	keep := func(reasons ...string) Advice {
		a.Verdict, a.SuggestedSlots = VerdictKeep, ptr(slots)
		a.Reasons = append(a.Reasons, reasons...)
		return a
	}
	full := a.Basis.AllBusyLoad
	if pressure := pressures(full, s.Load.WorkAvailMin); len(pressure) > 0 {
		if slots <= AdviceMinSlots {
			return keep(append(pressure, ReasonAtMinimum)...)
		}
		a.Verdict, a.SuggestedSlots = VerdictDecrease, ptr(slots-1)
		a.Reasons = append(a.Reasons, pressure...)
		a.Reasons = append(a.Reasons, ReasonReregisters)
		return a
	}

	if a.Basis.AllBusyShare == nil || *a.Basis.AllBusyShare < AdviceSaturatedShare {
		return keep(ReasonNotSaturated)
	}
	if full == nil || full.Measured < AdviceMinAllBusyLoad.Seconds() {
		return hold(ReasonShortAllBusyLoad)
	}
	if short := shortfalls(full, s.Load.WorkAvailMin); len(short) > 0 {
		return keep(append([]string{ReasonSaturated}, short...)...)
	}
	a.Verdict, a.SuggestedSlots = VerdictIncrease, ptr(slots+1)
	a.Reasons = append(a.Reasons, ReasonSaturated, ReasonHeadroom, ReasonQueueUnobserved, ReasonReregisters)
	return a
}

// currentSlots は期間の終わりの枠数。記録が無ければ false。
func currentSlots(c Config) (int, bool) {
	switch {
	case len(c.Changes) > 0:
		return c.Changes[len(c.Changes)-1].Slots, true
	case c.AtStart != nil:
		return c.AtStart.Slots, true
	}
	return 0, false
}

// slotsChanged は、期間の中で枠数が変わったか。設定のリビジョンだけの変化 (更新の版の固定など) は数えない (#416)。
// 1 つの枠数だけの期間なら、全部の枠が busy だった間を同じ数で数えられる。
func slotsChanged(c Config) bool {
	slots, known := currentSlots(c)
	if !known {
		return false
	}
	if c.AtStart != nil && c.AtStart.Slots != slots {
		return true
	}
	return slices.ContainsFunc(c.Changes, func(st ConfigState) bool { return st.Slots != slots })
}

// pressures は逼迫の理由を並べる。全部の枠が busy だった間の負荷は、AdvicePressureMin 以上計測できたときだけ読む (短い山で減らさない)。
func pressures(full *LoadByBusy, workMin *uint64) []string {
	var out []string
	if full != nil && full.Measured >= AdvicePressureMin.Seconds() {
		// 読み込みを計測できていなければ (読み込みを記録しない版の記録)、書き出しが多くても逼迫とは言わない
		swapMeasured := min(full.SwapMeasured, full.SwapInMeasured) >= AdvicePressureMin.Seconds()
		if swapMeasured && atLeast(full.SwapOutPerHour, AdvicePressureSwapOut) && atLeast(full.SwapInPerHour, AdvicePressureSwapIn) {
			out = append(out, ReasonSwapPressure)
		}
		if atLeast(full.ThermalSerious, AdvicePressureThermal) {
			out = append(out, ReasonThermalPressure)
		}
		if atLeast(full.MemHigh, AdvicePressureMemHigh) && full.SwapOut != nil && *full.SwapOut > 0 {
			out = append(out, ReasonMemoryPressure)
		}
	}
	if workMin != nil && *workMin < AdvicePressureWork {
		out = append(out, ReasonDiskPressure)
	}
	return out
}

// shortfalls は、増枠するには余力が足りない・確かめられない理由を並べる。測れていないものは余力とみなさない。
func shortfalls(full *LoadByBusy, workMin *uint64) []string {
	var out []string
	if !below(full.CPUMean, AdviceCPUMean) || !below(full.CPUHigh, AdviceCPUHigh) {
		out = append(out, ReasonCPUBusy)
	}
	switch {
	case full.SwapMeasured < AdvicePressureMin.Seconds() || full.SwapOutPerHour == nil:
		out = append(out, ReasonSwapUnmeasured)
	case *full.SwapOutPerHour >= AdviceSwapOut:
		out = append(out, ReasonSwapActive)
	}
	if !below(full.ThermalElevated, AdviceThermalElevated) {
		out = append(out, ReasonThermalElevated)
	}
	if !below(full.MemHigh, AdviceMemHigh) {
		out = append(out, ReasonMemoryHigh)
	}
	switch {
	case workMin == nil:
		out = append(out, ReasonWorkUnmeasured)
	case *workMin < AdviceWork:
		out = append(out, ReasonWorkLow)
	}
	return out
}

// atLeast は v があり、limit 以上か。below は v があり、limit 未満か (無ければ false。未確認を余力とみなさない)。
func atLeast(v *float64, limit float64) bool { return v != nil && *v >= limit }
func below(v *float64, limit float64) bool   { return v != nil && *v < limit }

// mergeByBusy は、同時に busy だった数が slots 以上の負荷を 1 つに合わせる (Busy は slots)。無ければ nil。
// 平均と割合は負荷を計測できた秒で、1 時間あたりの書き出しと読み込みは、それぞれを計測できた秒で割る。
func mergeByBusy(rows []LoadByBusy, slots int) *LoadByBusy {
	var picked []LoadByBusy
	for _, r := range rows {
		if r.Busy >= slots && r.Measured > 0 {
			picked = append(picked, r)
		}
	}
	switch len(picked) {
	case 0:
		return nil
	case 1:
		m := picked[0]
		m.Busy = slots
		return &m
	}
	m := LoadByBusy{Busy: slots}
	var cpu, cpuHigh, mem, memHigh, elevated, serious, memMax, swapOut, swapIn float64
	swapSeen, swapInSeen := false, false
	for _, r := range picked {
		m.Measured += r.Measured
		m.SwapMeasured += r.SwapMeasured
		m.SwapInMeasured += r.SwapInMeasured
		cpu += deref0(r.CPUMean) * r.Measured
		cpuHigh += deref0(r.CPUHigh) * r.Measured
		mem += deref0(r.MemMean) * r.Measured
		memHigh += deref0(r.MemHigh) * r.Measured
		elevated += deref0(r.ThermalElevated) * r.Measured
		serious += deref0(r.ThermalSerious) * r.Measured
		memMax = max(memMax, deref0(r.MemMax))
		if r.SwapOut != nil {
			swapOut += *r.SwapOut
			swapSeen = true
		}
		if r.SwapIn != nil {
			swapIn += *r.SwapIn
			swapInSeen = true
		}
	}
	share := func(v float64) *float64 { return ptr(round(v/m.Measured, 4)) }
	m.CPUMean, m.CPUHigh, m.MemMean, m.MemHigh = share(cpu), share(cpuHigh), share(mem), share(memHigh)
	m.ThermalElevated, m.ThermalSerious, m.MemMax = share(elevated), share(serious), ptr(memMax)
	m.Measured, m.SwapMeasured, m.SwapInMeasured = roundMilli(m.Measured), roundMilli(m.SwapMeasured), roundMilli(m.SwapInMeasured)
	if swapSeen && m.SwapMeasured > 0 {
		m.SwapOut = ptr(swapOut)
		m.SwapOutPerHour = ptr(round(swapOut/(m.SwapMeasured/3600), 0))
	}
	if swapInSeen && m.SwapInMeasured > 0 {
		m.SwapIn = ptr(swapIn)
		m.SwapInPerHour = ptr(round(swapIn/(m.SwapInMeasured/3600), 0))
	}
	return &m
}

func deref0(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

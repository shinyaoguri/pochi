package jobstats

import (
	"math"
	"slices"
	"sort"
	"time"
)

// Summary は 1 つの期間の集計。秒数はミリ秒で丸める。値を出せないもの (標本が無い・分母が 0) は null にし、0 と書かない。
type Summary struct {
	// From と To は集計した期間 (10 分の区切りへ広げたもの)。To は含まない。
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// GeneratedAt は集計した時刻。To がこれより後なら、期間はまだ終わっていない。
	GeneratedAt time.Time `json:"generatedAt"`
	// RecordsFrom は、読めたいちばん古い記録の時刻。記録が無ければ null。
	RecordsFrom *time.Time `json:"recordsFrom"`

	Jobs     Jobs         `json:"jobs"`
	Duration Distribution `json:"duration"`
	Runners  Usage        `json:"runners"`
	Load     LoadSummary  `json:"load"`
	Config   Config       `json:"config"`
	// Advice は枠数の推奨 (Advise。docs/decisions/0062)。見せるだけで、枠数は変えない。
	Advice Advice `json:"advice"`
	// Notes は、数字を読むときの注意 (Note* の値)。
	Notes []string `json:"notes"`
}

// Jobs はジョブの件数。ジョブは終わった時刻の期間に数える。
type Jobs struct {
	// Completed は期間の中で終わったジョブの数。結果の内訳の合計と同じ。
	Completed int `json:"completed"`
	// PerHour は 1 時間あたりの Completed (期間のうち、集計した時刻までの長さで割る)。長さが 0 なら null。
	PerHour *float64 `json:"perHour"`
	// 結果の内訳。Failure は failure と timed_out、Other は skipped・neutral など、Unknown は結果を API で確かめられなかったもの。
	Success   int `json:"success"`
	Failure   int `json:"failure"`
	Cancelled int `json:"cancelled"`
	Other     int `json:"other"`
	Unknown   int `json:"unknown"`
	// Retried は Completed のうち、run の 2 回目以降の試行 (再実行) のもの。
	Retried int `json:"retried"`
	// StartedBefore は Completed のうち、期間より前に始まったもの。
	StartedBefore int `json:"startedBefore"`
	// RunningAtEnd は、期間の終わりに実行中だったジョブの数 (Completed には入らない)。
	RunningAtEnd int `json:"runningAtEnd"`
	// EndUnknown は、期間の中で始まり、終わりの hook も API の終了時刻も無いまま終わったと分かったジョブの数
	// (次のジョブが始まった・OS が再起動した・長く経った)。終わった時刻が分からないので Completed には入れない。
	EndUnknown int `json:"endUnknown"`
}

// Distribution は Completed の実行時間 (秒) の分布。
// 実行時間は API の終了 − 開始を優先し、無ければ hook の終了 − 開始。2 つの出どころの時刻は混ぜない。
// N が 5 未満なら N と範囲 (Min・Max) だけ、20 未満なら P90 を出さない。
type Distribution struct {
	N int `json:"n"`
	// FromAPI と FromHook は、N の出どころごとの内訳。Missing は Completed のうち実行時間を測れなかったもの。
	FromAPI  int      `json:"fromApi"`
	FromHook int      `json:"fromHook"`
	Missing  int      `json:"missing"`
	Min      *float64 `json:"min"`
	Median   *float64 `json:"median"`
	P90      *float64 `json:"p90"`
	Max      *float64 `json:"max"`
}

// Usage はランナーの状態の積算 (秒)。ランナーごとの秒数を足したもの。
type Usage struct {
	// Span は期間のうち、集計した時刻までの長さ。Measured はそのうち状態を観測できた長さ (マシン全体で 1 本)。
	// Unmeasured は観測できなかった長さ (エージェントが止まっていた・記録より前・観測の間が空いた)。
	Span       float64 `json:"spanSeconds"`
	Measured   float64 `json:"measuredSeconds"`
	Unmeasured float64 `json:"unmeasuredSeconds"`
	Idle       float64 `json:"idleSeconds"`
	Busy       float64 `json:"busySeconds"`
	Offline    float64 `json:"offlineSeconds"`
	Unknown    float64 `json:"unknownSeconds"`
	// Utilization は Busy / (Idle + Busy)。未接続と状態不明は分母に入れない。分母が 0 なら null。
	Utilization *float64 `json:"utilization"`
	// Concurrency は、同時に busy だったランナーの数ごとの秒数 (添字が数)。
	Concurrency []float64     `json:"concurrencySeconds"`
	PerRunner   []RunnerUsage `json:"perRunner"`
}

// RunnerUsage はランナー 1 つの状態の積算 (秒)。
type RunnerUsage struct {
	Name        string   `json:"name"`
	Idle        float64  `json:"idleSeconds"`
	Busy        float64  `json:"busySeconds"`
	Offline     float64  `json:"offlineSeconds"`
	Unknown     float64  `json:"unknownSeconds"`
	Utilization *float64 `json:"utilization"`
}

// LoadSummary はマシンの負荷の積算。負荷は snapshot の host を 1 秒ごとに読んで積算したもので、host が null の秒は測れていない。
// 割合の分母は、それぞれを測れた秒数。分母が 0 なら null で、0 と書かない。
type LoadSummary struct {
	// Measured は期間のうち負荷を測れた長さ。Unmeasured は Usage.Span のうち測れなかった長さ
	// (エージェントが止まっていた・記録より前・観測の間が空いた・負荷を取れなかった・負荷を記録しない版だった)。
	Measured   float64 `json:"measuredSeconds"`
	Unmeasured float64 `json:"unmeasuredSeconds"`
	LoadFigures
	// SwapMeasured はスワップを測れた長さ。SwapUsedMax はその間のスワップの使用の最大 (バイト)。測れていなければ null。
	SwapMeasured float64 `json:"swapMeasuredSeconds"`
	SwapUsedMax  *uint64 `json:"swapUsedMaxBytes"`
	// SwapInMeasured はスワップからの読み込みを測れた長さ。読み込みを記録しない版の間は入らないので、SwapMeasured より短いことがある。
	SwapInMeasured float64 `json:"swapInMeasuredSeconds"`
	// WorkMeasured はジョブの作業先の空きを測れた長さ。WorkAvailMin はその間の空きの最小 (バイト)。測れていなければ null。
	WorkMeasured float64 `json:"workMeasuredSeconds"`
	WorkAvailMin *uint64 `json:"workAvailMinBytes"`
	// ByBusy は、同時に busy だったランナーの数ごとの負荷 (数の順)。負荷を測れた秒が無い数は載せない。
	ByBusy []LoadByBusy `json:"byBusy"`
}

// LoadByBusy は、同時に busy だったランナーの数が Busy だった間の負荷。
type LoadByBusy struct {
	Busy int `json:"busy"`
	// Measured はその間に負荷を測れた長さ。SwapMeasured はそのうちスワップを測れた長さ、SwapInMeasured はスワップからの読み込みを測れた長さ。
	Measured       float64 `json:"measuredSeconds"`
	SwapMeasured   float64 `json:"swapMeasuredSeconds"`
	SwapInMeasured float64 `json:"swapInMeasuredSeconds"`
	LoadFigures
}

// LoadFigures は、負荷を測れた間の CPU・メモリ・スワップの書き出しと読み込み・熱状態。分母が 0 なら null。
type LoadFigures struct {
	// CPUMean は CPU の使用率の平均 (0〜1)。CPUHigh は使用率が HighLoad 以上だった時間の割合。
	CPUMean *float64 `json:"cpuMean"`
	CPUHigh *float64 `json:"cpuHighShare"`
	// MemMean・MemMax はメモリの使用率の平均と最大。MemHigh は使用率が HighLoad 以上だった時間の割合。
	MemMean *float64 `json:"memMean"`
	MemMax  *float64 `json:"memMax"`
	MemHigh *float64 `json:"memHighShare"`
	// SwapOut はスワップを測れた間にスワップへ書き出した量 (バイト)、SwapOutPerHour はその 1 時間あたり。
	SwapOut        *float64 `json:"swapOutBytes"`
	SwapOutPerHour *float64 `json:"swapOutBytesPerHour"`
	// SwapIn は読み込みを測れた間にスワップから読み込んだ量 (バイト)、SwapInPerHour はその 1 時間あたり。
	SwapIn        *float64 `json:"swapInBytes"`
	SwapInPerHour *float64 `json:"swapInBytesPerHour"`
	// ThermalElevated は熱状態が fair 以上だった時間の割合、ThermalSerious は serious 以上だった時間の割合。
	ThermalElevated *float64 `json:"thermalElevatedShare"`
	ThermalSerious  *float64 `json:"thermalSeriousShare"`
}

// Config は期間の中の構成 (設定のリビジョンと枠数)。
type Config struct {
	// AtStart は期間の始まりの構成。記録が無ければ null。
	AtStart *ConfigState `json:"atStart"`
	// Changes は期間の中で変わった構成 (時刻の順)。
	Changes []ConfigState `json:"changes"`
	// Mixed は、期間の中に 2 つ以上の構成が混ざっているか。
	Mixed bool `json:"mixed"`
}

// ConfigState は 1 つの構成。
type ConfigState struct {
	At       time.Time `json:"at"`
	Revision string    `json:"revision"`
	// Slots は枠数 (runners[].count の合計)。
	Slots int `json:"slots"`
}

// 読むときの注意 (Summary.Notes)。
const (
	// NoteNoRecords は、記録が 1 つも無い。
	NoteNoRecords = "no_records"
	// NoteBeforeRecords は、期間の始まりが記録より前 (保持の長さを過ぎた・記録を始める前)。
	NoteBeforeRecords = "before_records"
	// NoteNoMeasurement は、期間の中でランナーの状態を 1 秒も観測できていない。稼働率は出せない。
	NoteNoMeasurement = "no_measurement"
	// NotePartialMeasurement は、期間の一部 (1 分以上) を観測できていない。
	NotePartialMeasurement = "partial_measurement"
	// NoteNoConnectedRunner は、観測できた間、接続していたランナーが無い。稼働率は出せない。
	NoteNoConnectedRunner = "no_connected_runner"
	// NoteNoJobs は、観測できているのに、期間の中で終わったジョブも、終わりに実行中のジョブも、busy だった時間も無い (需要が無かった)。
	NoteNoJobs = "no_jobs"
	// NoteFewSamples は、実行時間の標本が 20 未満。
	NoteFewSamples = "few_samples"
	// NoteEndUnknown は、終わった時刻が分からないジョブがある (hook の欠落・再起動)。
	NoteEndUnknown = "end_unknown"
	// NoteConfigChanged は、期間の中で構成が変わった。前後を分けて比べる。
	NoteConfigChanged = "config_changed"
	// NoteNoLoad は、ランナーの状態を観測できた間に、負荷を 1 秒も測れていない (負荷を取れない・負荷を記録しない版だった)。
	NoteNoLoad = "no_load"
	// NotePartialLoad は、ランナーの状態を観測できた間のうち 1 分以上、負荷を測れていない。負荷の数字は測れた間だけのもの。
	NotePartialLoad = "partial_load"
)

// 標本の数の下限。
const (
	// minSamplesForMedian より少なければ、数と範囲だけを出す。
	minSamplesForMedian = 5
	// minSamplesForP90 より少なければ、p90 を出さない。
	minSamplesForP90 = 20
	// unmeasuredNotice は、これ以上観測できなかった時間があれば注意を出す長さ。
	unmeasuredNotice = time.Minute
)

// job は記録から組み立てた 1 つのジョブ。
type job struct {
	runner    string
	hash      string
	attempt   int
	hookStart time.Time
	hookEnd   time.Time
	// closed は、終わりの hook は無いが、終わったと分かった (次の開始・OS の再起動・長く経った)。
	closed bool
	api    *record
}

// summarize は記録 recs から、期間 [from, to) を集計する。now は集計する時刻、retention より古い記録は使わない。
func summarize(recs []record, from, to, now time.Time, retention time.Duration) Summary {
	from, to, now = floorBucket(from), ceilBucket(to), now.UTC()
	cutoff := now.Add(-retention)
	s := Summary{From: from, To: to, GeneratedAt: now.Truncate(time.Second), Notes: []string{}}

	var kept []record
	for _, rec := range recs {
		if rec.K != kindRev && recordTime(rec).Before(cutoff) {
			continue
		}
		kept = append(kept, rec)
		if rec.K != kindRev {
			if t := rec.T.UTC(); s.RecordsFrom == nil || t.Before(*s.RecordsFrom) {
				s.RecordsFrom = &t
			}
		}
	}

	end := to
	if now.Before(end) {
		end = now
	}
	span := max(end.Sub(from), 0)

	jobs := buildJobs(kept, now)
	s.Jobs, s.Duration = countJobs(jobs, from, to, span)
	s.Runners = sumUsage(kept, from, to, span)
	s.Load = sumLoad(kept, from, to, span)
	s.Config = configIn(recs, from, to)
	s.Notes = notes(s)
	s.Advice = Advise(s)
	return s
}

// recordTime は、保持の長さと比べる記録の時刻。hook は hook の時刻、そのほかは書いた時刻 (slots は 10 分の始まり)。
func recordTime(rec record) time.Time {
	if (rec.K == kindStart || rec.K == kindEnd) && rec.At != nil {
		return *rec.At
	}
	return rec.T
}

// buildJobs は hook の記録をランナーごとに時刻の順 (同じ時刻は記録した順) に並べ、開始と終了を組にする。
//
//   - 同じ hook の記録 (読み直しで二度書かれたもの) は 1 つにする
//   - 終了は、同じランナー・同じハッシュで、それより前に始まって終わっていない開始と組にする。無ければ終了だけのジョブにする
//   - ランナーは 1 度に 1 つしか実行しないので、次の開始が来たら、終わっていないジョブは終わったものとする
//   - 最後まで終わっていないジョブは、その開始より後に OS が起動していたか、lostAfter を過ぎていれば終わったものとする
//
// API の最終結果は、組にした hook の開始 (無ければ終了) の時刻で当てる。同じジョブの結果が何度もあれば、
// 結果のあるいちばん新しいもの (諦めたあとに結果が出たら、そちら) を使う。
func buildJobs(recs []record, now time.Time) []*job {
	type hookEv struct {
		start bool
		at    time.Time
		hash  string
		a     int
	}
	seen := map[hookKey]bool{}
	byRunner := map[string][]hookEv{}
	var boots []time.Time
	apis := map[apiKey]*record{}
	for i := range recs {
		rec := &recs[i]
		switch rec.K {
		case kindStart, kindEnd:
			if rec.At == nil || rec.R == "" {
				continue
			}
			key := hookKey{kind: rec.K, runner: rec.R, job: rec.J, at: *rec.At}
			if seen[key] {
				continue
			}
			seen[key] = true
			byRunner[rec.R] = append(byRunner[rec.R], hookEv{start: rec.K == kindStart, at: *rec.At, hash: rec.J, a: rec.A})
		case kindBoot:
			if rec.OS != nil {
				boots = append(boots, *rec.OS)
			}
		case kindAPI:
			key, ok := apiKeyOf(rec.R, rec.J, deref(rec.HS), deref(rec.HE))
			if !ok {
				continue
			}
			if old := apis[key]; old != nil && old.C != "" && rec.C == "" {
				continue
			}
			apis[key] = rec
		}
	}

	runners := make([]string, 0, len(byRunner))
	for name := range byRunner {
		runners = append(runners, name)
	}
	sort.Strings(runners)
	var jobs []*job
	for _, name := range runners {
		evs := byRunner[name]
		// hook の時刻は秒単位なので、前のジョブの終了と次のジョブの開始が同じ秒になる。同じ時刻は記録した順
		// (1 つのランナーの hook は受け口に順に追記され、その順に書いている) のまま並べる
		sort.SliceStable(evs, func(i, j int) bool { return evs[i].at.Before(evs[j].at) })
		var open *job
		for _, ev := range evs {
			if ev.start {
				if open != nil {
					open.closed = true
				}
				open = &job{runner: name, hash: ev.hash, attempt: ev.a, hookStart: ev.at}
				jobs = append(jobs, open)
				continue
			}
			if open != nil && open.hash == ev.hash && !open.hookStart.After(ev.at) {
				open.hookEnd = ev.at
				open = nil
				continue
			}
			jobs = append(jobs, &job{runner: name, hash: ev.hash, attempt: ev.a, hookEnd: ev.at})
		}
		if open != nil {
			for _, boot := range boots {
				if boot.After(open.hookStart) && !boot.After(now) {
					open.closed = true
				}
			}
			if now.Sub(open.hookStart) > lostAfter {
				open.closed = true
			}
		}
	}

	for _, j := range jobs {
		if !j.hookStart.IsZero() {
			j.api = apis[apiKey{runner: j.runner, job: j.hash, anchor: j.hookStart}]
		}
		if j.api == nil && !j.hookEnd.IsZero() {
			j.api = apis[apiKey{runner: j.runner, job: j.hash, anchor: j.hookEnd, end: true}]
		}
	}
	return jobs
}

// timing は、ジョブの開始と、期間に振り分ける終了の時刻と、実行時間。実行時間と終了の時刻は同じ出どころから取る。
type timing struct {
	start, end time.Time
	duration   float64
	// source は実行時間の出どころ ("api"・"hook")。測れなければ空。
	source string
}

func (j *job) timing() timing {
	t := timing{start: j.hookStart}
	var apiStart, apiEnd time.Time
	if j.api != nil {
		apiStart, apiEnd = deref(j.api.S), deref(j.api.E)
	}
	if t.start.IsZero() {
		t.start = apiStart
	}
	switch {
	case !apiStart.IsZero() && !apiEnd.IsZero() && !apiEnd.Before(apiStart):
		t.end, t.duration, t.source = apiEnd, apiEnd.Sub(apiStart).Seconds(), "api"
	case !j.hookStart.IsZero() && !j.hookEnd.IsZero():
		t.end, t.duration, t.source = j.hookEnd, j.hookEnd.Sub(j.hookStart).Seconds(), "hook"
	case !j.hookEnd.IsZero():
		t.end = j.hookEnd
	case !apiEnd.IsZero():
		t.end = apiEnd
	}
	return t
}

// outcome は API の結果を、集計の内訳に分ける。
func outcome(conclusion string) string {
	switch conclusion {
	case "success":
		return "success"
	case "failure", "timed_out":
		return "failure"
	case "cancelled":
		return "cancelled"
	case "":
		return "unknown"
	}
	return "other"
}

// countJobs はジョブを期間 [from, to) に振り分けて数え、実行時間の分布を作る。span は 1 時間あたりの件数の分母。
func countJobs(jobs []*job, from, to time.Time, span time.Duration) (Jobs, Distribution) {
	var c Jobs
	var d Distribution
	var durations []float64
	for _, j := range jobs {
		t := j.timing()
		switch {
		case t.end.IsZero():
			if j.closed {
				if !t.start.Before(from) && t.start.Before(to) {
					c.EndUnknown++
				}
			} else if !t.start.IsZero() && t.start.Before(to) {
				c.RunningAtEnd++
			}
			continue
		case !t.end.Before(to):
			if !t.start.IsZero() && t.start.Before(to) {
				c.RunningAtEnd++
			}
			continue
		case t.end.Before(from):
			continue
		}
		c.Completed++
		conclusion := ""
		if j.api != nil {
			conclusion = j.api.C
		}
		switch outcome(conclusion) {
		case "success":
			c.Success++
		case "failure":
			c.Failure++
		case "cancelled":
			c.Cancelled++
		case "other":
			c.Other++
		default:
			c.Unknown++
		}
		if j.attempt >= 2 {
			c.Retried++
		}
		if !t.start.IsZero() && t.start.Before(from) {
			c.StartedBefore++
		}
		switch t.source {
		case "api":
			d.FromAPI++
			durations = append(durations, t.duration)
		case "hook":
			d.FromHook++
			durations = append(durations, t.duration)
		default:
			d.Missing++
		}
	}
	if span > 0 {
		c.PerHour = ptr(round(float64(c.Completed)/span.Hours(), 4))
	}
	d.N = len(durations)
	if d.N > 0 {
		slices.Sort(durations)
		d.Min, d.Max = ptr(roundMilli(durations[0])), ptr(roundMilli(durations[d.N-1]))
		if d.N >= minSamplesForMedian {
			d.Median = ptr(roundMilli(percentile(durations, 0.5)))
		}
		if d.N >= minSamplesForP90 {
			d.P90 = ptr(roundMilli(percentile(durations, 0.9)))
		}
	}
	return c, d
}

// percentile は、並べた sorted の p 分位を最近傍順位法で返す (観測した値のどれかになる)。
func percentile(sorted []float64, p float64) float64 {
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	return sorted[min(max(i, 0), len(sorted)-1)]
}

// sumUsage は、期間 [from, to) の 10 分ごとの積算を足す。
func sumUsage(recs []record, from, to time.Time, span time.Duration) Usage {
	u := Usage{Span: roundMilli(span.Seconds()), Concurrency: []float64{}, PerRunner: []RunnerUsage{}}
	per := map[string]*[4]float64{}
	for _, rec := range recs {
		if rec.K != kindSlots || rec.T.Before(from) || !rec.T.Before(to) {
			continue
		}
		u.Measured += rec.M
		for name, v := range rec.RS {
			acc := per[name]
			if acc == nil {
				acc = &[4]float64{}
				per[name] = acc
			}
			for i := range v {
				acc[i] += v[i]
			}
		}
		for i, v := range rec.CC {
			for len(u.Concurrency) <= i {
				u.Concurrency = append(u.Concurrency, 0)
			}
			u.Concurrency[i] += v
		}
	}
	names := make([]string, 0, len(per))
	for name := range per {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		v := per[name]
		u.Idle += v[0]
		u.Busy += v[1]
		u.Offline += v[2]
		u.Unknown += v[3]
		u.PerRunner = append(u.PerRunner, RunnerUsage{
			Name: name, Idle: roundMilli(v[0]), Busy: roundMilli(v[1]), Offline: roundMilli(v[2]), Unknown: roundMilli(v[3]),
			Utilization: utilization(v[0], v[1]),
		})
	}
	u.Utilization = utilization(u.Idle, u.Busy)
	u.Measured = roundMilli(min(u.Measured, span.Seconds()))
	u.Unmeasured = roundMilli(max(span.Seconds()-u.Measured, 0))
	u.Idle, u.Busy, u.Offline, u.Unknown = roundMilli(u.Idle), roundMilli(u.Busy), roundMilli(u.Offline), roundMilli(u.Unknown)
	for i := range u.Concurrency {
		u.Concurrency[i] = roundMilli(u.Concurrency[i])
	}
	return u
}

// sumLoad は、期間 [from, to) の 10 分ごとの負荷の積算を足す。
func sumLoad(recs []record, from, to time.Time, span time.Duration) LoadSummary {
	l := LoadSummary{ByBusy: []LoadByBusy{}}
	var bins []loadBin
	var swapMax, workMin uint64
	swapSeen, workSeen := false, false
	for _, rec := range recs {
		if rec.K != kindLoad || rec.T.Before(from) || !rec.T.Before(to) {
			continue
		}
		swapSecs := 0.0
		for i, b := range rec.L {
			for len(bins) <= i {
				bins = append(bins, loadBin{})
			}
			bins[i].add(b)
			swapSecs += b.SS
		}
		if swapSecs > 0 {
			swapMax, swapSeen = max(swapMax, rec.SX), true
		}
		if rec.WS > 0 {
			if !workSeen || rec.WM < workMin {
				workMin = rec.WM
			}
			workSeen = true
			l.WorkMeasured += rec.WS
		}
	}
	var total loadBin
	for i, b := range bins {
		total.add(b)
		if b.S <= 0 {
			continue
		}
		l.ByBusy = append(l.ByBusy, LoadByBusy{Busy: i, Measured: roundMilli(b.S), SwapMeasured: roundMilli(b.SS), SwapInMeasured: roundMilli(b.IS), LoadFigures: loadFigures(b)})
	}
	l.LoadFigures = loadFigures(total)
	l.Measured = roundMilli(min(total.S, span.Seconds()))
	l.Unmeasured = roundMilli(max(span.Seconds()-l.Measured, 0))
	l.SwapMeasured = roundMilli(min(total.SS, span.Seconds()))
	l.SwapInMeasured = roundMilli(min(total.IS, span.Seconds()))
	l.WorkMeasured = roundMilli(min(l.WorkMeasured, span.Seconds()))
	if swapSeen {
		l.SwapUsedMax = &swapMax
	}
	if workSeen {
		l.WorkAvailMin = &workMin
	}
	return l
}

// loadFigures は積算 b から、平均と割合を出す。分母 (負荷・スワップ・読み込みを測れた秒) が 0 のものは nil。
func loadFigures(b loadBin) LoadFigures {
	var f LoadFigures
	if b.S > 0 {
		share := func(v float64) *float64 { return ptr(round(v/b.S, 4)) }
		f.CPUMean, f.CPUHigh = share(b.C), share(b.CH)
		f.MemMean, f.MemMax, f.MemHigh = share(b.M), ptr(round(b.MX, 4)), share(b.MH)
		f.ThermalElevated, f.ThermalSerious = share(b.TF+b.TS+b.TC), share(b.TS+b.TC)
	}
	if b.SS > 0 {
		f.SwapOut = ptr(math.Round(b.SO))
		f.SwapOutPerHour = ptr(math.Round(b.SO / (b.SS / 3600)))
	}
	if b.IS > 0 {
		f.SwapIn = ptr(math.Round(b.SI))
		f.SwapInPerHour = ptr(math.Round(b.SI / (b.IS / 3600)))
	}
	return f
}

// utilization は busy / (idle + busy)。分母が 0 なら nil (観測が無いことを 0 % と書かない)。
func utilization(idle, busy float64) *float64 {
	if idle+busy <= 0 {
		return nil
	}
	return ptr(round(busy/(idle+busy), 4))
}

// configIn は、期間 [from, to) の始まりの構成と、期間の中の変化を返す。続けて同じ構成の記録 (世代を回したときの書き直し) は 1 つにする。
func configIn(recs []record, from, to time.Time) Config {
	var states []ConfigState
	for _, rec := range recs {
		if rec.K != kindRev || rec.N == nil {
			continue
		}
		states = append(states, ConfigState{At: rec.T.UTC(), Revision: rec.Rev, Slots: *rec.N})
	}
	sort.SliceStable(states, func(i, j int) bool { return states[i].At.Before(states[j].At) })
	c := Config{Changes: []ConfigState{}}
	var last *ConfigState
	for i := range states {
		st := states[i]
		if last != nil && last.Revision == st.Revision && last.Slots == st.Slots {
			continue
		}
		switch {
		case !st.At.After(from):
			c.AtStart = &st
		case st.At.Before(to):
			c.Changes = append(c.Changes, st)
		}
		last = &states[i]
	}
	c.Mixed = len(c.Changes) > 1 || (len(c.Changes) == 1 && c.AtStart != nil)
	return c
}

// notes は、数字を読むときの注意を並べる。
func notes(s Summary) []string {
	n := []string{}
	switch {
	case s.RecordsFrom == nil:
		n = append(n, NoteNoRecords)
	case s.RecordsFrom.After(s.From):
		n = append(n, NoteBeforeRecords)
	}
	u := s.Runners
	switch {
	case u.Span > 0 && u.Measured == 0:
		n = append(n, NoteNoMeasurement)
	case u.Unmeasured >= unmeasuredNotice.Seconds():
		n = append(n, NotePartialMeasurement)
	}
	if u.Measured > 0 && u.Utilization == nil {
		n = append(n, NoteNoConnectedRunner)
	}
	if u.Measured > 0 && s.Jobs.Completed == 0 && s.Jobs.RunningAtEnd == 0 && u.Busy == 0 {
		n = append(n, NoteNoJobs)
	}
	if s.Duration.N > 0 && s.Duration.N < minSamplesForP90 {
		n = append(n, NoteFewSamples)
	}
	if s.Jobs.EndUnknown > 0 {
		n = append(n, NoteEndUnknown)
	}
	if s.Config.Mixed {
		n = append(n, NoteConfigChanged)
	}
	// 負荷は、ランナーの状態を観測できた間と比べる (エージェントが止まっていた間は、上の計測できていないの注意に出る)
	switch {
	case u.Measured > 0 && s.Load.Measured == 0:
		n = append(n, NoteNoLoad)
	case u.Measured-s.Load.Measured >= unmeasuredNotice.Seconds():
		n = append(n, NotePartialLoad)
	}
	return n
}

func ptr[T any](v T) *T { return &v }

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}

func roundMilli(v float64) float64 { return round(v, 3) }

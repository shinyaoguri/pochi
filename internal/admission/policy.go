// Package admission は、この Mac が負荷に応じて新しいジョブを受け付けるとしたら
// 何枠にするかを試算する。ランナーを操作する手段は持たない (ADR-0063)。
package admission

import "time"

const (
	interval = 10 * time.Second
	maxGap   = 3 * time.Second // 計測は 2 秒ごと。1 回抜けたら連続とみなさない
	window   = 30 * time.Second
	cooldown = time.Minute
	recovery = 3 * time.Minute

	Missing = "計測不足で保留"
)

// Load はその周期に測れた値だけ。CPU と Mem は 0〜1、SwapOut は B/s、Free はバイト。
type Load struct {
	CPU, Mem                   float64
	SwapOut, Free              uint64
	Thermal                    string
	SwapMeasured, WorkMeasured bool
}

// Decision の Current と Target は前回と今回の仮の枠数。
type Decision struct {
	Current, Target int
	Reason          string
}

// Observer は同じ上下限での試算を続ける。設定を変えたら作り直す。
type Observer struct {
	min, max, current                 int
	last, next, blockedUntil          time.Time
	healthySince, hotSince, highSince time.Time
	validPrevious                     bool
	rates                             []rate
}

// SwapOut は前の標本から今回までの平均なので、区間の長さで重み付けする。
type rate struct {
	from, to    time.Time
	bytesPerSec uint64
}

// New は登録枠の合計から始める。設定で 1 <= min <= max を確かめておく。
func New(min, max int) *Observer { return &Observer{min: min, max: max, current: max} }

// Observe は計測ごとに呼ぶ。初回と 10 秒ごと、緊急時にはその場で判断を返す。
func (o *Observer) Observe(at time.Time, l Load) (Decision, bool) {
	// Mac がスリープしていた時間も計測の途切れに含める。
	at = at.Round(0)
	gap := at.Sub(o.last)
	complete := l.Thermal != "" && l.SwapMeasured && l.WorkMeasured
	if gap <= 0 || gap > maxGap || o.last.IsZero() {
		o.next = at
		o.validPrevious = false
		if gap <= 0 {
			o.blockedUntil = time.Time{}
		}
	}
	if !o.validPrevious || !complete {
		o.rates = o.rates[:0]
		o.healthySince, o.hotSince, o.highSince = time.Time{}, time.Time{}, time.Time{}
	}
	if complete {
		if o.validPrevious {
			for len(o.rates) > 0 && at.Sub(o.rates[0].to) >= window {
				o.rates = o.rates[1:]
			}
			o.rates = append(o.rates, rate{o.last, at, l.SwapOut})
		}
		since(&o.hotSince, at, l.Thermal == "serious")
		since(&o.highSince, at, l.Mem >= .90)
		since(&o.healthySince, at, l.CPU < .80 && l.Mem < .85 && l.SwapOut == 0 && l.Thermal == "nominal" && l.Free >= 20<<30)
	}
	o.last, o.validPrevious = at, complete

	var emergency string
	switch {
	case l.Thermal == "critical":
		emergency = "熱状態 critical"
	case l.WorkMeasured && l.Free < 10<<30:
		emergency = "作業先の空き 10 GiB 未満"
	}
	if at.Before(o.next) && emergency == "" {
		return Decision{}, false
	}
	if !at.Before(o.next) {
		o.next = o.next.Add(interval)
	}
	d := o.decide(at, emergency, complete)
	if d.Target < d.Current {
		o.blockedUntil = at.Add(cooldown)
	}
	if d.Target > d.Current {
		o.healthySince = at
	}
	o.current = d.Target
	return d, true
}

// decide は計測した履歴と直前の仮の枠数から、今回の判断を返す。履歴は変えない。
func (o *Observer) decide(at time.Time, emergency string, complete bool) Decision {
	d := Decision{Current: o.current, Target: o.current, Reason: "維持"}
	switch {
	case emergency != "":
		d.Target, d.Reason = 0, emergency
	case !complete:
		d.Reason = Missing
	case o.current < o.max && held(o.healthySince, at, recovery):
		d.Target, d.Reason = max(o.min, o.current+1), "余力が 3 分継続"
	default:
		if reason := o.pressure(at); reason != "" {
			d.Reason = reason
			if o.current > o.min && !at.Before(o.blockedUntil) {
				d.Target--
			} else if o.current <= o.min {
				d.Reason += " (下限以下)"
			} else {
				d.Reason += " (減枠後の待機中)"
			}
		}
	}
	return d
}

func since(start *time.Time, at time.Time, ok bool) {
	if !ok {
		*start = time.Time{}
	} else if start.IsZero() {
		*start = at
	}
}

func held(start, at time.Time, d time.Duration) bool {
	return !start.IsZero() && at.Sub(start) >= d
}

func (o *Observer) pressure(at time.Time) string {
	if held(o.hotSince, at, window) {
		return "熱状態 serious が 30 秒継続"
	}
	cutoff := at.Add(-window)
	if len(o.rates) == 0 || o.rates[0].from.After(cutoff) {
		return ""
	}
	var bytes float64
	for _, r := range o.rates {
		from := r.from
		if from.Before(cutoff) {
			from = cutoff
		}
		bytes += float64(r.bytesPerSec) * r.to.Sub(from).Seconds()
	}
	avg := bytes / window.Seconds()
	switch {
	case avg >= 5<<20:
		return "スワップ書き出し 30 秒平均 5 MiB/s 以上"
	case avg >= 1<<20 && held(o.highSince, at, window):
		return "メモリ 90% 以上が 30 秒継続・スワップ書き出し平均 1 MiB/s 以上"
	default:
		return ""
	}
}

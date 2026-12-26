package selfupdate

import (
	"time"

	"github.com/shinyaoguri/pochi/internal/dist"
)

// エージェントが更新を要求するかの判断 (docs/decisions/0045 の「エージェントの判断」)。
// 時計・設定・ファイル・GitHub には触れず、渡された値だけで決める (つなぐのは cmd/pochi の agent_update.go)。

// Mode は、設定リポジトリの update.version で選んだ更新のしかた。
type Mode string

const (
	// ModeManual は、自動では版を変えない (update を書かない・manual)。
	ModeManual Mode = "manual"
	// ModePinned は、決めた版に固定する (vX.Y.Z)。いまより古い版も選べる。
	ModePinned Mode = "pinned"
	// ModeLatest は、GitHub Releases の最新に追従する (latest)。古い版へは下げない。
	ModeLatest Mode = "latest"
)

// Status は、判断の結果の様子。状態プロトコルの agent.update.status と同じ語彙。
type Status string

const (
	// StatusIdle は、することが無い (手動・いまの版が適用する版・最新がいまより古い)。
	StatusIdle Status = "idle"
	// StatusWaiting は、適用する版があるが、ジョブを実行中のランナーが空くのか、やり直しの待ち時間が過ぎるのを待っている。
	StatusWaiting Status = "waiting"
	// StatusApplying は、要求した・更新ジョブが動いている。
	StatusApplying Status = "applying"
	// StatusHeld は、この版では自動で要求しない (やり直さない失敗・手で前の版に戻した・手元のビルド)。人の操作か、設定で別の版を選ぶのを待つ。
	StatusHeld Status = "held"
	// StatusUnknown は、適用する版がまだ分からない (latest で、最新をまだ調べられていない)。
	StatusUnknown Status = "unknown"
)

const (
	// RequestGrace は、要求してから更新ジョブが結果を書き始めるまで待つ長さ。この間は要求し直さない。
	RequestGrace = 5 * time.Minute
	// RunningStale は、結果が running のまま、止まったと見なすまでの長さ (unavailable と同じに扱う)。
	RunningStale = time.Hour
	// BackoffBase と BackoffMax は、unavailable・not-found のやり直しの待ち時間 (倍にしていき、上限で止める)。
	BackoffBase = 30 * time.Minute
	BackoffMax  = 6 * time.Hour
	// BusyRetry は、更新ジョブが busy で見送ったあと、要求し直すまでの長さ。
	BusyRetry = 5 * time.Minute
)

// Input は判断に使う値。
type Input struct {
	Now time.Time
	// Current は、動いている pochi の版 (先頭の v は付けない)。
	Current string
	Mode    Mode
	// Pinned は ModePinned の版。Latest は ModeLatest で調べた最新の版 (まだ分からなければ空)。
	Pinned, Latest string
	// Busy は、ジョブを実行中のランナーがあるか。ジョブの実行中には入れない版 (更新ジョブが busy で見送った版) でだけ、要求を止める。
	Busy bool
	// Result は更新ジョブの最後の結果、Request は最後の要求。無ければ nil。
	Result  *Result
	Request *Request
}

// Decision は判断の結果。
type Decision struct {
	// Target は適用する版 (先頭の v は付けない)。手動か、まだ分からなければ空。
	Target string
	Status Status
	// Request は、いま Target を要求するか。
	Request bool
	// RetryAt は、StatusWaiting で、待ち時間が過ぎる時刻 (ランナーを待っているだけならゼロ)。
	RetryAt time.Time
	// Why は、人が読む理由 (pochi update status とログ)。
	Why string
}

// Decide は、更新を要求するかを決める。
func Decide(in Input) Decision {
	var d Decision
	switch in.Mode {
	case ModePinned:
		d.Target = in.Pinned
	case ModeLatest:
		if in.Latest == "" {
			return Decision{Status: StatusUnknown, Why: "最新の版をまだ調べられていない"}
		}
		d.Target = in.Latest
	default:
		return Decision{Status: StatusIdle, Why: "自動では更新しない (update.version が無いか manual)"}
	}
	if !dist.IsRelease(d.Target) {
		d.Status, d.Why = StatusHeld, "適用する版 "+d.Target+" を読めない"
		return d
	}
	if !dist.IsRelease(in.Current) {
		d.Status, d.Why = StatusHeld, "手元でビルドした pochi は自動では更新しない"
		return d
	}
	if d.Target == in.Current {
		d.Status, d.Why = StatusIdle, "適用する版が動いている"
		return d
	}
	if in.Mode == ModeLatest {
		if older, err := dist.Older(d.Target, in.Current); err != nil || older {
			d.Status, d.Why = StatusIdle, "最新の版がいまの版より古いので、下げない"
			return d
		}
	}

	res := in.Result
	if res != nil && res.Target != d.Target {
		// 別の版の結果は、この版の判断に使わない
		res = nil
	}
	// 要求してから、更新ジョブがまだ結果を書き始めていない
	if req := in.Request; req != nil && req.Version == d.Target && in.Now.Sub(req.RequestedAt) < RequestGrace &&
		(res == nil || !res.Started(*req)) {
		d.Status, d.Why = StatusApplying, "要求した。更新ジョブが始まるのを待っている"
		return d
	}
	if res != nil {
		switch res.Outcome {
		case Running:
			if in.Now.Sub(res.StartedAt) < RunningStale {
				d.Status, d.Why = StatusApplying, "更新ジョブが動いている"
				return d
			}
			// 止まったと見なす。待ち時間 (RunningStale) はもう過ぎているので、要求し直してよい
		case Failed:
			if !res.Reason.Retryable() {
				d.Status, d.Why = StatusHeld, "この版は "+string(res.Reason)+" で失敗したので、もう自動では試さない"
				return d
			}
			if at := res.FinishedAt.Add(Backoff(res.Attempts)); in.Now.Before(at) {
				d.Status, d.RetryAt, d.Why = StatusWaiting, at, "前回 "+string(res.Reason)+" で失敗したので、待ち時間が過ぎるのを待っている"
				return d
			}
		case Deferred:
			if at := res.FinishedAt.Add(BusyRetry); in.Now.Before(at) {
				d.Status, d.RetryAt, d.Why = StatusWaiting, at, "更新ジョブがジョブの実行中で見送ったので、少し待っている"
				return d
			}
		case Applied:
			// 適用した版より古い版が動いているのは、人が --allow-downgrade で戻したとき。設定を同期できずに戻したなら、
			// 手元の設定は戻す前の版を指したままなので、要求すると不良版へ上げ直してしまう (#333)
			if older, err := dist.Older(in.Current, d.Target); err == nil && older {
				d.Status, d.Why = StatusHeld, "この版を適用したあと、手で前の版に戻されたので、もう自動では試さない"
				return d
			}
		}
	}
	// ジョブの実行中に入れてよい版かは、取り出してみないと分からない (docs/decisions/0061)。busy でも要求し、更新ジョブが見分ける。
	// 同じ版をジョブの実行中だからと見送った結果があれば、入れてよい版ではないので、今までどおりランナーが空くのを待つ
	if in.Busy && res != nil && res.Outcome == Deferred && res.Reason == ReasonBusy {
		d.Status, d.Why = StatusWaiting, "ジョブの実行中には入れない版なので、ジョブを実行中のランナーが空くのを待っている"
		return d
	}
	d.Status, d.Request, d.Why = StatusApplying, true, "要求する"
	return d
}

// Backoff は、同じ版で続けて attempts 回失敗したあとの待ち時間。BackoffBase から倍にしていき、BackoffMax で止める。
func Backoff(attempts int) time.Duration {
	wait := BackoffBase
	for i := 1; i < attempts && wait < BackoffMax; i++ {
		wait *= 2
	}
	return min(wait, BackoffMax)
}

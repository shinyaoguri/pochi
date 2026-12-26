package selfupdate

import (
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	pinned := func(v string) Input { return Input{Now: now, Current: "0.3.0", Mode: ModePinned, Pinned: v} }
	latest := func(v string) Input { return Input{Now: now, Current: "0.3.0", Mode: ModeLatest, Latest: v} }
	with := func(in Input, f func(*Input)) Input { f(&in); return in }
	failed := func(reason Reason, attempts int, finished time.Duration) *Result {
		return &Result{Target: "0.3.1", From: "0.3.0", Outcome: Failed, Reason: reason, Attempts: attempts,
			StartedAt: ago(finished + time.Minute), FinishedAt: ago(finished)}
	}

	for name, tc := range map[string]struct {
		in      Input
		status  Status
		target  string
		request bool
		retryAt time.Time
	}{
		// 正常な更新
		"固定した版へ上げる":    {in: pinned("0.3.1"), status: StatusApplying, target: "0.3.1", request: true},
		"固定した古い版へ戻す":   {in: pinned("0.2.9"), status: StatusApplying, target: "0.2.9", request: true},
		"最新へ追従する":      {in: latest("0.4.0"), status: StatusApplying, target: "0.4.0", request: true},
		"別の版の失敗は気にしない": {in: with(pinned("0.3.2"), func(in *Input) { in.Result = failed(ReasonBroken, 1, time.Minute) }), status: StatusApplying, target: "0.3.2", request: true},
		"適用済みの版より新しい版を手で入れたら、固定した版へ戻す": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Current = "0.3.2"
				in.Result = &Result{Target: "0.3.1", Outcome: Applied, FinishedAt: ago(time.Hour)}
			}),
			status: StatusApplying, target: "0.3.1", request: true,
		},
		"手で前の版に戻しても、別の版は要求する": {
			in:     with(pinned("0.3.2"), func(in *Input) { in.Result = &Result{Target: "0.3.1", Outcome: Applied, FinishedAt: ago(time.Hour)} }),
			status: StatusApplying, target: "0.3.2", request: true,
		},

		// 適用した版から、人が手で前の版に戻した。設定を同期できないままでも、同じ版へ上げ直さない (#333)
		"適用済みの版から手で戻したら、固定していても上げ直さない": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Result = &Result{Target: "0.3.1", Outcome: Applied, FinishedAt: ago(time.Minute)} }),
			status: StatusHeld, target: "0.3.1",
		},
		"適用済みの版から手で戻したら、最新でも上げ直さない": {
			in: with(latest("0.3.1"), func(in *Input) {
				in.Result = &Result{Target: "0.3.1", Outcome: Applied, FinishedAt: ago(24 * time.Hour)}
			}),
			status: StatusHeld, target: "0.3.1",
		},

		// 見送り
		"手動":       {in: Input{Now: now, Current: "0.3.0", Mode: ModeManual}, status: StatusIdle},
		"モードが空":    {in: Input{Now: now, Current: "0.3.0"}, status: StatusIdle},
		"同じ版":      {in: pinned("0.3.0"), status: StatusIdle, target: "0.3.0"},
		"最新が同じ版":   {in: latest("0.3.0"), status: StatusIdle, target: "0.3.0"},
		"最新が古い":    {in: latest("0.2.9"), status: StatusIdle, target: "0.2.9"},
		"最新が分からない": {in: latest(""), status: StatusUnknown},
		"手元のビルド":   {in: with(pinned("0.3.1"), func(in *Input) { in.Current = "0.0.0" }), status: StatusHeld, target: "0.3.1"},
		"Go が作った版": {in: with(latest("0.3.1"), func(in *Input) { in.Current = "0.2.2-0.20261201-abcdef" }), status: StatusHeld, target: "0.3.1"},
		"読めない版":    {in: pinned("v0.3.1"), status: StatusHeld, target: "v0.3.1"},
		// ジョブの実行中に入れてよい版かは、更新ジョブが取り出して見分ける (docs/decisions/0061)
		"ランナーが busy でも、まず要求する": {in: with(pinned("0.3.1"), func(in *Input) { in.Busy = true }), status: StatusApplying, target: "0.3.1", request: true},
		"busy で見送られた版は、ランナーが空くのを待つ": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Busy = true
				in.Result = &Result{Target: "0.3.1", Outcome: Deferred, Reason: ReasonBusy, Attempts: 2, FinishedAt: ago(time.Hour)}
			}),
			status: StatusWaiting, target: "0.3.1",
		},
		"別の版が busy で見送られても、この版は busy のまま要求する": {
			in: with(pinned("0.3.2"), func(in *Input) {
				in.Busy = true
				in.Result = &Result{Target: "0.3.1", Outcome: Deferred, Reason: ReasonBusy, Attempts: 2, FinishedAt: ago(time.Hour)}
			}),
			status: StatusApplying, target: "0.3.2", request: true,
		},
		"失敗のあとの待ち時間が過ぎれば、busy でも要求する": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Busy = true
				in.Result = failed(ReasonUnavailable, 1, 30*time.Minute)
			}),
			status: StatusApplying, target: "0.3.1", request: true,
		},
		"要求したばかり": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Request = &Request{Version: "0.3.1", RequestedAt: ago(4 * time.Minute)} }),
			status: StatusApplying, target: "0.3.1",
		},
		"要求したばかりでも、前の結果は要求より古い": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Request = &Request{Version: "0.3.1", RequestedAt: ago(time.Minute)}
				in.Result = failed(ReasonUnavailable, 1, 2*time.Hour)
			}),
			status: StatusApplying, target: "0.3.1",
		},
		"要求から 5 分たっても結果が無ければ、要求し直す": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Request = &Request{Version: "0.3.1", RequestedAt: ago(RequestGrace)} }),
			status: StatusApplying, target: "0.3.1", request: true,
		},
		"別の版の要求は待たない": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Request = &Request{Version: "0.3.2", RequestedAt: ago(time.Minute)} }),
			status: StatusApplying, target: "0.3.1", request: true,
		},
		"更新ジョブが動いている": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Result = &Result{Target: "0.3.1", Outcome: Running, StartedAt: ago(59 * time.Minute)}
			}),
			status: StatusApplying, target: "0.3.1",
		},
		"busy で見送られた直後": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Result = &Result{Target: "0.3.1", Outcome: Deferred, Reason: ReasonBusy, Attempts: 3, FinishedAt: ago(4 * time.Minute)}
			}),
			status: StatusWaiting, target: "0.3.1", retryAt: now.Add(time.Minute),
		},
		"busy で見送られて 5 分たった": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Result = &Result{Target: "0.3.1", Outcome: Deferred, Reason: ReasonBusy, Attempts: 3, FinishedAt: ago(BusyRetry)}
			}),
			status: StatusApplying, target: "0.3.1", request: true,
		},

		// 検証の失敗 (同じ版ではもう要求しない)
		"署名か照合が合わない":    {in: with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonBroken, 1, 24*time.Hour) }), status: StatusHeld, target: "0.3.1"},
		"update を持たない版": {in: with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonUnsupported, 1, 24*time.Hour) }), status: StatusHeld, target: "0.3.1"},
		"手動の移行が要る":      {in: with(latest("0.3.1"), func(in *Input) { in.Result = failed(ReasonNeedsSetup, 1, 24*time.Hour) }), status: StatusHeld, target: "0.3.1"},
		"理由の分からない失敗":    {in: with(pinned("0.3.1"), func(in *Input) { in.Result = failed("", 1, 24*time.Hour) }), status: StatusHeld, target: "0.3.1"},

		// 復旧
		"起動できずに戻した": {in: with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonRolledBack, 1, 24*time.Hour) }), status: StatusHeld, target: "0.3.1"},
		"戻すのにも失敗した": {in: with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonStuck, 1, 24*time.Hour) }), status: StatusHeld, target: "0.3.1"},
		"更新ジョブが止まった (running のまま 1 時間)": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Result = &Result{Target: "0.3.1", Outcome: Running, StartedAt: ago(RunningStale)} }),
			status: StatusApplying, target: "0.3.1", request: true,
		},
		"届かなかった直後は待つ": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonUnavailable, 1, 29*time.Minute) }),
			status: StatusWaiting, target: "0.3.1", retryAt: now.Add(time.Minute),
		},
		"届かなかったあと 30 分たてば要求し直す": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonUnavailable, 1, 30*time.Minute) }),
			status: StatusApplying, target: "0.3.1", request: true,
		},
		"版がまだ無いのが 3 回続いたら 2 時間待つ": {
			in:     with(pinned("0.3.1"), func(in *Input) { in.Result = failed(ReasonNotFound, 3, 119*time.Minute) }),
			status: StatusWaiting, target: "0.3.1", retryAt: now.Add(time.Minute),
		},
		"待ち時間の中でも、ランナーが busy なら待ち時間を見せる": {
			in: with(pinned("0.3.1"), func(in *Input) {
				in.Busy = true
				in.Result = failed(ReasonUnavailable, 1, 10*time.Minute)
			}),
			status: StatusWaiting, target: "0.3.1", retryAt: now.Add(20 * time.Minute),
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := Decide(tc.in)
			if d.Status != tc.status || d.Target != tc.target || d.Request != tc.request || !d.RetryAt.Equal(tc.retryAt) {
				t.Errorf("Decide = {status %s, target %q, request %v, retryAt %v} (%s)、want {%s, %q, %v, %v}",
					d.Status, d.Target, d.Request, d.RetryAt, d.Why, tc.status, tc.target, tc.request, tc.retryAt)
			}
			if d.Why == "" {
				t.Error("理由が空")
			}
		})
	}
}

func TestBackoff(t *testing.T) {
	for attempts, want := range map[int]time.Duration{
		0: 30 * time.Minute, 1: 30 * time.Minute, 2: time.Hour, 3: 2 * time.Hour, 4: 4 * time.Hour, 5: 6 * time.Hour, 100: 6 * time.Hour,
	} {
		if got := Backoff(attempts); got != want {
			t.Errorf("Backoff(%d) = %v、want %v", attempts, got, want)
		}
	}
}

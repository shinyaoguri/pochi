package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/selfupdate"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// updaterFixture は、エージェントの更新の判断を、時計・設定・結果のファイル・GitHub・sudo を差し替えて動かす。
type updaterFixture struct {
	t        *testing.T
	now      time.Time
	version  string // update.version (空なら update を書かない)
	noConfig bool
	busy     bool

	latest    string
	latestErr error
	latests   int

	requestErr error
	requests   []string

	result    *selfupdate.Result
	resultErr error
	pending   *selfupdate.Request

	model *state.Model
	logs  bytes.Buffer
	u     *selfUpdater
}

func newUpdaterFixture(t *testing.T, version string) *updaterFixture {
	f := &updaterFixture{t: t, now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC), version: version, latest: "0.4.0"}
	f.model = state.New(state.Options{Agent: &protocol.Agent{Version: "0.3.0", StartedAt: f.now}})
	deps := &selfUpdateDeps{
		current: "0.3.0",
		latest: func(context.Context) (string, error) {
			f.latests++
			return f.latest, f.latestErr
		},
		request: func(_ context.Context, bin, v string) error {
			f.requests = append(f.requests, bin+" "+v)
			return f.requestErr
		},
		result:  func() (*selfupdate.Result, error) { return f.result, f.resultErr },
		pending: func() (*selfupdate.Request, error) { return f.pending, nil },
	}
	cfg := func() *config.Config {
		if f.noConfig {
			return nil
		}
		return &config.Config{Update: config.Update{Version: f.version}}
	}
	f.u = newSelfUpdater(deps, "/usr/local/bin/pochi", cfg, f.model, agentClock{Now: func() time.Time { return f.now }}, log.New(&f.logs, "", 0))
	f.u.busy = func() bool { return f.busy }
	return f
}

func (f *updaterFixture) tick() *protocol.Update {
	f.t.Helper()
	f.u.tick(context.Background())
	return f.model.Snapshot().Agent.Update
}

func (f *updaterFixture) wantUpdate(got *protocol.Update, mode protocol.UpdateMode, target string, status protocol.UpdateStatus) {
	f.t.Helper()
	if got == nil {
		f.t.Fatal("agent.update が null")
	}
	gotTarget := ""
	if got.Target != nil {
		gotTarget = *got.Target
	}
	if got.Mode != mode || gotTarget != target || got.Status != status {
		f.t.Errorf("agent.update = {%s %q %s}、want {%s %q %s}\nログ:\n%s", got.Mode, gotTarget, got.Status, mode, target, status, f.logs.String())
	}
}

// 正常な更新: 固定した版を、sudoers の規則に書いたパスで要求する。
func TestSelfUpdaterRequestsPinned(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateApplying)
	if want := []string{"/usr/local/bin/pochi 0.3.1"}; !slices.Equal(f.requests, want) {
		t.Errorf("要求 = %q、want %q", f.requests, want)
	}
	if !strings.Contains(f.logs.String(), "v0.3.1 へ更新するよう要求しました") {
		t.Errorf("要求したことを記録しない:\n%s", f.logs.String())
	}

	// 更新ジョブが要求を書き取ったあとは、結果を待つ
	f.pending = &selfupdate.Request{Version: "0.3.1", RequestedAt: f.now}
	f.now = f.now.Add(time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateApplying)
	if len(f.requests) != 1 {
		t.Errorf("結果を待たずに要求し直した: %q", f.requests)
	}
}

// 見送り: 手動・設定が無い・同じ版・ジョブの実行中に入れない版で busy、では要求しない。
func TestSelfUpdaterHolds(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(f *updaterFixture)
		mode   protocol.UpdateMode
		target string
		status protocol.UpdateStatus
	}{
		"update を書かない": {change: func(f *updaterFixture) { f.version = "" }, mode: protocol.UpdateManual, status: protocol.UpdateIdle},
		"manual":       {change: func(f *updaterFixture) { f.version = config.UpdateManual }, mode: protocol.UpdateManual, status: protocol.UpdateIdle},
		"設定がまだ無い":      {change: func(f *updaterFixture) { f.noConfig = true }, mode: protocol.UpdateManual, status: protocol.UpdateIdle},
		"同じ版":          {change: func(f *updaterFixture) { f.version = "v0.3.0" }, mode: protocol.UpdatePinned, target: "0.3.0", status: protocol.UpdateIdle},
		"busy で見送られた版で、ランナーが busy": {
			change: func(f *updaterFixture) {
				f.busy = true
				f.result = &selfupdate.Result{Target: "0.3.1", Outcome: selfupdate.Deferred, Reason: selfupdate.ReasonBusy, Attempts: 1, FinishedAt: f.now.Add(-time.Hour)}
			},
			mode: protocol.UpdatePinned, target: "0.3.1", status: protocol.UpdateWaiting,
		},
		"最新が古い": {change: func(f *updaterFixture) { f.version, f.latest = config.UpdateLatest, "0.2.9" }, mode: protocol.UpdateLatest, target: "0.2.9", status: protocol.UpdateIdle},
		"やり直さない失敗": {
			change: func(f *updaterFixture) {
				f.result = &selfupdate.Result{Target: "0.3.1", Outcome: selfupdate.Failed, Reason: selfupdate.ReasonBroken, Attempts: 1, FinishedAt: f.now.Add(-24 * time.Hour)}
			},
			mode: protocol.UpdatePinned, target: "0.3.1", status: protocol.UpdateHeld,
		},
		"結果のファイルを読めない": {
			change: func(f *updaterFixture) { f.resultErr = errors.New("壊れている") },
			mode:   protocol.UpdatePinned, target: "0.3.1", status: protocol.UpdateUnknown,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpdaterFixture(t, "v0.3.1")
			tc.change(f)
			f.wantUpdate(f.tick(), tc.mode, tc.target, tc.status)
			if len(f.requests) > 0 {
				t.Errorf("要求した: %q", f.requests)
			}
		})
	}
}

// 結果のファイルの中身を、detail を除いて snapshot に載せる。
func TestSelfUpdaterShowsLastResult(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	f.result = &selfupdate.Result{Target: "0.3.1", From: "0.3.0", Outcome: selfupdate.Failed, Reason: selfupdate.ReasonRolledBack,
		Detail: "起動しなかった", Attempts: 1, StartedAt: f.now.Add(-2 * time.Hour), FinishedAt: f.now.Add(-time.Hour)}
	got := f.tick()
	if got.Last == nil || got.Last.Target != "0.3.1" || got.Last.Outcome != "failed" || got.Last.Reason == nil || *got.Last.Reason != "rolled-back" ||
		!got.Last.At.Equal(f.now.Add(-time.Hour)) {
		t.Errorf("last = %+v", got.Last)
	}

	// 動いている間は、始まった時刻を載せる。理由は null
	f.result = &selfupdate.Result{Target: "0.3.1", Outcome: selfupdate.Running, StartedAt: f.now.Add(-time.Minute)}
	got = f.tick()
	if got.Last == nil || got.Last.Reason != nil || !got.Last.At.Equal(f.now.Add(-time.Minute)) || got.Status != protocol.UpdateApplying {
		t.Errorf("動いている間の update = %+v (last %+v)", got, got.Last)
	}
}

// latest は、最新を 6 時間ごとに調べる。調べられなければ 30 分後に調べ直し、その間は unknown。
func TestSelfUpdaterLatest(t *testing.T) {
	f := newUpdaterFixture(t, config.UpdateLatest)
	f.latestErr = errors.New("届かない")
	f.wantUpdate(f.tick(), protocol.UpdateLatest, "", protocol.UpdateUnknown)
	f.now = f.now.Add(29 * time.Minute)
	f.tick()
	if f.latests != 1 {
		t.Errorf("30 分たつ前に調べ直した (%d 回)", f.latests)
	}

	f.latestErr = nil
	f.now = f.now.Add(time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdateLatest, "0.4.0", protocol.UpdateApplying)
	if f.latests != 2 || !slices.Equal(f.requests, []string{"/usr/local/bin/pochi 0.4.0"}) {
		t.Errorf("調べた回数 %d、要求 %q", f.latests, f.requests)
	}

	// 同じ版を再要求しない間は、次の定期照会まで待つ。
	f.result = &selfupdate.Result{Target: "0.4.0", Outcome: selfupdate.Failed, Reason: selfupdate.ReasonBroken, FinishedAt: f.now}
	f.latest = "0.5.0"
	f.now = f.now.Add(updateLatestEvery - time.Minute)
	f.tick()
	if f.latests != 2 {
		t.Errorf("6 時間たつ前に調べ直した (%d 回)", f.latests)
	}
	f.now = f.now.Add(time.Minute)
	f.tick()
	if f.latests != 3 || f.requests[len(f.requests)-1] != "/usr/local/bin/pochi 0.5.0" {
		t.Errorf("6 時間後に調べ直さない (%d 回、要求 %q)", f.latests, f.requests)
	}
}

func TestSelfUpdaterRechecksLatestAfterBusy(t *testing.T) {
	for _, tc := range []struct {
		latest string
		status protocol.UpdateStatus
		want   []string
	}{
		{"0.3.0", protocol.UpdateIdle, nil},
		{"0.2.9", protocol.UpdateIdle, nil},
		{"0.4.0", protocol.UpdateApplying, []string{"/usr/local/bin/pochi 0.4.0"}},
		{"0.5.0", protocol.UpdateApplying, []string{"/usr/local/bin/pochi 0.5.0"}},
	} {
		t.Run(tc.latest, func(t *testing.T) {
			f := newUpdaterFixture(t, config.UpdateLatest)
			f.busy = true
			f.wantUpdate(f.tick(), protocol.UpdateLatest, "0.4.0", protocol.UpdateApplying)
			f.result = &selfupdate.Result{Target: "0.4.0", Outcome: selfupdate.Deferred, Reason: selfupdate.ReasonBusy, FinishedAt: f.now}
			f.latest = tc.latest
			f.now = f.now.Add(selfupdate.BusyRetry)
			f.wantUpdate(f.tick(), protocol.UpdateLatest, "0.4.0", protocol.UpdateWaiting)
			if f.latests != 1 || len(f.requests) != 1 {
				t.Fatalf("空く前に再照会か再要求をした: 照会 %d 回、要求 %q", f.latests, f.requests)
			}

			f.busy = false
			f.now = f.now.Add(time.Minute)
			f.wantUpdate(f.tick(), protocol.UpdateLatest, tc.latest, tc.status)
			if f.latests != 2 || !slices.Equal(f.requests[1:], tc.want) {
				t.Errorf("照会 %d 回、再要求 %q、want 2 回、%q", f.latests, f.requests[1:], tc.want)
			}
		})
	}
}

func TestSelfUpdaterLatestRetryAfterLookupFailure(t *testing.T) {
	f := newUpdaterFixture(t, config.UpdateLatest)
	f.tick()
	f.result = &selfupdate.Result{Target: "0.4.0", Outcome: selfupdate.Failed, Reason: selfupdate.ReasonUnavailable, Attempts: 1, FinishedAt: f.now}
	f.latestErr = errors.New("届かない")
	f.now = f.now.Add(selfupdate.BackoffBase - time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdateLatest, "0.4.0", protocol.UpdateWaiting)
	if f.latests != 1 {
		t.Fatalf("待ち時間のうちに再照会した (%d 回)", f.latests)
	}
	f.now = f.now.Add(time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdateLatest, "", protocol.UpdateUnknown)
	f.latestErr = nil
	f.latest = "0.5.0"
	f.now = f.now.Add(updateLatestRetry - time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdateLatest, "", protocol.UpdateUnknown)
	if f.latests != 2 || len(f.requests) != 1 {
		t.Fatalf("照会失敗後の待ち時間: 照会 %d 回、要求 %q", f.latests, f.requests)
	}
	f.now = f.now.Add(time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdateLatest, "0.5.0", protocol.UpdateApplying)
	if f.latests != 3 || !slices.Equal(f.requests[1:], []string{"/usr/local/bin/pochi 0.5.0"}) {
		t.Errorf("回復後: 照会 %d 回、要求 %q", f.latests, f.requests)
	}
}

func TestSelfUpdaterStartUnconfirmed(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	f.requestErr = errors.New("開始を確認できない")
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateWaiting)
	f.pending = &selfupdate.Request{Version: "0.3.1", RequestedAt: f.now}
	f.now = f.now.Add(updateTick)
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateWaiting)
	// 遅れて更新ジョブが始まったら、その記録を優先する。
	f.result = &selfupdate.Result{Target: "0.3.1", StartedAt: f.now, Outcome: selfupdate.Running}
	f.now = f.now.Add(updateTick)
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateApplying)
	if len(f.requests) != 1 {
		t.Errorf("再要求した: %q", f.requests)
	}
}

// 要求 (sudo) に失敗したら、30 分は要求し直さない。
func TestSelfUpdaterRequestFailure(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	f.requestErr = errors.New("sudo が許していない")
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateWaiting)
	f.now = f.now.Add(updateRequestRetry - time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateWaiting)
	if len(f.requests) != 1 {
		t.Errorf("30 分たつ前に要求し直した: %q", f.requests)
	}
	if n := strings.Count(f.logs.String(), "sudo が許していない"); n != 1 {
		t.Errorf("同じ失敗を %d 回記録した:\n%s", n, f.logs.String())
	}
	f.requestErr = nil
	f.now = f.now.Add(time.Minute)
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateApplying)
	if f.latests != 0 || !slices.Equal(f.requests, []string{"/usr/local/bin/pochi 0.3.1", "/usr/local/bin/pochi 0.3.1"}) {
		t.Errorf("版固定での再要求: 照会 %d 回、要求 %q", f.latests, f.requests)
	}
}

// ジョブの実行中に入れてよい版かは、更新ジョブが取り出して見分けるので、ランナーが busy でも要求する (docs/decisions/0061)。
func TestSelfUpdaterRequestsWhileBusy(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	f.busy = true
	f.wantUpdate(f.tick(), protocol.UpdatePinned, "0.3.1", protocol.UpdateApplying)
	if want := []string{"/usr/local/bin/pochi 0.3.1"}; !slices.Equal(f.requests, want) {
		t.Errorf("要求 = %q、want %q", f.requests, want)
	}
}

// 待っている間は、毎分は記録しない。
func TestSelfUpdaterLogsChangesOnly(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	f.busy = true
	f.result = &selfupdate.Result{Target: "0.3.1", Outcome: selfupdate.Deferred, Reason: selfupdate.ReasonBusy, Attempts: 1, FinishedAt: f.now.Add(-time.Hour)}
	for range 5 {
		f.tick()
		f.now = f.now.Add(updateTick)
	}
	if n := strings.Count(f.logs.String(), "\n"); n != 1 {
		t.Errorf("%d 行記録した:\n%s", n, f.logs.String())
	}
}

// エージェントとしてつなぐと、snapshot の agent.update が埋まる。つながなければ null。
func TestAgentWiresSelfUpdate(t *testing.T) {
	f := newUpdaterFixture(t, "v0.3.1")
	ctx, cancel := context.WithCancel(context.Background())
	changed, stop := f.model.Subscribe()
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.u.run(ctx)
	}()
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("agent.update が埋まらない")
	}
	cancel()
	<-done
	if u := f.model.Snapshot().Agent.Update; u == nil || u.Mode != protocol.UpdatePinned {
		t.Errorf("agent.update = %+v", u)
	}
}

// sudo は、許されているかを確かめてから、規則と同じ形で呼ぶ。
func TestSudoUpdateStart(t *testing.T) {
	cmd := &updateCommander{}
	if err := sudoUpdateStart(context.Background(), cmd, "/usr/bin/sudo", "/usr/local/bin/pochi", "0.3.1"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/usr/bin/sudo -n -l /usr/local/bin/pochi update start v0.3.1",
		"/usr/bin/sudo -n /usr/local/bin/pochi update start v0.3.1",
	}
	if !slices.Equal(cmd.calls, want) {
		t.Errorf("呼んだもの = %q、want %q", cmd.calls, want)
	}
	if !regexp.MustCompile(`^` + service.UpdateStartPattern + `$`).MatchString(strings.TrimPrefix(want[1], "/usr/bin/sudo -n /usr/local/bin/pochi ")) {
		t.Error("呼ぶ引数が sudoers の規則に合わない")
	}

	cmd = &updateCommander{fail: "-l"}
	if err := sudoUpdateStart(context.Background(), cmd, "/usr/bin/sudo", "/usr/local/bin/pochi", "0.3.1"); err == nil || !strings.Contains(err.Error(), "許していない") {
		t.Errorf("断られたのに %v", err)
	}
	if len(cmd.calls) != 1 {
		t.Errorf("断られたのに実行した: %q", cmd.calls)
	}

	for _, tc := range []struct{ bin, version string }{
		{"pochi", "0.3.1"}, {"/usr/local/bin/../bin/pochi", "0.3.1"}, {"/usr/local/bin/pochi", "0.0.0"}, {"/usr/local/bin/pochi", "0.3.1 run"},
	} {
		cmd := &updateCommander{}
		if err := sudoUpdateStart(context.Background(), cmd, "/usr/bin/sudo", tc.bin, tc.version); err == nil || len(cmd.calls) > 0 {
			t.Errorf("%q %q: 誤り %v、呼んだもの %q", tc.bin, tc.version, err, cmd.calls)
		}
	}
}

type updateCommander struct {
	calls []string
	fail  string
}

func (c *updateCommander) Run(_ context.Context, argv []string) ([]byte, error) {
	c.calls = append(c.calls, strings.Join(argv, " "))
	if c.fail != "" && slices.Contains(argv, c.fail) {
		return nil, &service.ExitError{Argv: argv, Code: 1}
	}
	return nil, nil
}

// 先行版 (GitHub の prerelease) は、その版に固定した Mac だけが要求する。latest に追従する Mac には、正式版に切り替えるまで届かない
// (docs/decisions/0333)。版を調べるところまで、実物の dist.Client で通す。
func TestSelfUpdaterCandidateIsolation(t *testing.T) {
	type release struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
	}
	stable, candidate := &release{TagName: "v0.3.0"}, &release{TagName: "v0.4.0", Prerelease: true}
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if !strings.HasSuffix(r.URL.Path, "/releases/latest") {
			http.NotFound(w, r)
			return
		}
		// GitHub の latest は、prerelease と下書きを除いた最新
		for _, rel := range []*release{candidate, stable} {
			if !rel.Prerelease {
				json.NewEncoder(w).Encode(rel)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	client := &dist.Client{APIBaseURL: srv.URL}
	follow := func(version string) *updaterFixture {
		f := newUpdaterFixture(t, version)
		f.u.deps.latest = func(ctx context.Context) (string, error) {
			rel, err := client.Latest(ctx)
			return rel.Version, err
		}
		return f
	}

	canary, other := follow("v0.4.0"), follow(config.UpdateLatest)
	canary.wantUpdate(canary.tick(), protocol.UpdatePinned, "0.4.0", protocol.UpdateApplying)
	other.wantUpdate(other.tick(), protocol.UpdateLatest, "0.3.0", protocol.UpdateIdle)
	if len(canary.requests) != 1 || len(other.requests) != 0 {
		t.Fatalf("要求: 先行機 %q、追従機 %q", canary.requests, other.requests)
	}

	// 正式版に切り替えると、次の照会で届く
	candidate.Prerelease = false
	other.now = other.now.Add(updateLatestEvery)
	other.wantUpdate(other.tick(), protocol.UpdateLatest, "0.4.0", protocol.UpdateApplying)

	// 切り替えたあとで先行版に戻すと、まだ要求していない Mac には届かない (緊急停止)
	waiting := follow(config.UpdateLatest)
	waiting.busy = true
	waiting.result = &selfupdate.Result{Target: "0.4.0", Outcome: selfupdate.Deferred, Reason: selfupdate.ReasonBusy, FinishedAt: waiting.now.Add(-time.Hour)}
	waiting.wantUpdate(waiting.tick(), protocol.UpdateLatest, "0.4.0", protocol.UpdateWaiting)
	candidate.Prerelease = true
	waiting.busy, waiting.now = false, waiting.now.Add(time.Minute)
	waiting.wantUpdate(waiting.tick(), protocol.UpdateLatest, "0.3.0", protocol.UpdateIdle)
	if len(waiting.requests) != 0 {
		t.Errorf("止めた版を要求した: %q", waiting.requests)
	}
}

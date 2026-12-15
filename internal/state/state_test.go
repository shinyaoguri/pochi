package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
)

// t0 はテストの基準の時刻。hook の時刻は秒単位なので、秒に端数の無い値にする。
var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// clock は手で進める時計。
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fixture は、時計を差し替えた Model と、snapshot を取るたびにスキーマに合うことを確かめる道具。
type fixture struct {
	t      *testing.T
	m      *Model
	clock  *clock
	schema *schematest.Schema
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	c := &clock{now: t0}
	return &fixture{t: t, m: New(Options{Now: c.Now}), clock: c, schema: schematest.LoadSnapshot(t)}
}

// snap は現在の snapshot を返す。送るメッセージがスキーマに合うことも、ここで毎回確かめる。
func (f *fixture) snap() protocol.Snapshot {
	f.t.Helper()
	s := f.m.Snapshot()
	data, err := json.Marshal(s)
	if err != nil {
		f.t.Fatal(err)
	}
	if problems := f.schema.ValidateStrict(data); len(problems) > 0 {
		f.t.Fatalf("snapshot がスキーマに合わない: %s\n  %s", data, strings.Join(problems, "\n  "))
	}
	return s
}

func (f *fixture) wantState(want protocol.MachineState) {
	f.t.Helper()
	if got := f.snap().State; got != want {
		f.t.Fatalf("%s 経過: state = %q, want %q", f.clock.Now().Sub(t0), got, want)
	}
}

// at は基準から sec 秒後の時刻。
func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

// started と completed は hook のイベントを作る。run が同じなら同じジョブ。
func started(runner string, run int64, sec int) jobhook.Event {
	return jobhook.Event{
		Kind: jobhook.Started, At: at(sec), Runner: runner,
		Repo: "mylab/paper", Workflow: "build", RunID: run, RunAttempt: 1, JobKey: "latex",
		Actor: "alice", EventName: "pull_request", Ref: "feat/login", SHA: "9b8e7d6",
	}
}

func completed(runner string, run int64, sec int) jobhook.Event {
	ev := started(runner, run, sec)
	ev.Kind = jobhook.Completed
	return ev
}

func idOf(runner string, run int64) JobID {
	return JobID{Runner: runner, RunID: run, RunAttempt: 1}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInitialSnapshot(t *testing.T) {
	f := newFixture(t)
	got := asJSON(t, f.snap())
	want := `{"type":"snapshot","v":1,"machine":{"id":"","displayName":""},"state":"syncing","runners":[],"recent":[],` +
		`"host":null,"sync":{"status":"syncing","revision":null,"checkedAt":null},"doctor":null,"agent":null,"runnerList":null}`
	if got != want {
		t.Errorf("最初の snapshot:\n got %s\nwant %s", got, want)
	}
}

// 渡したエージェントのプロセスを、秒単位の UTC にして載せる。snapshot を書き換えても、モデルの値は変わらない。
func TestAgent(t *testing.T) {
	jst := time.FixedZone("JST", 9*60*60)
	m := New(Options{Agent: &protocol.Agent{Version: "0.3.0", StartedAt: time.Date(2026, 12, 2, 18, 0, 0, 999_000_000, jst)}})
	snap := m.Snapshot()
	want := protocol.Agent{Version: "0.3.0", StartedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
	if snap.Agent == nil || *snap.Agent != want {
		t.Fatalf("agent = %+v, want %+v", snap.Agent, want)
	}
	snap.Agent.Version = "書き換え"
	if got := m.Snapshot().Agent.Version; got != "0.3.0" {
		t.Errorf("snapshot を書き換えるとモデルの値が変わった: %q", got)
	}
}

// 更新の様子は agent に載せる。同じ値では知らせず、snapshot を書き換えてもモデルの値は変わらない。agent が無ければ載らない。
func TestSetUpdate(t *testing.T) {
	jst := time.FixedZone("JST", 9*60*60)
	m := New(Options{Agent: &protocol.Agent{Version: "0.3.0", StartedAt: time.Date(2026, 12, 2, 18, 0, 0, 0, jst),
		Update: &protocol.Update{Mode: protocol.UpdateLatest}}})
	if u := m.Snapshot().Agent.Update; u != nil {
		t.Fatalf("SetUpdate の前に update = %+v (Options の値は使わない)", u)
	}
	changed, cancel := m.Subscribe()
	defer cancel()
	target, reason := "0.3.1", "broken"
	in := &protocol.Update{Mode: protocol.UpdatePinned, Target: &target, Status: protocol.UpdateHeld,
		Last: &protocol.UpdateResult{Target: "0.3.1", Outcome: "failed", Reason: &reason, At: time.Date(2026, 12, 2, 19, 0, 0, 500_000_000, jst)}}
	m.SetUpdate(in)
	select {
	case <-changed:
	default:
		t.Fatal("SetUpdate で知らせない")
	}
	target, reason = "書き換え", "書き換え"
	got := m.Snapshot().Agent.Update
	if got == nil || *got.Target != "0.3.1" || *got.Last.Reason != "broken" || !got.Last.At.Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)) || got.Last.At.Location() != time.UTC {
		t.Fatalf("update = %+v (last %+v)", got, got.Last)
	}
	*got.Target = "書き換え"
	if v := *m.Snapshot().Agent.Update.Target; v != "0.3.1" {
		t.Errorf("snapshot を書き換えるとモデルの値が変わった: %q", v)
	}

	again, broken := "0.3.1", "broken"
	m.SetUpdate(&protocol.Update{Mode: protocol.UpdatePinned, Target: &again, Status: protocol.UpdateHeld,
		Last: &protocol.UpdateResult{Target: "0.3.1", Outcome: "failed", Reason: &broken, At: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}})
	select {
	case <-changed:
		t.Error("同じ値でも知らせた")
	default:
	}
	m.SetUpdate(nil)
	if u := m.Snapshot().Agent.Update; u != nil {
		t.Errorf("nil にしても update = %+v", u)
	}

	noAgent := New(Options{})
	noAgent.SetUpdate(in)
	if a := noAgent.Snapshot().Agent; a != nil {
		t.Errorf("agent が無いのに agent = %+v", a)
	}
}

func TestMachineAndSyncAndHost(t *testing.T) {
	f := newFixture(t)
	f.m.SetMachine("mac-mini-1", "")
	if got := f.snap().Machine; got != (protocol.Machine{ID: "mac-mini-1", DisplayName: "mac-mini-1"}) {
		t.Errorf("display_name を省くと id で代えるはず: %+v", got)
	}
	f.m.SetMachine("mac-mini-1", "ぽち 1 号")
	if got := f.snap().Machine.DisplayName; got != "ぽち 1 号" {
		t.Errorf("displayName = %q", got)
	}

	rev := "9b8e7d6"
	checked := at(3).Add(500 * time.Millisecond)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK, Revision: &rev, CheckedAt: &checked})
	rev = "書き換えた"
	s := f.snap()
	if s.Sync.Status != protocol.SyncOK || *s.Sync.Revision != "9b8e7d6" || !s.Sync.CheckedAt.Equal(at(3)) {
		t.Errorf("sync = %s", asJSON(t, s.Sync))
	}
	// 返した snapshot を書き換えても Model は変わらない
	*s.Sync.Revision = "x"
	if got := *f.snap().Sync.Revision; got != "9b8e7d6" {
		t.Errorf("Snapshot が Model と値を共有している: %q", got)
	}

	h := &protocol.Host{CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalFair}
	f.m.SetHost(h)
	h.CPU = 1
	if got := f.snap().Host; got == nil || got.CPU != 0.5 {
		t.Errorf("host = %+v", got)
	}
	f.m.SetHost(nil)
	if got := f.snap().Host; got != nil {
		t.Errorf("値なしは null のはず: %+v", got)
	}
}

// host の swap・work (docs/decisions/0051) は値で比べて写す。sampler は周期ごとに新しいポインタを渡すので、
// ポインタで比べると値が同じでも毎秒知らせてしまう。
func TestHostSwapAndWork(t *testing.T) {
	f := newFixture(t)
	sample := func(avail uint64) *protocol.Host {
		return &protocol.Host{
			CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalNominal,
			Swap: &protocol.HostSwap{UsedBytes: 1 << 30, OutBytesPerSec: 4096},
			Work: &protocol.HostWork{AvailBytes: avail, TotalBytes: 1 << 40},
		}
	}
	h := sample(100 << 30)
	f.m.SetHost(h)
	h.Swap.UsedBytes = 0
	h.Work.AvailBytes = 0
	s := f.snap()
	if got := asJSON(t, s.Host); got != `{"cpu":0.5,"mem":0.25,"thermal":"nominal","swap":{"usedBytes":1073741824,"inBytesPerSec":0,"outBytesPerSec":4096},"work":{"availBytes":107374182400,"totalBytes":1099511627776}}` {
		t.Errorf("Model が渡した値と共有している: %s", got)
	}
	s.Host.Swap.UsedBytes = 1
	s.Host.Work.AvailBytes = 1
	if got := f.snap().Host; got.Swap.UsedBytes != 1<<30 || got.Work.AvailBytes != 100<<30 {
		t.Errorf("Snapshot が Model と値を共有している: %+v %+v", *got.Swap, *got.Work)
	}

	changed, cancel := f.m.Subscribe()
	defer cancel()
	for _, tt := range []struct {
		name   string
		set    *protocol.Host
		notify bool
	}{
		{"同じ値の別のポインタ", sample(100 << 30), false},
		{"空きが減った", sample(99 << 30), true},
		{"work が未確認になった", &protocol.Host{CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalNominal, Swap: sample(0).Swap}, true},
		{"swap も未確認になった", &protocol.Host{CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalNominal}, true},
		{"未確認のまま", &protocol.Host{CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalNominal}, false},
	} {
		f.m.SetHost(tt.set)
		got := false
		select {
		case <-changed:
			got = true
		default:
		}
		if got != tt.notify {
			t.Errorf("%s: 知らせた = %v, want %v", tt.name, got, tt.notify)
		}
	}
}

// doctor は、調べるまで null、警告が無ければ空の配列。state には影響しない。
func TestDoctor(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	if got := f.snap().Doctor; got != nil {
		t.Errorf("調べる前は null のはず: %+v", got)
	}
	f.m.SetDoctor(&protocol.Doctor{})
	if got := asJSON(t, f.snap().Doctor); got != `{"warnings":[]}` {
		t.Errorf("警告なし = %s", got)
	}

	ids := []string{"filevault", "firewall"}
	f.m.SetDoctor(&protocol.Doctor{Warnings: ids})
	ids[0] = "書き換えた"
	f.wantState(protocol.Idle)
	s := f.snap()
	if got := asJSON(t, s.Doctor); got != `{"warnings":["filevault","firewall"]}` {
		t.Errorf("警告あり = %s", got)
	}
	// 返した snapshot を書き換えても Model は変わらない
	s.Doctor.Warnings[0] = "x"
	if got := f.snap().Doctor.Warnings[0]; got != "filevault" {
		t.Errorf("Snapshot が Model と値を共有している: %q", got)
	}

	// 変わったときだけ知らせる (1 日 1 回、同じ結果が届く)
	changed, cancel := f.m.Subscribe()
	defer cancel()
	for _, tt := range []struct {
		name   string
		set    *protocol.Doctor
		notify bool
	}{
		{"同じ結果", &protocol.Doctor{Warnings: []string{"filevault", "firewall"}}, false},
		{"件数が同じで中身が違う", &protocol.Doctor{Warnings: []string{"filevault", "sudoers"}}, true},
		{"警告が消えた", &protocol.Doctor{}, true},
		{"警告が無いまま", &protocol.Doctor{Warnings: []string{}}, false},
		{"分からなくなった", nil, true},
	} {
		f.m.SetDoctor(tt.set)
		got := false
		select {
		case <-changed:
			got = true
		default:
		}
		if got != tt.notify {
			t.Errorf("%s: 知らせた = %v, want %v", tt.name, got, tt.notify)
		}
	}
}

// 続く状態は working → error → syncing → offline → idle の順で、最初に当てはまるもの。
func TestSustainedStatePriority(t *testing.T) {
	const (
		busy = iota
		idle
		offline
	)
	tests := []struct {
		name    string
		sync    protocol.SyncStatus
		runners []int
		want    protocol.MachineState
	}{
		{"ランナーなし", protocol.SyncOK, nil, protocol.Idle},
		{"全部 idle", protocol.SyncOK, []int{idle, idle}, protocol.Idle},
		{"1 つ busy", protocol.SyncOK, []int{idle, busy}, protocol.Working},
		{"busy は error より先", protocol.SyncError, []int{busy, offline}, protocol.Working},
		{"busy は syncing より先", protocol.SyncSyncing, []int{busy}, protocol.Working},
		{"error は offline より先", protocol.SyncError, []int{offline, offline}, protocol.Error},
		{"error は idle より先", protocol.SyncError, []int{idle}, protocol.Error},
		{"syncing は offline より先", protocol.SyncSyncing, []int{offline}, protocol.Syncing},
		{"全部 offline", protocol.SyncOK, []int{offline, offline}, protocol.Offline},
		{"一部だけ offline なら offline にしない", protocol.SyncOK, []int{offline, idle}, protocol.Idle},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.clock.set(at(1000))
			f.m.SetSync(protocol.Sync{Status: tt.sync})
			var cfg []RunnerConfig
			var api []RunnerStatus
			var events []jobhook.Event
			for i, kind := range tt.runners {
				name := fmt.Sprintf("r%d", i+1)
				cfg = append(cfg, RunnerConfig{Name: name, Scope: "org:mylab"})
				api = append(api, RunnerStatus{Name: name, Status: map[int]protocol.RunnerStatus{busy: protocol.RunnerBusy, idle: protocol.RunnerIdle, offline: protocol.RunnerOffline}[kind]})
				if kind == busy {
					// 受け取ってから十分に経っている (picking_up は終わっている)
					events = append(events, started(name, int64(i+1), 0))
				}
			}
			f.m.SetRunners(cfg)
			f.m.ApplyHookEvents(events)
			f.m.ApplyRunners(f.clock.Now(), api)
			f.wantState(tt.want)

			s := f.snap()
			for i, kind := range tt.runners {
				want := map[int]protocol.RunnerStatus{busy: protocol.RunnerBusy, idle: protocol.RunnerIdle, offline: protocol.RunnerOffline}[kind]
				if s.Runners[i].Status != want {
					t.Errorf("runners[%d].status = %q, want %q", i, s.Runners[i].Status, want)
				}
			}
		})
	}
}

func TestPickingUpThenWorking(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.wantState(protocol.Idle)

	f.clock.set(at(10))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 10)})
	f.wantState(protocol.PickingUp)

	s := f.snap()
	if len(s.Runners) != 1 || s.Runners[0].Status != protocol.RunnerBusy || s.Runners[0].Job == nil {
		t.Fatalf("runners = %s", asJSON(t, s.Runners))
	}
	want := `{"repo":"mylab/paper","workflow":"build","job":null,"actor":"alice","event":"pull_request","ref":"feat/login",` +
		`"startedAt":"2026-12-02T12:00:10Z","url":null}`
	if got := asJSON(t, s.Runners[0].Job); got != want {
		t.Errorf("job:\n got %s\nwant %s", got, want)
	}

	f.clock.set(at(10).Add(DefaultPickupFor - time.Millisecond))
	f.wantState(protocol.PickingUp)
	f.clock.set(at(10).Add(DefaultPickupFor))
	f.wantState(protocol.Working)
}

// 完了条件: ランナー 2 つで片方だけ成功したとき、success を数秒出してから working に戻る。
func TestSuccessFlashesThenBackToWorking(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.m.SetRunners([]RunnerConfig{{Name: "r1", Scope: "org:mylab"}, {Name: "r2", Scope: "org:mylab"}})
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), started("r2", 2, 1)})
	f.wantState(protocol.Working)

	// r1 のジョブが終わる。hook からは結果が分からないので、補完が届くまでは続く状態 (r2 が走っているので working)
	f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 100)})
	f.wantState(protocol.Working)
	s := f.snap()
	if s.Runners[0].Status != protocol.RunnerIdle || s.Runners[0].Job != nil || s.Runners[1].Status != protocol.RunnerBusy {
		t.Fatalf("runners = %s", asJSON(t, s.Runners))
	}
	if len(s.Recent) != 1 || s.Recent[0].Conclusion != nil {
		t.Fatalf("recent = %s", asJSON(t, s.Recent))
	}

	// 2 秒後に結果が届く。そこから ResultFor のあいだ success
	f.clock.set(at(102))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	f.wantState(protocol.Success)
	if got := f.snap().Recent[0].Conclusion; got == nil || *got != protocol.ConclusionSuccess {
		t.Errorf("recent[0].conclusion = %v", got)
	}
	f.clock.set(at(102).Add(DefaultResultFor - time.Millisecond))
	f.wantState(protocol.Success)
	f.clock.set(at(102).Add(DefaultResultFor))
	f.wantState(protocol.Working)

	// 残りも終わると idle へ
	f.clock.set(at(200))
	f.m.ApplyHookEvents([]jobhook.Event{completed("r2", 2, 200)})
	f.wantState(protocol.Idle)
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r2", 2), Conclusion: protocol.ConclusionFailure})
	f.wantState(protocol.Failure)
	f.clock.advance(DefaultResultFor)
	f.wantState(protocol.Idle)

	want := `[{"repo":"mylab/paper","workflow":"build","actor":"alice","event":"pull_request","ref":"feat/login","conclusion":"failure","finishedAt":"2026-12-02T12:03:20Z","concludedAt":"2026-12-02T12:03:20Z"},` +
		`{"repo":"mylab/paper","workflow":"build","actor":"alice","event":"pull_request","ref":"feat/login","conclusion":"success","finishedAt":"2026-12-02T12:01:40Z","concludedAt":"2026-12-02T12:01:42Z"}]`
	if got := asJSON(t, f.snap().Recent); got != want {
		t.Errorf("recent (新しい順):\n got %s\nwant %s", got, want)
	}
}

// 結果は GitHub API の値のまま recent に載せる。一瞬の状態にするのは、成功・失敗・キャンセルに当たるものだけ。
func TestEachConclusionHasItsState(t *testing.T) {
	tests := []struct {
		conclusion protocol.Conclusion
		want       protocol.MachineState
	}{
		{protocol.ConclusionSuccess, protocol.Success},
		{protocol.ConclusionFailure, protocol.Failure},
		{protocol.ConclusionTimedOut, protocol.Failure},
		{protocol.ConclusionCancelled, protocol.Cancelled},
		{protocol.ConclusionSkipped, protocol.Idle},
		{"neutral", protocol.Idle},
		{"これから足される値", protocol.Idle},
	}
	for _, tt := range tests {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.clock.set(at(60))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), completed("r1", 1, 60)})
		f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: tt.conclusion})
		f.wantState(tt.want)
		if got := f.snap().Recent[0].Conclusion; got == nil || *got != tt.conclusion {
			t.Errorf("%q: recent[0].conclusion = %v", tt.conclusion, got)
		}
	}
}

// 一瞬の状態が重なったら新しい方を出す。
func TestTransientNewestWins(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), started("r2", 2, 0), completed("r1", 1, 100), completed("r2", 2, 100)})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	f.wantState(protocol.Success)

	// 1 秒後に別のジョブの失敗が分かる → failure が勝つ
	f.clock.set(at(101))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r2", 2), Conclusion: protocol.ConclusionFailure})
	f.wantState(protocol.Failure)

	// さらに 1 秒後に新しいジョブを受け取る → picking_up が勝つ
	f.clock.set(at(102))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 3, 102)})
	f.wantState(protocol.PickingUp)

	// picking_up (102 から 5 秒) が終わるころには、success (100 から) も failure (101 から) も終わっている
	f.clock.set(at(102).Add(DefaultPickupFor))
	f.wantState(protocol.Working)
}

// 新しい一瞬の状態が先に終わったら、まだ続いている古い方へ戻る。
func TestTransientFallsBackToOlderOne(t *testing.T) {
	c := &clock{now: t0}
	m := New(Options{Now: c.Now, PickupFor: 2 * time.Second, ResultFor: 10 * time.Second})
	m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	c.set(at(100))
	m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), completed("r1", 1, 100)})
	m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	c.set(at(101))
	m.ApplyHookEvents([]jobhook.Event{started("r1", 2, 101)})
	if got := m.Snapshot().State; got != protocol.PickingUp {
		t.Fatalf("state = %q", got)
	}
	c.set(at(103))
	if got := m.Snapshot().State; got != protocol.Success {
		t.Fatalf("picking_up が終わったら、続いている success へ戻るはず: %q", got)
	}
	c.set(at(110))
	if got := m.Snapshot().State; got != protocol.Working {
		t.Fatalf("state = %q", got)
	}
}

// 結果が分からないまま completed が来たとき: 待っている間は続く状態を出し、待てなかった結果は一瞬の状態にしない。
func TestConclusionArrivingTooLate(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), completed("r1", 1, 100)})
	f.wantState(protocol.Idle)

	// ちょうど ConclusionWait なら間に合う
	f.clock.set(at(100).Add(DefaultConclusionWait))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionFailure})
	f.wantState(protocol.Failure)

	f.clock.set(at(200))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 2, 150), completed("r1", 2, 200)})
	f.clock.set(at(200).Add(DefaultConclusionWait + time.Second))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 2), Conclusion: protocol.ConclusionSuccess})
	f.wantState(protocol.Idle)
	// recent には載る
	if got := f.snap().Recent[0].Conclusion; got == nil || *got != protocol.ConclusionSuccess {
		t.Errorf("遅れた結果も recent には載るはず: %v", got)
	}
}

// recent の concludedAt は、結果を知って recent に載せた時刻 (秒単位)。結果待ちの間は null、訂正では変わらない。
// 30 秒を過ぎて分かった結果にも入れる (一瞬の状態にするかは別に決まる)。終了より先に分かった結果は、終了を受け取った時刻。
func TestConcludedAt(t *testing.T) {
	concludedAt := func(f *fixture, i int) string {
		f.t.Helper()
		r := f.snap().Recent[i]
		if r.ConcludedAt == nil {
			return "null"
		}
		return r.ConcludedAt.Format(time.RFC3339Nano)
	}

	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), completed("r1", 1, 100)})
	if got := concludedAt(f, 0); got != "null" {
		t.Errorf("結果待ちの間: concludedAt = %s, want null", got)
	}
	// 8 秒と少しあとに分かった (秒に切り詰める)
	f.clock.set(at(108).Add(700 * time.Millisecond))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionFailure})
	if got := concludedAt(f, 0); got != "2026-12-02T12:01:48Z" {
		t.Errorf("判明: concludedAt = %s", got)
	}
	// 訂正では変わらない
	f.clock.set(at(120))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	if got := concludedAt(f, 0); got != "2026-12-02T12:01:48Z" {
		t.Errorf("訂正のあと: concludedAt = %s", got)
	}

	// 30 秒を過ぎて分かった結果: 時刻は入るが、一瞬の状態は出ない
	f.clock.set(at(200))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 2, 150), completed("r1", 2, 200)})
	f.clock.set(at(231))
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 2), Conclusion: protocol.ConclusionFailure})
	f.wantState(protocol.Idle)
	if got := concludedAt(f, 0); got != "2026-12-02T12:03:51Z" {
		t.Errorf("遅れて分かった結果: concludedAt = %s", got)
	}

	// 終了より先に分かった結果: 実行中は recent に無く、終了を受け取った時刻になる
	f.clock.set(at(300))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 3, 290)})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 3), Conclusion: protocol.ConclusionSuccess})
	f.clock.set(at(303))
	f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 3, 302)})
	f.wantState(protocol.Success)
	if got := concludedAt(f, 0); got != "2026-12-02T12:05:03Z" {
		t.Errorf("終了より先に分かった結果: concludedAt = %s", got)
	}
}

// 結果が終了の hook より先に届いたら、覚えておいて終了のときに出す。
func TestConclusionBeforeCompleted(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0)})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Name: "latex", URL: "https://example.test/job/2", Conclusion: protocol.ConclusionCancelled})
	f.wantState(protocol.Working)
	job := f.snap().Runners[0].Job
	if job.Job == nil || *job.Job != "latex" || job.URL == nil || *job.URL != "https://example.test/job/2" {
		t.Errorf("補完したジョブ名と URL が載るはず: %s", asJSON(t, job))
	}
	f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 100)})
	f.wantState(protocol.Cancelled)
}

func TestJobInfoIsIdempotentAndPartial(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0)})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Name: "latex"})
	// 分からない項目 (空) は、前に届いた値を消さない
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), URL: "https://example.test/job/2"})
	job := f.snap().Runners[0].Job
	if job.Job == nil || *job.Job != "latex" || job.URL == nil {
		t.Errorf("job = %s", asJSON(t, job))
	}

	f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 100)})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	f.wantState(protocol.Success)
	f.clock.advance(DefaultResultFor)
	f.wantState(protocol.Idle)
	// 同じ結果がもう一度届いても、出し直さない
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	f.wantState(protocol.Idle)
	// 結果の訂正は recent を直すだけ
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionFailure})
	f.wantState(protocol.Idle)
	if got := *f.snap().Recent[0].Conclusion; got != protocol.ConclusionFailure {
		t.Errorf("conclusion = %q", got)
	}

	// 空の結果 (まだ分からない) と、知らないジョブは無視する
	before := asJSON(t, f.snap())
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: ""})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 99), Name: "x", Conclusion: protocol.ConclusionSuccess})
	f.m.ApplyJobInfo(JobInfo{ID: idOf("nope", 1), Name: "x", Conclusion: protocol.ConclusionSuccess})
	if after := asJSON(t, f.snap()); after != before {
		t.Errorf("変わらないはず:\n before %s\n after  %s", before, after)
	}
}

// 同じランナーが 1 つの実行の中で同じキーのジョブ (matrix) を続けて受けたとき、StartedAt で見分ける。
func TestJobIDDistinguishesMatrixJobsByStartedAt(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	first, second := started("r1", 1, 0), started("r1", 1, 60)
	f.m.ApplyHookEvents([]jobhook.Event{first, completed("r1", 1, 50), second})

	f.m.ApplyJobInfo(JobInfo{ID: JobIDOf(first), Name: "latex (a)", Conclusion: protocol.ConclusionFailure})
	s := f.snap()
	if s.Runners[0].Job.Job != nil {
		t.Errorf("1 つ目の補完が、実行中の 2 つ目に当たった: %s", asJSON(t, s.Runners[0].Job))
	}
	if s.Recent[0].Conclusion == nil || *s.Recent[0].Conclusion != protocol.ConclusionFailure {
		t.Errorf("1 つ目の結果が recent に載るはず: %s", asJSON(t, s.Recent))
	}

	f.m.ApplyJobInfo(JobInfo{ID: JobIDOf(second), Name: "latex (b)"})
	if got := f.snap().Runners[0].Job.Job; got == nil || *got != "latex (b)" {
		t.Errorf("2 つ目の補完が実行中のジョブに当たるはず: %v", got)
	}

	// StartedAt を省くと、合うもののうち実行中 → 新しい順に当たる
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Name: "latex (c)"})
	if got := *f.snap().Runners[0].Job.Job; got != "latex (c)" {
		t.Errorf("job = %q", got)
	}
	// JobKey が違えば当たらない
	id := idOf("r1", 1)
	id.JobKey = "other"
	f.m.ApplyJobInfo(JobInfo{ID: id, Name: "x"})
	if got := *f.snap().Runners[0].Job.Job; got != "latex (c)" {
		t.Errorf("job = %q", got)
	}
}

// 完了条件: 同じ hook イベントが 2 回来ても結果が変わらない。
func TestDuplicateHookEventsChangeNothing(t *testing.T) {
	history := []jobhook.Event{
		started("r1", 1, 0),
		started("r2", 2, 1),
		completed("r1", 1, 30),
		// 同じ秒に、終了と次の開始が並ぶ
		started("r1", 3, 30),
		completed("r2", 2, 40),
		completed("r1", 3, 50),
		started("r1", 4, 98),
	}

	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyHookEvents(history)
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 3), Conclusion: protocol.ConclusionSuccess})
	want := asJSON(t, f.snap())
	if !strings.Contains(want, `"state":"picking_up"`) || strings.Count(want, `"finishedAt"`) != 3 {
		t.Fatalf("前提が違う: %s", want)
	}

	// 動いている Model に、同じイベントが丸ごともう一度届く (受け口が先頭から読み直された)
	f.m.ApplyHookEvents(history)
	if got := asJSON(t, f.snap()); got != want {
		t.Errorf("読み直しで変わった:\n got %s\nwant %s", got, want)
	}
	// 1 つずつ、順序を変えて届いても同じ
	for i := len(history) - 1; i >= 0; i-- {
		f.m.ApplyHookEvents([]jobhook.Event{history[i]})
	}
	if got := asJSON(t, f.snap()); got != want {
		t.Errorf("逆順の読み直しで変わった:\n got %s\nwant %s", got, want)
	}

	// 起こし直したエージェント (作り直した Model) が同じイベントを読んでも、同じ状態に着く
	g := newFixture(t)
	g.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	g.clock.set(at(100))
	g.m.ApplyHookEvents(history)
	g.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 3), Conclusion: protocol.ConclusionSuccess})
	if got := asJSON(t, g.snap()); got != want {
		t.Errorf("作り直した Model が別の状態に着いた:\n got %s\nwant %s", got, want)
	}

	// 古いイベントの読み直しで、一瞬の状態は出直さない
	f.clock.set(at(1000))
	f.m.ApplyHookEvents(history)
	f.wantState(protocol.Working)
	h := newFixture(t)
	h.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	h.clock.set(at(1000))
	h.m.ApplyHookEvents(history)
	h.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 3), Conclusion: protocol.ConclusionSuccess})
	h.wantState(protocol.Working)
}

func TestLostHookEvents(t *testing.T) {
	t.Run("終了を取りこぼして次の開始が来た", func(t *testing.T) {
		f := newFixture(t)
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), started("r1", 2, 60)})
		s := f.snap()
		if len(s.Recent) != 1 || s.Recent[0].Conclusion != nil || !s.Recent[0].FinishedAt.Equal(at(60)) {
			t.Errorf("前のジョブは、次の開始の時刻に結果不明で終わったことにする: %s", asJSON(t, s.Recent))
		}
		if !s.Runners[0].Job.StartedAt.Equal(at(60)) {
			t.Errorf("job = %s", asJSON(t, s.Runners[0].Job))
		}
	})
	t.Run("開始を知らないジョブの終了", func(t *testing.T) {
		f := newFixture(t)
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 100)})
		s := f.snap()
		if len(s.Recent) != 1 || s.Recent[0].Actor != "alice" || s.Runners[0].Status != protocol.RunnerIdle {
			t.Fatalf("snapshot = %s", asJSON(t, s))
		}
		f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
		f.wantState(protocol.Success)
	})
	t.Run("別のジョブの終了", func(t *testing.T) {
		f := newFixture(t)
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), completed("r1", 2, 100)})
		s := f.snap()
		if len(s.Recent) != 2 || s.Runners[0].Job != nil {
			t.Errorf("覚えていたジョブも片付けるはず: %s", asJSON(t, s))
		}
	})
	t.Run("名前の無いランナーと知らない種別は捨てる", func(t *testing.T) {
		f := newFixture(t)
		f.clock.set(at(100))
		noName := started("", 1, 0)
		unknown := started("r1", 1, 0)
		unknown.Kind = "paused"
		f.m.ApplyHookEvents([]jobhook.Event{noName, unknown})
		if s := f.snap(); len(s.Runners) != 0 {
			t.Errorf("runners = %s", asJSON(t, s.Runners))
		}
	})
}

// 時刻の無いイベント・先の時刻のイベントは、いま起きたものとして扱う。先の時刻を覚えて後続を捨て続けない。
func TestEventTimeIsClamped(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100).Add(300 * time.Millisecond))
	future := started("r1", 1, 100000)
	f.m.ApplyHookEvents([]jobhook.Event{future})
	if got := f.snap().Runners[0].Job.StartedAt; !got.Equal(at(100)) {
		t.Errorf("startedAt = %s", got)
	}
	f.clock.set(at(200))
	f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 200)})
	if s := f.snap(); s.Runners[0].Job != nil {
		t.Errorf("先の時刻のイベントのあとも、普通のイベントを受け付けるはず: %s", asJSON(t, s))
	}

	noTime := started("r1", 2, 0)
	noTime.At = time.Time{}
	f.clock.set(at(300))
	f.m.ApplyHookEvents([]jobhook.Event{noTime})
	if got := f.snap().Runners[0].Job.StartedAt; !got.Equal(at(300)) {
		t.Errorf("startedAt = %s", got)
	}
}

// newBootFixture は、OS の起動時刻を boot にした Model の fixture を返す。
func newBootFixture(t *testing.T, boot time.Time) *fixture {
	t.Helper()
	f := newFixture(t)
	f.m = New(Options{Now: f.clock.Now, BootTime: boot})
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	return f
}

// 電源断や OS の再起動で終わったジョブは、終了の hook が残らない。起動より前に始まった実行中のジョブは、
// 起動時刻に終わったものとして片付ける (#146)。起動より後に始まったジョブには触れない。
func TestJobsStartedBeforeBootAreFinished(t *testing.T) {
	const day = 24 * 60 * 60
	t.Run("起動より前に始まったジョブは、起動時刻に結果不明で終わる", func(t *testing.T) {
		// 起動は t0。エージェントは起動の 100 秒後に受け口を読み直す
		f := newBootFixture(t, t0.Add(400*time.Millisecond))
		f.clock.set(at(100))
		history := []jobhook.Event{
			started("r1", 1, -15*day),
			// 起動より前に、終了まで済んだジョブ。終了の時刻のまま残る
			started("r3", 3, -200),
			completed("r3", 3, -100),
		}
		f.m.ApplyHookEvents(history)
		s := f.snap()
		if s.State != protocol.Idle || s.Runners[0].Name != "r1" || s.Runners[0].Status != protocol.RunnerIdle || s.Runners[0].Job != nil {
			t.Fatalf("起動より前に始まったジョブを片付けていない: %s", asJSON(t, s))
		}
		if len(s.Recent) != 2 || !s.Recent[0].FinishedAt.Equal(t0) || s.Recent[0].Conclusion != nil || !s.Recent[1].FinishedAt.Equal(at(-100)) {
			t.Fatalf("recent = %s", asJSON(t, s.Recent))
		}
		want := asJSON(t, s)

		// 受け口の読み直し (同じイベントがもう一度届く) でも、作り直した Model でも、同じ状態に着く
		f.m.ApplyHookEvents(history)
		if got := asJSON(t, f.snap()); got != want {
			t.Errorf("読み直しで変わった:\n got %s\nwant %s", got, want)
		}
		g := newBootFixture(t, t0)
		g.clock.set(at(100))
		g.m.ApplyHookEvents(history)
		if got := asJSON(t, g.snap()); got != want {
			t.Errorf("作り直した Model が別の状態に着いた:\n got %s\nwant %s", got, want)
		}

		// 結果は API の補完に任せる。起動から時間が経っているので、一瞬の状態は出さない
		f.m.ApplyJobInfo(JobInfo{ID: JobID{Runner: "r1", RunID: 1, RunAttempt: 1, StartedAt: at(-15 * day)}, Conclusion: protocol.ConclusionFailure})
		s = f.snap()
		if s.Recent[0].Conclusion == nil || *s.Recent[0].Conclusion != protocol.ConclusionFailure || s.State != protocol.Idle {
			t.Errorf("結果を補えるはず: %s", asJSON(t, s))
		}
	})
	t.Run("起動より後に始まったジョブは続いている", func(t *testing.T) {
		// hook の時刻は秒単位なので、起動と同じ秒に始まったジョブは起動より後とみなす
		f := newBootFixture(t, t0.Add(400*time.Millisecond))
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0)})
		s := f.snap()
		if s.State != protocol.Working || s.Runners[0].Status != protocol.RunnerBusy || len(s.Recent) != 0 {
			t.Errorf("続いているジョブを終わらせた: %s", asJSON(t, s))
		}
		// 起動より前のジョブと並んでいても、片付けるのは前のものだけ
		f.m.ApplyHookEvents([]jobhook.Event{started("r0", 9, -day)})
		s = f.snap()
		if s.Runners[0].Name != "r0" || s.Runners[0].Status != protocol.RunnerIdle || s.Runners[1].Status != protocol.RunnerBusy || len(s.Recent) != 1 {
			t.Errorf("snapshot = %s", asJSON(t, s))
		}
	})
	t.Run("起動時刻が無ければ従来どおり", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, -15*day)})
		if s := f.snap(); s.Runners[0].Status != protocol.RunnerBusy || len(s.Recent) != 0 {
			t.Errorf("snapshot = %s", asJSON(t, s))
		}
	})
	t.Run("起動時刻が先の時刻なら片付けない", func(t *testing.T) {
		// 時計が戻った。どちらの時刻も信じられない
		f := newBootFixture(t, at(500))
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 30)})
		if s := f.snap(); s.Runners[0].Status != protocol.RunnerBusy || len(s.Recent) != 0 {
			t.Errorf("snapshot = %s", asJSON(t, s))
		}
	})
}

func TestApplyRunners(t *testing.T) {
	t.Run("hook が届かないときは API の online / busy で出す", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.clock.set(at(100))
		f.m.ApplyRunners(at(100), []RunnerStatus{{Name: "r1", Status: protocol.RunnerBusy}, {Name: "r2", Status: protocol.RunnerOffline}, {Name: "r3", Status: protocol.RunnerIdle}, {Name: "r4", Status: "unknown"}})
		s := f.snap()
		want := `[{"name":"r1","scope":"","status":"busy","job":null},{"name":"r2","scope":"","status":"offline","job":null},{"name":"r3","scope":"","status":"idle","job":null}]`
		if got := asJSON(t, s.Runners); got != want {
			t.Errorf("runners:\n got %s\nwant %s", got, want)
		}
		if s.State != protocol.Working {
			t.Errorf("state = %q", s.State)
		}
		// 見えなくなったランナーは、分かる範囲 (idle) に戻る
		f.m.ApplyRunners(at(100), nil)
		f.wantState(protocol.Idle)
	})

	t.Run("hook の直後は API の busy を使わない", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.clock.set(at(100))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0), completed("r1", 1, 100)})
		// 終わった直後は、API がまだ busy と言う
		f.clock.set(at(110))
		f.m.ApplyRunners(at(110), []RunnerStatus{{Name: "r1", Status: protocol.RunnerBusy}})
		f.wantState(protocol.Idle)
		// HookGrace を過ぎても busy なら、開始の hook を取りこぼしたとみなす
		f.clock.set(at(100).Add(DefaultHookGrace + time.Second))
		f.m.ApplyRunners(f.clock.Now(), []RunnerStatus{{Name: "r1", Status: protocol.RunnerBusy}})
		f.wantState(protocol.Working)
		if s := f.snap(); s.Runners[0].Status != protocol.RunnerBusy || s.Runners[0].Job != nil {
			t.Errorf("runners = %s", asJSON(t, s.Runners))
		}
	})

	t.Run("終了の hook を取りこぼしたジョブを片付ける", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.clock.set(at(10))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0)})
		// 受け取った直後は、API がまだ busy でないと言う
		f.m.ApplyRunners(at(10), []RunnerStatus{{Name: "r1", Status: protocol.RunnerIdle}})
		if s := f.snap(); s.Runners[0].Job == nil {
			t.Fatalf("hook の直後に片付けてはいけない: %s", asJSON(t, s))
		}
		// 長いジョブ: API も busy と言っている間は、何分たっても片付けない
		f.clock.set(at(500))
		f.m.ApplyRunners(at(500), []RunnerStatus{{Name: "r1", Status: protocol.RunnerBusy}})
		if s := f.snap(); s.Runners[0].Job == nil || len(s.Recent) != 0 {
			t.Fatalf("走っているジョブを片付けてはいけない: %s", asJSON(t, s))
		}
		// 接続が切れているだけなら片付けない
		f.clock.set(at(500))
		f.m.ApplyRunners(at(500), []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}})
		if s := f.snap(); s.Runners[0].Job == nil || s.Runners[0].Status != protocol.RunnerBusy {
			t.Fatalf("接続が切れただけで片付けてはいけない: %s", asJSON(t, s))
		}
		f.m.ApplyRunners(at(500), []RunnerStatus{{Name: "r1", Status: protocol.RunnerIdle}})
		s := f.snap()
		if s.Runners[0].Job != nil || s.State != protocol.Idle {
			t.Fatalf("片付けるはず: %s", asJSON(t, s))
		}
		if len(s.Recent) != 1 || s.Recent[0].Conclusion != nil || !s.Recent[0].FinishedAt.Equal(at(500)) {
			t.Errorf("recent = %s", asJSON(t, s.Recent))
		}
	})
}

// API で見た状態は、見た時刻から RunnerStaleAfter が過ぎたら使わない (一覧を読めなくなったまま、古い offline を出し続けない)。
func TestStaleRunnerStatusIsDropped(t *testing.T) {
	f := newFixture(t)
	f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	f.clock.set(at(100))
	f.m.ApplyRunners(at(100), []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}, {Name: "r2", Status: protocol.RunnerBusy}})
	f.wantState(protocol.Working)

	f.clock.set(at(100).Add(DefaultRunnerStaleAfter))
	if s := f.snap(); s.Runners[0].Status != protocol.RunnerOffline || s.Runners[1].Status != protocol.RunnerBusy {
		t.Fatalf("ちょうど RunnerStaleAfter までは使う: %s", asJSON(t, s.Runners))
	}
	f.clock.set(at(100).Add(DefaultRunnerStaleAfter + time.Second))
	if s := f.snap(); s.Runners[0].Status != protocol.RunnerIdle || s.Runners[1].Status != protocol.RunnerIdle || s.State != protocol.Idle {
		t.Fatalf("古くなったら、見ていない扱い (idle) に戻す: %s", asJSON(t, s))
	}

	// 同じ内容を見た時刻だけ古いまま渡し直しても、戻らない (補完の側は、ジョブが変わるたびに同じ一覧を渡してくる)
	f.m.ApplyRunners(at(100), []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}})
	if s := f.snap(); s.Runners[0].Status != protocol.RunnerIdle {
		t.Fatalf("runners = %s", asJSON(t, s.Runners))
	}
	// 確かめ直せたら、また使う
	f.m.ApplyRunners(f.clock.Now(), []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}})
	if s := f.snap(); s.Runners[0].Status != protocol.RunnerOffline {
		t.Fatalf("runners = %s", asJSON(t, s.Runners))
	}
}

// WatchRunners の後は、API で確かめていないランナーを unknown にし、一覧を最後に読めた時刻を runnerList に載せる (#251)。
// 確かめた空き (idle) と、接続が分からない枠を分けるため。
func TestWatchRunners(t *testing.T) {
	statuses := func(s protocol.Snapshot) string {
		out := make([]string, len(s.Runners))
		for i, r := range s.Runners {
			out[i] = r.Name + "=" + string(r.Status)
		}
		return strings.Join(out, " ")
	}
	twoRunners := []RunnerConfig{{Name: "r1", Scope: "org:mylab"}, {Name: "r2", Scope: "org:mylab"}}

	t.Run("API で見ない動かし方では今までどおり idle で、runnerList は null", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.m.SetRunners(twoRunners)
		s := f.snap()
		if got := statuses(s); got != "r1=idle r2=idle" || s.RunnerList != nil {
			t.Fatalf("runners = %s, runnerList = %s", got, asJSON(t, s.RunnerList))
		}
	})

	t.Run("初回の取得前は unknown で、checkedAt は null", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.m.SetRunners(twoRunners)
		f.m.WatchRunners()
		s := f.snap()
		if got := statuses(s); got != "r1=unknown r2=unknown" {
			t.Fatalf("runners = %s", got)
		}
		if s.RunnerList == nil || s.RunnerList.CheckedAt != nil {
			t.Fatalf("runnerList = %s", asJSON(t, s.RunnerList))
		}
		// unknown は offline に数えない: マシン全体は idle のまま
		if s.State != protocol.Idle {
			t.Errorf("state = %q", s.State)
		}
	})

	t.Run("読めたら確かめた状態になり、一覧に無い枠と古くなった枠は unknown", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.m.SetRunners(twoRunners)
		f.m.WatchRunners()
		f.clock.set(at(100))
		// r2 は登録した直後で、まだ一覧に載っていない
		f.m.ApplyRunners(at(100), []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}})
		s := f.snap()
		if got := statuses(s); got != "r1=offline r2=unknown" {
			t.Fatalf("runners = %s", got)
		}
		if s.RunnerList == nil || s.RunnerList.CheckedAt == nil || !s.RunnerList.CheckedAt.Equal(at(100)) {
			t.Fatalf("runnerList = %s", asJSON(t, s.RunnerList))
		}
		// 一部だけが offline のとき、マシン全体は offline にしない
		if s.State != protocol.Idle {
			t.Errorf("state = %q", s.State)
		}

		f.m.ApplyRunners(at(100), []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}, {Name: "r2", Status: protocol.RunnerIdle}})
		if got := statuses(f.snap()); got != "r1=offline r2=idle" {
			t.Fatalf("runners = %s", got)
		}
		f.clock.set(at(100).Add(DefaultRunnerStaleAfter))
		if got := statuses(f.snap()); got != "r1=offline r2=idle" {
			t.Fatalf("ちょうど RunnerStaleAfter までは使う: %s", got)
		}
		// 一覧を読めないまま古くなったら、古い offline も idle も捨てて unknown にする。checkedAt は最後に読めた時刻のまま
		f.clock.set(at(100).Add(DefaultRunnerStaleAfter + time.Second))
		s = f.snap()
		if got := statuses(s); got != "r1=unknown r2=unknown" {
			t.Fatalf("古くなった後: %s", got)
		}
		if !s.RunnerList.CheckedAt.Equal(at(100)) {
			t.Errorf("checkedAt = %s", s.RunnerList.CheckedAt)
		}
		// 古い時刻で渡し直されても、checkedAt は戻らない
		f.m.ApplyRunners(at(50), nil)
		if s := f.snap(); !s.RunnerList.CheckedAt.Equal(at(100)) {
			t.Errorf("checkedAt = %s", s.RunnerList.CheckedAt)
		}
		// 読めるようになれば戻る
		f.m.ApplyRunners(f.clock.Now(), []RunnerStatus{{Name: "r1", Status: protocol.RunnerIdle}, {Name: "r2", Status: protocol.RunnerIdle}})
		if got := statuses(f.snap()); got != "r1=idle r2=idle" {
			t.Fatalf("復旧の後: %s", got)
		}
	})

	t.Run("hook で実行中の枠は、確かめていなくても busy", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.m.SetRunners(twoRunners)
		f.m.WatchRunners()
		f.clock.set(at(10))
		f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0)})
		s := f.snap()
		if got := statuses(s); got != "r1=busy r2=unknown" || s.State != protocol.Working {
			t.Fatalf("runners = %s, state = %q", got, s.State)
		}
		// hook の直後に API が busy と言っても、hook の「終わった」を信じて idle にする (確かめた空き)
		f.m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 20)})
		f.clock.set(at(25))
		f.m.ApplyRunners(at(25), []RunnerStatus{{Name: "r1", Status: protocol.RunnerBusy}, {Name: "r2", Status: protocol.RunnerIdle}})
		if got := statuses(f.snap()); got != "r1=idle r2=idle" {
			t.Fatalf("runners = %s", got)
		}
	})

	t.Run("全台が offline なら state は offline、0 枠なら idle", func(t *testing.T) {
		f := newFixture(t)
		f.m.SetSync(protocol.Sync{Status: protocol.SyncOK})
		f.m.SetRunners(twoRunners)
		f.m.WatchRunners()
		f.m.ApplyRunners(t0, []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}, {Name: "r2", Status: protocol.RunnerOffline}})
		f.wantState(protocol.Offline)
		f.m.SetRunners(nil)
		s := f.snap()
		if len(s.Runners) != 0 || s.State != protocol.Idle || s.RunnerList == nil {
			t.Fatalf("snapshot = %s", asJSON(t, s))
		}
	})
}

func TestSetRunners(t *testing.T) {
	f := newFixture(t)
	f.clock.set(at(100))
	f.m.ApplyHookEvents([]jobhook.Event{started("old", 1, 0), started("r2", 2, 0)})
	if got := asJSON(t, f.snap().Runners); !strings.Contains(got, `"name":"old"`) {
		t.Fatalf("設定が分かるまでは、見えたランナーを名前の順に出すはず: %s", got)
	}

	// 設定の順に並び、設定に無いランナーは出さない。設定にあるランナーは、まだ何も見えていなくても出す
	f.m.SetRunners([]RunnerConfig{{Name: "r2", Scope: "org:mylab"}, {Name: "r1", Scope: "org:mylab"}})
	s := f.snap()
	if len(s.Runners) != 2 || s.Runners[0].Name != "r2" || s.Runners[0].Scope != "org:mylab" || s.Runners[0].Job == nil ||
		s.Runners[1].Name != "r1" || s.Runners[1].Status != protocol.RunnerIdle {
		t.Fatalf("runners = %s", asJSON(t, s.Runners))
	}

	// 設定に無いランナーのイベントは、あとから来ても出さない (消したランナーの受け口が残っている)
	f.m.ApplyHookEvents([]jobhook.Event{started("old", 3, 50)})
	f.m.ApplyRunners(at(100), []RunnerStatus{{Name: "old", Status: protocol.RunnerBusy}})
	if s := f.snap(); len(s.Runners) != 2 {
		t.Errorf("runners = %s", asJSON(t, s.Runners))
	}

	f.m.SetRunners(nil)
	if s := f.snap(); len(s.Runners) != 0 || s.Runners == nil {
		t.Errorf("ランナーを置かない設定では空の配列: %s", asJSON(t, s.Runners))
	}
}

// ジョブは受け口に好きなランナー名を書けるので、覚えるランナーの数に上限がある。
func TestUnknownRunnersAreBounded(t *testing.T) {
	f := newFixture(t)
	f.clock.set(at(100))
	var events []jobhook.Event
	for i := 0; i < maxRunners+50; i++ {
		events = append(events, started(fmt.Sprintf("fake-%04d", i), int64(i+1), 0))
	}
	f.m.ApplyHookEvents(events)
	if got := len(f.snap().Runners); got != maxRunners {
		t.Errorf("ランナーの数 = %d, want %d", got, maxRunners)
	}
}

func TestRecentIsBoundedAndNewestFirst(t *testing.T) {
	c := &clock{now: at(1000)}
	m := New(Options{Now: c.Now, RecentLimit: 3})
	// ランナーごとにまとまって届く (r2 の古い終了が、r1 の新しい終了のあとに来る)
	m.ApplyHookEvents([]jobhook.Event{
		completed("r1", 1, 10), completed("r1", 2, 30), completed("r1", 3, 50),
		completed("r2", 4, 20), completed("r2", 5, 40),
	})
	var got []int
	for _, r := range m.Snapshot().Recent {
		got = append(got, int(r.FinishedAt.Sub(t0)/time.Second))
	}
	if want := []int{50, 40, 30}; !reflect.DeepEqual(got, want) {
		t.Errorf("recent の終了時刻 = %v, want %v", got, want)
	}
}

func TestSubscribe(t *testing.T) {
	f := newFixture(t)
	changed, cancel := f.m.Subscribe()
	other, cancelOther := f.m.Subscribe()
	defer cancelOther()

	received := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	if received(changed) {
		t.Fatal("何も変わっていないのに届いた")
	}
	// 受け取りが遅れた分は 1 つにまとまり、Model の側は待たない
	f.m.SetMachine("a", "")
	f.m.SetMachine("b", "")
	f.m.SetHost(&protocol.Host{CPU: 0.1, Thermal: protocol.ThermalNominal})
	if !received(changed) || received(changed) {
		t.Fatal("通知は 1 つにまとまるはず")
	}
	if !received(other) {
		t.Fatal("ほかの購読にも届くはず")
	}

	// 変わらない入力では知らせない
	f.m.SetMachine("b", "")
	f.m.SetHost(&protocol.Host{CPU: 0.1, Thermal: protocol.ThermalNominal})
	f.m.ApplyHookEvents(nil)
	f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Name: "x"})
	if received(changed) {
		t.Fatal("変わっていないのに届いた")
	}

	steps := []struct {
		name   string
		change func()
	}{
		{"hook", func() { f.m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 0)}) }},
		{"補完", func() { f.m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Name: "latex"}) }},
		{"ランナー", func() { f.m.ApplyRunners(t0, []RunnerStatus{{Name: "r1", Status: protocol.RunnerIdle}}) }},
		{"同期", func() { f.m.SetSync(protocol.Sync{Status: protocol.SyncOK}) }},
		{"設定", func() { f.m.SetRunners([]RunnerConfig{{Name: "r1"}}) }},
		{"host なし", func() { f.m.SetHost(nil) }},
	}
	for _, step := range steps {
		step.change()
		if !received(changed) {
			t.Errorf("%s: 届かなかった", step.name)
		}
	}

	cancel()
	f.m.SetMachine("c", "")
	if received(changed) {
		t.Fatal("cancel のあとに届いた")
	}
}

// timers は Run に渡す偽のタイマー。時計と一緒に進み、期限の来たタイマーを鳴らす。
type timers struct {
	clock *clock

	mu      sync.Mutex
	created chan time.Time
	pending []pendingTimer
}

type pendingTimer struct {
	deadline time.Time
	ch       chan time.Time
}

func newTimers(c *clock) *timers {
	return &timers{clock: c, created: make(chan time.Time, 64)}
}

func (ts *timers) new(deadline time.Time) (<-chan time.Time, func()) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ch := make(chan time.Time, 1)
	if now := ts.clock.Now(); !deadline.After(now) {
		// 掛ける前に時刻が来ていた
		ch <- now
	} else {
		ts.pending = append(ts.pending, pendingTimer{deadline: deadline, ch: ch})
	}
	ts.created <- deadline
	return ch, func() {}
}

// set は時計を進め、期限の来たタイマーを鳴らす。
func (ts *timers) set(now time.Time) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.clock.set(now)
	kept := ts.pending[:0]
	for _, p := range ts.pending {
		if p.deadline.After(now) {
			kept = append(kept, p)
			continue
		}
		p.ch <- now
	}
	ts.pending = kept
}

// waitFor は、時刻 want のタイマーが作られるまで待つ (入力が重なると、同じタイマーが作り直されることがある)。
func (ts *timers) waitFor(t *testing.T, want time.Time) {
	t.Helper()
	for deadline := range ts.created {
		if deadline.Equal(want) {
			return
		}
		t.Logf("タイマー %s を読み飛ばす (待っているのは %s)", deadline, want)
	}
}

// 一瞬の状態が終わる時刻に、入力が無くても購読している側へ知らせる。
func TestRunNotifiesWhenTransientEnds(t *testing.T) {
	c := &clock{now: t0}
	ts := newTimers(c)
	m := New(Options{Now: c.Now, NewTimer: ts.new})
	m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	changed, cancel := m.Subscribe()
	defer cancel()

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()

	// ジョブを受け取ると、picking_up の終わりに合わせてタイマーを掛ける
	ts.set(at(10).Add(200 * time.Millisecond))
	m.ApplyHookEvents([]jobhook.Event{started("r1", 1, 10)})
	<-changed
	ts.waitFor(t, at(10).Add(DefaultPickupFor))
	if got := m.Snapshot().State; got != protocol.PickingUp {
		t.Fatalf("state = %q", got)
	}

	// 時刻が来たら知らせる。受けた側が読み直すと working になっている
	ts.set(at(10).Add(DefaultPickupFor))
	<-changed
	if got := m.Snapshot().State; got != protocol.Working {
		t.Fatalf("state = %q", got)
	}

	// 結果が分かったら、その終わりに合わせて掛け直す
	ts.set(at(60))
	m.ApplyHookEvents([]jobhook.Event{completed("r1", 1, 60)})
	<-changed
	m.ApplyJobInfo(JobInfo{ID: idOf("r1", 1), Conclusion: protocol.ConclusionSuccess})
	<-changed
	ts.waitFor(t, at(60).Add(DefaultResultFor))
	ts.set(at(60).Add(DefaultResultFor))
	<-changed
	if got := m.Snapshot().State; got != protocol.Idle {
		t.Fatalf("state = %q", got)
	}

	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
}

// API で見た状態が古くなる時刻にも、入力が無くても知らせる。
func TestRunNotifiesWhenRunnerStatusGoesStale(t *testing.T) {
	c := &clock{now: t0}
	ts := newTimers(c)
	m := New(Options{Now: c.Now, NewTimer: ts.new})
	m.SetSync(protocol.Sync{Status: protocol.SyncOK})
	changed, cancel := m.Subscribe()
	defer cancel()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go m.Run(ctx)

	m.ApplyRunners(t0, []RunnerStatus{{Name: "r1", Status: protocol.RunnerOffline}})
	<-changed
	if got := m.Snapshot().State; got != protocol.Offline {
		t.Fatalf("state = %q", got)
	}
	stale := t0.Add(DefaultRunnerStaleAfter + time.Nanosecond)
	ts.waitFor(t, stale)
	ts.set(stale)
	<-changed
	if got := m.Snapshot().State; got != protocol.Idle {
		t.Fatalf("state = %q", got)
	}
}

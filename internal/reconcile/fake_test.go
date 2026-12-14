package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/runner"
)

// t0 はテストの基準の時刻。
var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

// machineState は、ランナーの置き場と launchd の代わりになる、メモリの中のマシン。
// fakeRunners と fakeServices が同じものを見て、呼ばれた順を calls に残す。
type machineState struct {
	mu sync.Mutex
	// instances はランナーの置き場 (名前 → 印の中身)。
	instances map[string]runner.Instance
	// service は LaunchDaemon の様子。無い名前は ServiceNotInstalled。
	service map[string]ServiceState
	// activity は Options.Activity が返す値。無い名前は ActivityUnknown。
	activity map[string]Activity
	// calls は、状態を変える呼び出しを呼ばれた順に並べたもの。
	calls []string
	// lists は List が、adds は Add が呼ばれた回数。
	lists, adds int

	listErr error
	// addErr は Add の前に呼ばれ、誤りを返すと登録が失敗する。
	addErr func(spec runner.Spec) error
	// removeErr・installErr・uninstallErr は、名前ごとの失敗。"*" はどの名前にも当てはまる。
	removeErr, installErr, uninstallErr map[string]error
	// stateErr は State の失敗。
	stateErr error
	// stuck は、Uninstall が成功を返しても登録が残るランナー。
	stuck map[string]bool
	// leavePlist なら、Install が失敗しても plist を残す (plist を書いたあと bootstrap だけが失敗した形。#145)。
	leavePlist bool
	// onRemoveCheck は、消す直前の Activity の問い合わせ (2 回目以降) に差し込む。
	onActivity func(name string, nth int) (Activity, bool)
	asked      map[string]int
}

func newMachine(runners ...Runner) *machineState {
	m := &machineState{
		instances:    map[string]runner.Instance{},
		service:      map[string]ServiceState{},
		activity:     map[string]Activity{},
		removeErr:    map[string]error{},
		installErr:   map[string]error{},
		uninstallErr: map[string]error{},
		stuck:        map[string]bool{},
		asked:        map[string]int{},
	}
	for _, r := range runners {
		m.instances[r.Name] = r.Instance
		m.service[r.Name] = r.Service
		m.activity[r.Name] = r.Activity
	}
	return m
}

func (m *machineState) record(format string, args ...any) {
	m.calls = append(m.calls, fmt.Sprintf(format, args...))
}

// took は、これまでの呼び出しを返して空にする。
func (m *machineState) took() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	calls := m.calls
	m.calls = nil
	if calls == nil {
		calls = []string{}
	}
	return calls
}

func (m *machineState) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := []string{}
	for name := range m.instances {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if nameLess(a, b) {
			return -1
		}
		return 1
	})
	return names
}

func (m *machineState) set(change func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change()
}

func (m *machineState) listCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lists
}

func lookup(errs map[string]error, name string) error {
	if err := errs[name]; err != nil {
		return err
	}
	return errs["*"]
}

func (m *machineState) activityOf(name string) Activity {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked[name]++
	if m.onActivity != nil {
		if a, ok := m.onActivity(name, m.asked[name]); ok {
			return a
		}
	}
	return m.activity[name]
}

type fakeRunners struct{ m *machineState }

func (f fakeRunners) List() ([]runner.Instance, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.m.lists++
	if f.m.listErr != nil {
		return nil, f.m.listErr
	}
	var list []runner.Instance
	for _, inst := range f.m.instances {
		list = append(list, inst)
	}
	// 実物と同じく名前の順 (辞書順) で返す
	slices.SortFunc(list, func(a, b runner.Instance) int {
		if a.Name < b.Name {
			return -1
		}
		return 1
	})
	return list, nil
}

func (f fakeRunners) Add(ctx context.Context, spec runner.Spec) (runner.Instance, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.m.adds++
	if err := ctx.Err(); err != nil {
		return runner.Instance{}, err
	}
	if f.m.addErr != nil {
		if err := f.m.addErr(spec); err != nil {
			f.m.record("register-failed %s", spec.Scope)
			return runner.Instance{}, err
		}
	}
	for n := 1; ; n++ {
		name := fmt.Sprintf("%s-%d", spec.MachineID, n)
		if _, used := f.m.instances[name]; used {
			continue
		}
		inst := runner.Instance{
			Name: name, MachineID: spec.MachineID, Scope: spec.Scope, Group: spec.Group,
			Labels: spec.Labels, Registered: true, Dir: "/runners/" + name,
		}
		f.m.instances[name] = inst
		f.m.record("register %s %s", name, specString(&spec))
		return inst, nil
	}
}

func (f fakeRunners) Remove(ctx context.Context, name string) error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.m.service[name].installed() {
		// 実物の CLI が守っている約束 (docs/decisions/0020)。リコンサイルが破ったら、テストを落とす
		panic("LaunchDaemon が登録されたままのランナー " + name + " を消そうとした")
	}
	if _, ok := f.m.instances[name]; !ok {
		return runner.ErrNotManaged
	}
	if err := lookup(f.m.removeErr, name); err != nil {
		f.m.record("unregister-failed %s", name)
		return err
	}
	delete(f.m.instances, name)
	f.m.record("unregister %s", name)
	return nil
}

func (f fakeRunners) Forget(name string) error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.m.service[name].installed() {
		panic("LaunchDaemon が登録されたままのランナー " + name + " を消そうとした")
	}
	if _, ok := f.m.instances[name]; !ok {
		return runner.ErrNotManaged
	}
	if err := lookup(f.m.removeErr, name); err != nil {
		f.m.record("forget-failed %s", name)
		return err
	}
	delete(f.m.instances, name)
	f.m.record("forget %s", name)
	return nil
}

type fakeServices struct{ m *machineState }

func (f fakeServices) State(ctx context.Context, name string) (ServiceState, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.m.stateErr != nil {
		return ServiceNotInstalled, f.m.stateErr
	}
	return f.m.service[name], nil
}

func (f fakeServices) Install(ctx context.Context, name, dir string) error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if dir != "/runners/"+name {
		return fmt.Errorf("dir = %q", dir)
	}
	if err := lookup(f.m.installErr, name); err != nil {
		f.m.record("install-failed %s", name)
		if f.m.leavePlist {
			f.m.service[name] = ServiceNotStarted
		}
		return err
	}
	f.m.service[name] = ServiceLoaded
	f.m.record("install %s", name)
	return nil
}

func (f fakeServices) Uninstall(ctx context.Context, name string) error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if err := lookup(f.m.uninstallErr, name); err != nil {
		f.m.record("uninstall-failed %s", name)
		return err
	}
	if !f.m.stuck[name] {
		delete(f.m.service, name)
	}
	f.m.record("uninstall %s", name)
	return nil
}

// needsAdmin は、権限が無くて LaunchDaemon を操作できない境界が返す誤り。
func needsAdmin(what string) error {
	return fmt.Errorf("%s: %w", what, ErrNeedsAdmin)
}

var errBoom = errors.New("boom")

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

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fixture は、偽物のマシンにつないだ Reconciler。
type fixture struct {
	t     *testing.T
	r     *Reconciler
	m     *machineState
	clock *clock
	// timers は Run が作ったタイマーが、作られた順に届く。
	timers chan fakeTimer
	logs   []string

	cfgMu sync.Mutex
	cfg   *config.Config
	// listing は Options.Listing が返す値。nil なら Options.Listing を渡さない (newFixture のまま)。
	listing *Listing
	// hold は Options.HoldRemovals が返す値。held は、それに渡された設定。
	hold bool
	held []*config.Config
}

type fakeTimer struct {
	at   time.Time
	fire chan time.Time
}

func newFixture(t *testing.T, cfg *config.Config, runners ...Runner) *fixture {
	t.Helper()
	return newFixtureOn(t, newMachine(runners...), cfg)
}

// newFixtureOn は、既にある偽物のマシン m に、新しい Reconciler をつなぐ (エージェントを起こし直した形)。
// Reconciler がメモリに持つもの (失敗の回数・一覧に見えなかった時刻) は引き継がない。
func newFixtureOn(t *testing.T, m *machineState, cfg *config.Config) *fixture {
	t.Helper()
	f := &fixture{
		t:      t,
		m:      m,
		clock:  &clock{now: t0},
		timers: make(chan fakeTimer, 16),
		cfg:    cfg,
	}
	r, err := New(Options{
		Config: func() (*config.Config, bool) {
			f.cfgMu.Lock()
			defer f.cfgMu.Unlock()
			return f.cfg, f.cfg != nil
		},
		Runners:  fakeRunners{f.m},
		Services: fakeServices{f.m},
		Activity: f.m.activityOf,
		Listing: func() Listing {
			f.cfgMu.Lock()
			defer f.cfgMu.Unlock()
			if f.listing == nil {
				return Listing{}
			}
			l := *f.listing
			l.Names = slices.Clone(l.Names)
			return l
		},
		HoldRemovals: func(cfg *config.Config) bool {
			f.cfgMu.Lock()
			defer f.cfgMu.Unlock()
			f.held = append(f.held, cfg)
			return f.hold
		},
		Now: f.clock.Now,
		NewTimer: func(at time.Time) (<-chan time.Time, func()) {
			ft := fakeTimer{at: at, fire: make(chan time.Time, 1)}
			f.timers <- ft
			return ft.fire, func() {}
		},
		Logf: func(format string, args ...any) { f.logs = append(f.logs, fmt.Sprintf(format, args...)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	return f
}

// setListing は、GitHub の一覧を、いまの時刻に names で確かめたことにする。
func (f *fixture) setListing(names ...string) {
	f.cfgMu.Lock()
	defer f.cfgMu.Unlock()
	f.listing = &Listing{Org: "lab", MachineID: machine, Names: names, CheckedAt: f.clock.Now()}
}

// setHold は、Options.HoldRemovals が返す値を変える。
func (f *fixture) setHold(hold bool) {
	f.cfgMu.Lock()
	defer f.cfgMu.Unlock()
	f.hold = hold
}

func (f *fixture) setConfig(cfg *config.Config) {
	f.cfgMu.Lock()
	defer f.cfgMu.Unlock()
	f.cfg = cfg
}

// pass は 1 周期を回し、その間の呼び出しを返す。
func (f *fixture) pass() []string {
	f.t.Helper()
	_ = f.r.Reconcile(context.Background())
	return f.m.took()
}

// nextTimer は、Run が次に作ったタイマーを返す。作られないまま 5 秒たったら落とす (正常なら待たない)。
func (f *fixture) nextTimer() fakeTimer {
	f.t.Helper()
	select {
	case ft := <-f.timers:
		return ft
	case <-time.After(5 * time.Second):
		f.t.Fatal("Run がタイマーを作らない")
		return fakeTimer{}
	}
}

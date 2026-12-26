// Package state は、集めた入力からマシン 1 台ぶんの snapshot (internal/protocol) を組み立てる。
//
// 入力は 9 つで、どれも Model のメソッドとして受ける。届く順序に頼らず、同じ入力がもう一度来ても結果が変わらないようにしてある。
//
//   - ApplyHookEvents — job hooks のイベント (internal/jobhook)。ジョブの開始・終了と「誰のジョブか」
//   - ApplyJobInfo — API で補った結果 (conclusion)・ジョブ名・URL (internal/jobinfo)
//   - ApplyRunners — API で見たランナーの idle / busy / offline (internal/jobinfo)。hook が届かないときの最低限の状態
//   - WatchRunners — API でランナーを見始めたこと。これより後は、API で確かめていないランナーを unknown にする
//   - SetQueue — 研究室の待ち候補
//   - SetRoom — 研究室の成長とおやつ
//   - SetHost — マシンの負荷 (internal/host)
//   - SetSync・SetMachine・SetRunners — 設定リポジトリから決まるもの (internal/configsync・#11)
//   - SetDoctor — 設定の抜けの検査の結果 (internal/doctor)
//
// マシン全体の state の決め方と、時間で決まる部分 (一瞬の状態を何秒出すか・結果を何秒待つか) の根拠は
// docs/design/state-protocol.md と docs/decisions/0023。時計は Options で差し替えられる。
//
// このパッケージは HTTP も、設定の同期も、GitHub API も知らない (internal/configsync・internal/jobinfo・internal/doctor を import しない)。
// それぞれの値を上のメソッドへ写すのは、つなぐ側 (pochi agent) の役目。
package state

import (
	"context"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
)

const (
	// DefaultPickupFor は、ジョブを受け取ってから picking_up を出す長さ (hook が走った時刻から数える)。
	DefaultPickupFor = 5 * time.Second
	// DefaultResultFor は、結果が分かってから success / failure / cancelled を出す長さ (分かった時刻から数える)。
	DefaultResultFor = 5 * time.Second
	// DefaultConclusionWait は、ジョブが終わってから結果 (conclusion) を待つ長さ。
	// これより遅れて届いた結果は recent には載せるが、一瞬の状態としては出さない (終わった「直後」ではないため)。
	DefaultConclusionWait = 30 * time.Second
	// DefaultHookGrace は、hook のイベントを API で見た busy より優先する長さ。
	// API の busy は hook より遅れて変わるので、最後の hook からこの時間が過ぎるまでは API の busy を使わない。
	DefaultHookGrace = 60 * time.Second
	// DefaultRunnerStaleAfter は、API で見たランナーの状態を使い続ける長さ。これより古くなったら「見ていない」扱いに戻す。
	// ランナーの一覧は 60 秒ごと、読めない間は 5 分ごとに確かめ直される (docs/decisions/0022) ので、その 2 回ぶん。
	DefaultRunnerStaleAfter = 10 * time.Minute
	// DefaultRecentLimit は recent に残すジョブの数。
	DefaultRecentLimit = 10

	// maxRunners は、設定に無いランナーを覚えておく数の上限。
	// ジョブは受け口に好きなランナー名のイベントを書ける (docs/decisions/0018) ので、育ち続けないようにする。
	maxRunners = 256
)

// Options は Model の既定を差し替える。ゼロ値の項目は既定値になる。
type Options struct {
	// Now は現在時刻を返す。既定は time.Now。
	Now func() time.Time
	// NewTimer は Run が使うタイマーを作る。時刻 at になったら値が届くチャネルと、止める関数を返す。
	// 既定は time.NewTimer (Now を差し替えるときは、こちらも同じ時計に合わせて差し替える)。
	NewTimer func(at time.Time) (fired <-chan time.Time, stop func())

	PickupFor        time.Duration
	ResultFor        time.Duration
	ConclusionWait   time.Duration
	HookGrace        time.Duration
	RunnerStaleAfter time.Duration
	RecentLimit      int

	// Agent は、snapshot の agent に載せるエージェントのプロセス。nil なら null。
	Agent *protocol.Agent

	// BootTime は OS の起動時刻 (darwin では kern.boottime)。ゼロ値なら使わない。
	// これより前に始まった実行中のジョブは、電源断や OS の再起動で終わっている (終了の hook は残らない) ので、
	// ApplyHookEvents が起動時刻に終わったものとして片付ける。エージェントだけの再起動や通信断では変わらない値なので、
	// 続いているジョブを終わらせることはない。
	BootTime time.Time
}

// RunnerConfig は、このマシンに置くと決まっているランナー 1 つ。
type RunnerConfig struct {
	// Name はランナーのインスタンス名。
	Name string
	// Scope は登録先 (org:<org>)。
	Scope string
}

// RunnerStatus は、GitHub API で見たランナー 1 つの状態。
type RunnerStatus struct {
	// Name はランナーのインスタンス名。
	Name string
	// Status は idle (接続していてジョブ待ち)・busy (接続していて実行中)・offline (接続していない)。
	// それ以外の値のランナーは、見えなかったものとして扱う。
	Status protocol.RunnerStatus
}

// JobID はジョブ 1 つを指す。hook のイベントから JobIDOf で作る。
type JobID struct {
	// Runner はランナーのインスタンス名。
	Runner string
	// RunID と RunAttempt はワークフローの実行。
	RunID      int64
	RunAttempt int
	// JobKey はワークフローの YAML でのジョブのキー。空なら比べない。
	JobKey string
	// StartedAt は started の hook が走った時刻。ゼロ値なら比べず、ほかが合うもののうち新しいものを指す。
	// 同じランナーが 1 つの実行の中で同じキーのジョブ (matrix) を続けて受けたときに、これで見分ける。
	StartedAt time.Time
}

// JobIDOf は started のイベントから、そのジョブを指す JobID を作る。
// completed のイベントに使うときは、返った値の StartedAt をゼロ値にする (終了の時刻が入ってしまうため)。
func JobIDOf(ev jobhook.Event) JobID {
	return JobID{Runner: ev.Runner, RunID: ev.RunID, RunAttempt: ev.RunAttempt, JobKey: ev.JobKey, StartedAt: ev.At}
}

// JobInfo は、API で補ったジョブの情報。分からない項目はゼロ値のままにする (前に届いた値を消さない)。
type JobInfo struct {
	ID JobID
	// Name はジョブ名 (matrix の組み合わせを含む、GitHub の画面に出る名前)。
	Name string
	// URL はジョブのページ。
	URL string
	// Conclusion は結果 (GitHub API の値のまま)。まだ終わっていない・分からないときは空。
	Conclusion protocol.Conclusion
}

// Model は入力を受けて snapshot を組み立てる。どのメソッドも、どのゴルーチンから呼んでもよい。
type Model struct {
	now      func() time.Time
	newTimer func(time.Time) (<-chan time.Time, func())

	pickupFor        time.Duration
	resultFor        time.Duration
	conclusionWait   time.Duration
	hookGrace        time.Duration
	runnerStaleAfter time.Duration
	recentLimit      int
	agent            *protocol.Agent // 変わらないので、ロックの外で持つ
	bootTime         time.Time       // 秒に丸めた OS の起動時刻。ゼロ値なら使わない

	mu      sync.Mutex
	machine protocol.Machine
	queue   []string
	room    *protocol.Room
	// update は snapshot の agent.update。agent が無ければ載らない。
	update *protocol.Update
	// configured は設定で決まっているランナー。known が false の間は、hook と API で見えたランナーを出す。
	configured []RunnerConfig
	known      bool
	runners    map[string]*runner
	// watching は、API でランナーを見ているか (WatchRunners を呼んだか)。listAt は一覧を最後に読めた時刻で、まだならゼロ値。
	watching bool
	listAt   time.Time
	// finished は終わったジョブ (新しい順、recentLimit まで)。
	finished []*job
	// flashes は結果が分かった直後の一瞬の状態。期限が過ぎたものは次の更新で捨てる。
	flashes  []flash
	host     *protocol.Host
	syncInfo protocol.Sync
	doctor   *protocol.Doctor
	subs     map[chan struct{}]struct{}
	// wake は Run に「次に時間で変わる時刻が変わったかもしれない」と知らせる。
	wake chan struct{}
}

// runner はランナー 1 つについて覚えていること。
type runner struct {
	// job は hook で知った実行中のジョブ。
	job *job
	// lastAt は最後に反映した hook のイベントの時刻。これより古いイベントは読み直しとみなして捨てる。
	lastAt time.Time
	// seen は lastAt と同じ秒のイベントのうち、反映済みのもの。
	seen map[eventKey]bool
	// api は API で見た状態。apiAt はそれを見た時刻。見ていなければ api は nil。
	api   *RunnerStatus
	apiAt time.Time
}

// eventKey は同じ秒の中でイベントを見分ける。
type eventKey struct {
	kind       jobhook.Kind
	runID      int64
	runAttempt int
	jobKey     string
}

// job は実行中か、終わったジョブ。
type job struct {
	id                             JobID
	repo, workflow, actor, ev, ref string
	startedAt                      time.Time
	name, url                      string
	conclusion                     protocol.Conclusion
	finishedAt                     time.Time
	// concludedAt は、終わったジョブの結果を知って recent に載せた時刻 (秒単位)。
	// 一瞬の状態を出し始める時刻と同じで、renderer はここからカードに結果を見せる。結果の訂正では変えない。
	concludedAt time.Time
}

// flash は、from から until まで続く状態より優先して出す一瞬の状態。
type flash struct {
	state       protocol.MachineState
	from, until time.Time
}

// New は Model を作る。入力が何も無い間の snapshot は、ランナーなし・host は null・sync は syncing。
func New(opts Options) *Model {
	m := &Model{
		now:              opts.Now,
		newTimer:         opts.NewTimer,
		pickupFor:        opts.PickupFor,
		resultFor:        opts.ResultFor,
		conclusionWait:   opts.ConclusionWait,
		hookGrace:        opts.HookGrace,
		runnerStaleAfter: opts.RunnerStaleAfter,
		recentLimit:      opts.RecentLimit,
		runners:          map[string]*runner{},
		syncInfo:         protocol.Sync{Status: protocol.SyncSyncing},
		subs:             map[chan struct{}]struct{}{},
		wake:             make(chan struct{}, 1),
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.newTimer == nil {
		m.newTimer = func(at time.Time) (<-chan time.Time, func()) {
			t := time.NewTimer(time.Until(at))
			return t.C, func() { t.Stop() }
		}
	}
	if m.pickupFor <= 0 {
		m.pickupFor = DefaultPickupFor
	}
	if m.resultFor <= 0 {
		m.resultFor = DefaultResultFor
	}
	if m.conclusionWait <= 0 {
		m.conclusionWait = DefaultConclusionWait
	}
	if m.hookGrace <= 0 {
		m.hookGrace = DefaultHookGrace
	}
	if m.runnerStaleAfter <= 0 {
		m.runnerStaleAfter = DefaultRunnerStaleAfter
	}
	if m.recentLimit <= 0 {
		m.recentLimit = DefaultRecentLimit
	}
	if opts.Agent != nil {
		a := *opts.Agent
		a.StartedAt = a.StartedAt.UTC().Truncate(time.Second)
		a.Update = nil // 更新の様子は変わるので、SetUpdate で入れてロックの中で持つ
		m.agent = &a
	}
	if !opts.BootTime.IsZero() {
		m.bootTime = opts.BootTime.UTC().Truncate(time.Second)
	}
	return m
}

// Subscribe は、snapshot が変わったかもしれないときに 1 つ値が届くチャネルを返す。
// 何が変わったかは載せないので、受けた側は Snapshot を読み直す。受け取りが遅れた分の通知は 1 つにまとまり、
// 読み手が遅くても Model の側は待たない。cancel を呼ぶと通知を止める (チャネルは閉じない)。
//
// 時間だけで変わる分 (一瞬の状態が終わる) は、Run が動いている間だけ通知される。
func (m *Model) Subscribe() (changed <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.subs, ch)
		m.mu.Unlock()
	}
}

// notify は購読している側と Run に知らせる。mu を持って呼ぶ。
func (m *Model) notify() {
	m.notifySubscribers()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// notifySubscribers は購読している側にだけ知らせる。mu を持って呼ぶ。
func (m *Model) notifySubscribers() {
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Run は、時間だけで snapshot が変わる時刻 (一瞬の状態の終わり) に購読している側へ知らせ続ける。
// ctx が終わったら ctx.Err() を返す。1 つの Model につき 1 回だけ呼ぶ。
func (m *Model) Run(ctx context.Context) error {
	// armed は、タイマーを掛けてある時刻。入力が重なってタイマーを掛け直している間にその時刻を過ぎても、
	// 知らせ損ねないよう、周回の頭で過ぎたかを確かめる
	var armed time.Time
	for {
		m.mu.Lock()
		now := m.now()
		if !armed.IsZero() && !now.Before(armed) {
			m.notifySubscribers()
		}
		next, ok := m.nextChange(now)
		m.mu.Unlock()

		var fired <-chan time.Time
		stop := func() {}
		armed = time.Time{}
		if ok {
			armed = next
			fired, stop = m.newTimer(next)
		}
		select {
		case <-ctx.Done():
			stop()
			return ctx.Err()
		case <-m.wake:
			// 入力が変わった。次の時刻を計算し直す
			stop()
		case <-fired:
		}
	}
}

// nextChange は、now より後で、入力が無くても snapshot が変わる最も早い時刻を返す。mu を持って呼ぶ。
func (m *Model) nextChange(now time.Time) (next time.Time, ok bool) {
	consider := func(t time.Time) {
		if t.After(now) && (!ok || t.Before(next)) {
			next, ok = t, true
		}
	}
	for _, r := range m.runners {
		if r.job != nil {
			consider(r.job.startedAt.Add(m.pickupFor))
		}
		if r.api != nil {
			// ちょうどその時刻までは使うので、変わるのはその直後
			consider(r.apiAt.Add(m.runnerStaleAfter + time.Nanosecond))
		}
	}
	for _, f := range m.flashes {
		consider(f.until)
	}
	return next, ok
}

// SetMachine はマシンの名前を入れる。displayName が空なら id で代える。
func (m *Model) SetMachine(id, displayName string) {
	if displayName == "" {
		displayName = id
	}
	machine := protocol.Machine{ID: id, DisplayName: displayName}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.machine == machine {
		return
	}
	m.machine = machine
	m.notify()
}

// SetRunners は、このマシンに置くと決まっているランナーを入れる。snapshot の runners はこの順に並び、
// ここに無いランナーのイベントは出さない。呼ぶまでは、hook と API で見えたランナーを名前の順に出す。
func (m *Model) SetRunners(runners []RunnerConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configured = append([]RunnerConfig(nil), runners...)
	m.known = true
	keep := map[string]bool{}
	for _, rc := range runners {
		keep[rc.Name] = true
	}
	for name := range m.runners {
		if !keep[name] {
			delete(m.runners, name)
		}
	}
	m.notify()
}

// SetQueue は依頼者だけを保持する。nil と空の一覧を区別する。
func (m *Model) SetQueue(names []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if (names == nil) == (m.queue == nil) && slices.Equal(names, m.queue) {
		return
	}
	m.queue = slices.Clone(names)
	m.notify()
}

// SetRoom は、研究室の成長とおやつを入れる。
func (m *Model) SetRoom(room protocol.Room) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.room != nil && m.room.Machines == room.Machines && equalTime(m.room.TreatAt, room.TreatAt) {
		return
	}
	m.room = cloneRoom(room)
	m.notify()
}

func equalTime(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}

func cloneRoom(room protocol.Room) *protocol.Room {
	if room.TreatAt != nil {
		at := *room.TreatAt
		room.TreatAt = &at
	}
	return &room
}

// SetHost はマシンの負荷を入れる。値が無いときは nil (snapshot の host が null になる)。
func (m *Model) SetHost(h *protocol.Host) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.Equal(m.host) {
		return
	}
	m.host = h.Clone()
	m.notify()
}

// SetSync は設定リポジトリとの同期の状態を入れる。
func (m *Model) SetSync(s protocol.Sync) {
	// 呼んだ側があとで書き換えても影響しないよう、ポインタの先を写す
	if s.Revision != nil {
		v := *s.Revision
		s.Revision = &v
	}
	if s.CheckedAt != nil {
		v := s.CheckedAt.UTC().Truncate(time.Second)
		s.CheckedAt = &v
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncInfo = s
	m.notify()
}

// SetDoctor は設定の抜けの検査の結果を入れる。nil はまだ調べていない (snapshot の doctor が null になる)。
// マシン全体の state には影響しない (警告は作業を止めない — docs/decisions/0005)。
func (m *Model) SetDoctor(d *protocol.Doctor) {
	d = copyDoctor(d)
	m.mu.Lock()
	defer m.mu.Unlock()
	if (d == nil) == (m.doctor == nil) && (d == nil || slices.Equal(d.Warnings, m.doctor.Warnings)) {
		return
	}
	m.doctor = d
	m.notify()
}

// SetUpdate は pochi 本体の更新の様子を入れる (snapshot の agent.update。docs/decisions/0045)。
// nil は更新を扱わない (null になる)。Options.Agent が無ければ snapshot には載らない。state には影響しない。
func (m *Model) SetUpdate(u *protocol.Update) {
	u = copyUpdate(u)
	m.mu.Lock()
	defer m.mu.Unlock()
	if reflect.DeepEqual(u, m.update) {
		return
	}
	m.update = u
	m.notify()
}

// copyUpdate は u の写しを返す。時刻は秒単位の UTC にする。
func copyUpdate(u *protocol.Update) *protocol.Update {
	if u == nil {
		return nil
	}
	c := *u
	if u.Target != nil {
		v := *u.Target
		c.Target = &v
	}
	if u.Last != nil {
		last := *u.Last
		last.At = last.At.UTC().Truncate(time.Second)
		if u.Last.Reason != nil {
			v := *u.Last.Reason
			last.Reason = &v
		}
		c.Last = &last
	}
	return &c
}

// copyDoctor は d の写しを返す。警告が無いときも、JSON で null にならないよう空の配列にする。
func copyDoctor(d *protocol.Doctor) *protocol.Doctor {
	if d == nil {
		return nil
	}
	return &protocol.Doctor{Warnings: append([]string{}, d.Warnings...)}
}

// ApplyHookEvents は job hooks のイベントを、渡された順に反映する。
//
// エージェントを起こし直すと受け口が先頭から読み直され、同じイベントがもう一度届く (docs/decisions/0018)。
// 作り直した Model は同じ順に反映して同じ状態に着き、動いている Model は、ランナーごとに
// 「最後に反映したイベントより古いもの・同じもの」を捨てるので、何度届いても結果は変わらない。
// 古いイベントで一瞬の状態が出直すこともない (どれも時刻で決まる)。
//
// Options.BootTime があれば、渡されたイベントを反映したあとで、OS の起動より前に始まった実行中のジョブを片付ける
// (finishBeforeBoot)。終了のイベントより先に片付けないよう、1 回に渡された分をすべて反映してから行う。
// 1 つのランナーの受け口に残っている分は、jobhook.Reader が 1 回の Poll でまとめて返す。
func (m *Model) ApplyHookEvents(events []jobhook.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	changed := false
	for _, ev := range events {
		if m.applyHookEvent(ev, now) {
			changed = true
		}
	}
	if changed {
		m.finishBeforeBoot(now)
		m.prune(now)
		m.notify()
	}
}

// finishBeforeBoot は、OS の起動時刻より前に始まった実行中のジョブを、起動時刻に終わったものとして recent へ移す。mu を持って呼ぶ。
//
// 電源断や OS の再起動でジョブが途中で終わると、終了の hook は書かれない。エージェントは起動時に受け口を読み直して
// 開始の hook からジョブを復元するので、片付けなければランナーは busy のまま残り、API の idle が来るまで
// (GitHub から登録が消えたランナーでは、いつまでも) 終わらない (#146)。ジョブはどれも起動より前に終わっているので、
// 終わった時刻には起動時刻を充てる。結果は分からないので空のまま、API の補完 (ApplyJobInfo) に任せる。
//
// 起動時刻が先の時刻 (時計が戻った) なら、どちらの時刻も信じられないので片付けない。
func (m *Model) finishBeforeBoot(now time.Time) {
	if m.bootTime.IsZero() || m.bootTime.After(now) {
		return
	}
	names := make([]string, 0, len(m.runners))
	for name, r := range m.runners {
		if r.job != nil && r.job.startedAt.Before(m.bootTime) {
			names = append(names, name)
		}
	}
	// 同じ時刻に終わるジョブの recent での並びが毎回同じになるよう、ランナーの名前の順に片付ける
	sort.Strings(names)
	for _, name := range names {
		m.finish(m.runners[name], m.bootTime, now)
	}
}

func (m *Model) applyHookEvent(ev jobhook.Event, now time.Time) bool {
	if ev.Runner == "" || (ev.Kind != jobhook.Started && ev.Kind != jobhook.Completed) {
		return false
	}
	r := m.runner(ev.Runner)
	if r == nil {
		return false
	}
	at := ev.At.UTC().Truncate(time.Second)
	// 時刻が無い・先の時刻のイベントは、いま起きたものとして扱う (先の時刻を覚えると、それより前のイベントを捨て続けてしまう)
	if ev.At.IsZero() || at.After(now) {
		at = now.UTC().Truncate(time.Second)
	}
	key := eventKey{kind: ev.Kind, runID: ev.RunID, runAttempt: ev.RunAttempt, jobKey: ev.JobKey}
	switch {
	case at.Before(r.lastAt):
		return false
	case at.Equal(r.lastAt):
		if r.seen[key] {
			return false
		}
	default:
		r.lastAt = at
		r.seen = map[eventKey]bool{}
	}
	r.seen[key] = true

	id := JobIDOf(ev)
	id.StartedAt = at
	switch ev.Kind {
	case jobhook.Started:
		// 前のジョブの終了を取りこぼしていた。ランナーは 1 度に 1 つしか動かさないので、前のジョブは終わっている
		if r.job != nil {
			m.finish(r, at, now)
		}
		r.job = &job{
			id: id, repo: ev.Repo, workflow: ev.Workflow, actor: ev.Actor, ev: ev.EventName, ref: ev.Ref,
			startedAt: at,
		}
	case jobhook.Completed:
		id.StartedAt = time.Time{}
		if r.job != nil && !matches(r.job.id, id) {
			// 別のジョブの終了。開始を取りこぼしていたので、覚えていたジョブは片付ける
			m.finish(r, at, now)
		}
		if r.job == nil {
			// 開始を知らないジョブ。終了のイベントに載っている分だけで recent に載せる
			r.job = &job{id: id, repo: ev.Repo, workflow: ev.Workflow, actor: ev.Actor, ev: ev.EventName, ref: ev.Ref}
		}
		m.finish(r, at, now)
	}
	return true
}

// runner は名前に対応する runner を返す。出さないと決まっているランナーと、覚える上限を超えた分は nil。mu を持って呼ぶ。
func (m *Model) runner(name string) *runner {
	if r := m.runners[name]; r != nil {
		return r
	}
	if m.known {
		found := false
		for _, rc := range m.configured {
			if rc.Name == name {
				found = true
			}
		}
		if !found {
			return nil
		}
	} else if len(m.runners) >= maxRunners {
		return nil
	}
	r := &runner{seen: map[eventKey]bool{}}
	m.runners[name] = r
	return r
}

// finish は r の実行中のジョブを、at に終わったものとして recent へ移す。mu を持って呼ぶ。
func (m *Model) finish(r *runner, at, now time.Time) {
	j := r.job
	r.job = nil
	j.finishedAt = at
	// 新しい順を保って差し込む (ランナーをまたいだ読み直しでは、古い終了があとから届く)
	i := sort.Search(len(m.finished), func(i int) bool { return !m.finished[i].finishedAt.After(at) })
	m.finished = append(m.finished, nil)
	copy(m.finished[i+1:], m.finished[i:])
	m.finished[i] = j
	if len(m.finished) > m.recentLimit {
		m.finished = m.finished[:m.recentLimit]
	}
	// 終了より先に結果が届いていた
	if j.conclusion != "" {
		m.conclude(j, now)
	}
}

// conclude は、終わったジョブの結果が recent に載った時刻を覚え、一瞬の状態を出し始める。mu を持って呼ぶ。
func (m *Model) conclude(j *job, now time.Time) {
	j.concludedAt = now.UTC().Truncate(time.Second)
	m.flash(j, now)
}

// flash は、結果が分かったジョブの一瞬の状態を出し始める。成功でも失敗でもない結果 (skipped など) と、
// 終わってから時間が経ちすぎた結果では出さない。mu を持って呼ぶ。
func (m *Model) flash(j *job, now time.Time) {
	state, ok := j.conclusion.State()
	if !ok || now.Sub(j.finishedAt) > m.conclusionWait {
		return
	}
	m.flashes = append(m.flashes, flash{state: state, from: now, until: now.Add(m.resultFor)})
}

// prune は期限の過ぎた一瞬の状態を捨てる。mu を持って呼ぶ。
func (m *Model) prune(now time.Time) {
	kept := m.flashes[:0]
	for _, f := range m.flashes {
		if f.until.After(now) {
			kept = append(kept, f)
		}
	}
	m.flashes = kept
}

// matches は、job の id が want の指すジョブかを返す。want の JobKey と StartedAt は、ゼロ値なら比べない。
func matches(id, want JobID) bool {
	if id.Runner != want.Runner || id.RunID != want.RunID || id.RunAttempt != want.RunAttempt {
		return false
	}
	if want.JobKey != "" && id.JobKey != want.JobKey {
		return false
	}
	if !want.StartedAt.IsZero() && !id.StartedAt.Equal(want.StartedAt.UTC().Truncate(time.Second)) {
		return false
	}
	return true
}

// ApplyJobInfo は、API で補ったジョブの情報を反映する。指すジョブを覚えていなければ何もしない。
//
// 結果 (Conclusion) が分かると recent に載り、ジョブが終わってから ConclusionWait 以内なら、
// 一瞬の状態 (success / failure / cancelled。protocol.Conclusion.State の対応) を ResultFor のあいだ出す。
// 同じ情報がもう一度来ても出し直さない。
// ジョブの終了 (hook) より先に結果が届いたときは覚えておき、終了が届いたときに出す。
func (m *Model) ApplyJobInfo(info JobInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	j, running := m.find(info.ID)
	if j == nil {
		return
	}
	changed := false
	if info.Name != "" && j.name != info.Name {
		j.name, changed = info.Name, true
	}
	if info.URL != "" && j.url != info.URL {
		j.url, changed = info.URL, true
	}
	if info.Conclusion != "" && j.conclusion != info.Conclusion {
		first := j.conclusion == ""
		j.conclusion, changed = info.Conclusion, true
		// 結果の訂正 (2 度目) では出し直さない
		if first && !running {
			m.conclude(j, now)
		}
	}
	if changed {
		m.prune(now)
		m.notify()
	}
}

// find は id の指すジョブを、実行中のもの・終わったもの (新しい順) の順に探す。mu を持って呼ぶ。
func (m *Model) find(id JobID) (j *job, running bool) {
	if r := m.runners[id.Runner]; r != nil && r.job != nil && matches(r.job.id, id) {
		return r.job, true
	}
	for _, j := range m.finished {
		if matches(j.id, id) {
			return j, false
		}
	}
	return nil, false
}

// WatchRunners は、API でランナーの一覧を見始めたことを知らせる。これより後の snapshot は runnerList を載せ、
// API で確かめていないランナー (一覧をまだ読めていない・読めないまま RunnerStaleAfter が過ぎた・一覧に載っていない) を
// idle ではなく unknown にする。呼ばない間 (hook だけで動かすとき) は、確かめようが無いので今までどおり idle にする。
func (m *Model) WatchRunners() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watching {
		return
	}
	m.watching = true
	m.notify()
}

// ApplyRunners は、API で見たランナーの状態を丸ごと入れ替える。at は見た時刻 (最後に確かめられた時刻)。
// statuses に無いランナーは「見えなかった」扱いになり、hook で分かる範囲 (idle / busy) だけを出す。
// 見た時刻から RunnerStaleAfter が過ぎた状態も、同じく使わない。同じ内容を何度渡してもよい。
//
// hook のほうが早く正確なので、ランナーの最後の hook から HookGrace が過ぎるまでは API の busy を使わない。
// 過ぎてからは API を信じる: 接続していて busy でないのにジョブを覚えていれば (終了の hook を取りこぼした) 片付け、
// busy なのにジョブを知らなければ (開始の hook を取りこぼした) job が null の busy として出す。
func (m *Model) ApplyRunners(at time.Time, statuses []RunnerStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if at.IsZero() || at.After(now) {
		at = now
	}
	at = at.UTC()
	if at.After(m.listAt) {
		m.listAt = at
	}
	for _, r := range m.runners {
		r.api = nil
	}
	for _, st := range statuses {
		switch st.Status {
		case protocol.RunnerIdle, protocol.RunnerBusy, protocol.RunnerOffline:
		default:
			continue
		}
		r := m.runner(st.Name)
		if r == nil {
			continue
		}
		st := st
		r.api, r.apiAt = &st, at
		// 接続が切れているだけのランナーは、手元ではまだ走っているかもしれないので片付けない
		if r.job != nil && st.Status == protocol.RunnerIdle && m.apiWins(r) {
			m.finish(r, at.Truncate(time.Second), now)
		}
	}
	m.prune(now)
	m.notify()
}

// apiWins は、r について API で見た busy を hook より優先してよいかを返す。
func (m *Model) apiWins(r *runner) bool {
	return r.api != nil && r.apiAt.After(r.lastAt.Add(m.hookGrace))
}

// Snapshot は現在の snapshot を返す。返す値は呼んだ側のもので、Model と何も共有しない。
func (m *Model) Snapshot() protocol.Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()

	snap := protocol.NewSnapshot()
	snap.Machine = m.machine
	if m.queue != nil {
		q := slices.Clone(m.queue)
		snap.Queue = &q
	}
	if m.room != nil {
		snap.Room = cloneRoom(*m.room)
	}
	snap.Sync = m.syncInfo
	if m.syncInfo.Revision != nil {
		v := *m.syncInfo.Revision
		snap.Sync.Revision = &v
	}
	if m.syncInfo.CheckedAt != nil {
		v := *m.syncInfo.CheckedAt
		snap.Sync.CheckedAt = &v
	}
	snap.Host = m.host.Clone()
	snap.Doctor = copyDoctor(m.doctor)
	if m.agent != nil {
		a := *m.agent
		a.Update = copyUpdate(m.update)
		snap.Agent = &a
	}

	// 一瞬の状態。重なったら新しい方
	var transient protocol.MachineState
	var transientFrom time.Time
	offer := func(state protocol.MachineState, from, until time.Time) {
		if from.After(now) || !until.After(now) {
			return
		}
		if transient == "" || !from.Before(transientFrom) {
			transient, transientFrom = state, from
		}
	}

	if m.watching {
		snap.RunnerList = &protocol.RunnerList{}
		if !m.listAt.IsZero() {
			v := m.listAt
			snap.RunnerList.CheckedAt = &v
		}
	}

	// API で確かめていないランナー。API で見ないなら確かめようが無いので、今までどおり idle にする
	unchecked := protocol.RunnerIdle
	if m.watching {
		unchecked = protocol.RunnerUnknown
	}
	busy, offline := 0, 0
	for _, rc := range m.shown() {
		out := protocol.Runner{Name: rc.Name, Scope: rc.Scope, Status: unchecked}
		r := m.runners[rc.Name]
		// 古くなった API の状態は使わない (古い offline も捨てて、確かめていないことにする)
		fresh := r != nil && r.api != nil && now.Sub(r.apiAt) <= m.runnerStaleAfter
		switch {
		case r == nil:
		case r.job != nil:
			out.Status = protocol.RunnerBusy
			out.Job = jobOf(r.job)
			offer(protocol.PickingUp, r.job.startedAt, r.job.startedAt.Add(m.pickupFor))
		case fresh && r.api.Status == protocol.RunnerBusy && m.apiWins(r):
			out.Status = protocol.RunnerBusy
		case fresh && r.api.Status == protocol.RunnerOffline:
			out.Status = protocol.RunnerOffline
		case fresh:
			// API が busy と言っていても、最後の hook から間もない間は hook の「終わった」を信じる
			out.Status = protocol.RunnerIdle
		}
		switch out.Status {
		case protocol.RunnerBusy:
			busy++
		case protocol.RunnerOffline:
			offline++
		}
		snap.Runners = append(snap.Runners, out)
	}
	for _, f := range m.flashes {
		offer(f.state, f.from, f.until)
	}
	for _, j := range m.finished {
		snap.Recent = append(snap.Recent, recentOf(j))
	}

	// 続く状態。上から順に、最初に当てはまるもの
	switch {
	case busy > 0:
		snap.State = protocol.Working
	case m.syncInfo.Status == protocol.SyncError:
		snap.State = protocol.Error
	case m.syncInfo.Status == protocol.SyncSyncing:
		snap.State = protocol.Syncing
	case len(snap.Runners) > 0 && offline == len(snap.Runners):
		snap.State = protocol.Offline
	default:
		snap.State = protocol.Idle
	}
	if transient != "" {
		snap.State = transient
	}
	return snap
}

// shown は snapshot に出すランナーを、出す順に返す。mu を持って呼ぶ。
func (m *Model) shown() []RunnerConfig {
	if m.known {
		return m.configured
	}
	out := make([]RunnerConfig, 0, len(m.runners))
	for name := range m.runners {
		out = append(out, RunnerConfig{Name: name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func jobOf(j *job) *protocol.Job {
	out := &protocol.Job{
		Repo: j.repo, Workflow: j.workflow, Actor: j.actor, Event: j.ev, Ref: j.ref,
		StartedAt: j.startedAt,
	}
	if j.name != "" {
		name := j.name
		out.Job = &name
	}
	if j.url != "" {
		url := j.url
		out.URL = &url
	}
	return out
}

func recentOf(j *job) protocol.RecentJob {
	out := protocol.RecentJob{
		Repo: j.repo, Workflow: j.workflow, Actor: j.actor, Event: j.ev, Ref: j.ref,
		FinishedAt: j.finishedAt,
	}
	if j.conclusion != "" {
		c := j.conclusion
		out.Conclusion = &c
	}
	if !j.concludedAt.IsZero() {
		t := j.concludedAt
		out.ConcludedAt = &t
	}
	return out
}

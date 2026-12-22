// Package reconcile は、このマシンのランナーの構成を設定リポジトリの runners[] どおりに揃える
// (docs/design/config-repo.md の「取得と反映」の 4、docs/decisions/0024)。
//
// 3 つの部分に分けてある。
//
//   - Plan — 設定と実際のランナーを比べて、行う操作の列を決める。マシンにも GitHub にも触れない
//   - 実行 — 操作の列を、Runners (登録・削除) と Services (LaunchDaemon) という境界の向こうで行う
//   - Reconciler — 周期ときっかけで上の 2 つを回し、反映の状況を Status と Subscribe で見せる
//
// どの周期も、マシンの状態を読み直して操作を決め直す。前の周期の続きを覚えないので、途中で失敗しても
// 落ちても、次の周期が同じ手順をやり直して収束する。覚えるのは、GitHub の一覧に見えなくなった時刻だけで
// (登録が消えたランナーを見つけるため。docs/decisions/0035)、それもメモリにだけ置き、落ちたら数え直す。
//
// このパッケージは internal/configsync も internal/state も import しない。
// 設定・ジョブを実行中かどうか・LaunchDaemon の操作は、どれも Options の関数と interface で受ける。
// つなぐのは pochi agent の役目。LaunchDaemon の境界の実物は SudoServices (sudoers が許したコマンドを sudo で呼ぶ)。
package reconcile

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/runner"
)

const (
	// DefaultInterval は、きっかけが無くても構成を確かめ直す間隔。
	// 確かめるだけの周期はランナーの置き場と LaunchDaemon の状態を読むだけで、GitHub には問い合わせない。
	DefaultInterval = 60 * time.Second
	// DefaultMaxBackoff は、失敗が続いたときに間隔を延ばす上限。
	// 登録のやり直しは、認証なしの GitHub API (1 時間に 60 回まで。docs/decisions/0020) を呼ぶので、詰めて繰り返さない。
	DefaultMaxBackoff = 15 * time.Minute
	// DefaultErrorAfter は、失敗した周期が何回続いたら StateError にするか。
	// 1 回の失敗 (GitHub の一時的な不調など) では「反映中」のままやり直す。
	DefaultErrorAfter = 3
	// DefaultMissingAfter は、GitHub の一覧に続けて見えなかったら登録が消えたとみなす長さ (docs/decisions/0035)。
	// 一覧は 1 分ごとに確かめるので、約 10 回続けて見えなかったことになる。登録した直後に一覧へ載るまでの間や、
	// 一時的に欠けた一覧で、動いているランナーを作り直さないための猶予。
	DefaultMissingAfter = 10 * time.Minute
	// DefaultListingFreshFor は、GitHub の一覧を「いまの姿」として使ってよい長さ。これより古い一覧 (読めない間) では、
	// 登録が消えたかどうかを決めない。
	DefaultListingFreshFor = 2 * time.Minute
)

// ErrNeedsAdmin は、Services が LaunchDaemon の登録・解除を自分ではできないときに返す。
// エージェントは `_pochi` で動くので、管理者権限が要る launchctl の操作はできない (docs/decisions/0017)。
// この誤りを受けたら、人が操作するまで進まないものとして StateError にする。
var ErrNeedsAdmin = errors.New("reconcile: LaunchDaemon の操作に管理者権限が要る")

// Runners は、ランナーの一覧・登録・削除の境界。*runner.Manager がそのまま当てはまる。
type Runners interface {
	// Forget は、GitHub の登録を解除せずにディレクトリを消す。GitHub の側で登録が既に消えたランナー (ReasonMissing) に使う。
	// LaunchDaemon を外したあとで呼ばれる。
	Forget(name string) error
	// List は pochi が作ったランナー (印のあるもの) を返す。
	List() ([]runner.Instance, error)
	// Add はランナーを 1 つ導入して登録する。LaunchDaemon には登録しない。失敗したら何も残さない。
	Add(ctx context.Context, spec runner.Spec) (runner.Instance, error)
	// Remove は登録を解除してディレクトリを消す。LaunchDaemon を外したあとで呼ばれる。
	Remove(ctx context.Context, name string) error
}

// Services は、ランナーの LaunchDaemon を操作する境界。
//
// State は読むだけで、`_pochi` でもできる。Install と Uninstall は管理者権限が要るので、
// できないときは ErrNeedsAdmin (を包んだ誤り) を返す。実物は SudoServices (docs/decisions/0024)。
type Services interface {
	// State は、name のランナーの LaunchDaemon の様子を返す。止めてあるのか起動していないだけなのかを
	// 見分けられないときは、誤りを返す (どちらとも決めつけない)。
	State(ctx context.Context, name string) (ServiceState, error)
	// Install は、dir にある name のランナーを LaunchDaemon として登録して起動する。済んでいれば何もしない。
	// plist が置かれていて起動していないだけなら、起動だけをし直す。
	Install(ctx context.Context, name, dir string) error
	// Uninstall は、name のランナーを止めて LaunchDaemon の登録を外す。外れ切ってから戻る。登録が無ければ何もしない。
	Uninstall(ctx context.Context, name string) error
}

// ServiceState は、ランナーの LaunchDaemon の様子。
type ServiceState int

const (
	// ServiceNotInstalled は、plist が無く、launchd にも読み込まれていない。
	ServiceNotInstalled ServiceState = iota
	// ServiceLoaded は、launchd に読み込まれている (動いているか、launchd が起こし直すのを待っている)。
	ServiceLoaded
	// ServiceStopped は、plist はあるが、管理者が止めた (`pochi service stop` が付ける launchd の無効の印がある)。
	// 止めた人の意図を残すので、起こし直さない (docs/decisions/0017)。
	ServiceStopped
	// ServiceNotStarted は、plist はあるが、無効の印が無いのに launchd に読み込まれていない
	// (plist を書いたあと bootstrap だけが失敗した・disable を付けずに手で bootout した、など)。
	// OS を再起動すれば launchd が読み込むものなので、起こし直す (#145)。プロセスは動いていない。
	ServiceNotStarted
)

// String は記録に出す名前を返す。
func (s ServiceState) String() string {
	switch s {
	case ServiceNotInstalled:
		return "not-installed"
	case ServiceLoaded:
		return "loaded"
	case ServiceStopped:
		return "stopped"
	case ServiceNotStarted:
		return "not-started"
	}
	return "ServiceState(" + strconv.Itoa(int(s)) + ")"
}

// installed は、plist があるか launchd に読み込まれているか (ランナーを消す前に、LaunchDaemon を外す必要があるか) を返す。
func (s ServiceState) installed() bool {
	return s != ServiceNotInstalled
}

// State は反映の状況。値は snapshot の sync.status と同じ語彙にしてある (docs/design/state-protocol.md)。
type State string

const (
	// StateOK は、構成が設定どおりに揃っている。有効な設定がまだ無いときもこれ (揃えるものが無い)。
	StateOK State = "ok"
	// StateSyncing は、反映の途中。操作を実行している間と、放っておけば進む残りがある間
	// (ジョブが終わるのを待っている・失敗をやり直している)、有効な設定でまだ周期を回し終えていない間
	// (起動したばかり・設定が替わったばかり。#213)。
	StateSyncing State = "syncing"
	// StateError は、残りがあるのに進まない。人が操作するのを待っている (ErrNeedsAdmin) か、失敗が続いている。
	// 周期は回り続け、直れば StateOK に戻る。
	StateError State = "error"
)

// Step は、失敗した段階。
type Step string

const (
	// StepObserve は、ランナーの置き場か LaunchDaemon の状態を読めなかった。
	StepObserve Step = "observe"
	// StepRegister は、ランナーの導入・登録 (Runners.Add)。
	StepRegister Step = "register"
	// StepServiceInstall は、LaunchDaemon の登録 (Services.Install)。
	StepServiceInstall Step = "service-install"
	// StepServiceUninstall は、LaunchDaemon の解除 (Services.Uninstall)。
	StepServiceUninstall Step = "service-uninstall"
	// StepUnregister は、ランナーの登録解除・削除 (Runners.Remove)。
	StepUnregister Step = "unregister"
)

// Failure は、直近の周期で失敗した操作 1 つ。
type Failure struct {
	// Step は失敗した段階。
	Step Step
	// Name は対象のランナー。登録の失敗 (名前が決まる前) と、一覧を読めなかったときは空。
	Name string
	// Message は人が読む説明。
	Message string
	// NeedsAdmin は、管理者権限が要る操作を実行できなかった (ErrNeedsAdmin)。
	// Step が StepServiceInstall なら `sudo pochi service install runner/<Name>`、
	// StepServiceUninstall なら `sudo pochi service uninstall runner/<Name>` を人が実行すれば、次の周期で先へ進む。
	NeedsAdmin bool
}

// Status は反映の状況。
type Status struct {
	// State は ok / syncing / error。
	State State
	// Applying は、いま操作を実行している最中か。
	Applying bool
	// Runners は、最後に読めた実際のランナー。snapshot の runners に並べる順 (設定の項目の順、その中は連番の順。
	// これから消すものは最後) にしてある。
	Runners []Runner
	// ObservedAt は Runners を読めた時刻。1 度も読めていなければゼロ値 (有効な設定がまだ無い間も読まない)。
	ObservedAt time.Time
	// Pending は、まだ済んでいない操作 (Runners に対して Plan が返したもの)。待ち (KindWait) と保留 (KindHold) も含む。
	Pending []Action
	// Failures は直近の周期の失敗。次の周期で失敗しなければ消える。
	Failures []Failure
}

// Options は Reconciler の設定。
type Options struct {
	// Config は、いま有効な設定を返す。まだ無ければ ok が false (その間は何もしない)。
	// 設定が替わったことは、返すポインタが変わったことで見分ける (configsync.Syncer.Current の Config をそのまま返す)。
	Config func() (cfg *config.Config, ok bool)
	// Runners はランナーの一覧・登録・削除の境界。
	Runners Runners
	// Services は LaunchDaemon の境界。
	Services Services
	// Activity は、name のランナーがジョブを実行しているかを返す。nil なら、どのランナーも ActivityUnknown
	// (LaunchDaemon が登録されたランナーを 1 つも消さない)。
	Activity func(name string) Activity
	// Listing は、GitHub の一覧のいまの値を返す。登録が消えたランナー (Runner.Missing) を見つけるのに使う。
	// nil なら見つけない (印が登録済みのランナーは、GitHub の側で消えても登録済みとして扱う)。
	Listing func() Listing
	// HoldRemovals は、Config が返した設定 cfg で、ランナーの台数を減らす操作 (設定に合わない・count を超えたランナーの
	// 削除と作り直し) を保留するかを返す。true の間は、それらを KindHold に置き換えて実行しない (片付け・start・add は進める)。
	// 設定の一部の項目を反映できないとき (別の organization を指す scope。docs/decisions/0026・#149) に、
	// その項目の分のランナーを「設定に無い」として消さないために使う。nil なら保留しない。周期ごとに呼ぶ。
	HoldRemovals func(cfg *config.Config) bool
	// Paused は、保守のために休止しているか (docs/decisions/0060) を返す。true の間は、読んで比べるだけで、何も実行しない
	// (足りないランナーを元の runner group に登録し直したり、止めたものを起こしたりしない)。残りがあれば StateSyncing のままにし、
	// 再開した次の周期で進める。nil なら休止しない。操作 1 つごとに呼ぶ。
	Paused func() bool
	// MissingAfter は、一覧に続けて見えなかったら登録が消えたとみなす長さ。0 なら DefaultMissingAfter。
	MissingAfter time.Duration
	// ListingFreshFor は、一覧を使ってよい長さ。0 なら DefaultListingFreshFor。
	ListingFreshFor time.Duration
	// Interval は確かめ直す間隔。0 なら DefaultInterval。
	Interval time.Duration
	// MaxBackoff は、失敗が続いたときの間隔の上限。0 なら DefaultMaxBackoff。
	MaxBackoff time.Duration
	// ErrorAfter は、失敗した周期が何回続いたら StateError にするか。0 なら DefaultErrorAfter。
	ErrorAfter int
	// Now は現在時刻を返す。nil なら time.Now。
	Now func() time.Time
	// NewTimer は Run が使うタイマーを作る。時刻 at になったら値が届くチャネルと、止める関数を返す。
	// nil なら time.NewTimer (Now を差し替えるときは、こちらも同じ時計に合わせて差し替える)。
	NewTimer func(at time.Time) (fired <-chan time.Time, stop func())
	// Logf は実行した操作と失敗を記録する。nil なら記録しない。同じ失敗が続く間は最初の 1 回だけ記録する。
	Logf func(format string, args ...any)
}

// Listing は、GitHub の organization に登録されているランナーの一覧 (の、このマシンの分)。
// 一覧に無いことを「登録が消えた」根拠にするので、最後まで読めた一覧だけを渡す (jobinfo.Tracker.Listed)。
type Listing struct {
	// Org は一覧を読んだ organization。scope がこの organization のランナーだけを、一覧と比べる。
	Org string
	// MachineID は一覧に含めたランナーのマシン ID (名前が <MachineID>-<連番> のものだけを並べてある)。
	// 印のマシン ID が違うランナーは、一覧と比べない。
	MachineID string
	// Names は一覧にあったランナーの名前。
	Names []string
	// CheckedAt は一覧を確かめた時刻。ゼロ値は、まだ 1 度も読めていない。
	CheckedAt time.Time
}

// listingHistory は、同じ名前でも登録し直すたびに数え直す。
type listingHistory struct {
	registeredAt time.Time // このプロセスで登録を終えた時刻。起動前からあるランナーはゼロ値
	absentSince  time.Time // 登録後に初めて名前が見えなかった一覧の時刻
}

// Reconciler はランナーの構成を設定どおりに保つ。メソッドは並行に呼んでよい。
type Reconciler struct {
	opts Options

	// passMu は Reconcile を 1 つずつに直列化する。
	passMu sync.Mutex
	// logged は直前の周期で記録した失敗。Reconcile だけが触る (passMu で守る)。
	logged []Failure
	// loggedHolds は直前の周期で記録した保留 (KindHold)。Reconcile だけが触る (passMu で守る)。
	loggedHolds []Action
	// history はランナーの名前ごとの登録と不在の記録。
	// Reconcile だけが触る (passMu で守る)。メモリにだけ持つので、エージェントが起き直したら数え直す (作り直しが遅れる側に倒れる)。
	history map[string]listingHistory

	mu       sync.Mutex
	state    State
	applying bool
	runners  []Runner
	observed time.Time
	pending  []Action
	failures []Failure
	// streak は、失敗した周期が続いた回数 (ErrNeedsAdmin だけの周期は数えない)。
	streak int
	// passed は、1 度でも周期を終えたか。lastCfg は、その周期で使った設定 (無かったら nil)。
	passed  bool
	lastCfg *config.Config
	subs    map[chan struct{}]struct{}

	// wake は Trigger が Run を起こすのに使う。
	wake chan struct{}
}

// New は Reconciler を作る。マシンにはまだ触れない。
func New(opts Options) (*Reconciler, error) {
	if opts.Config == nil {
		return nil, errors.New("reconcile: 設定の取得元が無い")
	}
	if opts.Runners == nil {
		return nil, errors.New("reconcile: ランナーを操作する境界が無い")
	}
	if opts.Services == nil {
		return nil, errors.New("reconcile: LaunchDaemon を操作する境界が無い")
	}
	if opts.Activity == nil {
		opts.Activity = func(string) Activity { return ActivityUnknown }
	}
	if opts.Paused == nil {
		opts.Paused = func() bool { return false }
	}
	if opts.MissingAfter <= 0 {
		opts.MissingAfter = DefaultMissingAfter
	}
	if opts.ListingFreshFor <= 0 {
		opts.ListingFreshFor = DefaultListingFreshFor
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = DefaultMaxBackoff
	}
	if opts.ErrorAfter <= 0 {
		opts.ErrorAfter = DefaultErrorAfter
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.NewTimer == nil {
		opts.NewTimer = func(at time.Time) (<-chan time.Time, func()) {
			t := time.NewTimer(time.Until(at))
			return t.C, func() { t.Stop() }
		}
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	return &Reconciler{
		opts:    opts,
		history: map[string]listingHistory{},
		state:   StateOK,
		subs:    make(map[chan struct{}]struct{}),
		wake:    make(chan struct{}, 1),
	}, nil
}

// Status は反映の状況を返す。
func (r *Reconciler) Status() Status {
	cur := r.config()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statusLocked(cur)
}

// statusLocked は、いまの設定が cur のときの状況を返す。mu を持って呼ぶ。
// cur は mu の外で読む (Options.Config は外の境界なので、mu を持ったまま呼ばない)。
func (r *Reconciler) statusLocked(cur *config.Config) Status {
	st := Status{
		State:      r.state,
		Applying:   r.applying,
		Runners:    slices.Clone(r.runners),
		ObservedAt: r.observed,
		Pending:    slices.Clone(r.pending),
		Failures:   slices.Clone(r.failures),
	}
	// 実行している間と、いまの設定でまだ周期を回し終えていない間は syncing。r.state は前の周期 (前の設定か、
	// 周期を回す前の初期値) の結果なので、まだ反映していない設定で ok と見せると、登録する前から揃って見える (#213)。
	// ただし error だった構成をやり直している間は error のままにする
	// (人の操作を待っている間、周期やコミットのたびに syncing と error を行き来させない)
	if (r.applying || cur != r.lastCfg) && r.state != StateError {
		st.State = StateSyncing
	}
	return st
}

// Subscribe は、Status の中身が変わるたびに 1 つ値が届くチャネルを返す (ObservedAt が進んだだけでは届かない)。
// 何が変わったかは載せないので、受けた側は Status を読み直す。受け取りが遅れた分の通知は 1 つにまとまる。
// cancel を呼ぶと通知を止める (チャネルは閉じない)。
func (r *Reconciler) Subscribe() (changed <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	r.mu.Lock()
	r.subs[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		delete(r.subs, ch)
		r.mu.Unlock()
	}
}

// update は mu を持って状況を書き換え、中身が変わっていれば購読している側へ知らせる。
func (r *Reconciler) update(change func()) {
	cur := r.config()
	r.mu.Lock()
	defer r.mu.Unlock()
	before := r.statusLocked(cur)
	change()
	after := r.statusLocked(cur)
	// 確かめた時刻が進んだだけなら知らせない (何も起きていない周期のたびに、読み手を起こさない)
	if before.ObservedAt.IsZero() == after.ObservedAt.IsZero() {
		before.ObservedAt = after.ObservedAt
	}
	if reflect.DeepEqual(before, after) {
		return
	}
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default: // まだ受け取られていない通知がある。読み直せば最新が見えるので重ねない
		}
	}
}

// Trigger は「何かが変わったかもしれない」と Run に知らせる。待たずに戻る。
//
// 設定の同期・状態モデル・API の補完の Subscribe が届くたびに、そのまま呼んでよい。Run は知らせを受けると、
// 設定が替わったか・待っていたランナーが空いたかだけを確かめ (どちらもメモリの中の値を読むだけ)、
// 当てはまるときだけ次の周期を前倒しする。
func (r *Reconciler) Trigger() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run は ctx が終わるまで、構成を定期的に確かめて揃える。最初の 1 回はすぐに行う。戻り値は ctx の error。
// 1 つの Reconciler につき 1 回だけ呼ぶ。
func (r *Reconciler) Run(ctx context.Context) error {
	for {
		// 失敗は Status に残り、次の周期でやり直すので、ここでは見ない
		_ = r.Reconcile(ctx)
		if err := r.wait(ctx, r.opts.Now().Add(r.delay())); err != nil {
			return err
		}
	}
}

// wait は、時刻 deadline になるか、前倒しするきっかけが来るまで待つ。
func (r *Reconciler) wait(ctx context.Context, deadline time.Time) error {
	for {
		fired, stop := r.opts.NewTimer(deadline)
		select {
		case <-ctx.Done():
			stop()
			return ctx.Err()
		case <-fired:
			return nil
		case <-r.wake:
			stop()
			if r.due() {
				return nil
			}
			// 関係の無い知らせだった。同じ時刻まで待ち直す
		}
	}
}

// delay は次の周期までの時間を返す。失敗した周期が続いている間は、倍々に延ばす。
func (r *Reconciler) delay() time.Duration {
	r.mu.Lock()
	streak := r.streak
	r.mu.Unlock()
	d := r.opts.Interval
	for range streak {
		d *= 2
		if d >= r.opts.MaxBackoff {
			return r.opts.MaxBackoff
		}
	}
	return d
}

// due は、次の周期を前倒しする理由があるかを返す: 設定が替わった、または待っていたランナーが空いた。
func (r *Reconciler) due() bool {
	r.mu.Lock()
	passed, last := r.passed, r.lastCfg
	var waiting []string
	for _, a := range r.pending {
		if a.Kind == KindWait {
			waiting = append(waiting, a.Name)
		}
	}
	r.mu.Unlock()

	if !passed {
		return true
	}
	if r.config() != last {
		return true
	}
	return slices.ContainsFunc(waiting, func(name string) bool { return r.opts.Activity(name) == ActivityIdle })
}

// config は有効な設定を返す。無ければ nil。
func (r *Reconciler) config() *config.Config {
	cfg, ok := r.opts.Config()
	if !ok {
		return nil
	}
	return cfg
}

// Reconcile は 1 周期分を行う: マシンの状態を読み、操作を決めて実行し、読み直して残りを Status に残す。
// 操作が 1 つでも失敗したら、それらをまとめた error を返す (同じ内容が Status にも残る)。
// 1 つの失敗でほかのランナーの操作は止めない。ctx が終わったら途中で止め、ctx の error を返す。
func (r *Reconciler) Reconcile(ctx context.Context) error {
	r.passMu.Lock()
	defer r.passMu.Unlock()

	cfg := r.config()
	if cfg == nil {
		// 揃える先が無い。last-known-good も無いマシンでは、ランナーに触れない
		r.update(func() {
			r.state, r.applying = StateOK, false
			r.pending, r.failures, r.streak = nil, nil, 0
			r.passed, r.lastCfg = true, nil
		})
		r.logged, r.loggedHolds = nil, nil
		return nil
	}

	var failures []Failure
	actual, err := r.observe(ctx)
	observed := err == nil
	var pending []Action
	if err != nil {
		failures = append(failures, Failure{Step: StepObserve, Message: err.Error()})
	} else {
		pending = r.plan(cfg, actual)
		if slices.ContainsFunc(pending, func(a Action) bool { return a.Kind != KindWait && a.Kind != KindHold }) && !r.opts.Paused() {
			r.update(func() { r.applying = true })
			failures = r.apply(ctx, pending, actual)
			// 実行したあとの姿を読み直す。残った操作は、次の周期が行うものと同じになる
			if after, err := r.observe(ctx); err != nil {
				failures = append(failures, Failure{Step: StepObserve, Message: err.Error()})
			} else {
				actual, pending = after, r.plan(cfg, after)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		// 止められた周期は、失敗として数えない。次に起きたときにやり直す
		r.update(func() { r.applying = false })
		return err
	}

	now := r.opts.Now()
	r.update(func() {
		r.applying = false
		if observed {
			r.runners, r.observed = order(cfg, actual), now
		}
		r.pending, r.failures = pending, failures
		r.passed, r.lastCfg = true, cfg

		admin := slices.ContainsFunc(failures, func(f Failure) bool { return f.NeedsAdmin })
		// 保留は、設定を人が直すまで進まない
		held := slices.ContainsFunc(pending, func(a Action) bool { return a.Kind == KindHold })
		if slices.ContainsFunc(failures, func(f Failure) bool { return !f.NeedsAdmin }) {
			r.streak++
		} else {
			r.streak = 0
		}
		switch {
		case len(pending) == 0 && len(failures) == 0:
			r.state = StateOK
		case admin || held || r.streak >= r.opts.ErrorAfter:
			r.state = StateError
		default:
			r.state = StateSyncing
		}
	})
	r.logFailures(failures)
	if observed {
		r.logHolds(pending)
	}

	errs := make([]error, len(failures))
	for i, f := range failures {
		errs[i] = &failureError{f}
	}
	return errors.Join(errs...)
}

// plan は、Plan の操作を、保留を求められていれば台数を減らす操作を KindHold に置き換えて返す (Options.HoldRemovals)。
func (r *Reconciler) plan(cfg *config.Config, actual []Runner) []Action {
	actions := Plan(cfg, actual)
	if r.opts.HoldRemovals != nil && r.opts.HoldRemovals(cfg) {
		actions = holdRemovals(actions)
	}
	return actions
}

// observe は、pochi のランナーと、それぞれの LaunchDaemon・ジョブの様子を読む。マシンの状態は変えない。
// 1 つでも読めなければ誤りにする (欠けた一覧から操作を決めない)。
func (r *Reconciler) observe(ctx context.Context) ([]Runner, error) {
	instances, err := r.opts.Runners.List()
	if err != nil {
		return nil, err
	}
	runners := make([]Runner, len(instances))
	for i, inst := range instances {
		service, err := r.opts.Services.State(ctx, inst.Name)
		if err != nil {
			return nil, err
		}
		runners[i] = Runner{Instance: inst, Service: service, Activity: r.opts.Activity(inst.Name)}
	}
	r.markMissing(runners)
	return runners, nil
}

// markMissing は、GitHub の一覧から消えたランナーの Missing を立てる (docs/decisions/0035)。passMu を持って呼ぶ。
//
// 消えたとみなすのは、次のすべてに当てはまるときだけ。どれかを確かめられなければ、登録済みのまま扱う。
//
//   - 印で登録済みで、scope の organization とマシン ID が、一覧を読んだものと同じ
//   - 一覧が新しい (ListingFreshFor 以内に確かめた)。一覧を読めない間は、決めない
//   - 一覧に無い状態が MissingAfter 以上続いている (見えなかった最初の一覧から、いまの一覧までの時刻の差)。
//     登録した直後に一覧へ載るまでの間や、一時的に欠けた一覧では作り直さない
//
// 一覧に現れた名前と、手元から無くなった名前は、数え直す。
func (r *Reconciler) markMissing(runners []Runner) {
	if r.opts.Listing == nil {
		return
	}
	l := r.opts.Listing()
	fresh := !l.CheckedAt.IsZero() && r.opts.Now().Sub(l.CheckedAt) <= r.opts.ListingFreshFor
	listed := make(map[string]bool, len(l.Names))
	for _, name := range l.Names {
		listed[name] = true
	}
	judged := map[string]bool{}
	for i := range runners {
		ri := &runners[i]
		org, ok := ri.Scope.Org()
		if !ri.Registered || !ok || !strings.EqualFold(org, l.Org) || ri.MachineID != l.MachineID {
			continue
		}
		judged[ri.Name] = true
		if !fresh {
			continue // 読めない間は、数えたぶんを残したまま決めない
		}
		h := r.history[ri.Name]
		// 登録直後の再観測でも、一覧は登録前のものが残っていることがある (#380)。
		if !l.CheckedAt.After(h.registeredAt) {
			continue
		}
		if listed[ri.Name] {
			delete(r.history, ri.Name)
			continue
		}
		if h.absentSince.IsZero() {
			h.absentSince = l.CheckedAt
			r.history[ri.Name] = h
		}
		ri.Missing = l.CheckedAt.Sub(h.absentSince) >= r.opts.MissingAfter
	}
	for name := range r.history {
		if !judged[name] {
			delete(r.history, name)
		}
	}
}

// logFailures は、直前の周期に無かった失敗だけを記録する (ログは回していないので、周期ごとに同じ行を書かない)。
func (r *Reconciler) logFailures(failures []Failure) {
	for _, f := range failures {
		if !slices.Contains(r.logged, f) {
			r.opts.Logf("%v", &failureError{f})
		}
	}
	r.logged = failures
}

// logHolds は、直前の周期に無かった保留 (KindHold) だけを記録する。保留している間、周期ごとに同じ行を書かない。
func (r *Reconciler) logHolds(pending []Action) {
	var holds []Action
	for _, a := range pending {
		if a.Kind != KindHold {
			continue
		}
		holds = append(holds, a)
		if !slices.ContainsFunc(r.loggedHolds, func(b Action) bool { return b.Name == a.Name && b.Reason == a.Reason }) {
			r.opts.Logf("ランナー %s は消さずに残します (%s。設定に反映できない項目があるので、直るまで台数を減らす操作を保留します)", a.Name, a.Reason)
		}
	}
	r.loggedHolds = holds
}

// failureError は Failure を error として返すための包み。
type failureError struct{ f Failure }

func (e *failureError) Error() string {
	msg := "reconcile: " + string(e.f.Step)
	if e.f.Name != "" {
		msg += " " + e.f.Name
	}
	return msg + ": " + e.f.Message
}

// Is は、管理者権限が要る失敗を errors.Is(err, ErrNeedsAdmin) で見分けられるようにする。
func (e *failureError) Is(target error) bool {
	return target == ErrNeedsAdmin && e.f.NeedsAdmin
}

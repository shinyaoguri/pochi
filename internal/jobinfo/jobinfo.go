// Package jobinfo は、job hooks だけでは分からないジョブの情報を GitHub API で補う (docs/decisions/0007・0022)。
//
// Tracker は次の 2 つを読み取り専用の API で調べる。
//
//   - hook で拾ったジョブ (jobhook.Event) について、workflow jobs API からジョブ名・URL・結果 (conclusion) を引く
//   - organization のランナーの一覧から、このマシンのランナーの idle / busy / offline を引く
//     (hook が届かないときにも、最低限の状態を保つため)
//
// 状態プロトコルの snapshot に写すのは、このパッケージの外 (#15) で行う。Tracker が外へ見せるのは
// 「補完の結果 (Find・Jobs)・ランナーの状態 (Runners)・変わったことの通知 (Subscribe)」だけ。
//
// RunReader は自機の担当外も含めて、許可したワークフロー実行の全体を別に読む (ADR-0066)。
//
// 補完できないジョブ (App が入っていないリポジトリなど) は StateUnavailable になるだけで、失敗は返さない。
// 表示は hook の値だけで続けられる。
package jobinfo

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/jobhook"
)

// 間隔と上限。数字の根拠は docs/decisions/0022。
const (
	// settleDelay は、hook のイベントを受けてから最初に問い合わせるまでの時間。
	// hook が走った時点では、API の側にまだ反映されていないことがある。
	settleDelay = 2 * time.Second
	// maxRetryDelay は、やり直しの間隔 (retryDelays) を使い切ったあとの間隔。
	maxRetryDelay = 30 * time.Second
	// giveUpAfter は、突き合わせや結果を「間隔を詰めて」待つ長さ。
	// 終わったジョブの結果がこの間に出なければ諦める。実行中のジョブは recheckInterval に落とす。
	giveUpAfter = 5 * time.Minute
	// recheckInterval は、実行中のジョブを確かめ直す間隔。completed の hook が届かなかったときに結果を拾う。
	recheckInterval = 5 * time.Minute
	// maxJobAge は、実行中とみなし続ける長さ。セルフホストランナーのジョブは最長 5 日。
	maxJobAge = 6 * 24 * time.Hour
	// clockSlack は、hook の時刻 (マシンの時計) と API の時刻 (GitHub の時計) を比べるときに見込むずれ。
	clockSlack = time.Minute

	// runnersInterval はランナーの一覧を確かめる間隔。
	runnersInterval = time.Minute
	// runnersBusyInterval は、hook で開始を拾えていないのに busy のランナーがある間の間隔。
	runnersBusyInterval = 15 * time.Second
	// runnersDeniedInterval は、ランナーの一覧を読めなかった (403・404) あとの間隔。
	runnersDeniedInterval = 5 * time.Minute

	// negativeTTL は、補完できなかったリポジトリへ問い合わせない長さ。
	negativeTTL = time.Hour
	// maxRepos は、覚えておくリポジトリの数の上限。
	maxRepos = 256
	// maxJobs は、覚えておくジョブの数の上限。超えたら古いものから忘れる。
	maxJobs = 32

	// authPause は、401 を受けたあとに問い合わせを止める長さ。
	authPause = time.Minute
	// rateLimitPause は、レート制限の応答が戻る時刻を示さなかったときに止める長さ。続いたら倍にする。
	rateLimitPause = time.Minute
	// maxPause は問い合わせを止める長さの上限。GitHub の制限は 1 時間で戻る。
	maxPause = time.Hour
	// reserveDivisor は、残りが上限の 1/reserveDivisor 以下になったら止めるための割る数。
	// トークンはランナーの登録・設定の pull と共有するので、表示のための問い合わせで使い切らない。
	reserveDivisor = 10
	// minDelay は Poll が返す待ち時間の下限。
	minDelay = time.Second

	// requestTimeout は既定の HTTP クライアントが 1 リクエストを打ち切るまでの時間。
	requestTimeout = 30 * time.Second
)

// retryDelays は、突き合わせや結果を待つ間のやり直しの間隔。使い切ったら maxRetryDelay。
var retryDelays = []time.Duration{3 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second}

// State は 1 つのジョブの補完の進み具合。
type State string

const (
	// StatePending は問い合わせの途中。ジョブ名と URL が先に入り、結果はあとから入ることがある。
	StatePending State = "pending"
	// StateDone は、API の側でジョブが終わり、結果 (Conclusion) まで入った。これ以上は変わらない。
	StateDone State = "done"
	// StateUnavailable は、補完を諦めた。理由は Reason。それまでに分かった項目 (ジョブ名など) は残る。
	StateUnavailable State = "unavailable"
)

// Reason は補完を諦めた理由。
type Reason string

const (
	// ReasonNoAccess は、App がそのリポジトリの Actions を読めない (App が入っていない・権限が無い)。
	// 同じリポジトリのジョブは、しばらく問い合わせずにこの理由になる。
	ReasonNoAccess Reason = "no_access"
	// ReasonNotFound は、リポジトリは読めるが run が見つからない (消された等)。
	ReasonNotFound Reason = "not_found"
	// ReasonTimeout は、待っても API のジョブと突き合わせられなかったか、結果が出なかった。
	ReasonTimeout Reason = "timeout"
)

// Job は 1 つのジョブの補完の結果。
type Job struct {
	// Runner・Repo・RunID・RunAttempt は hook のイベントの値。
	Runner     string
	Repo       string
	RunID      int64
	RunAttempt int
	// HookStartedAt と HookCompletedAt は、hook の started・completed のイベントの時刻 (jobhook.Event.At)。
	// そのイベントを受けていなければゼロ値。
	HookStartedAt   time.Time
	HookCompletedAt time.Time

	// State は補完の進み具合。Reason は State が StateUnavailable のときの理由。
	State  State
	Reason Reason

	// 以下は API の値。突き合わせられるまではゼロ値で、hook の値だけで表示する。

	// ID は API のジョブの ID。0 なら、まだ突き合わせられていない。
	ID int64
	// Name はジョブ名。matrix のジョブは "build (macos, 1.27)" のように組み合わせを含む
	// (hook の JobKey は YAML のキーで、組み合わせを区別できない)。
	Name string
	// URL はジョブのページ (html_url)。
	URL string
	// Status は API のジョブの status ("in_progress"・"completed" など)。
	Status string
	// Conclusion は結果 ("success"・"failure"・"cancelled"・"skipped"・"timed_out" など)。終わるまで空。
	Conclusion string
	// StartedAt と CompletedAt は API のジョブの開始・終了の時刻。無ければゼロ値。
	StartedAt   time.Time
	CompletedAt time.Time
}

// RunnerState はランナー 1 つの状態。値は snapshot の runners[].status に載る文字列そのもの
// (docs/design/state-protocol.md)。
type RunnerState string

const (
	// RunnerIdle は、GitHub に接続していてジョブを待っている。
	RunnerIdle RunnerState = "idle"
	// RunnerBusy は、GitHub に接続していてジョブを実行している。
	RunnerBusy RunnerState = "busy"
	// RunnerOffline は、GitHub に接続していない。
	RunnerOffline RunnerState = "offline"
)

// Runner は、organization から見たランナー 1 つの状態。
type Runner struct {
	// ID は GitHub の側のランナーの ID。
	ID int64
	// Name はランナーの名前 (<マシン ID>-<連番>)。
	Name  string
	State RunnerState
}

// Options は Tracker の設定。
type Options struct {
	// Org はランナーを登録している organization。
	Org string
	// MachineID はこのマシンの ID (設定リポジトリの id)。ランナーの一覧からは、名前が <MachineID>-<連番> のものだけを見る。
	MachineID string
	// Tokens は GitHub API に渡すトークンの取得元。
	Tokens ghauth.TokenSource
	// BaseURL は GitHub API のベース URL。空なら ghauth.DefaultBaseURL。
	BaseURL string
	// HTTPClient はリクエストに使うクライアント。nil なら 30 秒で打ち切るクライアント。
	// リダイレクトはたどらないので、CheckRedirect は使われない。
	HTTPClient *http.Client
	// Now は現在時刻を返す。nil なら time.Now。
	Now func() time.Time
	// After は d だけ待つためのチャネルを返す。nil なら time.After。テストで実時間を待たないために差し替える。
	After func(d time.Duration) <-chan time.Time
}

// Tracker は、hook で拾ったジョブとこのマシンのランナーについて、API の情報を集める。メソッドは並行に呼んでよい。
type Tracker struct {
	opts       Options
	client     *client
	runnerName *regexp.Regexp
	// wake は、Observe が Run を起こすのに使う。
	wake chan struct{}

	// pollMu は Poll を 1 つずつに直列化する。
	pollMu sync.Mutex
	// runnersETag はランナーの一覧の ETag。Poll だけが触る (pollMu で守る)。
	runnersETag string

	mu sync.Mutex
	// entries は覚えているジョブ。受けた順に並ぶ。
	entries []*entry
	// attempts は、ジョブを run の試行ごとにまとめたもの。問い合わせは試行ごとに 1 回で済ませる。
	attempts map[attemptKey]*attempt
	// repos はリポジトリごとに覚えていること (読めた・読めなかった)。
	repos map[string]*repoState

	runners          []Runner
	runnersCheckedAt time.Time
	runnersDue       time.Time
	// listed は、最後まで読めた一覧にあったこのマシンのランナーの名前。listedAt はそれを確かめた時刻。
	// ページの上限で打ち切った一覧では、どちらも進めない (Listed)。
	listed   []string
	listedAt time.Time

	apiPause

	subs map[chan struct{}]struct{}
}

// apiPause は Tracker と RunReader が別々に持つ。待ち時間の決め方だけを共有する。
type apiPause struct {
	// pauseUntil より前には、どの問い合わせもしない (レート制限・401)。
	pauseUntil time.Time
	// rateLimitStreak は、戻る時刻の分からないレート制限が続いた回数。
	rateLimitStreak int
}

// attemptKey は run の 1 回の試行。workflow jobs API を引く単位。
type attemptKey struct {
	repo    string
	runID   int64
	attempt int
}

// attempt は、1 つの試行について覚えていること。
type attempt struct {
	// etag と jobs は直近の応答。304 のときは jobs を使い回す。
	etag string
	jobs []apiJob
}

// phase は、ジョブをどの段階として追っているか。
type phase int

const (
	// phaseRunning は、started を受けて completed をまだ受けていない。
	phaseRunning phase = iota
	// phaseFinishing は、終わったことが分かっていて、結果を待っている。
	phaseFinishing
	// phaseFinal は、これ以上問い合わせない (StateDone か StateUnavailable)。
	phaseFinal
)

// entry は覚えているジョブ 1 つ。
type entry struct {
	job   Job
	phase phase
	// since は、いまの phase に入った時刻 (このプロセスの時計)。hook の時刻は再起動後の読み直しで古いことがあるので使わない。
	since time.Time
	// tries は、いまの phase で問い合わせた回数。
	tries int
	// due は次に問い合わせる時刻。
	due time.Time
}

// repoState は、リポジトリについて覚えていること。
type repoState struct {
	// ok は、このリポジトリのジョブを読めたことがある。
	ok bool
	// blockedUntil より前には、このリポジトリへ問い合わせない (負のキャッシュ)。
	blockedUntil time.Time
	// touched は最後に書き換えた時刻。上限を超えたときに古いものから忘れるのに使う。
	touched time.Time
}

// New は Tracker を作る。GitHub へはまだ問い合わせない。
func New(opts Options) (*Tracker, error) {
	if opts.Tokens == nil {
		return nil, errors.New("jobinfo: トークンの取得元が無い")
	}
	if !orgRE.MatchString(opts.Org) {
		return nil, errors.New("jobinfo: organization の名前が正しくない")
	}
	if opts.MachineID == "" {
		return nil, errors.New("jobinfo: マシン ID が無い")
	}
	if opts.BaseURL == "" {
		opts.BaseURL = ghauth.DefaultBaseURL
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: requestTimeout}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.After == nil {
		opts.After = time.After
	}
	return &Tracker{
		opts:   opts,
		client: newClient(opts),
		// pochi が付ける名前 (<マシン ID>-<連番>) だけを通す。同じ organization のほかのマシンのランナーは見ない
		runnerName: regexp.MustCompile(`^` + regexp.QuoteMeta(opts.MachineID) + `-[0-9]+$`),
		wake:       make(chan struct{}, 1),
		attempts:   make(map[attemptKey]*attempt),
		repos:      make(map[string]*repoState),
		subs:       make(map[chan struct{}]struct{}),
	}, nil
}

// Observe は hook のイベントを受け取り、そのジョブの補完を始める (問い合わせは Poll か Run が行う)。
// 同じイベントを再び渡しても結果は変わらない (再起動後の読み直しをそのまま渡してよい)。
// 問い合わせに要る値 (Runner・Repo・RunID) の欠けたイベントは無視する。
func (t *Tracker) Observe(events ...jobhook.Event) {
	t.mu.Lock()
	now := t.opts.Now()
	changed := false
	for _, ev := range events {
		if t.observe(ev, now) {
			changed = true
			t.evict()
		}
	}
	if changed {
		t.notify()
	}
	t.mu.Unlock()
	if changed {
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
}

// observe は 1 つのイベントを取り込む。何かを変えたら true を返す。mu を持って呼ぶ。
func (t *Tracker) observe(ev jobhook.Event, now time.Time) bool {
	if ev.Runner == "" || ev.RunID <= 0 || ev.At.IsZero() || !validRepo(ev.Repo) {
		return false
	}
	key := attemptKey{repo: ev.Repo, runID: ev.RunID, attempt: ev.RunAttempt}
	same := func(e *entry) bool {
		return e.job.Runner == ev.Runner && e.key() == key
	}

	switch ev.Kind {
	case jobhook.Started:
		for _, e := range t.entries {
			if same(e) && e.job.HookStartedAt.Equal(ev.At) {
				return false // 読み直しで同じイベントが来た
			}
		}
		if now.Sub(ev.At) > maxJobAge {
			return false // 読み直しで出てきた古い開始。もう走っていない
		}
		e := t.add(ev, now)
		e.job.HookStartedAt = ev.At
		t.supersede(ev.Runner, now)
		return true

	case jobhook.Completed:
		// 同じランナー・同じ試行で、まだ終わりを受けていないいちばん新しい開始と組にする
		var open *entry
		for _, e := range t.entries {
			if !same(e) {
				continue
			}
			if e.job.HookCompletedAt.Equal(ev.At) {
				return false // 読み直しで同じイベントが来た
			}
			if e.job.HookCompletedAt.IsZero() && !e.job.HookStartedAt.IsZero() && !e.job.HookStartedAt.After(ev.At) {
				open = e
			}
		}
		if open == nil {
			// 開始を受けていない (取りこぼした・忘れた)。終わりだけで追う
			open = t.add(ev, now)
		}
		open.job.HookCompletedAt = ev.At
		if open.phase == phaseRunning {
			open.enter(phaseFinishing, now)
		}
		return true
	}
	return false
}

// add は ev のジョブを覚える。読めないと分かっているリポジトリのジョブは、問い合わせずに諦める。mu を持って呼ぶ。
func (t *Tracker) add(ev jobhook.Event, now time.Time) *entry {
	e := &entry{job: Job{
		Runner:     ev.Runner,
		Repo:       ev.Repo,
		RunID:      ev.RunID,
		RunAttempt: ev.RunAttempt,
		State:      StatePending,
	}}
	e.enter(phaseRunning, now)
	if ev.Kind == jobhook.Completed {
		e.enter(phaseFinishing, now)
	}
	if rs := t.repos[ev.Repo]; rs != nil && now.Before(rs.blockedUntil) {
		e.finish(StateUnavailable, ReasonNoAccess)
	}
	t.entries = append(t.entries, e)
	if t.attempts[e.key()] == nil {
		t.attempts[e.key()] = &attempt{}
	}
	return e
}

// supersede は、runner で実行中として追っているジョブのうち、開始がいちばん新しいもの以外を「終わった」として扱う。
// ランナーは 1 度に 1 つのジョブしか動かさないので、次の開始が来たなら前のジョブは終わっている
// (completed の hook を取りこぼした)。mu を持って呼ぶ。
func (t *Tracker) supersede(runner string, now time.Time) {
	var latest time.Time
	for _, e := range t.entries {
		if e.job.Runner == runner && e.job.HookStartedAt.After(latest) {
			latest = e.job.HookStartedAt
		}
	}
	for _, e := range t.entries {
		if e.job.Runner == runner && e.phase == phaseRunning && e.job.HookStartedAt.Before(latest) {
			e.enter(phaseFinishing, now)
		}
	}
}

// evict は、覚えているジョブが上限を超えたら古いものから忘れる。もう問い合わせないものを先に忘れる。mu を持って呼ぶ。
func (t *Tracker) evict() {
	for len(t.entries) > maxJobs {
		victim := 0
		for i, e := range t.entries {
			if e.phase == phaseFinal {
				victim = i
				break
			}
		}
		key := t.entries[victim].key()
		t.entries = slices.Delete(t.entries, victim, victim+1)
		if !slices.ContainsFunc(t.entries, func(e *entry) bool { return e.key() == key }) {
			delete(t.attempts, key)
		}
	}
}

func (e *entry) key() attemptKey {
	return attemptKey{repo: e.job.Repo, runID: e.job.RunID, attempt: e.job.RunAttempt}
}

// enter は e を phase p に移し、少し置いてから問い合わせるようにする。
func (e *entry) enter(p phase, now time.Time) {
	e.phase, e.since, e.tries, e.due = p, now, 0, now.Add(settleDelay)
}

// finish は e をこれ以上問い合わせない状態にする。
func (e *entry) finish(state State, reason Reason) {
	e.phase, e.job.State, e.job.Reason = phaseFinal, state, reason
}

// Find は、hook のイベント ev のジョブの補完の結果を返す。started でも completed でも引ける。
// 覚えていなければ ok が false になる (欠けたイベント・古くて忘れたジョブ)。
func (t *Tracker) Find(ev jobhook.Event) (job Job, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := attemptKey{repo: ev.Repo, runID: ev.RunID, attempt: ev.RunAttempt}
	for _, e := range t.entries {
		if e.job.Runner != ev.Runner || e.key() != key || ev.At.IsZero() {
			continue
		}
		at := e.job.HookStartedAt
		if ev.Kind == jobhook.Completed {
			at = e.job.HookCompletedAt
		}
		if at.Equal(ev.At) {
			return e.job, true
		}
	}
	return Job{}, false
}

// Jobs は、覚えているジョブの補完の結果をすべて返す (受けた順)。覚えておくのは新しい方から maxJobs 件まで。
func (t *Tracker) Jobs() []Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	jobs := make([]Job, len(t.entries))
	for i, e := range t.entries {
		jobs[i] = e.job
	}
	return jobs
}

// Runners は、organization から見たこのマシンのランナーの状態 (名前の順) と、それを最後に確かめられた時刻を返す。
// 1 度も確かめられていなければ checkedAt はゼロ値になる。一覧を読めない間は、最後に読めた内容のまま checkedAt が進まなくなる。
// organization に登録されていないランナーは一覧に現れない。
func (t *Tracker) Runners() (runners []Runner, checkedAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.runners), t.runnersCheckedAt
}

// Listed は、organization に登録されているこのマシンのランナーの名前 (名前の順) と、その一覧を確かめた時刻を返す。
// Runners と違い、最後まで読めた一覧 (ページの上限で打ち切らなかったもの) だけを使う。一覧に無いことを
// 「登録が無い」根拠にする側 (docs/decisions/0035) のため。最後まで読めた一覧が 1 度も無ければ checkedAt はゼロ値。
func (t *Tracker) Listed() (names []string, checkedAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.listed), t.listedAt
}

// Subscribe は、Jobs か Runners が返す値 (一覧を確かめた時刻を含む) が変わるたびに 1 つ値が届くチャネルを返す。
// 何が変わったかは載せないので、受けた側は読み直す。受け取りが遅れた分の通知は 1 つにまとまる。
// cancel を呼ぶと通知を止める (チャネルは閉じない)。
func (t *Tracker) Subscribe() (changed <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	t.mu.Lock()
	t.subs[ch] = struct{}{}
	t.mu.Unlock()
	return ch, func() {
		t.mu.Lock()
		delete(t.subs, ch)
		t.mu.Unlock()
	}
}

// notify は購読している側へ知らせる。mu を持って呼ぶ。
func (t *Tracker) notify() {
	for ch := range t.subs {
		select {
		case ch <- struct{}{}:
		default: // まだ受け取られていない通知がある。読み直せば最新が見えるので重ねない
		}
	}
}

// Run は ctx が終わるまで、時刻の来た問い合わせを行う。Observe でイベントが入ると、待ちを切り上げる。
// 戻り値は ctx の error。
func (t *Tracker) Run(ctx context.Context) error {
	for {
		d := t.Poll(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.opts.After(d):
		case <-t.wake:
		}
	}
}

// Poll は、時刻の来ている問い合わせをすべて行い、次に用事ができるまでの時間を返す。
// 失敗は結果 (Job.State・Runners の checkedAt) に映るだけで、ここからは返さない。
func (t *Tracker) Poll(ctx context.Context) time.Duration {
	t.pollMu.Lock()
	defer t.pollMu.Unlock()

	if t.runnersAreDue() {
		t.pollRunners(ctx)
	}
	for ctx.Err() == nil {
		key, ok := t.nextAttempt()
		if !ok {
			break
		}
		t.pollAttempt(ctx, key)
	}
	return t.untilNext()
}

// paused は、問い合わせを止めている間かを返す。mu を持って呼ぶ。
func (t *Tracker) paused(now time.Time) bool {
	return now.Before(t.pauseUntil)
}

func (t *Tracker) runnersAreDue() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.opts.Now()
	return !t.paused(now) && !now.Before(t.runnersDue)
}

// nextAttempt は、問い合わせる時刻の来ている試行を 1 つ返す。いくつもあれば、新しく受けたジョブのものを先にする
// (いま走っているジョブの表示を、読み直した古いジョブより先に埋める)。
func (t *Tracker) nextAttempt() (attemptKey, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.opts.Now()
	if t.paused(now) {
		return attemptKey{}, false
	}
	for _, e := range slices.Backward(t.entries) {
		if e.phase != phaseFinal && !now.Before(e.due) {
			return e.key(), true
		}
	}
	return attemptKey{}, false
}

// untilNext は、次に用事ができるまでの時間を返す。
func (t *Tracker) untilNext() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.opts.Now()
	next := t.runnersDue
	for _, e := range t.entries {
		if e.phase != phaseFinal && e.due.Before(next) {
			next = e.due
		}
	}
	if t.pauseUntil.After(next) {
		next = t.pauseUntil
	}
	return max(next.Sub(now), minDelay)
}

// pollRunners は、organization のランナーの一覧を確かめる。
func (t *Tracker) pollRunners(ctx context.Context) {
	res, err := t.client.listRunners(ctx, t.opts.Org, t.runnersETag)

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.opts.Now()
	if err != nil {
		t.runnersDue = now.Add(runnersInterval)
		if kind := t.failed(err, now); kind == errNoAccess || kind == errNotFound {
			// App の権限かインストール先の問題。人が直すまで続くので、間隔を空ける
			t.runnersDue = now.Add(runnersDeniedInterval)
		}
		return
	}
	t.succeeded(now, t.client.rate)
	if !res.notModified {
		t.runnersETag = res.etag
		runners := make([]Runner, 0, len(res.items))
		for _, r := range res.items {
			if !t.runnerName.MatchString(r.Name) {
				continue
			}
			state := RunnerIdle
			switch {
			case r.Status != "online":
				state = RunnerOffline
			case r.Busy:
				state = RunnerBusy
			}
			runners = append(runners, Runner{ID: r.ID, Name: r.Name, State: state})
		}
		slices.SortFunc(runners, func(a, b Runner) int {
			// 連番は桁数が違うことがあるので、短い名前を先にする (mac-2 を mac-10 より前に)
			if len(a.Name) != len(b.Name) {
				return len(a.Name) - len(b.Name)
			}
			if a.Name < b.Name {
				return -1
			}
			if a.Name > b.Name {
				return 1
			}
			return 0
		})
		t.runners = runners
		if !res.truncated {
			t.listed = make([]string, len(runners))
			for i, r := range runners {
				t.listed[i] = r.Name
			}
		}
	}
	// 一覧の中身が同じでも、確かめた時刻が進んだことを知らせる (受けた側は、一覧がまだ新しいと分かる)
	t.runnersCheckedAt = now
	// 304 は ETag を付けて尋ねたときだけ返る。ETag は 1 ページに収まった (最後まで読めた) 一覧にしか付けない
	if !res.truncated {
		t.listedAt = now
	}
	t.notify()
	t.runnersDue = now.Add(t.runnersDelay())
}

// runnersDelay は、次にランナーの一覧を確かめるまでの時間を返す。
// busy なのに hook で開始を拾えていないランナーがある間は、hook が届いていないとみて間隔を詰める。mu を持って呼ぶ。
func (t *Tracker) runnersDelay() time.Duration {
	for _, r := range t.runners {
		if r.State != RunnerBusy {
			continue
		}
		known := slices.ContainsFunc(t.entries, func(e *entry) bool {
			return e.phase == phaseRunning && e.job.Runner == r.Name
		})
		if !known {
			return runnersBusyInterval
		}
	}
	return runnersInterval
}

// pollAttempt は、1 つの試行のジョブを取り、その試行で追っているジョブすべてに当てる。
func (t *Tracker) pollAttempt(ctx context.Context, key attemptKey) {
	t.mu.Lock()
	a := t.attempts[key]
	etag := ""
	if a != nil {
		etag = a.etag
	}
	t.mu.Unlock()
	if a == nil {
		return
	}
	res, err := t.client.listJobs(ctx, key, etag)

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.opts.Now()
	a = t.attempts[key]
	if a == nil {
		return // 問い合わせの間に忘れた
	}
	// all はこの試行のジョブすべて、mine はそのうちまだ問い合わせるもの
	var all, mine []*entry
	for _, e := range t.entries {
		if e.key() != key {
			continue
		}
		all = append(all, e)
		if e.phase != phaseFinal {
			mine = append(mine, e)
		}
	}
	before := make([]Job, len(mine))
	for i, e := range mine {
		before[i] = e.job
	}
	defer func() {
		for i, e := range mine {
			if e.job != before[i] {
				t.notify()
				return
			}
		}
	}()

	if err != nil {
		rs := t.repo(key.repo, now)
		switch kind := t.failed(err, now); {
		case kind == errRateLimit || kind == errAuth:
			// 止めている間は問い合わせないので、時刻も回数もそのままにする
		case kind == errNoAccess || (kind == errNotFound && !rs.ok):
			// App がこのリポジトリを読めない。同じリポジトリのジョブごと諦め、しばらく問い合わせない
			rs.blockedUntil = now.Add(negativeTTL)
			for _, e := range t.entries {
				if e.phase != phaseFinal && e.job.Repo == key.repo {
					e.finish(StateUnavailable, ReasonNoAccess)
				}
			}
		case kind == errNotFound:
			// 読めていたリポジトリで run が見つからない。この試行だけを諦める。
			// App が外されたのかもしれないので「読めた」は取り消し、次も見つからなければリポジトリごと止める
			rs.ok = false
			for _, e := range mine {
				e.finish(StateUnavailable, ReasonNotFound)
			}
		default:
			for _, e := range mine {
				e.reschedule(now)
			}
		}
		return
	}
	t.succeeded(now, t.client.rate)
	t.repo(key.repo, now).ok = true
	if !res.notModified {
		a.etag, a.jobs = res.etag, res.items
	}
	assign(all, a.jobs)
	for _, e := range mine {
		e.reschedule(now)
	}
}

// reschedule は、問い合わせた結果を受けて、e を終わらせるか次の時刻を決める。
func (e *entry) reschedule(now time.Time) {
	if e.job.Status == "completed" && e.job.Conclusion != "" {
		e.finish(StateDone, "")
		return
	}
	if now.Before(e.due) {
		return // 同じ試行のほかのジョブのついでに見ただけ
	}
	e.tries++
	waited := now.Sub(e.since)
	switch {
	case e.phase == phaseFinishing && waited >= giveUpAfter:
		e.finish(StateUnavailable, ReasonTimeout)
	case e.phase == phaseRunning && now.Sub(e.job.HookStartedAt) > maxJobAge:
		e.finish(StateUnavailable, ReasonTimeout)
	case e.phase == phaseRunning && (e.job.ID != 0 || waited >= giveUpAfter):
		// ジョブ名と URL は取れた (か、取れそうにない)。あとは completed の hook を待ち、ときどき確かめ直す
		e.due = now.Add(recheckInterval)
	case e.tries <= len(retryDelays):
		e.due = now.Add(retryDelays[e.tries-1])
	default:
		e.due = now.Add(maxRetryDelay)
	}
}

// repo は、リポジトリについて覚えていることを返す (無ければ作る)。mu を持って呼ぶ。
func (t *Tracker) repo(name string, now time.Time) *repoState {
	rs := t.repos[name]
	if rs == nil {
		if len(t.repos) >= maxRepos {
			// いちばん長く触っていないものを忘れる。忘れても、次のジョブで 1 回問い合わせ直すだけ
			oldest := ""
			for n, s := range t.repos {
				if oldest == "" || s.touched.Before(t.repos[oldest].touched) {
					oldest = n
				}
			}
			delete(t.repos, oldest)
		}
		rs = &repoState{}
		t.repos[name] = rs
	}
	rs.touched = now
	return rs
}

// succeeded は、応答を受け取れたときの後始末をする。残りが少なければ、戻る時刻まで問い合わせを止める。mu を持って呼ぶ。
func (t *apiPause) succeeded(now time.Time, r rateInfo) {
	t.rateLimitStreak = 0
	if r.ok && r.remaining <= r.limit/reserveDivisor && r.reset.After(now) {
		t.pause(r.reset, now)
	}
}

// failed は、失敗の種類を返す。レート制限と 401 では、問い合わせを止める。mu を持って呼ぶ。
func (t *apiPause) failed(err error, now time.Time) errKind {
	var ae *apiError
	if !errors.As(err, &ae) {
		return errTemporary
	}
	switch ae.kind {
	case errRateLimit:
		until := ae.retryAt
		if !until.After(now) {
			// 戻る時刻が分からない。1 分から始めて、続いたら倍にする (GitHub の文書の指示)
			until = now.Add(min(rateLimitPause<<min(t.rateLimitStreak, 10), maxPause))
			t.rateLimitStreak++
		}
		t.pause(until, now)
	case errAuth:
		t.pause(now.Add(authPause), now)
	}
	return ae.kind
}

// pause は、until まで問い合わせを止める。mu を持って呼ぶ。
func (t *apiPause) pause(until, now time.Time) {
	// 応答の値がおかしくても、上限より長くは止めない
	if limit := now.Add(maxPause); until.After(limit) {
		until = limit
	}
	if until.After(t.pauseUntil) {
		t.pauseUntil = until
	}
}

// Package configsync は、設定リポジトリ (docs/design/config-repo.md) を GitHub から取りに行き、
// 検証を通ったリビジョンを last-known-good としてディスクに保つ (docs/decisions/0003・0021)。
//
// 1 周期でやることは次のとおり。git は使わず、GitHub の REST API だけを呼ぶ。
//
//  1. ブランチの先頭のコミットを conditional request (ETag) で確かめる。変わっていなければ 304 で終わる
//  2. 変わっていたら、そのコミットの tarball を 1 回だけ取り、一時ディレクトリへ展開する
//  3. 展開したものを config.Load と同じ検査にかけ、通ったら rename で差し替える
//
// ランナーの構成を揃えること (リコンサイル) と、状態を表示側へ配ることは、このパッケージの外で行う。
// 外へ見せるのは「いま有効な設定 (Current)・同期の状態 (Status)・変わったことの通知 (Subscribe)」だけ。
package configsync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/ghauth"
)

const (
	// DefaultDir は last-known-good の既定の置き場。/var/pochi の下の、`_pochi` だけが入れる (0700) ディレクトリ
	// (置き場の正本は docs/decisions/0017。import ではつながず、値をそろえる)。
	DefaultDir = "/var/pochi/config"
	// DefaultBranch は Options.Branch を省いたときに見るブランチ。
	DefaultBranch = "main"

	// requestTimeout は既定の HTTP クライアントが 1 リクエストを打ち切るまでの時間。tarball の取得を含む。
	requestTimeout = 5 * time.Minute
	// maxBackoff は、レート制限を受けたときに次の確認を遅らせる幅の上限。
	// GitHub の制限は長くても 1 時間で戻るので、応答の値がおかしくてもそれより長くは待たない。
	maxBackoff = time.Hour
)

// State は同期の状態。値は snapshot の sync.status に載る文字列そのもの (docs/design/state-protocol.md)。
type State string

const (
	// StateOK は、有効な設定があり、反映できていないコミットも無い状態。
	StateOK State = "ok"
	// StateSyncing は、新しいコミットを取得・検証している間と、まだ 1 度も設定を取れていない間の状態。
	StateSyncing State = "syncing"
	// StateError は、設定を反映できず last-known-good (無ければ設定なし) で動いている状態。
	StateError State = "error"
)

// FailureKind は失敗の種類。待てば直るのか、人が直す必要があるのかを分ける。
type FailureKind string

const (
	// FailureInvalid は、取得したコミットの中身が検査を通らなかった (設定が壊れている)。
	// 設定リポジトリに直したコミットが入るまで続く。
	FailureInvalid FailureKind = "invalid"
	// FailureAccess は、設定リポジトリを読めなかった (認証の失敗・権限不足・リポジトリやブランチが無い)。
	// マシン側の設定か GitHub App のインストール先を直すまで続く。
	FailureAccess FailureKind = "access"
	// FailureTemporary は、ネットワークや GitHub の一時的な失敗 (接続できない・5xx・レート制限)。
	// 設定が壊れているわけではないので、State は変えずに次の周期でやり直す。
	FailureTemporary FailureKind = "temporary"
)

// Failure は 1 回の失敗の中身。
type Failure struct {
	// Kind は失敗の種類。
	Kind FailureKind
	// Revision は検査を通らなかったコミットの SHA。Kind が FailureInvalid のときと、
	// コミットが分かったあとで取得に失敗したときに入る。
	Revision string
	// Message は人が読む説明。トークンや、一時的な取得先の URL は入れない。
	Message string
	// Problems は設定の問題の一覧 (config.Load が返したもの)。展開の段階で弾いたときは空。
	Problems config.Problems
	// At は失敗した時刻。
	At time.Time
}

// Error は失敗を 1 行で表す。
func (f *Failure) Error() string {
	if f.Revision != "" {
		return fmt.Sprintf("configsync: %s (コミット %s)", f.Message, f.Revision)
	}
	return "configsync: " + f.Message
}

// Status は同期の状態。snapshot の sync に写すのは呼ぶ側 (#15) が行う。
type Status struct {
	// State は ok / syncing / error。
	State State
	// Revision はいま有効な設定のコミットの SHA。まだ無ければ空。
	Revision string
	// CheckedAt は、GitHub に先頭のコミットを最後に確かめられた時刻 (200 か 304 を受けた時刻)。
	// 起動してから 1 度も確かめられていなければゼロ値。
	CheckedAt time.Time
	// Failure は State が error である理由 (Kind は FailureInvalid か FailureAccess)。error でなければ nil。
	Failure *Failure
	// Temporary は、直近の周期が一時的な失敗で終わったときの中身。次に成功すると nil に戻る。
	// State には影響しない (CheckedAt が古くなることで、確かめられていない長さが分かる)。
	Temporary *Failure
}

// Revision は、検証を通って有効になっている設定リポジトリの 1 リビジョン。
type Revision struct {
	// SHA はコミットの SHA。
	SHA string
	// Config は pochi.yaml の中身。複数の読み手で共有するので書き換えない。
	Config *config.Config
	// Dir は展開済みのリビジョンの根 (直下に pochi.yaml と display/)。
	// 次のリビジョンに替わったあとも、その次に替わるまでは消さない (配信中の読み出しが途中で切れないようにする)。
	Dir string
}

// Options は Syncer の設定。
type Options struct {
	// Owner と Repo は設定リポジトリ (owner/repo)。
	Owner, Repo string
	// Branch は見るブランチ。空なら DefaultBranch。
	Branch string
	// Tokens は GitHub API に渡すトークンの取得元。
	Tokens ghauth.TokenSource
	// Dir は last-known-good の置き場。空なら DefaultDir。このディレクトリを使うプロセスは 1 つだけにする。
	Dir string
	// BaseURL は GitHub API のベース URL。空なら ghauth.DefaultBaseURL。
	BaseURL string
	// HTTPClient はリクエストに使うクライアント。nil なら 5 分で打ち切るクライアント。
	// リダイレクトは Syncer が自分でたどるので、CheckRedirect は使われない。
	HTTPClient *http.Client
	// Interval は、有効な設定がまだ無いときの確認の間隔。0 なら config.DefaultSyncInterval。
	// 有効な設定があるときは、その sync.interval に従う。
	Interval time.Duration
	// Limits は tarball の展開の上限。ゼロ値の項目には既定値が入る。
	Limits Limits
	// Accept は、検査を通った設定を有効にする前に呼ぶ、呼ぶ側の検査 (別のマシンの設定を弾くなど)。
	// 誤りを返した設定は、検査を通らない設定と同じに扱う (FailureInvalid。保存せず、last-known-good を保つ)。
	// 保存済みの last-known-good も、起動時にこれを通す。nil なら何も弾かない。
	Accept func(*config.Config) error
	// Now は現在時刻を返す。nil なら time.Now。
	Now func() time.Time
	// After は d だけ待つためのチャネルを返す。nil なら time.After。テストで実時間を待たないために差し替える。
	After func(d time.Duration) <-chan time.Time
}

// Syncer は設定リポジトリを定期的に取りに行く。メソッドは並行に呼んでよい。
type Syncer struct {
	opts   Options
	client *client
	store  *store

	// syncMu は Sync を 1 つずつに直列化する。
	syncMu sync.Mutex

	// 以下は Sync だけが触る (syncMu で守る)
	etag    string // 先頭のコミットを最後まで処理し終えたときの ETag。次の確認の If-None-Match に載せる
	badSHA  string // 検査を通らなかった先頭のコミット。同じコミットを取り直さないために覚えておく
	holdDir string // 1 つ前のリビジョンのディレクトリ。次に替わるまで残す

	mu        sync.Mutex
	current   *Revision
	syncing   bool
	checkedAt time.Time
	failure   *Failure
	temporary *Failure
	notBefore time.Time // レート制限を受けたとき、これより前には確かめない
	subs      map[chan struct{}]struct{}
}

// New は Syncer を作る。Dir に保存済みの last-known-good があれば読み込み、それを有効な設定として始める。
// GitHub へはまだ問い合わせない。保存済みのものが読めない・検査を通らないときは、設定なしで始める
// (次の Sync が取り直す)。
func New(opts Options) (*Syncer, error) {
	if opts.Tokens == nil {
		return nil, errors.New("configsync: トークンの取得元が無い")
	}
	if opts.Branch == "" {
		opts.Branch = DefaultBranch
	}
	if err := CheckTarget(opts.Owner, opts.Repo, opts.Branch); err != nil {
		return nil, err
	}
	if opts.Dir == "" {
		opts.Dir = DefaultDir
	}
	if opts.BaseURL == "" {
		opts.BaseURL = ghauth.DefaultBaseURL
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: requestTimeout}
	}
	if opts.Interval <= 0 {
		opts.Interval = config.DefaultSyncInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.After == nil {
		opts.After = time.After
	}
	opts.Limits = opts.Limits.withDefaults()

	st, err := openStore(opts.Dir)
	if err != nil {
		return nil, err
	}
	s := &Syncer{
		opts:   opts,
		client: newClient(opts),
		store:  st,
		subs:   make(map[chan struct{}]struct{}),
	}
	if rev := st.load(); rev != nil && s.accept(rev.Config) == nil {
		// 断られたもの (Accept を足す前に保存した、別のマシンの設定など) は使わず、下の prune で消す
		s.current = rev
	}
	// 前回の途中で残ったものを片付ける。失敗しても動作には響かない (次の差し替えでまた試す)
	keep := ""
	if s.current != nil {
		keep = s.current.SHA
	}
	st.prune(keep)
	return s, nil
}

// Current はいま有効な設定を返す。まだ 1 度も検査を通った設定が無ければ ok が false になる。
func (s *Syncer) Current() (rev Revision, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return Revision{}, false
	}
	return *s.current, true
}

// Status は同期の状態を返す。
func (s *Syncer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{CheckedAt: s.checkedAt}
	if s.current != nil {
		st.Revision = s.current.SHA
	}
	if s.failure != nil {
		f := *s.failure
		st.Failure = &f
	}
	if s.temporary != nil {
		f := *s.temporary
		st.Temporary = &f
	}
	switch {
	case s.syncing:
		st.State = StateSyncing
	case s.failure != nil:
		st.State = StateError
	case s.current == nil:
		st.State = StateSyncing
	default:
		st.State = StateOK
	}
	return st
}

// Subscribe は、有効な設定か同期の状態が変わるたびに 1 つ値が届くチャネルを返す。
// 何が変わったかは載せないので、受けた側は Current と Status を読み直す。受け取りが遅れた分の通知は 1 つにまとまる。
// cancel を呼ぶと通知を止める (チャネルは閉じない)。
func (s *Syncer) Subscribe() (changed <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

// update は mu を持って状態を書き換え、購読している側へ知らせる。
func (s *Syncer) update(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default: // まだ受け取られていない通知がある。読み直せば最新が見えるので重ねない
		}
	}
}

// Run は ctx が終わるまで、設定を定期的に取りに行く。最初の 1 回はすぐに行う。
// 間隔は有効な設定の sync.interval (無ければ Options.Interval)。戻り値は ctx の error。
func (s *Syncer) Run(ctx context.Context) error {
	for {
		// 失敗は Status に残り、次の周期でやり直すので、ここでは見ない
		_ = s.Sync(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.opts.After(s.delay()):
		}
	}
}

// delay は次の確認までの時間を返す。
func (s *Syncer) delay() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.opts.Interval
	if s.current != nil && s.current.Config.Sync.Interval > 0 {
		d = s.current.Config.Sync.Interval
	}
	// レート制限を受けていたら、戻る時刻までは確かめない
	if wait := s.notBefore.Sub(s.opts.Now()); wait > d {
		d = min(wait, maxBackoff)
	}
	return d
}

// Sync は 1 周期分を行う。先頭のコミットを確かめ、変わっていれば取得・検証して差し替える。
// 失敗したときは *Failure を返す (同じ内容が Status にも残る)。有効な設定は、失敗しても前のまま変わらない。
func (s *Syncer) Sync(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	head, err := s.client.head(ctx, s.etag)
	if err != nil {
		return s.fail(ctx, "", err)
	}
	now := s.opts.Now()
	if head.notModified {
		// 前に最後まで処理したコミットのまま。検査を通らなかったコミットが先頭なら、error のままにする
		// (読めない失敗のあとは ETag を捨てているので、ここへ来るときの失敗は FailureInvalid だけ)
		s.update(func() {
			s.checkedAt = now
			s.temporary = nil
			s.notBefore = time.Time{}
		})
		return s.sticky()
	}

	cur, _ := s.Current()
	switch head.sha {
	case cur.SHA:
		// 先頭がいまの設定と同じ (起動直後の最初の確認か、壊れたコミットが取り消されて元へ戻った)
		s.etag, s.badSHA = head.etag, ""
		s.update(func() {
			s.checkedAt = now
			s.failure, s.temporary = nil, nil
			s.notBefore = time.Time{}
		})
		return nil
	case s.badSHA:
		// 検査を通らなかったコミットのまま (ETag だけが変わった)。取り直しても結果は同じ
		s.etag = head.etag
		s.update(func() {
			s.checkedAt = now
			s.temporary = nil
			s.notBefore = time.Time{}
		})
		return s.sticky()
	}

	s.update(func() {
		s.checkedAt = now
		s.syncing = true
		s.notBefore = time.Time{}
	})
	rev, err := s.fetch(ctx, head.sha)
	if err != nil {
		var se *syncError
		if errors.As(err, &se) && se.kind == FailureInvalid {
			// このコミットは何度取り直しても通らない。ETag を覚え、次に先頭が変わるまで取りに行かない
			s.etag, s.badSHA = head.etag, head.sha
		}
		return s.fail(ctx, head.sha, err)
	}

	prev := cur.Dir
	s.etag, s.badSHA = head.etag, ""
	s.update(func() {
		s.current = rev
		s.syncing = false
		s.failure, s.temporary = nil, nil
	})
	// 1 つ前のリビジョンは、配信中の読み出しのために次の差し替えまで残す。それより前のものを消す
	if s.holdDir != "" && s.holdDir != rev.Dir {
		s.store.remove(s.holdDir)
	}
	s.holdDir = prev
	return nil
}

// fetch はコミット sha の tarball を取り、展開して検査し、通れば last-known-good として保存する。
func (s *Syncer) fetch(ctx context.Context, sha string) (*Revision, error) {
	body, err := s.client.tarball(ctx, sha)
	if err != nil {
		return nil, err
	}
	defer body.Close()

	tmp, err := s.store.incoming()
	if err != nil {
		return nil, err
	}
	// 保存まで進めば tmp は rename で無くなっている。途中で抜けたときだけ消える
	defer s.store.remove(tmp)

	if err := extract(body, tmp, s.opts.Limits); err != nil {
		return nil, err
	}
	cfg, err := config.LoadDir(tmp)
	if err != nil {
		var problems config.Problems
		if errors.As(err, &problems) {
			return nil, &syncError{kind: FailureInvalid, message: "設定が検査を通らない: " + problems.Error(), problems: problems}
		}
		return nil, fmt.Errorf("展開した設定を読めない: %w", err)
	}
	if err := s.accept(cfg); err != nil {
		return nil, &syncError{kind: FailureInvalid, message: "このマシンでは使えない設定: " + err.Error()}
	}
	dir, err := s.store.commit(tmp, sha)
	if err != nil {
		return nil, err
	}
	return &Revision{SHA: sha, Config: cfg, Dir: dir}, nil
}

// accept は Options.Accept を呼ぶ (nil なら何も弾かない)。
func (s *Syncer) accept(cfg *config.Config) error {
	if s.opts.Accept == nil {
		return nil
	}
	return s.opts.Accept(cfg)
}

// fail は失敗を Status に残し、*Failure を返す。sha は、分かっていれば失敗したコミット。
func (s *Syncer) fail(ctx context.Context, sha string, err error) error {
	if ctx.Err() != nil {
		// 止められただけなので、失敗としては残さない
		s.update(func() { s.syncing = false })
		return ctx.Err()
	}
	f := &Failure{Kind: FailureTemporary, Revision: sha, Message: err.Error(), At: s.opts.Now()}
	var retryAt time.Time
	var se *syncError
	if errors.As(err, &se) {
		f.Kind, f.Message, f.Problems = se.kind, se.message, se.problems
		retryAt = se.retryAt
	}
	if f.Kind == FailureAccess {
		// 読めるようになったら、先頭のコミットを 304 で済ませずに確かめ直す
		// (覚えている ETag のコミットへ先頭が戻っても、読めなかった間の失敗を黙って消さない)
		s.etag, s.badSHA = "", ""
	}
	s.update(func() {
		s.syncing = false
		if f.Kind == FailureTemporary {
			s.temporary = f
			if !retryAt.IsZero() {
				s.notBefore = retryAt
			}
			return
		}
		s.failure, s.temporary = f, nil
	})
	return f
}

// sticky は、State を error にしている失敗を error として返す (無ければ nil)。
func (s *Syncer) sticky() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure == nil {
		return nil
	}
	f := *s.failure
	return &f
}

// syncError は、種類の分かっている失敗。これに包まれていない error は一時的な失敗として扱う。
type syncError struct {
	kind     FailureKind
	message  string
	problems config.Problems
	// retryAt は、レート制限が戻る時刻 (分かるときだけ)。
	retryAt time.Time
}

func (e *syncError) Error() string { return e.message }

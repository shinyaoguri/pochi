package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// authRetryInterval は、トークンの取得元を作れなかったあと、作り直すまでに空ける時間。
// 取得元は設定の pull・API の補完・ランナーの登録が別々に呼ぶので、失敗している間に呼ばれるたびに
// GitHub へ問い合わせないようにする。
const authRetryInterval = 30 * time.Second

// machineAuth は、マシン側の設定と秘密鍵から作るトークンの取得元を、最初に要るときまで作らずにおく ghauth.TokenSource。
//
// 取得元を作るには、秘密鍵を読み、App の JWT でインストール ID を引く必要がある (machineTokens)。
// 起動した時点では、どちらもできないことがある (鍵がまだ無い・ネットワークがまだ上がっていない)。
// そこで起動時には作らず、Token が呼ばれたときに作り、作れなければ誤りを返して次の機会にやり直す。
// エージェントは、その間も hook と負荷を配り続ける (docs/decisions/0026)。
type machineAuth struct {
	// open はトークンの取得元を作る (machineTokens を呼ぶ)。
	open func(ctx context.Context) (ghauth.TokenSource, error)
	// checkKey は、秘密鍵を読めるかだけを確かめる。open が失敗した理由が鍵の側にあるかを見分けるのに使う。
	checkKey func() error
	now      func() time.Time
	// report は失敗を記録する (nil を渡すと、失敗が止んだことになる)。
	report func(err error)

	// changed には、Blocked の答えが変わったかもしれないときに 1 つ値が届く。
	changed chan struct{}

	// blocked は mu の外から読む (mu は GitHub への問い合わせの間も持つので、状態を読む側を待たせない)。
	blocked atomic.Bool

	mu      sync.Mutex
	src     ghauth.TokenSource
	err     error
	retryAt time.Time
}

func newMachineAuth(open func(ctx context.Context) (ghauth.TokenSource, error), checkKey func() error,
	now func() time.Time, report func(err error)) *machineAuth {
	return &machineAuth{open: open, checkKey: checkKey, now: now, report: report, changed: make(chan struct{}, 1)}
}

// Token は ghauth.TokenSource の実装。
//
// 取得元が「インストール ID のインストールが無い」と返したら、App を入れ直してインストール ID が替わったものとみて、
// 取得元を捨てて 1 度だけその場で作り直す (インストール ID を引き直す)。入っていなければ、作り直しが
// ghauth.ErrNotInstalled を返して Blocked になる。「JWT が通らない」(鍵が App のものでない等) なら、取得元を捨てて Blocked にし、
// authRetryInterval ごとに作り直しを試みる (鍵が直れば戻る)。
func (a *machineAuth) Token(ctx context.Context) (string, error) {
	for retried := false; ; retried = true {
		src, err := a.source(ctx)
		if err != nil {
			return "", err
		}
		token, err := src.Token(ctx)
		if err == nil {
			return token, nil
		}
		if !a.discard(src, err, retried) {
			return "", err
		}
	}
}

// discard は、取得元 src が返した誤り err が、取得元を作り直さないと直らないものなら src を捨てる。
// その場で作り直してよければ true を返す。retried は、この呼び出しですでに 1 度作り直したか。
func (a *machineAuth) discard(src ghauth.TokenSource, err error, retried bool) bool {
	unauthorized := errors.Is(err, ghauth.ErrUnauthorized)
	if !unauthorized && !errors.Is(err, ghauth.ErrInstallationNotFound) {
		// GitHub に届かない・5xx など。取得元はそのままで、次の呼び出しでやり直す
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.src != src {
		// 並行した呼び出しが、もう作り直した
		return !unauthorized && !retried
	}
	a.src = nil
	a.report(err)
	if !unauthorized && !retried {
		a.err = nil
		return true
	}
	// 作り直しても直らなかった (か、待っても直らない)。間隔を空けて作り直す
	a.err, a.retryAt = err, a.now().Add(authRetryInterval)
	a.setBlocked(unauthorized)
	return false
}

// Reject は ghauth.Rejecter の実装。いまの取得元へ渡す (App を入れ直すとトークンが失効するので、取得元に取り直させる。
// 取り直すと古いインストール ID で ghauth.ErrInstallationNotFound になり、Token が取得元を作り直す)。
func (a *machineAuth) Reject(token string) {
	a.mu.Lock()
	src := a.src
	a.mu.Unlock()
	if src != nil {
		if r, ok := src.(ghauth.Rejecter); ok {
			r.Reject(token)
		}
	}
}

// source は取得元を返す。まだ無ければ作る。作れなかったあと authRetryInterval の間は、作り直さずに同じ誤りを返す。
func (a *machineAuth) source(ctx context.Context) (ghauth.TokenSource, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.src != nil {
		return a.src, nil
	}
	if a.err != nil && a.now().Before(a.retryAt) {
		return nil, a.err
	}
	src, err := a.open(ctx)
	if err != nil {
		if ctx.Err() != nil {
			// 終わる途中で打ち切られただけ。失敗として覚えない
			return nil, err
		}
		// 待っても直らないのは、鍵を読めないとき・GitHub が鍵を受け付けないとき・App が organization に入っていないとき。
		// それ以外 (GitHub に届かない・5xx など) は、待てば直るものとして扱う
		blocked := errors.Is(err, ghauth.ErrNotInstalled) || errors.Is(err, ghauth.ErrUnauthorized) || a.checkKey() != nil
		a.err, a.retryAt = err, a.now().Add(authRetryInterval)
		a.setBlocked(blocked)
		a.report(err)
		return nil, err
	}
	a.src, a.err = src, nil
	a.setBlocked(false)
	a.report(nil)
	return src, nil
}

// setBlocked は blocked を入れ替え、変わったら知らせる。
func (a *machineAuth) setBlocked(blocked bool) {
	if a.blocked.Swap(blocked) == blocked {
		return
	}
	select {
	case a.changed <- struct{}{}:
	default: // まだ受け取られていない知らせがある。読み直せば最新が見える
	}
}

// Blocked は、人が直すまでトークンを取れない状態か (鍵を読めない・GitHub が鍵を受け付けない・App が organization に入っていない) を返す。
func (a *machineAuth) Blocked() bool {
	return a.blocked.Load()
}

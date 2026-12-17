// Package peers は、閲覧のトークンを共有する同じネットワークの pochi (仲間) の名簿を持ち、仲間の状態を読み続ける
// (docs/decisions/0064)。
//
// 仲間の別の端末向けの待ち受け (internal/server の lan.go) へ、ブラウザと同じく POST /login で入り、/v1/events を読む。
// そのとき自分のマシン ID と待ち受けのポートを名乗るので (protocol.PeerIDHeader)、読まれた側もこちらを見つけてつなぎ返す。
// 名簿は /v1/peers で配り合う。仲間へ書き込む口は無い。
//
// 名簿に載せるのは、こちらのトークンで入れて、/v1/events の snapshot のマシン ID が名乗りと合った相手だけ。
// トークンが合わない相手は外し、つながらない相手は ForgetAfter のあいだ「つながらない」として残す。
//
// HTTP サーバーも閲覧のトークンの置き場も知らない。トークンは Options.Token で受け取り、名簿は Options.File に残す。
package peers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

const (
	// MaxPeers は、名簿に載せる仲間の数の上限 (自分を除く)。一覧に並ぶのは、自分を含めて MaxPeers+1 台まで。
	MaxPeers = 15
	// ForgetAfter は、つながらない仲間を名簿から外すまでの長さ。
	ForgetAfter = 7 * 24 * time.Hour
	// forgetGrace は、起動してから仲間を忘れ始めるまでの長さ。全員が長く止まっていたあとでも、名簿の全員へつなぎ直せるように。
	forgetGrace = time.Hour

	// maxBody は、/v1/state と /v1/peers の本文と、SSE の 1 行の長さの上限。snapshot は 1 台分なので十分に小さい。
	maxBody = 1 << 20
	// maxMachineID は、名乗りを受け付けるマシン ID の長さの上限 (internal/config の MaxIDLength より長めにとる)。
	maxMachineID = 64
)

// machineIDPattern は、名乗りを受け付けるマシン ID の形 (internal/config の idPattern と同じ規則)。
var machineIDPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// timing は、待つ長さ。テストが縮める。
type timing struct {
	// retryMin・retryMax は、仲間につなぎ直すまでの待ち時間 (失敗のたびに倍にする)。
	retryMin, retryMax time.Duration
	// idle は、仲間の SSE が何も送ってこないまま切るまでの長さ (keep-alive は 15 秒ごと)。
	idle time.Duration
	// gossip は、つながっている仲間の名簿を読み直す間隔。
	gossip time.Duration
	// tick は、トークンの作り直しを確かめ、忘れる仲間を外し、名簿を残す間隔。
	tick time.Duration
	// request は、login・/v1/state・/v1/peers の 1 回の上限。
	request time.Duration
	// cooldown は、名乗りや名簿で知った同じ相手を、確かめ直すまでに空ける長さ。
	cooldown time.Duration
	// saveSeen は、つながっている仲間の「最後につながった時刻」を、ファイルに書き直す間隔。
	saveSeen time.Duration
	// display は、仲間の display/ のファイル 1 つを中継し終えるまでの上限 (internal/server が送り切る上限と同じ)。
	display time.Duration
}

var defaultTiming = timing{
	retryMin: time.Second, retryMax: time.Minute, idle: 45 * time.Second, gossip: time.Minute,
	tick: 5 * time.Second, request: 10 * time.Second, cooldown: 30 * time.Second, saveSeen: time.Hour, display: time.Minute,
}

// Options は Manager の設定。
type Options struct {
	// SelfID は自分のマシン ID。名乗りに使い、名簿には載せない。必須。
	SelfID string
	// Port は、自分の別の端末向けの待ち受けのポート。名乗りに使う。必須。
	Port int
	// Token は、いまの閲覧のトークンを返す。仲間へ入るときに使う。空文字列なら入らない。必須。
	Token func() string
	// File は名簿を残すファイル。空なら残さない (起こし直すと、名簿は空から始まる)。
	File string
	// Transport は仲間への HTTP。nil なら、プロキシを使わない既定のもの。
	Transport http.RoundTripper
	// Now は時計。nil なら time.Now。
	Now func() time.Time
	// Logf は、仲間が増えた・減ったなどを記録する。nil なら記録しない。
	Logf func(format string, args ...any)
}

// Manager は名簿と、仲間ごとの購読を持つ。複数のゴルーチンから使える。
type Manager struct {
	opts   Options
	t      timing
	client *http.Client // Jar を持たない。仲間ごとの client はこれを写して作る

	mu      sync.Mutex
	ctx     context.Context // Run の文脈。Run の前は nil
	peers   map[string]*peer
	tried   map[string]time.Time // 確かめた相手 (ID と URL) と、その時刻
	subs    map[chan struct{}]struct{}
	token   string // 名簿を作ったときのトークン
	started time.Time
	dirty   bool // 名簿をファイルに書き直す
	full    bool // 上限で断ったことを記録した
}

// peer は名簿の仲間 1 台。フィールドは Manager.mu を持って読み書きする。
type peer struct {
	id, url string
	// known は、確かめ済みか (この起動でつながったか、名簿のファイルにあった)。確かめていない相手は、1 度だけつなぎ、
	// 確かめられなければ外す。一覧と /v1/peers には、確かめ済みのものだけを出す。
	known     bool
	connected bool
	lastSeen  time.Time // 最後につながっていた時刻
	savedSeen time.Time // ファイルに書いた lastSeen
	snapshot  json.RawMessage
	client    *http.Client
	cancel    context.CancelFunc
	kick      chan struct{} // つなぎ直しの待ちを打ち切る
}

// New は Manager を作る。動かすのは Run。
func New(opts Options) (*Manager, error) {
	if !validID(opts.SelfID) {
		return nil, fmt.Errorf("peers: 自分のマシン ID %q が正しくない", opts.SelfID)
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("peers: ポート %d が正しくない", opts.Port)
	}
	if opts.Token == nil {
		return nil, errors.New("peers: Token が無い")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.Transport == nil {
		opts.Transport = newTransport()
	}
	return &Manager{
		opts: opts, t: defaultTiming,
		client: &http.Client{
			Transport: opts.Transport,
			// 仲間が別のところへ送ろうとしても追わない
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		peers: map[string]*peer{}, tried: map[string]time.Time{}, subs: map[chan struct{}]struct{}{},
	}, nil
}

// newTransport は、仲間へつなぐための HTTP。環境変数のプロキシを使わない (仲間は同じネットワークにいる)。
func newTransport() *http.Transport {
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
	}
}

func validID(id string) bool {
	return len(id) <= maxMachineID && machineIDPattern.MatchString(id)
}

// Run は、名簿のファイルを読んで全員へつなぎ、ctx が終わるまで名簿の面倒を見る。終わるときに名簿を残す。
func (m *Manager) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m.mu.Lock()
	m.ctx = ctx
	m.started = m.opts.Now()
	m.token = m.opts.Token()
	m.mu.Unlock()
	if m.opts.File != "" {
		entries, err := Load(m.opts.File)
		if err != nil {
			m.opts.Logf("仲間の名簿を読めません。名乗りと名簿の交換で探し直します: %v", err)
		}
		for _, e := range entries {
			m.add(e.ID, e.URL, true, e.LastSeen)
		}
	}

	ticker := time.NewTicker(m.t.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			m.save()
			m.mu.Unlock()
			return
		case <-ticker.C:
			m.housekeep()
		}
	}
}

// housekeep は、トークンの作り直しを確かめ、長くつながらない仲間を忘れ、名簿をファイルに残す。
func (m *Manager) housekeep() {
	token := m.opts.Token()
	now := m.opts.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case token == "":
		// 読めないだけかもしれない。名簿は残し、仲間へは入れないまま待つ
	case m.token == "":
		m.token = token
	case token != m.token:
		// 作り直したら、この Mac は仲間から外れる (仲間はもう入れず、こちらも入れない)
		m.token = token
		if len(m.peers) > 0 {
			m.opts.Logf("閲覧のトークンが変わったので、仲間 %d 台を名簿から外しました", len(m.peers))
		}
		for id := range m.peers {
			m.removeLocked(id)
		}
	}
	for id, p := range m.peers {
		if !p.connected && p.known && now.Sub(m.started) >= forgetGrace && now.Sub(p.lastSeen) >= ForgetAfter {
			m.opts.Logf("仲間 %s に %v つながらないので、名簿から外しました", id, ForgetAfter)
			m.removeLocked(id)
		}
		if p.connected && now.Sub(p.savedSeen) >= m.t.saveSeen {
			m.dirty = true
		}
	}
	m.save()
}

// save は、名簿が変わっていればファイルに書く。mu を持って呼ぶ。
func (m *Manager) save() {
	if !m.dirty || m.opts.File == "" {
		return
	}
	entries := []Entry{}
	for _, p := range m.peers {
		if p.known {
			entries = append(entries, Entry{ID: p.id, URL: p.url, LastSeen: p.lastSeen})
			p.savedSeen = p.lastSeen
		}
	}
	if err := Save(m.opts.File, entries); err != nil {
		m.opts.Logf("仲間の名簿を残せません: %v", err)
		return
	}
	m.dirty = false
}

// Announce は、仲間を名乗って /v1/events を読みに来た相手を知らせる。addr は接続元の IP アドレスと、名乗ったポート。
// 確かめるのは非同期で、すぐに戻る。
func (m *Manager) Announce(id string, addr netip.AddrPort) {
	if !addr.IsValid() || addr.Port() == 0 {
		return
	}
	u := url.URL{Scheme: "http", Host: netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()).String(), Path: "/"}
	m.consider(id, u.String(), true)
}

// consider は、名乗りか名簿の交換で知った相手を名簿に足す (確かめは購読が行う)。
// direct は、相手自身がその場所から名乗ったか。確かめ済みの仲間の場所を変えるのは、つながっていない間の名乗りだけ。
func (m *Manager) consider(id, rawURL string, direct bool) {
	base, err := NormalizeURL(rawURL)
	if err != nil || !validID(id) || id == m.opts.SelfID {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	if p, ok := m.peers[id]; ok {
		switch {
		case p.connected:
		case p.url == base:
			// 相手は動いている。つなぎ直しの待ちを打ち切る
			p.poke()
		case direct && p.known:
			m.opts.Logf("仲間 %s の場所が変わりました: %s", id, base)
			p.url = base
			m.dirty = true
			p.poke()
		}
		return
	}
	key := id + " " + base
	now := m.opts.Now()
	if at, ok := m.tried[key]; ok && now.Sub(at) < m.t.cooldown {
		return
	}
	for k, at := range m.tried {
		if now.Sub(at) >= m.t.cooldown {
			delete(m.tried, k)
		}
	}
	if len(m.peers) >= MaxPeers {
		if !m.full {
			m.full = true
			m.opts.Logf("仲間は %d 台までなので、%s を名簿に足しません", MaxPeers, id)
		}
		return
	}
	m.tried[key] = now
	m.addLocked(id, base, false, time.Time{})
}

// add は名簿に仲間を足し、購読を始める。
func (m *Manager) add(id, rawURL string, known bool, lastSeen time.Time) {
	base, err := NormalizeURL(rawURL)
	if err != nil || !validID(id) || id == m.opts.SelfID {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.peers[id]; ok || len(m.peers) >= MaxPeers {
		return
	}
	if lastSeen.IsZero() {
		lastSeen = m.started
	}
	m.addLocked(id, base, known, lastSeen)
}

// addLocked は mu を持って呼ぶ。m.ctx が要る。
func (m *Manager) addLocked(id, base string, known bool, lastSeen time.Time) {
	ctx, cancel := context.WithCancel(m.ctx)
	client := *m.client
	client.Jar = newJar()
	p := &peer{id: id, url: base, known: known, lastSeen: lastSeen, savedSeen: lastSeen,
		client: &client, cancel: cancel, kick: make(chan struct{}, 1)}
	m.peers[id] = p
	go m.follow(ctx, p)
}

// removeLocked は仲間を名簿から外し、購読を止める。mu を持って呼ぶ。
func (m *Manager) removeLocked(id string) {
	p, ok := m.peers[id]
	if !ok {
		return
	}
	p.cancel()
	delete(m.peers, id)
	m.full = false
	if p.known {
		m.dirty = true
		m.notifyLocked()
	}
}

func (p *peer) poke() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// List は、名簿の確かめ済みの仲間を、マシン ID の順に返す。
func (m *Manager) List() []protocol.PeerEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []protocol.PeerEntry{}
	for _, p := range m.peers {
		if p.known {
			list = append(list, protocol.PeerEntry{ID: p.id, URL: p.url, Connected: p.connected})
		}
	}
	slices.SortFunc(list, func(a, b protocol.PeerEntry) int { return strings.Compare(a.ID, b.ID) })
	return list
}

// States は、名簿の確かめ済みの仲間の状態 (最後に読めた snapshot) を、マシン ID の順に返す。
func (m *Manager) States() []protocol.PeerState {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []protocol.PeerState{}
	for _, p := range m.peers {
		if p.known {
			list = append(list, protocol.PeerState{ID: p.id, Connected: p.connected, Snapshot: p.snapshot})
		}
	}
	slices.SortFunc(list, func(a, b protocol.PeerState) int { return strings.Compare(a.ID, b.ID) })
	return list
}

// Subscribe は、名簿か仲間の状態が変わったかもしれないときに 1 つ値が届くチャネルを返す。
// 受け取りが遅れた分の通知は 1 つにまとまる。cancel で通知を止める。
func (m *Manager) Subscribe() (changed <-chan struct{}, cancel func()) {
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

// notifyLocked は購読している側に知らせる。mu を持って呼ぶ。
func (m *Manager) notifyLocked() {
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

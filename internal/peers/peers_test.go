package peers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

const (
	tokenA = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	tokenB = "ZYXWVUTSRQPONMLKJIHGFEDCBA"
)

// fakePeer は、仲間の別の端末向けの待ち受けの代わり (internal/server の lan.go の、仲間が使うところだけ)。
type fakePeer struct {
	t   *testing.T
	srv *httptest.Server
	id  string

	mu         sync.Mutex
	token      string
	snapshotID string // snapshot に載せるマシン ID (名乗りと違う相手を作る)
	silent     bool   // snapshot のあと、keep-alive も送らない
	roster     []protocol.PeerEntry
	logins     int
	streams    int
	announced  []string // 名乗りのヘッダー ("<id> <port>")
	cut        chan struct{}
	generation int               // Cookie の世代。上げると、出した Cookie が効かなくなる (トークンは同じまま)
	files      map[string]string // display/ のファイル。ETag は `"<中身>"`
	displayed  []string          // display/ への要求 ("<method> <パス> <If-None-Match> <ほかのヘッダーの名前>")
}

func newFakePeer(t *testing.T, id, token string) *fakePeer {
	t.Helper()
	p := &fakePeer{t: t, id: id, token: token, snapshotID: id, cut: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", p.login)
	mux.HandleFunc("GET /v1/events", p.events)
	mux.HandleFunc("GET /v1/state", p.state)
	mux.HandleFunc("GET /v1/peers", p.peers)
	mux.HandleFunc("GET /v1/display/{name...}", p.display)
	p.srv = httptest.NewServer(mux)
	t.Cleanup(func() {
		p.disconnect()
		p.srv.Close()
	})
	return p
}

func (p *fakePeer) url() string { return p.srv.URL + "/" }

func (p *fakePeer) addr() netip.AddrPort {
	return netip.MustParseAddrPort(strings.TrimPrefix(p.srv.URL, "http://"))
}

func (p *fakePeer) set(f func(p *fakePeer)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakePeer) counts() (logins, streams int, announced []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.logins, p.streams, slices.Clone(p.announced)
}

// disconnect は、開いている SSE をすべて切る。
func (p *fakePeer) disconnect() {
	p.mu.Lock()
	defer p.mu.Unlock()
	close(p.cut)
	p.cut = make(chan struct{})
}

func (p *fakePeer) authorized(r *http.Request) bool {
	c, err := r.Cookie("pochi_lan_view")
	p.mu.Lock()
	defer p.mu.Unlock()
	return err == nil && c.Value == fmt.Sprintf("signed-%s/%d", p.token, p.generation)
}

func (p *fakePeer) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Token string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.logins++
	ok := body.Token == p.token
	value := fmt.Sprintf("signed-%s/%d", p.token, p.generation)
	p.mu.Unlock()
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "pochi_lan_view", Value: value, Path: "/"})
	w.WriteHeader(http.StatusNoContent)
}

func (p *fakePeer) snapshot() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	snap := protocol.NewSnapshot()
	snap.Machine = protocol.Machine{ID: p.snapshotID, DisplayName: p.snapshotID}
	data, _ := json.Marshal(snap)
	return data
}

func (p *fakePeer) events(w http.ResponseWriter, r *http.Request) {
	if !p.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	p.mu.Lock()
	p.streams++
	if id := r.Header.Get(protocol.PeerIDHeader); id != "" {
		p.announced = append(p.announced, id+" "+r.Header.Get(protocol.PeerPortHeader))
	}
	cut, silent := p.cut, p.silent
	p.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", p.snapshot())
	w.(http.Flusher).Flush()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-cut:
			return
		case <-ticker.C:
			if !silent {
				fmt.Fprint(w, ": keep-alive\n\n")
				w.(http.Flusher).Flush()
			}
		}
	}
}

func (p *fakePeer) state(w http.ResponseWriter, r *http.Request) {
	if !p.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(p.snapshot())
}

func (p *fakePeer) peers(w http.ResponseWriter, r *http.Request) {
	if !p.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	p.mu.Lock()
	list := protocol.PeerList{Peers: slices.Clone(p.roster)}
	p.mu.Unlock()
	json.NewEncoder(w).Encode(list)
}

func (p *fakePeer) display(w http.ResponseWriter, r *http.Request) {
	if !p.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var others []string
	for key := range r.Header {
		switch key {
		case "If-None-Match", "Cookie", "User-Agent", "Accept-Encoding":
		default:
			others = append(others, key)
		}
	}
	slices.Sort(others)
	p.mu.Lock()
	p.displayed = append(p.displayed, strings.Join([]string{r.Method, r.URL.Path, r.Header.Get("If-None-Match"), strings.Join(others, ",")}, " "))
	body, ok := p.files[r.PathValue("name")]
	p.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("ETag", `"`+body+`"`)
	if r.Header.Get("If-None-Match") == `"`+body+`"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	// 半分ずつ、間を空けて送る (受け取った側が、本文を読み終えるまで要求を生かしておくか)
	half := len(body) / 2
	w.Write([]byte(body[:half]))
	w.(http.Flusher).Flush()
	time.Sleep(20 * time.Millisecond)
	w.Write([]byte(body[half:]))
}

// testManager は、待ち時間を縮めて動かした Manager。
type testManager struct {
	*Manager
	test  *testing.T
	mu    sync.Mutex
	token string
	now   time.Time
	logs  []string
	stop  func()
	done  chan struct{}
}

var t0 = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

func newTestManager(t *testing.T, file string) *testManager {
	t.Helper()
	tm := &testManager{test: t, token: tokenA, now: t0, done: make(chan struct{})}
	m, err := New(Options{
		SelfID: "mac-mini-1", Port: 27625, File: file,
		Token: func() string { tm.mu.Lock(); defer tm.mu.Unlock(); return tm.token },
		Now:   func() time.Time { tm.mu.Lock(); defer tm.mu.Unlock(); return tm.now },
		Logf: func(format string, args ...any) {
			tm.mu.Lock()
			defer tm.mu.Unlock()
			tm.logs = append(tm.logs, fmt.Sprintf(format, args...))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.t = timing{retryMin: 10 * time.Millisecond, retryMax: 50 * time.Millisecond, idle: 5 * time.Second, gossip: 50 * time.Millisecond,
		tick: 20 * time.Millisecond, request: 2 * time.Second, cooldown: 100 * time.Millisecond, saveSeen: time.Hour,
		display: 2 * time.Second}
	tm.Manager = m
	return tm
}

func (tm *testManager) run() {
	ctx, cancel := context.WithCancel(context.Background())
	tm.stop = func() {
		cancel()
		<-tm.done
	}
	go func() {
		defer close(tm.done)
		tm.Run(ctx)
	}()
	tm.test.Cleanup(tm.stop)
	// Run が文脈を持つまで待つ (それより前の名乗りは捨てる)
	waitFor(tm.test, "Run が始まる", func() bool {
		tm.Manager.mu.Lock()
		defer tm.Manager.mu.Unlock()
		return tm.Manager.ctx != nil
	})
}

func (tm *testManager) set(f func(tm *testManager)) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	f(tm)
}

func (tm *testManager) logged(substr string) bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return slices.ContainsFunc(tm.logs, func(l string) bool { return strings.Contains(l, substr) })
}

// listed は、名簿の確かめ済みの仲間を "<id> <connected>" の形で返す。
func (tm *testManager) listed() []string {
	var out []string
	for _, e := range tm.List() {
		out = append(out, fmt.Sprintf("%s %v", e.ID, e.Connected))
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s を待ちきれない", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func writeRoster(t *testing.T, entries ...Entry) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), FileName)
	if err := Save(file, entries); err != nil {
		t.Fatal(err)
	}
	return file
}

// 名簿のファイルにある仲間へ、名乗ってつなぐ。
func TestFollowsRosterAndAnnounces(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	tm := newTestManager(t, writeRoster(t, Entry{ID: "mac-mini-2", URL: b.url()}))
	tm.run()
	waitFor(t, "mac-mini-2 につながる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-2 true"}) })
	logins, _, announced := b.counts()
	if logins != 1 || !slices.Equal(announced, []string{"mac-mini-1 27625"}) {
		t.Errorf("login %d 回・名乗り %v", logins, announced)
	}
	if !tm.logged("仲間 mac-mini-2 (" + b.url() + ") とつながりました") {
		t.Errorf("ログ = %v", tm.logs)
	}

	// 切れたら「つながらない」になり、つなぎ直す (Cookie は持っているので login し直さない)
	b.disconnect()
	waitFor(t, "つなぎ直す", func() bool { _, streams, _ := b.counts(); return streams >= 2 })
	waitFor(t, "つながる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-2 true"}) })
	if logins, _, _ := b.counts(); logins != 1 {
		t.Errorf("つなぎ直しで login した (%d 回)", logins)
	}
}

// 名乗った相手は、つなぎ返して snapshot のマシン ID が合ったときだけ名簿に載せる。
func TestAnnounceIsVerified(t *testing.T) {
	c := newFakePeer(t, "mac-mini-3", tokenA)
	liar := newFakePeer(t, "mac-mini-4", tokenA)
	liar.set(func(p *fakePeer) { p.snapshotID = "mac-mini-5" })
	stranger := newFakePeer(t, "mac-mini-6", tokenB)
	tm := newTestManager(t, "")
	tm.run()

	tm.Announce("mac-mini-1", c.addr()) // 自分を名乗るもの
	tm.Announce("Mac Mini", c.addr())   // ID の形でない
	tm.Announce("mac-mini-4", liar.addr())
	tm.Announce("mac-mini-6", stranger.addr())
	tm.Announce("mac-mini-3", c.addr())
	waitFor(t, "mac-mini-3 を名簿に載せる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-3 true"}) })
	waitFor(t, "確かめられない相手を外す", func() bool {
		tm.Manager.mu.Lock()
		defer tm.Manager.mu.Unlock()
		return len(tm.peers) == 1
	})
	if logins, _, _ := liar.counts(); logins != 1 {
		t.Errorf("名乗りと違う相手に %d 回 login した", logins)
	}
	if logins, _, _ := stranger.counts(); logins != 1 {
		t.Errorf("トークンの違う相手に %d 回 login した", logins)
	}
	if logins, streams, _ := c.counts(); logins != 1 || streams != 1 {
		t.Errorf("自分を名乗る相手にもつないだ (login %d・SSE %d)", logins, streams)
	}

	// 確かめられなかった相手は、cooldown を空けずには確かめ直さない
	tm.Announce("mac-mini-4", liar.addr())
	time.Sleep(20 * time.Millisecond)
	if logins, _, _ := liar.counts(); logins != 1 {
		t.Errorf("すぐに確かめ直した (%d 回)", logins)
	}
	tm.set(func(tm *testManager) { tm.now = tm.now.Add(tm.Manager.t.cooldown) })
	tm.Announce("mac-mini-4", liar.addr())
	waitFor(t, "cooldown のあとで確かめ直す", func() bool { logins, _, _ := liar.counts(); return logins == 2 })
}

// つながっている仲間の名簿から、つながっている仲間だけを足す。
func TestLearnsConnectedPeersFromRoster(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	c := newFakePeer(t, "mac-mini-3", tokenA)
	d := newFakePeer(t, "mac-mini-4", tokenA)
	b.set(func(p *fakePeer) {
		p.roster = []protocol.PeerEntry{
			{ID: "mac-mini-1", URL: "http://192.0.2.1:27625/", Connected: true}, // 自分
			{ID: "mac-mini-3", URL: c.url(), Connected: true},
			{ID: "mac-mini-4", URL: d.url(), Connected: false},
		}
	})
	tm := newTestManager(t, writeRoster(t, Entry{ID: "mac-mini-2", URL: b.url()}))
	tm.run()
	waitFor(t, "mac-mini-3 を知る", func() bool {
		return slices.Equal(tm.listed(), []string{"mac-mini-2 true", "mac-mini-3 true"})
	})
	time.Sleep(3 * tm.t.gossip)
	if logins, _, _ := d.counts(); logins != 0 {
		t.Errorf("つながっていない仲間にもつないだ")
	}
}

// トークンを受け付けない仲間は名簿から外し、ファイルからも消す。
func TestRejectedPeerIsRemoved(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	c := newFakePeer(t, "mac-mini-3", tokenA)
	file := writeRoster(t, Entry{ID: "mac-mini-2", URL: b.url()}, Entry{ID: "mac-mini-3", URL: c.url()})
	tm := newTestManager(t, file)
	tm.run()
	waitFor(t, "2 台につながる", func() bool { return len(tm.listed()) == 2 && !slices.Contains(tm.listed(), "mac-mini-2 false") })

	// mac-mini-2 がトークンを作り直した
	b.set(func(p *fakePeer) { p.token = tokenB })
	b.disconnect()
	waitFor(t, "mac-mini-2 を外す", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-3 true"}) })
	if !tm.logged("仲間 mac-mini-2 (" + b.url() + ") が閲覧のトークンを受け付けないので、名簿から外しました") {
		t.Errorf("ログ = %v", tm.logs)
	}
	waitFor(t, "ファイルから消す", func() bool {
		entries, err := Load(file)
		return err == nil && len(entries) == 1 && entries[0].ID == "mac-mini-3"
	})
}

// つながらない仲間は「つながらない」として残し、ForgetAfter つながらなければ忘れる。起動から forgetGrace の間は忘れない。
func TestOfflinePeerIsForgotten(t *testing.T) {
	dead := "http://127.0.0.1:1/"
	file := writeRoster(t,
		Entry{ID: "mac-mini-2", URL: dead, LastSeen: t0.Add(-ForgetAfter - time.Hour)},
		Entry{ID: "mac-mini-3", URL: dead, LastSeen: t0.Add(-time.Hour)})
	tm := newTestManager(t, file)
	tm.run()
	time.Sleep(5 * tm.t.tick)
	if got := tm.listed(); !slices.Equal(got, []string{"mac-mini-2 false", "mac-mini-3 false"}) {
		t.Fatalf("起動した直後に忘れた: %v", got)
	}
	tm.set(func(tm *testManager) { tm.now = t0.Add(forgetGrace) })
	waitFor(t, "mac-mini-2 を忘れる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-3 false"}) })
	if !tm.logged("仲間 mac-mini-2 に") {
		t.Errorf("ログ = %v", tm.logs)
	}
	// mac-mini-3 が最後につながったのは t0 の 1 時間前
	tm.set(func(tm *testManager) { tm.now = t0.Add(ForgetAfter - time.Hour - time.Second) })
	time.Sleep(5 * tm.t.tick)
	if got := tm.listed(); !slices.Equal(got, []string{"mac-mini-3 false"}) {
		t.Errorf("ForgetAfter より前に忘れた: %v", got)
	}
	tm.set(func(tm *testManager) { tm.now = t0.Add(ForgetAfter - time.Hour) })
	waitFor(t, "mac-mini-3 を忘れる", func() bool { return len(tm.listed()) == 0 })
}

// 名簿に載せるのは MaxPeers 台まで。
func TestMaxPeers(t *testing.T) {
	tm := newTestManager(t, "")
	tm.run()
	for i := range MaxPeers + 2 {
		p := newFakePeer(t, fmt.Sprintf("peer-%02d", i), tokenA)
		tm.Announce(p.id, p.addr())
	}
	waitFor(t, "上限まで載せる", func() bool { return len(tm.listed()) == MaxPeers })
	time.Sleep(5 * tm.t.tick)
	if got := len(tm.listed()); got != MaxPeers {
		t.Errorf("名簿 = %d 台", got)
	}
	if !tm.logged(fmt.Sprintf("仲間は %d 台までなので", MaxPeers)) {
		t.Errorf("ログ = %v", tm.logs)
	}
}

// 閲覧のトークンを作り直したら、仲間から外れる (名簿を空にする)。
func TestTokenChangeClearsRoster(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	file := writeRoster(t, Entry{ID: "mac-mini-2", URL: b.url()})
	tm := newTestManager(t, file)
	tm.run()
	waitFor(t, "つながる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-2 true"}) })
	// 読めないだけのときは、名簿を残す
	tm.set(func(tm *testManager) { tm.token = "" })
	time.Sleep(5 * tm.t.tick)
	if len(tm.listed()) != 1 {
		t.Fatalf("トークンを読めないだけで名簿を空にした")
	}
	tm.set(func(tm *testManager) { tm.token = tokenB })
	waitFor(t, "名簿を空にする", func() bool { return len(tm.listed()) == 0 })
	waitFor(t, "ファイルも空にする", func() bool { entries, err := Load(file); return err == nil && len(entries) == 0 })
	if !tm.logged("閲覧のトークンが変わったので、仲間 1 台を名簿から外しました") {
		t.Errorf("ログ = %v", tm.logs)
	}
}

// 黙ったままの仲間の SSE は、idle を過ぎたら切ってつなぎ直す。
func TestSilentPeerIsReconnected(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	b.set(func(p *fakePeer) { p.silent = true })
	tm := newTestManager(t, writeRoster(t, Entry{ID: "mac-mini-2", URL: b.url()}))
	tm.t.idle = 50 * time.Millisecond
	tm.run()
	waitFor(t, "つなぎ直す", func() bool { _, streams, _ := b.counts(); return streams >= 3 })
	if !tm.logged("仲間 mac-mini-2 とつながらなくなりました: " + errIdle.Error()) {
		t.Errorf("ログ = %v", tm.logs)
	}
}

// 仲間の場所が変わったら、本人の名乗りでだけ書き換える (ほかの仲間の名簿では変えない)。
func TestPeerMovesOnlyByItsOwnAnnounce(t *testing.T) {
	dead := "http://127.0.0.1:1/"
	b := newFakePeer(t, "mac-mini-2", tokenA)
	c := newFakePeer(t, "mac-mini-3", tokenA)
	c.set(func(p *fakePeer) {
		p.roster = []protocol.PeerEntry{{ID: "mac-mini-2", URL: b.url(), Connected: true}}
	})
	file := writeRoster(t, Entry{ID: "mac-mini-2", URL: dead}, Entry{ID: "mac-mini-3", URL: c.url()})
	tm := newTestManager(t, file)
	tm.run()
	waitFor(t, "mac-mini-3 につながる", func() bool { return slices.Contains(tm.listed(), "mac-mini-3 true") })
	time.Sleep(3 * tm.t.gossip)
	if logins, _, _ := b.counts(); logins != 0 {
		t.Fatalf("ほかの仲間の名簿で場所を変えた")
	}
	tm.Announce("mac-mini-2", b.addr())
	waitFor(t, "新しい場所でつながる", func() bool { return slices.Contains(tm.listed(), "mac-mini-2 true") })
	waitFor(t, "新しい場所を残す", func() bool {
		entries, _ := Load(file)
		return slices.ContainsFunc(entries, func(e Entry) bool { return e.ID == "mac-mini-2" && e.URL == b.url() })
	})
}

// 終わるときに名簿を残し、次に起動したときに読む。
func TestRosterSurvivesRestart(t *testing.T) {
	c := newFakePeer(t, "mac-mini-3", tokenA)
	file := filepath.Join(t.TempDir(), FileName)
	tm := newTestManager(t, file)
	tm.run()
	tm.Announce("mac-mini-3", c.addr())
	waitFor(t, "つながる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-3 true"}) })
	tm.stop()
	entries, err := Load(file)
	if err != nil || len(entries) != 1 || entries[0].ID != "mac-mini-3" || entries[0].URL != c.url() || !entries[0].LastSeen.Equal(t0) {
		t.Fatalf("残した名簿 = %+v (%v)", entries, err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("名簿の権限 = %v (%v)", info.Mode(), err)
	}
	again := newTestManager(t, file)
	again.run()
	waitFor(t, "起こし直してもつながる", func() bool { return slices.Equal(again.listed(), []string{"mac-mini-3 true"}) })
}

func TestProbe(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	ctx := context.Background()
	if id, err := Probe(ctx, nil, b.srv.URL, tokenA); err != nil || id != "mac-mini-2" {
		t.Errorf("Probe = %q, %v", id, err)
	}
	if _, err := Probe(ctx, nil, b.srv.URL, tokenB); !errors.Is(err, ErrRejected) {
		t.Errorf("違うトークン = %v", err)
	}
	b.set(func(p *fakePeer) { p.snapshotID = "" })
	if _, err := Probe(ctx, nil, b.srv.URL, tokenA); err == nil || !strings.Contains(err.Error(), "まだ分からない") {
		t.Errorf("マシン ID の無い仲間 = %v", err)
	}
	if _, err := Probe(ctx, nil, "https://"+strings.TrimPrefix(b.srv.URL, "http://"), tokenA); err == nil {
		t.Error("https を受け付けた")
	}
}

func TestNew(t *testing.T) {
	token := func() string { return tokenA }
	for name, opts := range map[string]Options{
		"ID が無い":       {Port: 1, Token: token},
		"ID の形でない":     {SelfID: "Mac", Port: 1, Token: token},
		"ポートが無い":       {SelfID: "mac-mini-1", Token: token},
		"ポートが範囲外":      {SelfID: "mac-mini-1", Port: 70000, Token: token},
		"トークンの出どころが無い": {SelfID: "mac-mini-1", Port: 1},
	} {
		if _, err := New(opts); err == nil {
			t.Errorf("%s: 誤りにならない", name)
		}
	}
}

// 仲間の display/ は、名簿の確かめ済みの仲間からだけ、条件付き GET のヘッダーだけを付けて読む。Cookie が切れていたら入り直す。
func TestOpenDisplay(t *testing.T) {
	b := newFakePeer(t, "mac-mini-2", tokenA)
	b.set(func(p *fakePeer) {
		p.files = map[string]string{"display.json": `{"version":1}`, "characters/a b%#?.png": "png"}
	})
	tm := newTestManager(t, writeRoster(t, Entry{ID: "mac-mini-2", URL: b.url()}))
	tm.run()
	waitFor(t, "mac-mini-2 につながる", func() bool { return slices.Equal(tm.listed(), []string{"mac-mini-2 true"}) })

	read := func(name, method string, header http.Header) (int, string, http.Header) {
		t.Helper()
		resp, err := tm.OpenDisplay(context.Background(), "mac-mini-2", name, method, header)
		if err != nil {
			t.Fatalf("%s %s: %v", method, name, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body), resp.Header
	}
	lastRequest := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		if len(b.displayed) == 0 {
			return ""
		}
		return b.displayed[len(b.displayed)-1]
	}

	if status, body, _ := read("display.json", http.MethodGet, nil); status != http.StatusOK || body != `{"version":1}` {
		t.Errorf("display.json = %d %q", status, body)
	}
	// 渡すのは条件付き GET のヘッダーだけ
	header := http.Header{"If-None-Match": {`"{"version":1}"`}, "Authorization": {"Bearer x"}, "Cookie": {"a=b"}, "X-Forwarded-For": {"192.0.2.1"}}
	if status, _, h := read("display.json", http.MethodGet, header); status != http.StatusNotModified || h.Get("ETag") == "" {
		t.Errorf("変わっていない display.json = %d %v", status, h)
	}
	if got := lastRequest(); got != `GET /v1/display/display.json "{"version":1}" ` {
		t.Errorf("仲間への要求 = %q", got)
	}
	// 名前は escape して渡す
	if status, body, _ := read("characters/a b%#?.png", http.MethodGet, nil); status != http.StatusOK || body != "png" {
		t.Errorf("escape の要る名前 = %d %q (%q)", status, body, lastRequest())
	}
	if status, body, _ := read("characters/a b%#?.png", http.MethodHead, nil); status != http.StatusOK || body != "" || !strings.HasPrefix(lastRequest(), "HEAD ") {
		t.Errorf("HEAD = %d %q (%q)", status, body, lastRequest())
	}
	if status, _, _ := read("nai.json", http.MethodGet, nil); status != http.StatusNotFound {
		t.Errorf("無いファイル = %d", status)
	}

	// 仲間が Cookie を出し直していたら (トークンは同じ)、login し直して 1 度だけやり直す
	logins, _, _ := b.counts()
	b.set(func(p *fakePeer) { p.generation++ })
	if status, body, _ := read("display.json", http.MethodGet, nil); status != http.StatusOK || body != `{"version":1}` {
		t.Errorf("Cookie が切れたあと = %d %q", status, body)
	}
	if after, _, _ := b.counts(); after != logins+1 {
		t.Errorf("login %d 回 (前は %d 回)", after, logins)
	}

	// 名簿に無い仲間・確かめていない仲間は読まない
	if _, err := tm.OpenDisplay(context.Background(), "mac-mini-9", "display.json", http.MethodGet, nil); !errors.Is(err, ErrUnknownPeer) {
		t.Errorf("名簿に無い仲間 = %v", err)
	}
	stranger := newFakePeer(t, "mac-mini-3", tokenB)
	tm.Announce("mac-mini-3", stranger.addr())
	if _, err := tm.OpenDisplay(context.Background(), "mac-mini-3", "display.json", http.MethodGet, nil); !errors.Is(err, ErrUnknownPeer) {
		t.Errorf("確かめていない仲間 = %v", err)
	}
}

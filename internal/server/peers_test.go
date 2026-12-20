package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
)

// fakePeers は名簿の代わり。名乗りを受け取った順に announced へ、display/ を求められた順に opened へ流す。
type fakePeers struct {
	mu        sync.Mutex
	list      []protocol.PeerEntry
	states    []protocol.PeerState
	subs      map[chan struct{}]struct{}
	announced chan string
	// files は、display/ の中継で仲間が返すもの ("<id>/<name>" ごと)。無ければ 404。
	files   map[string]fakeFile
	openErr error
	opened  chan string
}

// fakeFile は、仲間が display/ のファイルに返す答え。
type fakeFile struct {
	status int
	header map[string]string
	body   string
	length int64 // 0 なら body の長さ、負なら長さを付けない
}

func newFakePeers(list ...protocol.PeerEntry) *fakePeers {
	return &fakePeers{list: list, subs: map[chan struct{}]struct{}{}, announced: make(chan string, 64),
		files: map[string]fakeFile{}, opened: make(chan string, 64)}
}

func (p *fakePeers) States() []protocol.PeerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.states)
}

func (p *fakePeers) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	p.mu.Lock()
	p.subs[ch] = struct{}{}
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		delete(p.subs, ch)
		p.mu.Unlock()
	}
}

// setStates は仲間の状態を置き換えて、購読している相手へ知らせる。
func (p *fakePeers) setStates(states ...protocol.PeerState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states = states
	for ch := range p.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (p *fakePeers) OpenDisplay(_ context.Context, id, name, method string, header http.Header) (*http.Response, error) {
	p.opened <- strings.Join([]string{id, name, method, header.Get("If-None-Match"), header.Get("Cookie")}, " ")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.openErr != nil {
		return nil, p.openErr
	}
	file, ok := p.files[id+"/"+name]
	if !ok {
		file = fakeFile{status: http.StatusNotFound, body: "404 page not found\n"}
	}
	resp := &http.Response{StatusCode: file.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(file.body)),
		ContentLength: int64(len(file.body))}
	if file.length != 0 {
		resp.ContentLength = file.length
	}
	for k, v := range file.header {
		resp.Header.Set(k, v)
	}
	return resp, nil
}

func peerState(id string, connected bool, snapshot string) protocol.PeerState {
	st := protocol.PeerState{ID: id, Connected: connected}
	if snapshot != "" {
		st.Snapshot = json.RawMessage(snapshot)
	}
	return st
}

// peerMachines は次のイベントを、並べるマシンの一覧として読む。
func (s *stream) peerMachines() []protocol.PeerMachine {
	s.t.Helper()
	var got protocol.PeerMachines
	s.peerEvent(protocol.EventPeers, &got)
	return got.Machines
}

// peerState は次のイベントを、1 台の状態として読む。
func (s *stream) peerState() protocol.PeerState {
	s.t.Helper()
	var got protocol.PeerState
	s.peerEvent(protocol.EventPeer, &got)
	return got
}

func (s *stream) peerEvent(want string, v any) {
	s.t.Helper()
	_ = s.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	event, data, comment, err := s.next()
	if err != nil || event != want || comment != "" {
		s.t.Fatalf("event = %q (want %q), data = %q, comment = %q, err = %v", event, want, data, comment, err)
	}
	if err := json.Unmarshal([]byte(data), v); err != nil {
		s.t.Fatalf("%s: %v", data, err)
	}
}

func (p *fakePeers) List() []protocol.PeerEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.list)
}

func (p *fakePeers) Announce(id string, addr netip.AddrPort) {
	p.announced <- id + " " + addr.String()
}

// nothingAnnounced は、名乗りが知らされていないことを確かめる (知らせるのは SSE を返す前なので、待たなくてよい)。
func (p *fakePeers) nothingAnnounced(t *testing.T, what string) {
	t.Helper()
	select {
	case got := <-p.announced:
		t.Errorf("%s: 名乗りを知らせた: %s", what, got)
	default:
	}
}

// 名簿は、Cookie を持つ相手にだけ、別の端末向けの待ち受けで配る。
func TestLANPeerList(t *testing.T) {
	entries := []protocol.PeerEntry{
		{ID: "mac-mini-2", URL: "http://192.0.2.12:27625/", Connected: true},
		{ID: "mac-mini-3", URL: "http://192.0.2.13:27625/"},
	}
	f := startLAN(t, Options{Peers: newFakePeers(entries...)})
	if resp, body := f.get(protocol.PeersPath, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("Cookie なし = %d %q", resp.StatusCode, body)
	}
	cookie := map[string]string{"Cookie": f.cookie()}
	resp, body := f.get(protocol.PeersPath, cookie)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json; charset=utf-8" ||
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET %s = %d %v", protocol.PeersPath, resp.StatusCode, resp.Header)
	}
	var got protocol.PeerList
	if err := json.Unmarshal([]byte(body), &got); err != nil || !slices.Equal(got.Peers, entries) {
		t.Errorf("名簿 = %q (%v)", body, err)
	}

	// 仲間がいなくても null にしない
	empty := startLAN(t, Options{Peers: newFakePeers()})
	if _, body := empty.get(protocol.PeersPath, map[string]string{"Cookie": empty.cookie()}); body != `{"peers":[]}`+"\n" {
		t.Errorf("空の名簿 = %q", body)
	}
	// 名簿を持たない待ち受けは答えない。この Mac の中の待ち受けは、名簿 (仲間の URL) を持っていても配らない
	none := startLAN(t, Options{})
	if resp, _ := none.get(protocol.PeersPath, map[string]string{"Cookie": none.cookie()}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("名簿の無い待ち受け = %d", resp.StatusCode)
	}
	if resp, _ := start(t, Options{Peers: newFakePeers(entries...)}).get(protocol.PeersPath, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("この Mac の中の待ち受け = %d", resp.StatusCode)
	}
}

// 仲間を名乗る SSE は、ブラウザとは別の枠で数え、名簿へ知らせる。
func TestLANPeerStreamsUseTheirOwnPool(t *testing.T) {
	peers := newFakePeers()
	f := startLAN(t, Options{MaxEventClients: 1, Peers: peers})
	cookie := f.cookie()
	browser := map[string]string{"Cookie": cookie}
	f.events(browser).snapshot()
	if resp, _ := f.get(eventsPath, browser); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("ブラウザの 2 本目 = %d", resp.StatusCode)
	}
	peer := func(id string) map[string]string {
		return map[string]string{"Cookie": cookie, protocol.PeerIDHeader: id, protocol.PeerPortHeader: "27625"}
	}
	// ブラウザの枠が埋まっていても、仲間はつなげる
	for i := range MaxPeerEventClients {
		id := "mac-mini-" + string(rune('a'+i))
		f.events(peer(id)).snapshot()
		select {
		case got := <-peers.announced:
			if want := id + " 127.0.0.1:27625"; got != want {
				t.Errorf("名乗り = %q、want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s の名乗りが知らされない", id)
		}
	}
	if resp, _ := f.get(eventsPath, peer("mac-mini-x")); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("仲間の枠を超えた = %d", resp.StatusCode)
	}
	peers.nothingAnnounced(t, "枠を超えた接続")

	// この Mac の中の待ち受けでは、名簿を持っていても、名乗りを知らせず、枠も分けない
	local := start(t, Options{MaxEventClients: 1, Peers: peers})
	local.events(peer("mac-mini-2")).snapshot()
	if resp, _ := local.get(eventsPath, peer("mac-mini-3")); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("この Mac の中の 2 本目 = %d", resp.StatusCode)
	}
	peers.nothingAnnounced(t, "この Mac の中の待ち受け")
}

// 名乗りの形が正しくないとき・入っていないとき・HEAD では、名簿へ知らせない。
func TestLANAnnounceNeedsValidRequest(t *testing.T) {
	peers := newFakePeers()
	f := startLAN(t, Options{Peers: peers})
	cookie := f.cookie()
	for _, port := range []string{"", "0", "abc", "70000", "-1"} {
		f.events(map[string]string{"Cookie": cookie, protocol.PeerIDHeader: "mac-mini-2", protocol.PeerPortHeader: port}).snapshot()
		peers.nothingAnnounced(t, "ポート "+port)
	}
	headers := map[string]string{protocol.PeerIDHeader: "mac-mini-2", protocol.PeerPortHeader: "27625"}
	if resp, _ := f.get(eventsPath, headers); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("Cookie なし = %d", resp.StatusCode)
	}
	peers.nothingAnnounced(t, "Cookie なし")
	headers["Cookie"] = cookie
	if resp := f.request(http.MethodHead, eventsPath, headers); resp.StatusCode != http.StatusOK {
		t.Errorf("HEAD = %d", resp.StatusCode)
	}
	peers.nothingAnnounced(t, "HEAD")
}

// 一覧のページの SSE は、この Mac と仲間の全員をマシン ID の順に並べ、最初に全員を、以降は変わったものだけを送る。
func TestLANPeerEvents(t *testing.T) {
	peers := newFakePeers()
	peers.setStates(peerState("mac-mini-1", true, `{"machine":{"id":"mac-mini-1"}}`), peerState("mac-mini-3", false, ""))
	f := startLAN(t, Options{Peers: peers})
	f.model.SetMachine("mac-mini-2", "ぽち 2 号")
	s := f.eventsAt(protocol.PeerEventsPath, map[string]string{"Cookie": f.cookie()})
	if s.resp.Header.Get("Content-Type") != "text/event-stream" || s.resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("ヘッダー = %v", s.resp.Header)
	}

	want := []protocol.PeerMachine{{ID: "mac-mini-1"}, {ID: "mac-mini-2", Self: true}, {ID: "mac-mini-3"}}
	if got := s.peerMachines(); !slices.Equal(got, want) {
		t.Fatalf("並べるマシン = %+v", got)
	}
	if got := s.peerState(); got.ID != "mac-mini-1" || got.Self || !got.Connected || string(got.Snapshot) != `{"machine":{"id":"mac-mini-1"}}` {
		t.Errorf("仲間の状態 = %+v %s", got, got.Snapshot)
	}
	self := s.peerState()
	if self.ID != "mac-mini-2" || !self.Self || !self.Connected {
		t.Errorf("この Mac の状態 = %+v", self)
	}
	if problems := f.schema.ValidateStrict(self.Snapshot); len(problems) > 0 {
		t.Errorf("この Mac の snapshot がスキーマに合わない: %s\n  %s", self.Snapshot, strings.Join(problems, "\n  "))
	}
	if got := s.peerState(); got.ID != "mac-mini-3" || got.Connected || string(got.Snapshot) != "null" {
		t.Errorf("読めていない仲間の状態 = %+v %s", got, got.Snapshot)
	}

	// 変わった 1 台だけを送る
	peers.setStates(peerState("mac-mini-1", true, `{"machine":{"id":"mac-mini-1"}}`), peerState("mac-mini-3", true, `{"machine":{"id":"mac-mini-3"}}`))
	if got := s.peerState(); got.ID != "mac-mini-3" || !got.Connected {
		t.Errorf("つながった仲間 = %+v", got)
	}
	f.model.SetHost(&protocol.Host{CPU: 0.5, Mem: 0.5, Thermal: protocol.ThermalNominal})
	if got := s.peerState(); got.ID != "mac-mini-2" || !strings.Contains(string(got.Snapshot), `"cpu":0.5`) {
		t.Errorf("この Mac の変化 = %+v %s", got, got.Snapshot)
	}

	// 仲間が増えたら一覧と、増えた 1 台を送る。減ったら一覧だけを送る
	peers.setStates(peerState("mac-mini-0", false, ""), peerState("mac-mini-1", true, `{"machine":{"id":"mac-mini-1"}}`),
		peerState("mac-mini-3", true, `{"machine":{"id":"mac-mini-3"}}`))
	if got := s.peerMachines(); len(got) != 4 || got[0].ID != "mac-mini-0" {
		t.Errorf("増えたあとの一覧 = %+v", got)
	}
	if got := s.peerState(); got.ID != "mac-mini-0" {
		t.Errorf("増えた仲間 = %+v", got)
	}
	peers.setStates(peerState("mac-mini-0", false, ""), peerState("mac-mini-3", true, `{"machine":{"id":"mac-mini-3"}}`))
	if got := s.peerMachines(); len(got) != 3 || slices.ContainsFunc(got, func(m protocol.PeerMachine) bool { return m.ID == "mac-mini-1" }) {
		t.Errorf("減ったあとの一覧 = %+v", got)
	}
	f.model.SetHost(&protocol.Host{CPU: 0.25, Mem: 0.5, Thermal: protocol.ThermalNominal})
	if got := s.peerState(); got.ID != "mac-mini-2" {
		t.Errorf("減ったあとに届いたもの = %+v", got)
	}
	// 外れた仲間が戻ってきたら、改めて送る (前に送ったものを覚えたままにしない)
	peers.setStates(peerState("mac-mini-0", false, ""), peerState("mac-mini-1", true, `{"machine":{"id":"mac-mini-1"}}`),
		peerState("mac-mini-3", true, `{"machine":{"id":"mac-mini-3"}}`))
	s.peerMachines()
	if got := s.peerState(); got.ID != "mac-mini-1" {
		t.Errorf("戻ってきた仲間 = %+v", got)
	}
}

// 名簿を持たないときも、一覧のページにはこの Mac だけを送る。
func TestLANPeerEventsWithoutRoster(t *testing.T) {
	f := startLAN(t, Options{})
	f.model.SetMachine("mac-mini-2", "")
	s := f.eventsAt(protocol.PeerEventsPath, map[string]string{"Cookie": f.cookie()})
	if got := s.peerMachines(); !slices.Equal(got, []protocol.PeerMachine{{ID: "mac-mini-2", Self: true}}) {
		t.Errorf("並べるマシン = %+v", got)
	}
	if got := s.peerState(); got.ID != "mac-mini-2" || !got.Self {
		t.Errorf("この Mac の状態 = %+v", got)
	}
}

// 一覧のページの SSE はブラウザのものなので、ブラウザの枠で数える。トークンを作り直したら切る。
func TestLANPeerEventsAreBrowserStreams(t *testing.T) {
	ticks := make(chan time.Time)
	f := startLAN(t, Options{MaxEventClients: 1, NewTicker: func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} },
		Peers: newFakePeers()})
	cookie := map[string]string{"Cookie": f.cookie()}
	s := f.eventsAt(protocol.PeerEventsPath, cookie)
	s.peerMachines()
	s.peerState()
	// 本文 (SSE) は読まない。枠が空いていると返ってこない
	if resp := f.request(http.MethodGet, eventsPath, cookie); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("ブラウザの 2 本目 = %d", resp.StatusCode)
	}

	f.setToken(otherToken)
	ticks <- t0
	_ = s.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, comment, err := s.next(); err == nil {
		t.Errorf("古い接続に送った: %q", comment)
	}
}

// 仲間の display/ は、名簿の仲間のものだけを、形を確かめたパスで中継する。この Mac の display/ と同じヘッダーを付ける。
func TestLANPeerDisplay(t *testing.T) {
	peers := newFakePeers(protocol.PeerEntry{ID: "mac-mini-2", URL: "http://192.0.2.12:27625/", Connected: true})
	peers.files["mac-mini-2/display.json"] = fakeFile{status: http.StatusOK, body: `{"version":1}`,
		header: map[string]string{"Content-Type": "application/json", "ETag": `"v1"`, "Last-Modified": "Wed, 02 Dec 2026 12:00:00 GMT", "Set-Cookie": "x=y"}}
	peers.files["mac-mini-2/characters/shiba/a b%.png"] = fakeFile{status: http.StatusOK, body: "png"}
	peers.files["mac-mini-2/big.png"] = fakeFile{status: http.StatusOK, body: "x", length: maxRelayedDisplay + 1}
	peers.files["mac-mini-2/chunked.png"] = fakeFile{status: http.StatusOK, body: "x", length: -1}
	peers.files["mac-mini-2/broken.json"] = fakeFile{status: http.StatusInternalServerError, body: "boom"}
	peers.files["mac-mini-2/moved.json"] = fakeFile{status: http.StatusFound, header: map[string]string{"Location": "http://192.0.2.99/"}}
	f := startLAN(t, Options{Peers: peers})
	cookie := f.cookie()
	get := func(path string, extra ...string) (*http.Response, string) {
		t.Helper()
		headers := map[string]string{"Cookie": cookie}
		for i := 0; i+1 < len(extra); i += 2 {
			headers[extra[i]] = extra[i+1]
		}
		return f.get(path, headers)
	}
	opened := func() string {
		t.Helper()
		select {
		case got := <-peers.opened:
			return got
		default:
			return ""
		}
	}

	resp, body := get("/peers/mac-mini-2/v1/display/display.json")
	h := resp.Header
	if resp.StatusCode != http.StatusOK || body != `{"version":1}` || h.Get("Content-Type") != "application/json" || h.Get("ETag") != `"v1"` ||
		h.Get("Last-Modified") == "" || h.Get("Content-Length") != "13" || h.Get("Cache-Control") != "no-cache" ||
		h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Set-Cookie") != "" {
		t.Errorf("中継 = %d %q %v", resp.StatusCode, body, h)
	}
	// 仲間には、条件付き GET のヘッダーのほかは渡さない (見ている端末の Cookie も)
	if got := opened(); got != "mac-mini-2 display.json GET  " {
		t.Errorf("仲間への要求 = %q", got)
	}
	peers.files["mac-mini-2/display.json"] = fakeFile{status: http.StatusNotModified, header: map[string]string{"ETag": `"v1"`}}
	if resp, body := get("/peers/mac-mini-2/v1/display/display.json", "If-None-Match", `"v1"`); resp.StatusCode != http.StatusNotModified ||
		body != "" || resp.Header.Get("ETag") != `"v1"` {
		t.Errorf("変わっていないファイル = %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if got := opened(); got != `mac-mini-2 display.json GET "v1" ` {
		t.Errorf("条件付きの要求 = %q", got)
	}
	if resp, body := get("/peers/mac-mini-2/v1/display/characters/shiba/a%20b%25.png"); resp.StatusCode != http.StatusOK || body != "png" ||
		resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("escape した名前 = %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if got := opened(); got != "mac-mini-2 characters/shiba/a b%.png GET  " {
		t.Errorf("escape した名前の要求 = %q", got)
	}
	if resp := f.request(http.MethodHead, "/peers/mac-mini-2/v1/display/characters/shiba/a%20b%25.png", map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusOK ||
		resp.Header.Get("Content-Length") != "3" {
		t.Errorf("HEAD = %d %v", resp.StatusCode, resp.Header)
	}
	if got := opened(); !strings.Contains(got, " HEAD ") {
		t.Errorf("HEAD の要求 = %q", got)
	}

	// 名簿に無い仲間・形の正しくないパスは、仲間に問い合わせずに 404
	for _, path := range []string{"/peers/mac-mini-9/v1/display/display.json", "/peers/mac-mini-2/v1/state", "/peers/mac-mini-2/v1/events",
		"/peers/mac-mini-2/v1/display/", "/peers/mac-mini-2/v1/display/../../v1/state", "/peers/mac-mini-2/v1/display/.git/config",
		"/peers/mac-mini-2/v1/display/a//b.json", "/peers/mac-mini-2", "/peers/", "/peers//v1/display/display.json",
		"/peers/mac-mini-2/display.json"} {
		if resp, body := get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d %q", path, resp.StatusCode, body)
		}
		if got := opened(); got != "" {
			t.Errorf("GET %s で仲間に問い合わせた: %q", path, got)
		}
	}
	// 仲間の 404 は 404、ほかの答え・大きすぎるもの・長さの分からないもの・つながらないときは 502
	if resp, _ := get("/peers/mac-mini-2/v1/display/nai.json"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("仲間に無いファイル = %d", resp.StatusCode)
	}
	for _, name := range []string{"big.png", "chunked.png", "broken.json", "moved.json"} {
		if resp, body := get("/peers/mac-mini-2/v1/display/" + name); resp.StatusCode != http.StatusBadGateway || strings.Contains(body, "boom") ||
			resp.Header.Get("Location") != "" {
			t.Errorf("%s = %d %q %v", name, resp.StatusCode, body, resp.Header)
		}
	}
	peers.mu.Lock()
	peers.openErr = errors.New("つながらない")
	peers.mu.Unlock()
	if resp, _ := get("/peers/mac-mini-2/v1/display/display.json"); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("つながらない仲間 = %d", resp.StatusCode)
	}

	// 名簿を持たない待ち受けには無い (この Mac の中の待ち受けも同じ)
	none := startLAN(t, Options{})
	if resp, _ := none.get("/peers/mac-mini-2/v1/display/display.json", map[string]string{"Cookie": none.cookie()}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("名簿の無い待ち受け = %d", resp.StatusCode)
	}
	if resp, _ := start(t, Options{}).get("/peers/mac-mini-2/v1/display/display.json", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("この Mac の中の待ち受け = %d", resp.StatusCode)
	}
}

// fullPeerSnapshot は、仲間が配る snapshot の例。実行中と最近終わったジョブ・ランナーの登録先・検査の警告・エージェントの版と、
// この版の知らない項目 (future) を持つ。
const fullPeerSnapshot = `{"type":"snapshot","v":1,"machine":{"id":"mac-mini-3","displayName":"ぽち 3 号"},"state":"working",` +
	`"runners":[{"name":"mac-mini-3-a","scope":"org:mylab","status":"busy","job":{"repo":"mylab/secret-paper","workflow":"build",` +
	`"job":"latex","actor":"alice","event":"push","ref":"main","startedAt":"2026-12-02T12:00:00Z",` +
	`"url":"https://github.com/mylab/secret-paper/actions/runs/1/job/2"}},` +
	`{"name":"mac-mini-3-b","scope":"org:mylab","status":"idle","job":null}],` +
	`"queue":["secret-queue"],"recent":[{"repo":"mylab/secret-thesis","workflow":"test","actor":"bob","event":"pull_request","ref":"feature/x",` +
	`"conclusion":"failure","finishedAt":"2026-12-02T11:59:00Z","concludedAt":"2026-12-02T11:59:05Z"}],` +
	`"host":{"cpu":0.5,"mem":0.25,"thermal":"nominal","swap":{"usedBytes":1024,"inBytesPerSec":0,"outBytesPerSec":0}},` +
	`"sync":{"status":"ok","revision":"abc123","checkedAt":"2026-12-02T12:00:00Z"},` +
	`"doctor":{"warnings":["filevault-off"]},` +
	`"agent":{"version":"0.9.0","startedAt":"2026-12-02T10:00:00Z","update":null},` +
	`"runnerList":{"checkedAt":"2026-12-02T12:00:00Z"},"future":"secret-future"}`

// summarizedPeerSnapshot は、fullPeerSnapshot の要約。
const summarizedPeerSnapshot = `{"type":"snapshot","v":1,"machine":{"id":"mac-mini-3","displayName":"ぽち 3 号"},"state":"working",` +
	`"runners":[{"name":"mac-mini-3-a","scope":"","status":"busy","job":null},{"name":"mac-mini-3-b","scope":"","status":"idle","job":null}],` +
	`"recent":[],"host":{"cpu":0.5,"mem":0.25,"thermal":"nominal","swap":{"usedBytes":1024,"inBytesPerSec":0,"outBytesPerSec":0}},` +
	`"sync":{"status":"ok","revision":"abc123","checkedAt":"2026-12-02T12:00:00Z"},"doctor":null,"agent":null,` +
	`"runnerList":{"checkedAt":"2026-12-02T12:00:00Z"}}`

// leakedWords は、要約に残ってはいけない語 (ジョブ・登録先・検査の警告・エージェントの版・知らない項目)。
var leakedWords = []string{"secret", "alice", "bob", "latex", "feature/x", "github.com", "org:mylab", "filevault", "0.9.0", "future"}

// sameJSON は、a と b が同じ JSON の値かを返す (キーの順と空白は見ない)。
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("%s: %v", a, err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return reflect.DeepEqual(x, y)
}

// 要約は、許した項目だけを残す。落とした形も snapshot として正しい。読めないものは null にする。
func TestSummarizePeer(t *testing.T) {
	got := summarizePeer(json.RawMessage(fullPeerSnapshot))
	if !sameJSON(t, got, []byte(summarizedPeerSnapshot)) {
		t.Errorf("要約 = %s", got)
	}
	for _, word := range leakedWords {
		if strings.Contains(string(got), word) {
			t.Errorf("要約に %q が残った: %s", word, got)
		}
	}
	if problems := schematest.LoadSnapshot(t).ValidateStrict(got); len(problems) > 0 {
		t.Errorf("要約がスキーマに合わない: %s\n  %s", got, strings.Join(problems, "\n  "))
	}
	// ランナーの無い仲間も、配列を null にしない
	if got := summarizePeer(json.RawMessage(`{"type":"snapshot","v":1,"machine":{"id":"mac-mini-3","displayName":""},"state":"idle"}`)); !strings.Contains(string(got), `"runners":[]`) {
		t.Errorf("ランナーの無い仲間 = %s", got)
	}
	// この版の知らない状態も通す (読めない仲間にしない)
	if got := summarizePeer(json.RawMessage(strings.Replace(fullPeerSnapshot, `"state":"working"`, `"state":"dancing"`, 1))); !strings.Contains(string(got), `"state":"dancing"`) {
		t.Errorf("知らない状態の仲間 = %s", got)
	}
	for _, raw := range []string{"", "null", "{", `"text"`, "[]", "1"} {
		if got := summarizePeer(json.RawMessage(raw)); got != nil {
			t.Errorf("summarizePeer(%q) = %s、want nil", raw, got)
		}
	}
}

// この Mac の中の待ち受け (ローカル表示が読む) も、この Mac と仲間の状態を 1 本の SSE で送る。
// 仲間は要約し、この Mac は /v1/events と同じものを送る。CORS とオリジンの検査は、ほかのパスと同じ。
func TestLocalPeerEvents(t *testing.T) {
	peers := newFakePeers()
	peers.setStates(peerState("mac-mini-3", true, fullPeerSnapshot), peerState("mac-mini-4", false, ""))
	r := start(t, Options{Peers: peers, AllowedOrigins: []string{"http://localhost:8080"}})
	r.model.SetMachine("mac-mini-2", "ぽち 2 号")
	r.model.ApplyHookEvents([]jobhook.Event{started("mac-mini-2-a", 1, t0)})

	if resp, _ := r.get(protocol.PeerEventsPath, map[string]string{"Origin": "https://evil.example"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("許していないオリジン = %d", resp.StatusCode)
	}
	s := r.eventsAt(protocol.PeerEventsPath, map[string]string{"Origin": "http://localhost:8080"})
	if s.resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:8080" || s.resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("ヘッダー = %v", s.resp.Header)
	}
	want := []protocol.PeerMachine{{ID: "mac-mini-2", Self: true}, {ID: "mac-mini-3"}, {ID: "mac-mini-4"}}
	if got := s.peerMachines(); !slices.Equal(got, want) {
		t.Fatalf("並べるマシン = %+v", got)
	}
	// この Mac は、いま /v1/events で配っているものと同じ (ジョブの中身も載る)
	if got := s.peerState(); got.ID != "mac-mini-2" || !got.Self || !strings.Contains(string(got.Snapshot), "mylab/paper") {
		t.Errorf("この Mac の状態 = %+v %s", got, got.Snapshot)
	}
	got := s.peerState()
	if got.ID != "mac-mini-3" || got.Self || !got.Connected || !sameJSON(t, got.Snapshot, []byte(summarizedPeerSnapshot)) {
		t.Errorf("仲間の状態 = %+v %s", got, got.Snapshot)
	}
	if got := s.peerState(); got.ID != "mac-mini-4" || got.Connected || string(got.Snapshot) != "null" {
		t.Errorf("読めていない仲間の状態 = %+v %s", got, got.Snapshot)
	}

	// 要約に残らない項目だけが変わっても送らない。要約が変われば送る
	peers.setStates(peerState("mac-mini-3", true, strings.Replace(fullPeerSnapshot, "alice", "carol", 1)), peerState("mac-mini-4", false, ""))
	r.model.SetHost(&protocol.Host{CPU: 0.5, Mem: 0.5, Thermal: protocol.ThermalNominal})
	if got := s.peerState(); got.ID != "mac-mini-2" {
		t.Errorf("要約の変わらない仲間を送った: %+v %s", got, got.Snapshot)
	}
	peers.setStates(peerState("mac-mini-3", false, strings.Replace(fullPeerSnapshot, `"state":"working"`, `"state":"failure"`, 1)), peerState("mac-mini-4", false, ""))
	got = s.peerState()
	if got.ID != "mac-mini-3" || got.Connected || !strings.Contains(string(got.Snapshot), `"state":"failure"`) || strings.Contains(string(got.Snapshot), "secret") {
		t.Errorf("変わった仲間 = %+v %s", got, got.Snapshot)
	}

	// 名簿を持たなければ、この Mac だけを送る
	alone := start(t, Options{})
	alone.model.SetMachine("mac-mini-2", "")
	a := alone.eventsAt(protocol.PeerEventsPath, nil)
	if got := a.peerMachines(); !slices.Equal(got, []protocol.PeerMachine{{ID: "mac-mini-2", Self: true}}) {
		t.Errorf("名簿の無いときに並べるマシン = %+v", got)
	}
}

// この Mac の中の待ち受けも、名簿の仲間の display/ を中継する。CORS とオリジンの検査は、この Mac の display/ と同じ。
func TestLocalPeerDisplay(t *testing.T) {
	peers := newFakePeers(protocol.PeerEntry{ID: "mac-mini-3", URL: "http://192.0.2.13:27625/", Connected: true})
	peers.files["mac-mini-3/display.json"] = fakeFile{status: http.StatusOK, body: `{"version":1}`, header: map[string]string{"Content-Type": "application/json"}}
	r := start(t, Options{Peers: peers, AllowedOrigins: []string{"http://localhost:8080"}})
	opened := func() string {
		t.Helper()
		select {
		case got := <-peers.opened:
			return got
		default:
			return ""
		}
	}

	resp, body := r.get("/peers/mac-mini-3/v1/display/display.json", map[string]string{"Origin": "http://localhost:8080"})
	h := resp.Header
	if resp.StatusCode != http.StatusOK || body != `{"version":1}` || h.Get("Access-Control-Allow-Origin") != "http://localhost:8080" ||
		h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" || h.Get("Cache-Control") != "no-cache" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("中継 = %d %q %v", resp.StatusCode, body, h)
	}
	if got := opened(); got != "mac-mini-3 display.json GET  " {
		t.Errorf("仲間への要求 = %q", got)
	}
	if resp, _ := r.get("/peers/mac-mini-9/v1/display/display.json", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("名簿に無い仲間 = %d", resp.StatusCode)
	}
	if resp, _ := r.get("/peers/mac-mini-3/v1/display/display.json", map[string]string{"Origin": "https://evil.example"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("許していないオリジン = %d", resp.StatusCode)
	}
	if resp := r.request(http.MethodPost, "/peers/mac-mini-3/v1/display/display.json", nil); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", resp.StatusCode)
	}
	if got := opened(); got != "" {
		t.Errorf("断った要求で仲間に問い合わせた: %q", got)
	}
}

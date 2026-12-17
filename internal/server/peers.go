package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// 仲間 (閲覧のトークンを共有する、同じネットワークの pochi。docs/decisions/0064)。別の端末向けの待ち受けだけが答える。

// MaxPeerEventClients は、仲間を名乗る SSE の接続の数の上限。ブラウザ向けの上限 (DefaultMaxEventClients) とは別に数え、
// ブラウザの接続が仲間に押し出されないようにする。仲間は 15 台までなので、つなぎ直しの重なりに 1 本を足してある。
const MaxPeerEventClients = 16

// maxRelayedDisplay は、中継する仲間の display/ のファイル 1 つの大きさの上限 (1 ファイルは 16 MiB まで — docs/decisions/0021)。
const maxRelayedDisplay = 16 << 20

// Peers は仲間の名簿 (internal/peers の Manager)。
type Peers interface {
	// List は名簿の仲間を返す (自分を含めない)。
	List() []protocol.PeerEntry
	// Announce は、仲間を名乗って /v1/events を読みに来た相手を知らせる。addr は接続元の IP アドレスと名乗ったポート。
	// 確かめるのは受け取った側で、すぐに戻る。
	Announce(id string, addr netip.AddrPort)
	// States は、名簿の仲間の状態 (最後に読めた snapshot) を返す (自分を含めない)。
	States() []protocol.PeerState
	// Subscribe は、名簿か仲間の状態が変わったかもしれないときに 1 つ値が届くチャネルを返す。cancel で通知を止める。
	Subscribe() (changed <-chan struct{}, cancel func())
	// OpenDisplay は、名簿の仲間 id の display/ の name を読み始め、仲間の答えをそのまま返す。method は GET か HEAD で、
	// header は条件付き GET のヘッダー (If-None-Match・If-Modified-Since) だけ。本文は呼ぶ側が閉じる。
	OpenDisplay(ctx context.Context, id, name, method string, header http.Header) (*http.Response, error)
}

// eventPool は、同時に張れる SSE の接続の数。
type eventPool struct {
	open  atomic.Int64
	limit int64
}

// acquire は 1 本ぶんの枠を取る。取れなければ false。
func (p *eventPool) acquire() bool {
	if p.open.Add(1) > p.limit {
		p.open.Add(-1)
		return false
	}
	return true
}

func (p *eventPool) release() { p.open.Add(-1) }

// eventPool は、r の SSE を数える枠を返す。仲間を名乗っていれば、別の端末向けの待ち受けでは仲間の枠。
func (s *Server) eventPool(r *http.Request) *eventPool {
	if s.lan != nil && r.Header.Get(protocol.PeerIDHeader) != "" {
		return &s.lan.peerEvents
	}
	return &s.events
}

// announce は、仲間を名乗る接続を名簿へ知らせる。名乗りの形が正しくなければ知らせない (確かめは名簿の側)。
func (s *Server) announce(r *http.Request) {
	if s.lan == nil || s.lan.Peers == nil {
		return
	}
	id := r.Header.Get(protocol.PeerIDHeader)
	port, err := strconv.ParseUint(r.Header.Get(protocol.PeerPortHeader), 10, 16)
	if id == "" || err != nil || port == 0 {
		return
	}
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return
	}
	s.lan.Peers.Announce(id, netip.AddrPortFrom(remote.Addr(), uint16(port)))
}

// servePeers は名簿を返す。名簿を持たない (Peers が無い) ときは 404。
func (l *lan) servePeers(w http.ResponseWriter, r *http.Request, s *Server) {
	if l.Peers == nil {
		http.NotFound(w, r)
		return
	}
	list := protocol.PeerList{Peers: l.Peers.List()}
	if list.Peers == nil {
		list.Peers = []protocol.PeerEntry{}
	}
	data, err := json.Marshal(list)
	if err != nil {
		s.logf("server: 仲間の名簿を JSON にできない: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setWriteDeadline(w, s.writeTimeout)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)+1))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(append(data, '\n'))
}

// servePeerEvents は、一覧のページ (renderer/peers.html) に、この Mac と仲間の全員の状態を 1 本の SSE で送る。
//
// 最初に並べるマシンの一覧 (protocol.EventPeers) と 1 台ずつの状態 (protocol.EventPeer) を送り、以降は変わったものだけを送る。
// ブラウザが読むものなので、ブラウザの枠で数える。名簿を持たない (Peers が無い) ときは、この Mac だけを送る。
func (s *Server) servePeerEvents(w http.ResponseWriter, r *http.Request, alive func() bool) {
	if !s.events.acquire() {
		http.Error(w, "too many event streams", http.StatusServiceUnavailable)
		return
	}
	defer s.events.release()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}

	// 先に購読する。最初に送るものを作ってから購読するまでの間の変化を取りこぼさない
	changed, cancel := s.source.Subscribe()
	defer cancel()
	var peersChanged <-chan struct{}
	if peers := s.lan.Peers; peers != nil {
		c, cancelPeers := peers.Subscribe()
		defer cancelPeers()
		peersChanged = c
	}
	ticks, stop := s.newTicker(s.keepAlive)
	defer stop()

	write := s.sseWriter(w, alive)
	var machines []byte         // 最後に送った一覧
	sent := map[string][]byte{} // マシン ID ごとに、最後に送った状態
	send := func() error {
		var chunks [][]byte
		event := func(name string, data []byte) {
			chunks = append(chunks, []byte("event: "+name+"\ndata: "), data, []byte("\n\n"))
		}
		states := s.peerStates()
		list := protocol.PeerMachines{Machines: make([]protocol.PeerMachine, 0, len(states))}
		for _, st := range states {
			list.Machines = append(list.Machines, protocol.PeerMachine{ID: st.ID, Self: st.Self})
		}
		if data, err := json.Marshal(list); err != nil {
			s.logf("server: 並べるマシンの一覧を JSON にできない: %v", err)
		} else if !bytes.Equal(data, machines) {
			machines = data
			event(protocol.EventPeers, data)
			for id := range sent {
				if !slices.ContainsFunc(list.Machines, func(m protocol.PeerMachine) bool { return m.ID == id }) {
					delete(sent, id)
				}
			}
		}
		for _, st := range states {
			data, err := json.Marshal(st)
			if err != nil {
				// 仲間から届いた snapshot は JSON として確かめてあるので、ふつうは起きない
				s.logf("server: %s の状態を JSON にできない: %v", st.ID, err)
				continue
			}
			if !bytes.Equal(data, sent[st.ID]) {
				sent[st.ID] = data
				event(protocol.EventPeer, data)
			}
		}
		if len(chunks) == 0 {
			return nil
		}
		return write(chunks...)
	}

	if err := send(); err != nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-peersChanged:
		case <-ticks:
			if err := write([]byte(keepAliveLine)); err != nil {
				return
			}
			continue
		}
		if err := send(); err != nil {
			return
		}
	}
}

// peerStates は、この Mac と名簿の仲間の状態を、マシン ID の順に返す。
func (s *Server) peerStates() []protocol.PeerState {
	self := s.source.Snapshot()
	data, err := json.Marshal(self)
	if err != nil {
		s.logf("server: snapshot を JSON にできない: %v", err)
		data = nil
	}
	states := []protocol.PeerState{{ID: self.Machine.ID, Self: true, Connected: true, Snapshot: data}}
	if s.lan.Peers != nil {
		for _, st := range s.lan.Peers.States() {
			// 名簿は自分を載せないが、同じ ID を名乗る相手がいても、この Mac を 2 つ並べない
			if st.ID == self.Machine.ID {
				continue
			}
			st.Self = false
			states = append(states, st)
		}
	}
	slices.SortStableFunc(states, func(a, b protocol.PeerState) int { return strings.Compare(a.ID, b.ID) })
	return states
}

// servePeerDisplay は、名簿の仲間の display/ のファイル 1 つを中継する。rest は "<マシン ID>/v1/display/<パス>"。
//
// 一覧のページの中の renderer は、仲間の display/ をここから読む (同じオリジンなので、Cookie も CSP もこのサーバーのもの)。
// 名簿に無い仲間・形の正しくないパスは 404、仲間が答えないときは 502。この Mac の serveDisplay と同じく、中身は解釈しない。
func (s *Server) servePeerDisplay(w http.ResponseWriter, r *http.Request, rest string) {
	peers := s.lan.Peers
	id, name, ok := strings.Cut(rest, "/")
	if ok {
		name, ok = strings.CutPrefix(name, "v1/display/")
	}
	if peers == nil || !ok || !validDisplayPath(name) ||
		!slices.ContainsFunc(peers.List(), func(e protocol.PeerEntry) bool { return e.ID == id }) {
		http.NotFound(w, r)
		return
	}
	// 仲間に渡すのは条件付き GET のヘッダーだけ。見ている端末の Cookie などは渡さない
	conditional := http.Header{}
	for _, key := range []string{"If-None-Match", "If-Modified-Since"} {
		if v := r.Header.Get(key); v != "" {
			conditional.Set(key, v)
		}
	}
	resp, err := peers.OpenDisplay(r.Context(), id, name, r.Method, conditional)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	h := w.Header()
	copyHeaders := func(keys ...string) {
		for _, key := range keys {
			if v := resp.Header.Get(key); v != "" {
				h.Set(key, v)
			}
		}
	}
	switch resp.StatusCode {
	case http.StatusOK:
		// 大きさの分からないものは、上限を確かめられないので中継しない (仲間の serveDisplay は必ず長さを付ける)
		if resp.ContentLength < 0 || resp.ContentLength > maxRelayedDisplay {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		copyHeaders("ETag", "Last-Modified")
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			h.Set("Content-Type", ct)
		} else {
			h.Set("Content-Type", "application/octet-stream")
		}
		h.Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	case http.StatusNotModified:
		copyHeaders("ETag", "Last-Modified")
	case http.StatusNotFound:
		http.NotFound(w, r)
		return
	default:
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	// serveDisplay と同じく、毎回確かめ直させ、置かれた HTML をこのオリジンのページとして動かさせない
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.WriteHeader(resp.StatusCode)
	if resp.StatusCode != http.StatusOK || r.Method == http.MethodHead {
		return
	}
	s.setWriteDeadline(w, displayWriteTimeout)
	// 途中で切れるのは、見ている端末がページを閉じたときがほとんどなので記録しない (serveDisplay と同じ)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, resp.ContentLength))
}

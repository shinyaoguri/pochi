package server

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"strconv"
	"sync/atomic"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// 仲間 (閲覧のトークンを共有する、同じネットワークの pochi。docs/decisions/0064)。別の端末向けの待ち受けだけが答える。

// MaxPeerEventClients は、仲間を名乗る SSE の接続の数の上限。ブラウザ向けの上限 (DefaultMaxEventClients) とは別に数え、
// ブラウザの接続が仲間に押し出されないようにする。仲間は 15 台までなので、つなぎ直しの重なりに 1 本を足してある。
const MaxPeerEventClients = 16

// Peers は仲間の名簿 (internal/peers の Manager)。
type Peers interface {
	// List は名簿の仲間を返す (自分を含めない)。
	List() []protocol.PeerEntry
	// Announce は、仲間を名乗って /v1/events を読みに来た相手を知らせる。addr は接続元の IP アドレスと名乗ったポート。
	// 確かめるのは受け取った側で、すぐに戻る。
	Announce(id string, addr netip.AddrPort)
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

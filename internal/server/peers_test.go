package server

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// fakePeers は名簿の代わり。名乗りを受け取った順に announced へ流す。
type fakePeers struct {
	mu        sync.Mutex
	list      []protocol.PeerEntry
	announced chan string
}

func newFakePeers(list ...protocol.PeerEntry) *fakePeers {
	return &fakePeers{list: list, announced: make(chan string, 64)}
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

func withPeers(p Peers) func(*LANOptions) {
	return func(o *LANOptions) { o.Peers = p }
}

// 名簿は、Cookie を持つ相手にだけ、別の端末向けの待ち受けで配る。
func TestLANPeerList(t *testing.T) {
	entries := []protocol.PeerEntry{
		{ID: "mac-mini-2", URL: "http://192.0.2.12:27625/", Connected: true},
		{ID: "mac-mini-3", URL: "http://192.0.2.13:27625/"},
	}
	f := startLAN(t, Options{}, withPeers(newFakePeers(entries...)))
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
	empty := startLAN(t, Options{}, withPeers(newFakePeers()))
	if _, body := empty.get(protocol.PeersPath, map[string]string{"Cookie": empty.cookie()}); body != `{"peers":[]}`+"\n" {
		t.Errorf("空の名簿 = %q", body)
	}
	// 名簿を持たない待ち受けと、この Mac の中の待ち受けは答えない
	none := startLAN(t, Options{})
	if resp, _ := none.get(protocol.PeersPath, map[string]string{"Cookie": none.cookie()}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("名簿の無い待ち受け = %d", resp.StatusCode)
	}
	if resp, _ := start(t, Options{}).get(protocol.PeersPath, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("この Mac の中の待ち受け = %d", resp.StatusCode)
	}
}

// 仲間を名乗る SSE は、ブラウザとは別の枠で数え、名簿へ知らせる。
func TestLANPeerStreamsUseTheirOwnPool(t *testing.T) {
	peers := newFakePeers()
	f := startLAN(t, Options{MaxEventClients: 1}, withPeers(peers))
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

	// この Mac の中の待ち受けでは、名乗っても枠は分けない
	local := start(t, Options{MaxEventClients: 1})
	local.events(peer("mac-mini-2")).snapshot()
	if resp, _ := local.get(eventsPath, peer("mac-mini-3")); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("この Mac の中の 2 本目 = %d", resp.StatusCode)
	}
}

// 名乗りの形が正しくないとき・入っていないとき・HEAD では、名簿へ知らせない。
func TestLANAnnounceNeedsValidRequest(t *testing.T) {
	peers := newFakePeers()
	f := startLAN(t, Options{}, withPeers(peers))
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

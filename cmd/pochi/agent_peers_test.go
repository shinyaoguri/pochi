package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/peers"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/state"
)

// peerAgent は、別の端末から見せているエージェント 1 台 (仲間の結合テスト用)。
type peerAgent struct {
	id     string
	f      *wiredFixture
	agent  *testAgent
	client *lanClient
}

// startPeerAgent は、マシン ID が id で、閲覧のトークン token を持つエージェントを動かす。
// seed は名簿のファイルに置く仲間 (`pochi lan on --join` が書くもの)。待ち受けは 127.0.0.1 のポート違いにする。
func startPeerAgent(t *testing.T, id, token string, seed ...*peerAgent) *peerAgent {
	t.Helper()
	f := newWiredFixture(t)
	f.machine.ID = id
	f.machine.ConfigRepo = machine.DefaultConfigRepo("mylab", id)
	f.machine.LANPort = 27700
	if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
		t.Fatal(err)
	}
	if err := lantoken.Save(lanTokenPath(f.layout), token); err != nil {
		t.Fatal(err)
	}
	var entries []peers.Entry
	for _, s := range seed {
		entries = append(entries, peers.Entry{ID: s.id, URL: s.client.base + "/"})
	}
	if err := peers.Save(lanPeersPath(f.layout), entries); err != nil {
		t.Fatal(err)
	}
	p := &peerAgent{id: id, f: f, client: &lanClient{t: t}}
	f.listenLAN = func(string) (net.Listener, error) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			p.client.base = "http://" + ln.Addr().String()
		}
		return ln, err
	}
	p.agent = f.start()
	if code := p.client.login(token); code != http.StatusNoContent {
		t.Fatalf("%s に入れない: %d", id, code)
	}
	return p
}

// roster は、このエージェントの名簿を "<id> <connected>" の形で返す。
func (p *peerAgent) roster() []string {
	resp, body := p.client.do(http.MethodGet, protocol.PeersPath, "")
	if resp.StatusCode != http.StatusOK {
		p.client.t.Fatalf("%s の GET %s = %d %q", p.id, protocol.PeersPath, resp.StatusCode, body)
	}
	var list protocol.PeerList
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		p.client.t.Fatal(err)
	}
	var out []string
	for _, e := range list.Peers {
		out = append(out, fmt.Sprintf("%s %v", e.ID, e.Connected))
	}
	return out
}

func waitRoster(t *testing.T, p *peerAgent, want ...string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		got := p.roster()
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s の名簿 = %v、want %v\nログ:\n%s", p.id, got, want, p.agent.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 1 台ずつ知るだけで (C は B を、B は A を)、名乗りと名簿の交換で全員がつながる。
// トークンを作り直した 1 台は、ほかの仲間の名簿から外れ、自分の名簿も空になる。
func TestAgentPeersFindEachOther(t *testing.T) {
	token := lantoken.New()
	a := startPeerAgent(t, "mac-mini-1", token)
	b := startPeerAgent(t, "mac-mini-2", token, a)
	c := startPeerAgent(t, "mac-mini-3", token, b)

	waitRoster(t, a, "mac-mini-2 true", "mac-mini-3 true")
	waitRoster(t, b, "mac-mini-1 true", "mac-mini-3 true")
	waitRoster(t, c, "mac-mini-1 true", "mac-mini-2 true")

	// 名簿は、起こし直したときのためにファイルにも残る
	deadline := time.Now().Add(15 * time.Second)
	for {
		entries, err := peers.Load(lanPeersPath(a.f.layout))
		if err == nil && len(entries) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("A の名簿のファイル = %+v (%v)", entries, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// B だけがトークンを作り直すと、B は仲間から外れる
	if err := lantoken.Save(lanTokenPath(b.f.layout), lantoken.New()); err != nil {
		t.Fatal(err)
	}
	waitRoster(t, a, "mac-mini-3 true")
	waitRoster(t, c, "mac-mini-1 true")
	b.client.cookie = nil
	if code := b.client.login(token); code != http.StatusUnauthorized {
		t.Fatalf("作り直した B に古いトークンで入れた: %d", code)
	}

	for _, p := range []*peerAgent{a, b, c} {
		logs := p.agent.stderr.String()
		if strings.Contains(logs, token) {
			t.Errorf("%s のログにトークンが出ている:\n%s", p.id, logs)
		}
	}
	if logs := a.agent.stderr.String(); !strings.Contains(logs, "仲間 mac-mini-2 (") || !strings.Contains(logs, "とつながりました") {
		t.Errorf("A のログ:\n%s", logs)
	}
}

// 自分のマシン ID が分からない動かし方 (マシン側の設定も --config-dir も無い) では、仲間を持たない。
func TestOpenLANPeersNeedMachineID(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "lan-token")
	if err := lantoken.Save(tokenFile, lantoken.New()); err != nil {
		t.Fatal(err)
	}
	deps := agentDeps{listenLAN: func(string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }}
	logger := log.New(io.Discard, "", 0)
	for selfID, want := range map[string]bool{"": false, "mac-mini-1": true} {
		view, err := openLAN(deps, ":0", tokenFile, filepath.Join(dir, peers.FileName), selfID, server.Options{Source: state.New(state.Options{})}, logger)
		if err != nil {
			t.Fatal(err)
		}
		view.ln.Close()
		if got := view.peers != nil; got != want {
			t.Errorf("マシン ID %q: 名簿を作った = %v", selfID, got)
		}
	}
}

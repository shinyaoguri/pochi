package main

import (
	"bufio"
	"context"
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
	// 偽の GitHub が持つのは mac-mini-1 の設定リポジトリだけ。ほかの台は設定を取れず、display/ を配らない
	if id == "mac-mini-1" {
		f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	}
	f.roomFile = roomFilePath(f.layout)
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

// waitPeerEvents は、一覧のページの SSE (/v1/peers/events) を読み、want のマシンが並び、全員の状態がつながった snapshot で
// 届くまで待つ。
func waitPeerEvents(t *testing.T, p *peerAgent, want ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.client.base+protocol.PeerEventsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(p.client.cookie)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s の GET %s = %d", p.id, protocol.PeerEventsPath, resp.StatusCode)
	}
	var machines []string
	connected := map[string]bool{}
	br := bufio.NewReader(resp.Body)
	event := ""
	for {
		ok := slices.Equal(machines, want)
		for _, id := range want {
			ok = ok && connected[id]
		}
		if ok {
			return
		}
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("%s の一覧 = %v、つながった = %v、want %v: %v", p.id, machines, connected, want, err)
		}
		line = strings.TrimSuffix(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == protocol.EventPeers:
			var list protocol.PeerMachines
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &list); err != nil {
				t.Fatal(err)
			}
			machines = nil
			for _, m := range list.Machines {
				machines = append(machines, m.ID)
				if m.Self != (m.ID == p.id) {
					t.Errorf("%s の一覧で %s の self = %v", p.id, m.ID, m.Self)
				}
			}
		case strings.HasPrefix(line, "data: ") && event == protocol.EventPeer:
			var st struct {
				ID        string `json:"id"`
				Connected bool   `json:"connected"`
				Snapshot  *struct {
					Machine protocol.Machine `json:"machine"`
				} `json:"snapshot"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &st); err != nil {
				t.Fatal(err)
			}
			connected[st.ID] = st.Connected && st.Snapshot != nil && st.Snapshot.Machine.ID == st.ID
		}
	}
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

	// どの 1 台の一覧のページにも、全員が並ぶ。仲間の display/ は、その 1 台が中継する
	waitPeerEvents(t, a, "mac-mini-1", "mac-mini-2", "mac-mini-3")
	waitPeerEvents(t, c, "mac-mini-1", "mac-mini-2", "mac-mini-3")
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if resp, _ := a.client.do(http.MethodGet, "/v1/display/display.json", ""); resp.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("A が display/ を配らない\nログ:\n%s", a.agent.stderr.String())
		}
	}
	relayed, got := c.client.do(http.MethodGet, "/peers/mac-mini-1/v1/display/display.json", "")
	if relayed.StatusCode != http.StatusOK || got != wiredDisplayJSON || !strings.HasPrefix(relayed.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("C が中継した A の display.json = %d %q %v", relayed.StatusCode, got, relayed.Header)
	}
	if resp, _ := c.client.do(http.MethodGet, "/peers/mac-mini-2/v1/display/display.json", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("display/ の無い B の中継 = %d", resp.StatusCode)
	}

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

// streamedPeer は、/v1/peers/events で届いた 1 台分 (data の行そのものも持つ)。
type streamedPeer struct {
	raw   string
	state protocol.PeerState
}

// waitStreamedPeer は、url の /v1/peers/events を header を付けて読み、id の仲間の状態が ok を満たすまで待つ。
func waitStreamedPeer(t *testing.T, p *peerAgent, url string, header http.Header, id string, ok func(streamedPeer) bool) streamedPeer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s の GET %s = %d %v", p.id, url, resp.StatusCode, resp.Header)
	}
	br := bufio.NewReader(resp.Body)
	event := ""
	var last streamedPeer
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("%s の %s で %s が揃わない (最後 %s): %v\nログ:\n%s", p.id, url, id, last.raw, err, p.agent.stderr.String())
		}
		line = strings.TrimSuffix(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == protocol.EventPeer:
			got := streamedPeer{raw: strings.TrimPrefix(line, "data: ")}
			if err := json.Unmarshal([]byte(got.raw), &got.state); err != nil {
				t.Fatal(err)
			}
			if got.state.ID != id {
				continue
			}
			if last = got; ok(got) {
				return got
			}
		}
	}
}

// ブラウザが読む、この Mac の中の待ち受けにも仲間が並ぶ。仲間の snapshot は要約し、ジョブの中身を出さない (docs/decisions/0065)。
// 別の端末向けの一覧 (トークンあり) には今までどおり載る。仲間の display/ も中継し、名簿 (仲間の URL) は配らない。
func TestAgentShowsPeersToLocalBrowser(t *testing.T) {
	token := lantoken.New()
	a := startPeerAgent(t, "mac-mini-1", token)
	b := startPeerAgent(t, "mac-mini-2", token, a)
	waitRoster(t, a, "mac-mini-2 true")
	waitRoster(t, b, "mac-mini-1 true")

	b.agent.appendHook("mac-mini-2-1", hookLine("started", "mac-mini-2-1", 1, b.f.clock.Now()))
	busy := func(st streamedPeer) bool {
		var snap struct {
			Runners []struct {
				Status string `json:"status"`
			} `json:"runners"`
		}
		return st.state.Connected && json.Unmarshal(st.state.Snapshot, &snap) == nil && len(snap.Runners) == 1 && snap.Runners[0].Status == "busy"
	}
	local := waitStreamedPeer(t, a, a.agent.url+protocol.PeerEventsPath, http.Header{"Origin": {a.agent.url}}, "mac-mini-2", busy)
	for _, word := range []string{"mylab/paper", "alice", "feat/login", "latex", "org:"} {
		if strings.Contains(local.raw, word) {
			t.Errorf("この Mac の中の一覧に、仲間の %q が出ている: %s", word, local.raw)
		}
	}
	if !strings.Contains(local.raw, `"job":null`) || !strings.Contains(local.raw, `"recent":[]`) || !strings.Contains(local.raw, `"agent":null`) {
		t.Errorf("要約の形 = %s", local.raw)
	}
	lan := waitStreamedPeer(t, a, a.client.base+protocol.PeerEventsPath, http.Header{"Cookie": {a.client.cookie.String()}}, "mac-mini-2", busy)
	if !strings.Contains(lan.raw, "mylab/paper") {
		t.Errorf("別の端末向けの一覧に、仲間のジョブが出ない: %s", lan.raw)
	}

	// B の この Mac の中の待ち受けは、A の display/ を中継する。名簿 (仲間の URL) は配らない
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if resp, _ := a.client.do(http.MethodGet, "/v1/display/display.json", ""); resp.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("A が display/ を配らない\nログ:\n%s", a.agent.stderr.String())
		}
	}
	req, err := http.NewRequest(http.MethodGet, b.agent.url+"/peers/mac-mini-1/v1/display/display.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", b.agent.url)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != wiredDisplayJSON || resp.Header.Get("Access-Control-Allow-Origin") != b.agent.url {
		t.Errorf("B が この Mac の中で中継した A の display.json = %d %q %v", resp.StatusCode, body, resp.Header)
	}
	resp, err = http.Get(b.agent.url + protocol.PeersPath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("この Mac の中の GET %s = %d", protocol.PeersPath, resp.StatusCode)
	}
}

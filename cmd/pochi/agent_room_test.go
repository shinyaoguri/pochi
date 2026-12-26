package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/state"
)

func roomPeer(id string, connected bool, room string) protocol.PeerState {
	return protocol.PeerState{ID: id, Connected: connected, Snapshot: json.RawMessage(`{"machine":{"id":"` + id + `"}` + room + `}`)}
}

func TestGrownRoom(t *testing.T) {
	var many []protocol.PeerState
	for i := range 20 {
		many = append(many, roomPeer(fmt.Sprint("m", i), true, ""))
	}
	for _, tt := range []struct {
		name   string
		before int
		states []protocol.PeerState
		want   int
	}{
		{"1 台から始まる", 0, nil, 1},
		{"仲間がいなくなっても縮まない", 5, nil, 5},
		{"切断中の仲間も数える", 1, []protocol.PeerState{roomPeer("a", true, ""), {ID: "b"}}, 3},
		{"仲間の大きい記録を引き継ぐ", 1, []protocol.PeerState{roomPeer("a", true, `,"room":{"machines":9}`)}, 9},
		{"仲間の小さい記録では縮まない", 6, []protocol.PeerState{roomPeer("a", true, `,"room":{"machines":2}`)}, 6},
		{"上限を超える記録は使わない", 1, []protocol.PeerState{roomPeer("a", true, `,"room":{"machines":999}`)}, 2},
		{"負の記録は使わない", 1, []protocol.PeerState{roomPeer("a", true, `,"room":{"machines":-3}`)}, 2},
		{"形の違う記録は使わない", 1, []protocol.PeerState{roomPeer("a", true, `,"room":"big"`)}, 2},
		{"上限で止まる", 1, many, maxRoomMachines},
	} {
		if got := grownRoom(tt.before, tt.states); got != tt.want {
			t.Errorf("%s: %d、want %d", tt.name, got, tt.want)
		}
	}
}

// fakeRoster は、状態の変わらない名簿。
type fakeRoster struct {
	server.Peers
	states []protocol.PeerState
}

func (r fakeRoster) States() []protocol.PeerState         { return r.states }
func (r fakeRoster) Subscribe() (<-chan struct{}, func()) { return nil, func() {} }

// watchUntil は、snapshot の台数が want になるまで部屋を動かし、記録に書いた台数を返す。
func watchUntil(t *testing.T, path string, roster server.Peers, want int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	model := state.New(state.Options{})
	done := make(chan struct{})
	var logs bytes.Buffer
	keeper := openRoom(path, model, agentClock{}, log.New(&logs, "", 0))
	go func() {
		defer close(done)
		keeper.run(ctx, roster, time.Millisecond)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		saved, _ := loadRoom(path)
		if room := model.Snapshot().Room; room != nil && room.Machines == want && saved == want {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("台数が %d にならない: snapshot %+v 記録 %d\n%s", want, model.Snapshot().Room, saved, &logs)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
}

func TestRoomRemembers(t *testing.T) {
	path := filepath.Join(t.TempDir(), roomFileName)
	watchUntil(t, path, nil, 1)
	watchUntil(t, path, fakeRoster{states: []protocol.PeerState{{ID: "a"}, {ID: "b"}}}, 3)
	// 起こし直して、仲間がいなくなっていても残る
	watchUntil(t, path, nil, 3)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("記録のファイル = %v %v", info, err)
	}
	// 壊れた記録は、いまの台数から数え直して書き直す
	if err := os.WriteFile(path, []byte(`{"machines":400}`), 0o600); err != nil {
		t.Fatal(err)
	}
	watchUntil(t, path, fakeRoster{states: []protocol.PeerState{{ID: "a"}}}, 2)
}

// 部屋の記録を読んで snapshot に載せる。手元で試すとき (--config-dir) は、記録に触らない。
func TestAgentServesRoom(t *testing.T) {
	for _, tt := range []struct {
		local bool
		want  int
	}{{false, 7}, {true, 1}} {
		f := newWiredFixture(t)
		f.roomFile = filepath.Join(t.TempDir(), roomFileName)
		if err := saveRoom(f.roomFile, 7); err != nil {
			t.Fatal(err)
		}
		var args []string
		if tt.local {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "pochi.yaml"), []byte("version: 1\nid: mac-mini-1\ngithub:\n  app_id: 1\nrunners: []\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"--config-dir", dir}
		}
		a := f.start(args...)
		s := a.events()
		deadline := time.Now().Add(5 * time.Second)
		for {
			snap, body := a.getState(s)
			if snap.Room != nil {
				if snap.Room.Machines != tt.want {
					t.Errorf("--config-dir %v の部屋 = %s、want %d", tt.local, body, tt.want)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("snapshot に部屋の台数が載らない")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if saved, err := loadRoom(f.roomFile); saved != 7 || err != nil {
			t.Errorf("記録 = %d %v", saved, err)
		}
	}
}

// おやつは部屋の全員で 1 分に 1 回。仲間があげた時刻にも揃える。
func TestRoomTreat(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	model := state.New(state.Options{})
	room := openRoom("", model, agentClock{Now: func() time.Time { return now }}, log.New(&bytes.Buffer{}, "", 0))
	treatAt := func() string {
		if at := model.Snapshot().Room.TreatAt; at != nil {
			return at.Format("15:04:05")
		}
		return ""
	}
	room.observe(nil)
	if treatAt() != "" {
		t.Error("あげる前から時刻がある")
	}
	if wait := room.treat(); wait != 0 || treatAt() != "12:00:00" {
		t.Errorf("最初の 1 つ = %v %s", wait, treatAt())
	}
	now = now.Add(45 * time.Second)
	if wait := room.treat(); wait != 15*time.Second || treatAt() != "12:00:00" {
		t.Errorf("続けてあげた = %v %s", wait, treatAt())
	}
	peer := func(at string) []protocol.PeerState {
		return []protocol.PeerState{roomPeer("a", true, `,"room":{"machines":1,"treatAt":"`+at+`"}`)}
	}
	for _, tt := range []struct{ at, want string }{
		{"2026-12-26T11:59:00Z", "12:00:00"}, // 古いものへは戻らない
		{"2026-12-26T12:05:00Z", "12:00:00"}, // 時計の大きくずれた仲間
		{"きのう", "12:00:00"},
		{"2026-12-26T12:00:40Z", "12:00:40"},
	} {
		if room.observe(peer(tt.at)); treatAt() != tt.want {
			t.Errorf("仲間が %s にあげた = %s、want %s", tt.at, treatAt(), tt.want)
		}
	}
	now = now.Add(54 * time.Second)
	if wait := room.treat(); wait != time.Second {
		t.Errorf("仲間があげてから 59 秒 = %v", wait)
	}
	now = now.Add(time.Second)
	if wait := room.treat(); wait != 0 || treatAt() != "12:01:40" {
		t.Errorf("1 分たった = %v %s", wait, treatAt())
	}
}

// 1 台で閲覧の端末があげたおやつは、仲間の snapshot にも載る。この Mac の中の待ち受けからはあげられない。
func TestAgentsShareTreat(t *testing.T) {
	token := lantoken.New()
	a := startPeerAgent(t, "mac-mini-1", token)
	b := startPeerAgent(t, "mac-mini-2", token, a)
	resp, err := http.Post(a.agent.url+server.TreatPath, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("この Mac の中の待ち受け = %d", resp.StatusCode)
	}
	if resp, body := a.client.do(http.MethodPost, server.TreatPath, ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("おやつ = %d %s", resp.StatusCode, body)
	}
	s := b.agent.events()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		snap, body := b.agent.getState(s)
		if snap.Room != nil && snap.Room.TreatAt != nil && snap.Room.Machines == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("仲間に届かない: %s", body)
		}
	}
}

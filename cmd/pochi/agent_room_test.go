package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// fakeRoster は、States だけに答える名簿。
type fakeRoster struct {
	server.Peers
	states []protocol.PeerState
}

func (r fakeRoster) States() []protocol.PeerState { return r.states }

// watchUntil は、snapshot の台数が want になるまで watchRoom を動かし、記録に書いた台数を返す。
func watchUntil(t *testing.T, path string, roster server.Peers, want int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	model := state.New(state.Options{})
	done := make(chan struct{})
	var logs bytes.Buffer
	go func() {
		defer close(done)
		watchRoom(ctx, path, roster, model, time.Millisecond, log.New(&logs, "", 0))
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

func TestWatchRoomRemembers(t *testing.T) {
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

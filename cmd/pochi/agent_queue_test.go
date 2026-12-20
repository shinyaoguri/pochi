package main

import (
	"encoding/json"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"slices"
	"testing"
)

func TestSharedQueue(t *testing.T) {
	peer := func(id, org string, online bool) protocol.PeerState {
		snap := protocol.NewSnapshot()
		snap.Machine.ID = id
		snap.State = "idle"
		snap.Runners = []protocol.Runner{{Scope: "org:" + org, Status: "idle"}}
		names := []string{id}
		snap.Queue = &names
		data, _ := json.Marshal(snap)
		return protocol.PeerState{ID: id, Connected: online, Snapshot: data}
	}
	peers := []protocol.PeerState{peer("d", "lab", true), peer("a", "other", true), peer("b", "lab", false), peer("c", "lab", true)}
	ids, q := labMembers("lab", "e", peers)
	if !slices.Equal(ids, []string{"b", "c", "d"}) || !slices.Equal(q, []string{"c"}) {
		t.Fatalf("仲間 %v 待ち %v", ids, q)
	}
	_, q = labMembers("lab", "b", peers)
	if q != nil {
		t.Fatal("自分が調べる")
	}
	peers[3].Snapshot = json.RawMessage("null")
	_, q = labMembers("lab", "e", peers)
	if !slices.Equal(q, []string{"d"}) {
		t.Fatalf("代わりの読み手 %v", q)
	}
}

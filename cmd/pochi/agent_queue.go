package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/server"
)

// labMembers は同じ organization の仲間から、ID が最小で確認済みの依頼箱を1つだけ選ぶ。
// 自分より小さい ID からしか受け取らないので循環しない。切断した仲間の古い結果は使わない。
// 仲間の実行中・終了済みジョブの内容は読み取らない。
func labMembers(org, self string, peers []protocol.PeerState) ([]string, []string) {
	var ids, names []string
	source := self
	for _, peer := range peers {
		var snap struct {
			Machine protocol.Machine `json:"machine"`
			Runners []struct {
				Scope string `json:"scope"`
			} `json:"runners"`
			Queue []string `json:"queue"`
		}
		if peer.ID == "" || peer.ID == self || json.Unmarshal(peer.Snapshot, &snap) != nil || snap.Machine.ID != peer.ID {
			continue
		}
		same := false
		for _, r := range snap.Runners {
			if strings.EqualFold(r.Scope, "org:"+org) {
				same = true
				break
			}
		}
		if !same {
			continue
		}
		ids = append(ids, peer.ID)
		if peer.Connected && peer.ID < source && snap.Queue != nil {
			source, names = peer.ID, snap.Queue
		}
	}
	slices.Sort(ids)
	return ids, names
}

func (w *wiring) runQueue(ctx context.Context, peers server.Peers) {
	reader := w.tracker.NewQueueReader()
	var previous []string
	var next time.Time
	for ctx.Err() == nil {
		var states []protocol.PeerState
		if peers != nil {
			states = peers.States()
		}
		ids, shared := labMembers(w.machine.Org, w.machine.ID, states)
		if shared != nil {
			w.model.SetQueue(shared)
			next = time.Time{}
		} else if !time.Now().Before(next) || !slices.Equal(ids, previous) {
			previous = ids
			scan, cancel := context.WithTimeout(ctx, 25*time.Second)
			names, err := reader.Read(scan, ids)
			cancel()
			w.model.SetQueue(names)
			delay := 20 * time.Second
			if err != nil {
				delay = time.Minute
			}
			next = time.Now().Add(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

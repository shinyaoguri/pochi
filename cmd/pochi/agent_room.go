package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/shinyaoguri/pochi/internal/peers"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// 研究室の成長 (docs/decisions/0071)。これまでにいちばん多く集まった台数を覚え、仲間の記録と大きいほうに揃える。
// 減ることが無いので、どの順に、何度読み合っても、つながっている全員が同じ値に落ち着く。

const (
	roomFileName = "room.json"
	// maxRoomMachines は、部屋に集まる台数の上限 (名簿の仲間と自分)。これを超える記録は、壊れているものとして使わない。
	maxRoomMachines = peers.MaxPeers + 1
	// roomInterval は、名簿と仲間の記録を見る間隔。
	roomInterval = 5 * time.Second
)

// roomFilePath は、部屋の記録の置き場。データの根が無い (テスト) なら残さない。
func roomFilePath(l service.Layout) string {
	if l.DataDir == "" {
		return ""
	}
	return filepath.Join(l.DataDir, roomFileName)
}

// grownRoom は、いままでの記録 machines を、名簿の台数 (切断中も数える) と、仲間の記録に合わせて大きくする。
func grownRoom(machines int, states []protocol.PeerState) int {
	machines = max(machines, min(len(states)+1, maxRoomMachines))
	for _, st := range states {
		var snap struct {
			Room *protocol.Room `json:"room"`
		}
		if json.Unmarshal(st.Snapshot, &snap) == nil && snap.Room != nil && snap.Room.Machines <= maxRoomMachines {
			machines = max(machines, snap.Room.Machines)
		}
	}
	return machines
}

// loadRoom は path の記録を読む。無ければ 0。
func loadRoom(path string) (int, error) {
	if path == "" {
		return 0, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var room protocol.Room
	if err := json.NewDecoder(io.LimitReader(f, 1<<10)).Decode(&room); err != nil {
		return 0, fmt.Errorf("%s を読めない: %w", path, err)
	}
	if room.Machines < 1 || room.Machines > maxRoomMachines {
		return 0, fmt.Errorf("%s の台数 %d が正しくない", path, room.Machines)
	}
	return room.Machines, nil
}

// saveRoom は path に権限 600 で書く。一時ファイルに書いてから置き換える。
func saveRoom(path string, machines int) error {
	data, err := json.Marshal(protocol.Room{Machines: machines})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+roomFileName+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	_, err = tmp.Write(append(data, '\n'))
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// watchRoom は、ctx が終わるまで部屋の記録を育て、状態モデルに写す。
// path が空なら残さない。書けなくても、動いている間は覚えておく。
func watchRoom(ctx context.Context, path string, roster server.Peers, model *state.Model, interval time.Duration, logger *log.Logger) {
	saved, err := loadRoom(path)
	if err != nil {
		logger.Printf("部屋の記録を読めません。いまの台数から数え直します: %v", err)
	}
	problems := newRepeated(logger, "部屋の記録を残せません: ", "部屋の記録を、また残せるようになりました")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	machines := saved
	for {
		var states []protocol.PeerState
		if roster != nil {
			states = roster.States()
		}
		machines = grownRoom(machines, states)
		model.SetRoom(machines)
		if path != "" && machines != saved {
			err := saveRoom(path, machines)
			if err == nil {
				saved = machines
			}
			problems.report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

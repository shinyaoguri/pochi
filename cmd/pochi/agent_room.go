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
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/peers"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// 研究室の成長とおやつ (docs/decisions/0071)。これまでにいちばん多く集まった台数を覚え、仲間の記録と大きいほうに揃える。
// 減ることが無いので、どの順に、何度読み合っても、つながっている全員が同じ値に落ち着く。おやつの時刻も、同じように新しいほうに揃える。

const (
	roomFileName = "room.json"
	// maxRoomMachines は、部屋に集まる台数の上限 (名簿の仲間と自分)。これを超える記録は、壊れているものとして使わない。
	maxRoomMachines = peers.MaxPeers + 1
	// roomInterval は、仲間からの知らせが無くても、名簿と仲間の記録を見る間隔。
	roomInterval = 5 * time.Second
	// treatCooldown は、おやつをあげてから次をあげられるまでの長さ。部屋の全員で共有する (renderer/runtime/lab/treat.js と同じ値)。
	treatCooldown = time.Minute
	// treatSkew は、仲間の時計が進んでいてもよい長さ。
	treatSkew = 10 * time.Second
)

// roomFile は、記録のファイルの形。
type roomFile struct {
	Machines int `json:"machines"`
}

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
	var room roomFile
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
	data, err := json.Marshal(roomFile{Machines: machines})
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

// roomKeeper は、この Mac が覚えている部屋。研究室に集まった台数と、最後におやつをあげた時刻。
type roomKeeper struct {
	path   string // 台数の記録。空なら残さない
	model  *state.Model
	clock  agentClock
	logger *log.Logger

	mu       sync.Mutex
	machines int
	treatAt  time.Time // まだ誰もあげていなければゼロ値
}

// openRoom は、path の記録から部屋を作る。path が空なら 1 台から始める。
func openRoom(path string, model *state.Model, clock agentClock, logger *log.Logger) *roomKeeper {
	machines, err := loadRoom(path)
	if err != nil {
		logger.Printf("部屋の記録を読めません。いまの台数から数え直します: %v", err)
	}
	return &roomKeeper{path: path, model: model, clock: clock, logger: logger, machines: machines}
}

// treat は、おやつを 1 つあげる。部屋の誰かがあげてから treatCooldown が過ぎていなければ、何もせずに残り時間を返す。
func (r *roomKeeper) treat() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.now().UTC().Truncate(time.Second)
	if wait := treatCooldown - now.Sub(r.treatAt); !r.treatAt.IsZero() && wait > 0 {
		return wait
	}
	r.treatAt = now
	r.publish()
	return 0
}

// observe は、名簿と仲間の snapshot に合わせて部屋を更新し、台数を返す。
func (r *roomKeeper) observe(states []protocol.PeerState) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.machines = grownRoom(r.machines, states)
	r.treatAt = latestTreat(r.treatAt, states, r.clock.now())
	r.publish()
	return r.machines
}

// publish は状態モデルに写す。mu を持って呼ぶ。
func (r *roomKeeper) publish() {
	room := protocol.Room{Machines: max(r.machines, 1)}
	if !r.treatAt.IsZero() {
		at := r.treatAt
		room.TreatAt = &at
	}
	r.model.SetRoom(room)
}

// latestTreat は、自分と仲間のうち、いちばん新しいおやつの時刻を返す。
// 先の時刻は、時計のずれとして許す分を超えたら使わない (いつまでも次をあげられなくなる)。
func latestTreat(at time.Time, states []protocol.PeerState, now time.Time) time.Time {
	for _, st := range states {
		var snap struct {
			Room *struct {
				TreatAt time.Time `json:"treatAt"`
			} `json:"room"`
		}
		if json.Unmarshal(st.Snapshot, &snap) == nil && snap.Room != nil &&
			snap.Room.TreatAt.After(at) && !snap.Room.TreatAt.After(now.Add(treatSkew)) {
			at = snap.Room.TreatAt.UTC()
		}
	}
	return at
}

// run は、ctx が終わるまで部屋を仲間に合わせる。台数を書けなくても、動いている間は覚えておく。
func (r *roomKeeper) run(ctx context.Context, roster server.Peers, interval time.Duration) {
	problems := newRepeated(r.logger, "部屋の記録を残せません: ", "部屋の記録を、また残せるようになりました")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var changed <-chan struct{}
	if roster != nil {
		c, cancel := roster.Subscribe()
		defer cancel()
		changed = c
	}
	saved := r.machines
	for {
		var states []protocol.PeerState
		if roster != nil {
			states = roster.States()
		}
		if machines := r.observe(states); r.path != "" && machines != saved {
			err := saveRoom(r.path, machines)
			if err == nil {
				saved = machines
			}
			problems.report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
		}
	}
}

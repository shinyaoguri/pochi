// Package protocol は、監視側が表示側へ配る状態プロトコル (docs/design/state-protocol.md) の語彙を持つ。
//
// 表示側は別の言語で書くので、ここは契約の写しにすぎない。語彙を変えるときは state-protocol.md の表と一緒に直す。
package protocol

import (
	"encoding/json"
	"fmt"
)

// MachineState はマシン全体の状態。値は snapshot の state に載る文字列そのもの。
type MachineState string

const (
	// Idle はジョブ待ち。
	Idle MachineState = "idle"
	// PickingUp はジョブを受け取った直後。
	PickingUp MachineState = "picking_up"
	// Working はジョブ実行中。
	Working MachineState = "working"
	// Success はジョブが成功した直後。
	Success MachineState = "success"
	// Failure はジョブが失敗した直後。
	Failure MachineState = "failure"
	// Cancelled はジョブがキャンセルされた直後。
	Cancelled MachineState = "cancelled"
	// Offline はすべてのランナーが GitHub に接続していない状態。
	Offline MachineState = "offline"
	// Syncing は設定を反映中。
	Syncing MachineState = "syncing"
	// Error は設定の反映に失敗し、last-known-good で動作中。
	Error MachineState = "error"
)

// fallbacks は見た目の割り当てが無いときに代わりに使う、近い状態。キーに無い状態は終端 (これ以上たどれない)。
var fallbacks = map[MachineState]MachineState{
	PickingUp: Working,
	Success:   Idle,
	Failure:   Idle,
	Offline:   Idle,
	Syncing:   Idle,
	Cancelled: Failure,
	Error:     Offline,
}

// MachineStates は語彙のすべての状態を、state-protocol.md の表の順に返す。
func MachineStates() []MachineState {
	return []MachineState{Idle, PickingUp, Working, Success, Failure, Cancelled, Offline, Syncing, Error}
}

// Fallback は見た目の割り当てが無いときに代わりに使う状態を返す。終端の状態では ok が false になる。
func (s MachineState) Fallback() (next MachineState, ok bool) {
	next, ok = fallbacks[s]
	return next, ok
}

// Valid は s が語彙に含まれるかを返す。
func (s MachineState) Valid() bool {
	for _, v := range MachineStates() {
		if s == v {
			return true
		}
	}
	return false
}

// ParseMachineState は文字列を状態に直す。語彙に無い文字列 (表記ゆれを含む) はエラーにする。
func ParseMachineState(raw string) (MachineState, error) {
	s := MachineState(raw)
	if !s.Valid() {
		return "", fmt.Errorf("protocol: 未知の状態 %q", raw)
	}
	return s, nil
}

// UnmarshalJSON は語彙に無い状態を受け取ったらエラーにする。
func (s *MachineState) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	parsed, err := ParseMachineState(raw)
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

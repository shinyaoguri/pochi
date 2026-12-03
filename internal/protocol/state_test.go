package protocol

import (
	"encoding/json"
	"slices"
	"testing"
)

// vocabulary は docs/design/state-protocol.md の「状態の語彙」の表を写したもの (状態, フォールバック先)。
// フォールバック先が空文字列なら終端。
var vocabulary = []struct {
	raw      string
	fallback string
}{
	{"idle", ""},
	{"picking_up", "working"},
	{"working", ""},
	{"success", "idle"},
	{"failure", "idle"},
	{"cancelled", "failure"},
	{"offline", "idle"},
	{"syncing", "idle"},
	{"error", "offline"},
}

func TestMachineStatesMatchProtocol(t *testing.T) {
	var got, want []string
	for _, s := range MachineStates() {
		got = append(got, string(s))
	}
	for _, v := range vocabulary {
		want = append(want, v.raw)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("語彙が状態プロトコルの表と一致しない: got %v, want %v", got, want)
	}
}

func TestFallbackMatchesProtocol(t *testing.T) {
	for _, v := range vocabulary {
		t.Run(v.raw, func(t *testing.T) {
			s, err := ParseMachineState(v.raw)
			if err != nil {
				t.Fatal(err)
			}
			next, ok := s.Fallback()
			if got := string(next); got != v.fallback || ok != (v.fallback != "") {
				t.Errorf("Fallback() = (%q, %v), want %q", got, ok, v.fallback)
			}
		})
	}
}

func TestFallbackChainTerminates(t *testing.T) {
	for _, s := range MachineStates() {
		t.Run(string(s), func(t *testing.T) {
			visited := map[MachineState]bool{s: true}
			current := s
			for {
				next, ok := current.Fallback()
				if !ok {
					return
				}
				if !next.Valid() {
					t.Fatalf("%s のフォールバック先 %q が語彙に無い", current, next)
				}
				// 同じ状態を 2 度通るなら循環している (無限ループにしないよう、そこで打ち切る)
				if visited[next] {
					t.Fatalf("%s のフォールバックが %s で循環する", s, next)
				}
				visited[next] = true
				current = next
			}
		})
	}
}

func TestJSONRoundTrip(t *testing.T) {
	for _, s := range MachineStates() {
		t.Run(string(s), func(t *testing.T) {
			data, err := json.Marshal([]MachineState{s})
			if err != nil {
				t.Fatal(err)
			}
			if want := `["` + string(s) + `"]`; string(data) != want {
				t.Errorf("Marshal = %s, want %s", data, want)
			}
			var decoded []MachineState
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			if len(decoded) != 1 || decoded[0] != s {
				t.Errorf("往復で %v になった, want [%s]", decoded, s)
			}
		})
	}
}

func TestDecodingUnknownStateFails(t *testing.T) {
	for _, raw := range []string{"unknown", "pickingUp", "Idle", "canceled", ""} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseMachineState(raw); err == nil {
				t.Errorf("ParseMachineState(%q) がエラーにならない", raw)
			}
			var s MachineState
			data, _ := json.Marshal(raw)
			if err := json.Unmarshal(data, &s); err == nil {
				t.Errorf("json.Unmarshal(%s) がエラーにならず %q になった", data, s)
			}
		})
	}
	// 文字列でない JSON も弾く
	var s MachineState
	if err := json.Unmarshal([]byte(`1`), &s); err == nil {
		t.Errorf("数値の JSON がエラーにならない")
	}
}

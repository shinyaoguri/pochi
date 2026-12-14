package protocol

import (
	"encoding/json"
	"slices"
	"testing"
)

// キーは docs/design/state-protocol.md の snapshot の例 (host) と一致させる。
func TestHostJSONMatchesProtocol(t *testing.T) {
	data, err := json.Marshal(Host{CPU: 0.82, Mem: 0.61, MemTotalBytes: 16 << 30, Thermal: ThermalNominal})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"cpu":0.82,"mem":0.61,"memTotalBytes":17179869184,"thermal":"nominal"}`; string(data) != want {
		t.Errorf("Marshal = %s, want %s", data, want)
	}
}

// 値が 0 でもキーを省かない (renderer は 0 と「値なし」を区別する。値なしは host が null)。
func TestHostJSONKeepsZeroValues(t *testing.T) {
	data, err := json.Marshal(Host{Thermal: ThermalNominal})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"cpu":0,"mem":0,"thermal":"nominal"}`; string(data) != want {
		t.Errorf("Marshal = %s, want %s", data, want)
	}
}

// 値が無いときは、ポインタで持てば host が null になる。
func TestNilHostMarshalsAsNull(t *testing.T) {
	data, err := json.Marshal(struct {
		Host *Host `json:"host"`
	}{})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"host":null}`; string(data) != want {
		t.Errorf("Marshal = %s, want %s", data, want)
	}
}

func TestThermalsMatchProtocol(t *testing.T) {
	// state-protocol.md の host.thermal の語彙
	want := []string{"nominal", "fair", "serious", "critical"}
	var got []string
	for _, v := range Thermals() {
		got = append(got, string(v))
	}
	if !slices.Equal(got, want) {
		t.Errorf("熱状態の語彙が状態プロトコルと一致しない: got %v, want %v", got, want)
	}
}

func TestThermalValid(t *testing.T) {
	for _, v := range Thermals() {
		if !v.Valid() {
			t.Errorf("%q が語彙に無いことになった", v)
		}
	}
	for _, raw := range []string{"", "Nominal", "hot", "unknown"} {
		if Thermal(raw).Valid() {
			t.Errorf("%q が語彙にあることになった", raw)
		}
	}
}

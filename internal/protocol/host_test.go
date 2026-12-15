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

// swap・work は値があれば載せ、無ければキーごと省く (省いたときは「未確認」。docs/decisions/0051)。
// 中の値は 0 でも省かない (スワップを使っていない・入出力が無いのは、未確認と区別する)。
func TestHostJSONSwapAndWork(t *testing.T) {
	data, err := json.Marshal(Host{
		CPU: 0.82, Mem: 0.61, Thermal: ThermalNominal,
		Swap: &HostSwap{},
		Work: &HostWork{AvailBytes: 123 << 30, TotalBytes: 460 << 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"cpu":0.82,"mem":0.61,"thermal":"nominal","swap":{"usedBytes":0,"inBytesPerSec":0,"outBytesPerSec":0},` +
		`"work":{"availBytes":132070244352,"totalBytes":493921239040}}`
	if string(data) != want {
		t.Errorf("Marshal = %s, want %s", data, want)
	}
}

func TestHostEqualAndClone(t *testing.T) {
	base := func() *Host {
		return &Host{
			CPU: 0.5, Mem: 0.5, MemTotalBytes: 16 << 30, Thermal: ThermalNominal,
			Swap: &HostSwap{UsedBytes: 1 << 30, InBytesPerSec: 10, OutBytesPerSec: 20},
			Work: &HostWork{AvailBytes: 100, TotalBytes: 200},
		}
	}
	if !base().Equal(base()) {
		t.Error("同じ値で、ポインタだけが違うものが等しくない")
	}
	var none *Host
	if !none.Equal(nil) || none.Equal(base()) || base().Equal(nil) {
		t.Error("nil との比べ方が違う")
	}
	for name, change := range map[string]func(h *Host){
		"cpu":           func(h *Host) { h.CPU = 0.6 },
		"mem":           func(h *Host) { h.Mem = 0.6 },
		"memTotalBytes": func(h *Host) { h.MemTotalBytes = 0 },
		"thermal":       func(h *Host) { h.Thermal = ThermalFair },
		"swap が無い":      func(h *Host) { h.Swap = nil },
		"swap の使用量":     func(h *Host) { h.Swap.UsedBytes++ },
		"swap の書き出し":    func(h *Host) { h.Swap.OutBytesPerSec++ },
		"work が無い":      func(h *Host) { h.Work = nil },
		"work の空き":      func(h *Host) { h.Work.AvailBytes-- },
		"work のボリュームの量": func(h *Host) { h.Work.TotalBytes++ },
	} {
		h := base()
		change(h)
		if h.Equal(base()) || base().Equal(h) {
			t.Errorf("%s が違うのに等しい", name)
		}
	}

	orig := base()
	c := orig.Clone()
	if !c.Equal(orig) {
		t.Fatalf("写しが元と違う: %+v", c)
	}
	c.Swap.UsedBytes = 0
	c.Work.AvailBytes = 0
	if !orig.Equal(base()) {
		t.Error("写しを書き換えたら元も変わった")
	}
	if none.Clone() != nil {
		t.Error("nil の写しが nil でない")
	}
	if c := (&Host{Thermal: ThermalNominal}).Clone(); c.Swap != nil || c.Work != nil {
		t.Errorf("無いものが写しで現れた: %+v", c)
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

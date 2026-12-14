package protocol

// Host はマシンの負荷。snapshot の host に載る (docs/design/state-protocol.md)。
// 値が無いとき (対応していない OS・まだ測れていない・取得に失敗し続けている) は、snapshot の host を null にする。
type Host struct {
	// CPU は CPU の使用率 (0〜1)。
	CPU float64 `json:"cpu"`
	// Mem はメモリの使用率 (0〜1)。
	Mem float64 `json:"mem"`
	// MemTotalBytes は物理メモリの総量。総量が分からないときと古いエージェントでは省く。
	MemTotalBytes uint64 `json:"memTotalBytes,omitempty"`
	// Thermal は熱状態。
	Thermal Thermal `json:"thermal"`
}

// Thermal は熱状態。値は snapshot の host.thermal に載る文字列そのもので、
// macOS の ProcessInfo.ThermalState に合わせてある。
type Thermal string

const (
	ThermalNominal  Thermal = "nominal"
	ThermalFair     Thermal = "fair"
	ThermalSerious  Thermal = "serious"
	ThermalCritical Thermal = "critical"
)

// Thermals は語彙のすべての熱状態を、軽い順に返す。
func Thermals() []Thermal {
	return []Thermal{ThermalNominal, ThermalFair, ThermalSerious, ThermalCritical}
}

// Valid は t が語彙に含まれるかを返す。
func (t Thermal) Valid() bool {
	for _, v := range Thermals() {
		if t == v {
			return true
		}
	}
	return false
}

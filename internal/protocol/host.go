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
	// Swap はスワップの使用量と入出力 (docs/decisions/0051)。まだ 2 回測れていないとき・取れずにいるとき・古いエージェントでは省く。
	// 省いたときは「未確認」で、0 (スワップを使っていない) ではない。
	Swap *HostSwap `json:"swap,omitempty"`
	// Work はジョブの作業先のボリュームの空き (docs/decisions/0051)。作業先を読まない動かし方・取れずにいるとき・古いエージェントでは省く。
	// 省いたときは「未確認」で、余裕があるという意味ではない。
	Work *HostWork `json:"work,omitempty"`
}

// HostSwap はスワップの使用量と、直前の計測からの入出力の速さ。
type HostSwap struct {
	// UsedBytes はスワップファイルのうち使っている量 (バイト)。
	UsedBytes uint64 `json:"usedBytes"`
	// InBytesPerSec・OutBytesPerSec は、直前の計測からスワップへ読み込んだ・書き出した量の、1 秒あたりの平均 (バイト)。
	InBytesPerSec  uint64 `json:"inBytesPerSec"`
	OutBytesPerSec uint64 `json:"outBytesPerSec"`
}

// HostWork はジョブの作業先 (ランナーと作業領域の置き場) が属するボリュームの空き。
// 置き場が別々のボリュームにあるときは、空きの少ない方の値。
type HostWork struct {
	// AvailBytes は root 以外のユーザーが書けるバイト数 (statfs の f_bavail × f_bsize)。パージできる領域は含まない。
	AvailBytes uint64 `json:"availBytes"`
	// TotalBytes はそのボリュームの大きさ (バイト)。
	TotalBytes uint64 `json:"totalBytes"`
}

// Equal は h と o が同じ値かを返す。どちらも nil なら等しい。ポインタの先 (Swap・Work) も値で比べる。
func (h *Host) Equal(o *Host) bool {
	if h == nil || o == nil {
		return h == o
	}
	return h.CPU == o.CPU && h.Mem == o.Mem && h.MemTotalBytes == o.MemTotalBytes && h.Thermal == o.Thermal &&
		equalPtr(h.Swap, o.Swap) && equalPtr(h.Work, o.Work)
}

// Clone は h の写しを返す。ポインタの先 (Swap・Work) も写す。nil なら nil。
func (h *Host) Clone() *Host {
	if h == nil {
		return nil
	}
	c := *h
	c.Swap = clonePtr(h.Swap)
	c.Work = clonePtr(h.Work)
	return &c
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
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

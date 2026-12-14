// Package host はマシンの負荷 (CPU・メモリ・熱状態) と、OS の起動時刻 (BootTime) を取る。
//
// OS の API を呼ぶのは darwin かつ cgo を使えるビルドのファイルだけにし、生値を 0〜1 や熱状態の語彙に直す計算は
// OS に依存しない関数にして Linux でもテストする (docs/decisions/0013)。
// 定期的な取得は Sampler が行い、最新の値を snapshot の host に載せる形 (protocol.Host) で返す。
package host

import (
	"errors"
	"fmt"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// ErrUnsupported は負荷を取れないビルド (darwin 以外か、cgo 無しでビルドした darwin) で Read が返す。
var ErrUnsupported = errors.New("host: このビルドでは負荷を取れない")

// Sample は 1 回分の生値。
type Sample struct {
	CPU    CPUTicks
	Memory MemoryCounts
	// ThermalLevel は ProcessInfo.ThermalState の生値 (0〜3)。
	ThermalLevel int
}

// CPUTicks は全コアを合わせた CPU 時間の累積 tick (macOS の HOST_CPU_LOAD_INFO)。
// カーネルの値が 32 ビットなので、長く動かすと一周する。差は uint32 の引き算で取る。
type CPUTicks struct {
	User, System, Idle, Nice uint32
}

// CPUUsage は 2 回の計測の間に CPU が働いていた割合を 0〜1 で返す。間に tick が進んでいなければ 0。
func CPUUsage(prev, cur CPUTicks) float64 {
	// uint32 の引き算は一周しても正しい差になる
	busy := uint64(cur.User-prev.User) + uint64(cur.System-prev.System) + uint64(cur.Nice-prev.Nice)
	total := busy + uint64(cur.Idle-prev.Idle)
	if total == 0 {
		return 0
	}
	return clamp01(float64(busy) / float64(total))
}

// MemoryCounts は仮想記憶の統計 (macOS の HOST_VM_INFO64) のうち、使用量の計算に要るもの。
type MemoryCounts struct {
	// TotalBytes は物理メモリの総量 (sysctl hw.memsize)。
	TotalBytes uint64
	// PageSize は下のページ数の単位 (バイト)。
	PageSize uint64
	// Internal は匿名メモリのページ数、Purgeable はそのうち捨ててよいページ数。
	Internal, Purgeable uint64
	// Wired は固定されたページ数、Compressed は圧縮メモリが占めるページ数。
	Wired, Compressed uint64
}

// MemoryUsage は使用中のメモリの割合を 0〜1 で返す。
// 使用中 = アプリ (Internal - Purgeable) + 固定 + 圧縮。アクティビティモニタの「使用済みメモリ」と同じ数え方。
func MemoryUsage(m MemoryCounts) float64 {
	if m.TotalBytes == 0 {
		return 0
	}
	app := uint64(0)
	if m.Internal > m.Purgeable {
		app = m.Internal - m.Purgeable
	}
	used := (app + m.Wired + m.Compressed) * m.PageSize
	return clamp01(float64(used) / float64(m.TotalBytes))
}

// Thermal は熱状態。語彙の正本は状態プロトコル (protocol.Thermal) で、ここはその別名。
type Thermal = protocol.Thermal

const (
	ThermalNominal  = protocol.ThermalNominal
	ThermalFair     = protocol.ThermalFair
	ThermalSerious  = protocol.ThermalSerious
	ThermalCritical = protocol.ThermalCritical
)

// ThermalFromLevel は ProcessInfo.ThermalState の生値を熱状態に直す。範囲外の値はエラーにする。
func ThermalFromLevel(level int) (Thermal, error) {
	switch level {
	case 0:
		return ThermalNominal, nil
	case 1:
		return ThermalFair, nil
	case 2:
		return ThermalSerious, nil
	case 3:
		return ThermalCritical, nil
	default:
		return "", fmt.Errorf("host: 未知の熱状態 %d", level)
	}
}

func clamp01(v float64) float64 {
	return min(max(v, 0), 1)
}

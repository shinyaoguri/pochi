package host

import (
	"math"
	"testing"
)

func TestCPUUsage(t *testing.T) {
	tests := []struct {
		name      string
		prev, cur CPUTicks
		want      float64
	}{
		{"半分働いた", CPUTicks{User: 100, Idle: 100}, CPUTicks{User: 130, System: 10, Nice: 10, Idle: 150}, 0.5},
		{"全部働いた", CPUTicks{}, CPUTicks{User: 10}, 1},
		{"全部遊んでいた", CPUTicks{}, CPUTicks{Idle: 10}, 0},
		{"tick が進んでいない", CPUTicks{User: 5, Idle: 5}, CPUTicks{User: 5, Idle: 5}, 0},
		// 32 ビットのカウンタが一周しても、差は正しく取れる
		{"カウンタが一周した", CPUTicks{User: math.MaxUint32 - 9, Idle: math.MaxUint32 - 9}, CPUTicks{User: 20, Idle: 20}, 0.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CPUUsage(tt.prev, tt.cur); math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("CPUUsage = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMemoryUsage(t *testing.T) {
	const page = 16384
	tests := []struct {
		name string
		m    MemoryCounts
		want float64
	}{
		{"アプリ + 固定 + 圧縮", MemoryCounts{TotalBytes: 100 * page, PageSize: page, Internal: 40, Purgeable: 10, Wired: 20, Compressed: 10}, 0.6},
		{"捨ててよいページは数えない", MemoryCounts{TotalBytes: 100 * page, PageSize: page, Internal: 10, Purgeable: 10}, 0},
		// 統計は別々の瞬間に取られるので、Purgeable が Internal を上回ることがある
		{"Purgeable が Internal を上回る", MemoryCounts{TotalBytes: 100 * page, PageSize: page, Internal: 5, Purgeable: 10, Wired: 25}, 0.25},
		{"総量を超えたら 1 に丸める", MemoryCounts{TotalBytes: 10 * page, PageSize: page, Internal: 20}, 1},
		{"総量が 0", MemoryCounts{PageSize: page, Internal: 20}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MemoryUsage(tt.m); math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("MemoryUsage = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestThermalFromLevel(t *testing.T) {
	// ProcessInfo.ThermalState の生値と、状態プロトコルの host.thermal の対応
	want := map[int]Thermal{0: "nominal", 1: "fair", 2: "serious", 3: "critical"}
	for level, w := range want {
		got, err := ThermalFromLevel(level)
		if err != nil || got != w {
			t.Errorf("ThermalFromLevel(%d) = (%q, %v), want %q", level, got, err, w)
		}
	}
	for _, level := range []int{-1, 4} {
		if got, err := ThermalFromLevel(level); err == nil {
			t.Errorf("ThermalFromLevel(%d) がエラーにならず %q になった", level, got)
		}
	}
}

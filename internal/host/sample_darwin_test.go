//go:build darwin

package host

import (
	"testing"
	"time"
)

// 実機で値が取れ、0〜1 と熱状態の語彙に収まることを確かめる。値そのものは環境次第なので見ない。
func TestReadOnDarwin(t *testing.T) {
	first, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	second, err := Read()
	if err != nil {
		t.Fatal(err)
	}

	cpu := CPUUsage(first.CPU, second.CPU)
	if cpu < 0 || cpu > 1 {
		t.Errorf("CPU 使用率 %v が 0〜1 の外", cpu)
	}
	m := second.Memory
	if m.TotalBytes == 0 || m.PageSize == 0 || m.Internal+m.Wired == 0 {
		t.Errorf("メモリの統計が取れていない: %+v", m)
	}
	mem := MemoryUsage(m)
	if mem <= 0 || mem > 1 {
		t.Errorf("メモリ使用率 %v が (0, 1] の外", mem)
	}
	thermal, err := ThermalFromLevel(second.ThermalLevel)
	if err != nil {
		t.Error(err)
	}
	t.Logf("cpu=%.3f mem=%.3f thermal=%s (page=%d total=%d)", cpu, mem, thermal, m.PageSize, m.TotalBytes)
}

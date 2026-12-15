//go:build darwin && cgo

package host

import (
	"testing"
	"time"
)

// 実機で値が取れ、0〜1 と熱状態の語彙に収まることを確かめる。値そのものは環境次第なので見ない。
func TestReadOnDarwin(t *testing.T) {
	if !Supported {
		t.Error("Supported が false になっている")
	}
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
	if second.SwapErr != nil {
		t.Errorf("スワップを読めなかった: %v", second.SwapErr)
	}
	// 累積は起動からの値なので、0.2 秒で減ることはない
	if second.Swap.Ins < first.Swap.Ins || second.Swap.Outs < first.Swap.Outs {
		t.Errorf("スワップの累積が減った: %+v → %+v", first.Swap, second.Swap)
	}
	t.Logf("cpu=%.3f mem=%.3f thermal=%s (page=%d total=%d) swap=%+v", cpu, mem, thermal, m.PageSize, m.TotalBytes, second.Swap)
}

// 実機の statfs で、作業先の空きが読めることを確かめる。値そのものは環境次第なので、大小の関係だけを見る。
// テストの一時ディレクトリだけを読み、/var/pochi は読まない。
func TestReadWorkSpaceOnDarwin(t *testing.T) {
	dir := t.TempDir()
	ws, err := ReadWorkSpace([]string{dir, dir})
	if err != nil {
		t.Fatal(err)
	}
	if ws.TotalBytes == 0 || ws.AvailBytes > ws.TotalBytes || ws.Separate {
		t.Errorf("作業先の空き = %+v", ws)
	}
	if _, err := ReadWorkSpace([]string{dir, dir + "/無い"}); err == nil {
		t.Error("無いパスが誤りにならなかった")
	}
	t.Logf("%s: %+v", dir, ws)
}

// 既定の読み取り (Read) のまま Sampler を 2 周期回し、snapshot に載せる値が範囲に収まることを確かめる。
func TestSamplerOnDarwin(t *testing.T) {
	s := NewSampler()
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	if h := s.Latest(); h != nil {
		t.Errorf("1 回目で値が出た: %+v", *h)
	}
	time.Sleep(200 * time.Millisecond)
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	h := s.Latest()
	if h == nil {
		t.Fatal("2 回取っても値なし")
	}
	if h.CPU < 0 || h.CPU > 1 || h.Mem <= 0 || h.Mem > 1 || !h.Thermal.Valid() {
		t.Errorf("範囲の外に出た: %+v", *h)
	}
	t.Logf("host=%+v", *h)
}

package host

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// stepClock は、呼ばれるたびに 2 秒進む時計。
func stepClock() func() time.Time {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	return func() time.Time {
		now = now.Add(2 * time.Second)
		return now
	}
}

// swapSample は、CPU の tick を n で進め、スワップの値を付けた生値。
func swapSample(n uint32, used, ins, outs uint64) Sample {
	s := sampleOf(CPUTicks{User: n * 10, Idle: n * 10}, 50, 0)
	s.Swap = SwapCounts{UsedBytes: used, Ins: ins, Outs: outs}
	return s
}

func swapFailed(n uint32) Sample {
	s := sampleOf(CPUTicks{User: n * 10, Idle: n * 10}, 50, 0)
	s.SwapErr = errRead
	return s
}

// partsSampler は、script と時計を付けた Sampler と、届いた一部の結果を返す。
func partsSampler(sc *script, opts ...Option) (*Sampler, *[]PartReport) {
	var reports []PartReport
	opts = append([]Option{WithReader(sc.read), WithClock(stepClock()), WithOnPart(func(r PartReport) { reports = append(reports, r) })}, opts...)
	return NewSampler(opts...), &reports
}

func sampleN(t *testing.T, s *Sampler, n int) {
	t.Helper()
	for range n {
		if err := s.sample(); err != nil {
			t.Fatal(err)
		}
	}
}

func wantSwap(t *testing.T, s *Sampler, want *protocol.HostSwap) {
	t.Helper()
	h := s.Latest()
	if h == nil {
		t.Fatal("host が値なし")
	}
	if (h.Swap == nil) != (want == nil) || (want != nil && *h.Swap != *want) {
		t.Errorf("swap = %+v, want %+v", h.Swap, want)
	}
}

// 速さは直前の計測からの累積の差 × ページの大きさ ÷ 経った時間。使用量はいまの値。
func TestSamplerSwapRate(t *testing.T) {
	sc := &script{results: []result{
		ok(swapSample(1, 1<<30, 100, 200)),
		ok(swapSample(2, 2<<30, 110, 200)),
		ok(swapSample(3, 2<<30, 110, 205)),
	}}
	s, _ := partsSampler(sc)
	sampleN(t, s, 1)
	assertNone(t, s.Latest())
	sampleN(t, s, 1)
	// 10 ページ × 16 KiB ÷ 2 秒
	wantSwap(t, s, &protocol.HostSwap{UsedBytes: 2 << 30, InBytesPerSec: 81920})
	sampleN(t, s, 1)
	wantSwap(t, s, &protocol.HostSwap{UsedBytes: 2 << 30, OutBytesPerSec: 40960})
}

// 累積が減ったら (OS を起こし直した)、その周期はスワップを出さず、いまの値を基準に次の周期から出す。
func TestSamplerSwapCounterReset(t *testing.T) {
	sc := &script{results: []result{
		ok(swapSample(1, 0, 100, 100)),
		ok(swapSample(2, 0, 100, 100)),
		ok(swapSample(3, 0, 3, 100)),
		ok(swapSample(4, 0, 5, 101)),
	}}
	s, _ := partsSampler(sc)
	sampleN(t, s, 2)
	wantSwap(t, s, &protocol.HostSwap{})
	sampleN(t, s, 1)
	wantSwap(t, s, nil)
	sampleN(t, s, 1)
	wantSwap(t, s, &protocol.HostSwap{InBytesPerSec: 16384, OutBytesPerSec: 8192})
}

// スワップだけが読めないときは、直前の値を保ち、3 回続いたらスワップだけを省く。host は残る。
// 読めるようになったら 2 回目の計測から戻る。
func TestSamplerSwapFailureIsPerPart(t *testing.T) {
	results := []result{ok(swapSample(1, 1<<30, 0, 0)), ok(swapSample(2, 1<<30, 0, 0))}
	for i := range staleAfter {
		results = append(results, ok(swapFailed(uint32(3+i))))
	}
	results = append(results, ok(swapSample(10, 3<<30, 0, 0)), ok(swapSample(11, 3<<30, 0, 4)))
	sc := &script{results: results}
	s, reports := partsSampler(sc)
	sampleN(t, s, 2)
	wantSwap(t, s, &protocol.HostSwap{UsedBytes: 1 << 30})

	for range staleAfter - 1 {
		sampleN(t, s, 1)
		wantSwap(t, s, &protocol.HostSwap{UsedBytes: 1 << 30})
	}
	sampleN(t, s, 1)
	wantSwap(t, s, nil)
	if got := s.Latest(); got.Mem != 0.5 {
		t.Errorf("スワップが読めないだけで本体が変わった: %+v", got)
	}

	sampleN(t, s, 1)
	wantSwap(t, s, nil)
	sampleN(t, s, 1)
	wantSwap(t, s, &protocol.HostSwap{UsedBytes: 3 << 30, OutBytesPerSec: 32768})

	var errs []bool
	for _, r := range *reports {
		if r.Part != PartSwap {
			t.Errorf("作業先を渡していないのに %s が届いた", r.Part)
		}
		errs = append(errs, r.Err != nil)
	}
	if want := []bool{false, false, true, true, true, false, false}; !slices.Equal(errs, want) {
		t.Errorf("届いた誤りの有無 = %v, want %v", errs, want)
	}
}

// fakeWork は、呼ばれるたびに次の結果を返す作業先の読み取り。尽きたら最後の結果を返し続ける。
type fakeWork struct {
	results []workResult
	paths   [][]string
}

type workResult struct {
	ws  WorkSpace
	err error
}

func (f *fakeWork) read(paths []string) (WorkSpace, error) {
	r := f.results[min(len(f.paths), len(f.results)-1)]
	f.paths = append(f.paths, paths)
	return r.ws, r.err
}

func wantWork(t *testing.T, s *Sampler, want *protocol.HostWork) {
	t.Helper()
	h := s.Latest()
	if h == nil {
		t.Fatal("host が値なし")
	}
	if (h.Work == nil) != (want == nil) || (want != nil && *h.Work != *want) {
		t.Errorf("work = %+v, want %+v", h.Work, want)
	}
}

// 作業先を渡さなければ読まず、host.work は無い。
func TestSamplerWithoutWorkPaths(t *testing.T) {
	fw := &fakeWork{results: []workResult{{ws: WorkSpace{AvailBytes: 1, TotalBytes: 2}}}}
	s, reports := partsSampler(&script{results: []result{ok(swapSample(1, 0, 0, 0)), ok(swapSample(2, 0, 0, 0))}}, WithWorkReader(fw.read))
	sampleN(t, s, 2)
	wantWork(t, s, nil)
	if len(fw.paths) != 0 {
		t.Errorf("作業先を読んだ: %v", fw.paths)
	}
	for _, r := range *reports {
		if r.Part == PartWork {
			t.Errorf("作業先の結果が届いた: %+v", r)
		}
	}
}

// 作業先は周期ごとに読み、host と一緒に出す。読めない周期は直前の値を保ち、3 回続いたら work だけを省く。
func TestSamplerWorkSpace(t *testing.T) {
	space := func(avail uint64) workResult {
		return workResult{ws: WorkSpace{AvailBytes: avail, TotalBytes: 500 << 30}}
	}
	results := []workResult{space(100 << 30), space(90 << 30)}
	for range staleAfter {
		results = append(results, workResult{err: errRead})
	}
	results = append(results, workResult{ws: WorkSpace{AvailBytes: 80 << 30, TotalBytes: 400 << 30, Separate: true}})
	fw := &fakeWork{results: results}
	var load []result
	for i := range len(results) {
		load = append(load, ok(swapSample(uint32(i+1), 0, 0, 0)))
	}
	// 本体が読めない周期は、作業先も読まない
	load = slices.Insert(load, 2, ng(errRead))
	s, reports := partsSampler(&script{results: load}, WithWorkPaths("/var/pochi/jobs", "/var/pochi/runners"), WithWorkReader(fw.read))

	sampleN(t, s, 1)
	assertNone(t, s.Latest())
	sampleN(t, s, 1)
	wantWork(t, s, &protocol.HostWork{AvailBytes: 90 << 30, TotalBytes: 500 << 30})
	if err := s.sample(); !errors.Is(err, errRead) {
		t.Fatalf("本体の誤り = %v", err)
	}
	if len(fw.paths) != 2 {
		t.Errorf("本体が読めない周期に作業先を読んだ (%d 回)", len(fw.paths))
	}
	for range staleAfter - 1 {
		sampleN(t, s, 1)
		wantWork(t, s, &protocol.HostWork{AvailBytes: 90 << 30, TotalBytes: 500 << 30})
	}
	sampleN(t, s, 1)
	wantWork(t, s, nil)
	if s.Latest() == nil {
		t.Fatal("作業先が読めないだけで host が値なしになった")
	}
	sampleN(t, s, 1)
	wantWork(t, s, &protocol.HostWork{AvailBytes: 80 << 30, TotalBytes: 400 << 30})

	if want := []string{"/var/pochi/jobs", "/var/pochi/runners"}; !slices.Equal(fw.paths[0], want) {
		t.Errorf("読んだパス = %v, want %v", fw.paths[0], want)
	}
	var got []PartReport
	for _, r := range *reports {
		if r.Part == PartWork {
			got = append(got, r)
		}
	}
	if len(got) != 6 || got[0].Err != nil || got[2].Err == nil || got[4].Err == nil || got[5].Err != nil || !got[5].SeparateVolumes || got[1].SeparateVolumes {
		t.Errorf("作業先の結果 = %+v", got)
	}
}

// 本体が読めずに host が値なしになったあとは、戻った 2 回目の計測から、一部もその周期の値で出る。
func TestSamplerPartsAfterStaleHost(t *testing.T) {
	load := []result{ok(swapSample(1, 1<<30, 0, 0)), ok(swapSample(2, 1<<30, 0, 0))}
	for range staleAfter {
		load = append(load, ng(errRead))
	}
	load = append(load, ok(swapSample(10, 1<<30, 0, 0)), ok(swapSample(11, 1<<30, 0, 0)))
	fw := &fakeWork{results: []workResult{
		{ws: WorkSpace{AvailBytes: 9 << 30, TotalBytes: 2 << 30}},
		{ws: WorkSpace{AvailBytes: 9 << 30, TotalBytes: 2 << 30}},
		{ws: WorkSpace{AvailBytes: 1 << 30, TotalBytes: 2 << 30}},
	}}
	s, _ := partsSampler(&script{results: load}, WithWorkPaths("/w"), WithWorkReader(fw.read))
	for range load[:len(load)-1] {
		_ = s.sample()
	}
	assertNone(t, s.Latest())
	sampleN(t, s, 1)
	wantSwap(t, s, &protocol.HostSwap{UsedBytes: 1 << 30})
	wantWork(t, s, &protocol.HostWork{AvailBytes: 1 << 30, TotalBytes: 2 << 30})

	// Latest の写しを書き換えても Sampler は変わらない
	h := s.Latest()
	h.Swap.UsedBytes = 0
	h.Work.AvailBytes = 0
	wantSwap(t, s, &protocol.HostSwap{UsedBytes: 1 << 30})
	wantWork(t, s, &protocol.HostWork{AvailBytes: 1 << 30, TotalBytes: 2 << 30})
}

func TestReadWorkSpaceTakesSmallerVolume(t *testing.T) {
	vols := map[string]volumeStat{
		"/a":   {id: [2]int32{1, 1}, availBytes: 300, totalBytes: 1000},
		"/a/b": {id: [2]int32{1, 1}, availBytes: 300, totalBytes: 1000},
		"/c":   {id: [2]int32{2, 1}, availBytes: 100, totalBytes: 500},
		"/z":   {id: [2]int32{3, 1}, availBytes: 0, totalBytes: 0},
	}
	stat := func(path string) (volumeStat, error) {
		v, ok := vols[path]
		if !ok {
			return volumeStat{}, errRead
		}
		return v, nil
	}
	tests := []struct {
		name    string
		paths   []string
		want    WorkSpace
		wantErr bool
	}{
		{"同じボリューム", []string{"/a", "/a/b"}, WorkSpace{AvailBytes: 300, TotalBytes: 1000}, false},
		{"別のボリュームは空きの少ない方", []string{"/a", "/c"}, WorkSpace{AvailBytes: 100, TotalBytes: 500, Separate: true}, false},
		{"少ない方が先でも", []string{"/c", "/a"}, WorkSpace{AvailBytes: 100, TotalBytes: 500, Separate: true}, false},
		{"1 つでも読めなければ誤り", []string{"/a", "/missing"}, WorkSpace{}, true},
		{"大きさ 0 は誤り", []string{"/z"}, WorkSpace{}, true},
		{"パスが無い", nil, WorkSpace{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readWorkSpace(tt.paths, stat)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("readWorkSpace = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestBytesPerSec(t *testing.T) {
	for _, tt := range []struct {
		pages, page uint64
		elapsed     time.Duration
		want        uint64
	}{
		{10, 16384, 2 * time.Second, 81920},
		{1, 16384, 3 * time.Second, 5461},
		{0, 16384, time.Second, 0},
		{5, 16384, 0, 0},
		{5, 16384, -time.Second, 0},
	} {
		if got := BytesPerSec(tt.pages, tt.page, tt.elapsed); got != tt.want {
			t.Errorf("BytesPerSec(%d, %d, %v) = %d, want %d", tt.pages, tt.page, tt.elapsed, got, tt.want)
		}
	}
}

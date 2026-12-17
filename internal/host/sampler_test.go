package host

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

const testPage = 16384

// sampleOf は、使用率が mem (0〜100 の整数 %) になるメモリの統計を付けた生値を作る。
func sampleOf(cpu CPUTicks, memPercent uint64, thermalLevel int) Sample {
	return Sample{
		CPU:          cpu,
		Memory:       MemoryCounts{TotalBytes: 100 * testPage, PageSize: testPage, Wired: memPercent},
		ThermalLevel: thermalLevel,
	}
}

// script は、呼ばれるたびに次の結果を返す読み取り関数。尽きたら最後の結果を返し続ける。
type script struct {
	mu      sync.Mutex
	results []result
	calls   int
}

type result struct {
	sample Sample
	err    error
}

func (s *script) read() (Sample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.results[min(s.calls, len(s.results)-1)]
	s.calls++
	return r.sample, r.err
}

func (s *script) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func ok(sample Sample) result { return result{sample: sample} }
func ng(err error) result     { return result{err: err} }

var errRead = errors.New("読めなかった")

func assertHost(t *testing.T, got *protocol.Host, want protocol.Host) {
	t.Helper()
	if got == nil {
		t.Fatalf("値なしになった, want %+v", want)
	}
	if math.Abs(got.CPU-want.CPU) > 1e-9 || math.Abs(got.Mem-want.Mem) > 1e-9 || got.Thermal != want.Thermal {
		t.Errorf("Latest = %+v, want %+v", *got, want)
	}
}

func assertNone(t *testing.T, got *protocol.Host) {
	t.Helper()
	if got != nil {
		t.Fatalf("値なしのはずが %+v になった", *got)
	}
}

func TestSamplerNeedsTwoSamples(t *testing.T) {
	sc := &script{results: []result{
		ok(sampleOf(CPUTicks{User: 100, Idle: 100}, 30, 0)),
		ok(sampleOf(CPUTicks{User: 130, System: 10, Nice: 10, Idle: 150}, 60, 1)),
		ok(sampleOf(CPUTicks{User: 130, System: 10, Nice: 10, Idle: 250}, 40, 2)),
	}}
	s := NewSampler(WithReader(sc.read))
	assertNone(t, s.Latest())

	// 1 回目は CPU の差が取れないので、メモリと熱状態が取れていても値なしのまま
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertNone(t, s.Latest())

	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertHost(t, s.Latest(), protocol.Host{CPU: 0.5, Mem: 0.6, Thermal: protocol.ThermalFair})

	// 差は直前の計測から取る (最初の計測からではない)
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertHost(t, s.Latest(), protocol.Host{CPU: 0, Mem: 0.4, Thermal: protocol.ThermalSerious})
}

// 生値がどうであっても、cpu・mem は 0〜1 に、thermal は語彙に収まる。
func TestSamplerValuesStayInRange(t *testing.T) {
	tests := []struct {
		name      string
		prev, cur Sample
		want      protocol.Host
	}{
		{
			"tick が進まない",
			sampleOf(CPUTicks{User: 5, Idle: 5}, 50, 0),
			sampleOf(CPUTicks{User: 5, Idle: 5}, 50, 0),
			protocol.Host{CPU: 0, Mem: 0.5, Thermal: protocol.ThermalNominal},
		},
		{
			"uint32 が一周する",
			sampleOf(CPUTicks{User: math.MaxUint32 - 9, Idle: math.MaxUint32 - 9}, 50, 0),
			sampleOf(CPUTicks{User: 20, Idle: 20}, 50, 0),
			protocol.Host{CPU: 0.5, Mem: 0.5, Thermal: protocol.ThermalNominal},
		},
		{
			"カウンタが巻き戻る",
			sampleOf(CPUTicks{User: 100, Idle: 100}, 50, 0),
			sampleOf(CPUTicks{User: 90, Idle: 100}, 50, 0),
			protocol.Host{CPU: 1, Mem: 0.5, Thermal: protocol.ThermalNominal},
		},
		{
			"総メモリが 0",
			Sample{},
			Sample{CPU: CPUTicks{User: 10}, Memory: MemoryCounts{PageSize: testPage, Wired: 20}},
			protocol.Host{CPU: 1, Mem: 0, Thermal: protocol.ThermalNominal},
		},
		{
			"使用量が総メモリを超える",
			Sample{},
			sampleOf(CPUTicks{Idle: 10}, 250, 3),
			protocol.Host{CPU: 0, Mem: 1, Thermal: protocol.ThermalCritical},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := &script{results: []result{ok(tt.prev), ok(tt.cur)}}
			s := NewSampler(WithReader(sc.read))
			for range 2 {
				if err := s.sample(); err != nil {
					t.Fatal(err)
				}
			}
			got := s.Latest()
			assertHost(t, got, tt.want)
			if got.CPU < 0 || got.CPU > 1 || got.Mem < 0 || got.Mem > 1 || !got.Thermal.Valid() {
				t.Errorf("範囲の外に出た: %+v", *got)
			}
		})
	}
}

// 範囲外の熱状態は語彙に無い値を載せず、その周期を失敗として直前の値を保つ。
func TestSamplerRejectsUnknownThermalLevel(t *testing.T) {
	for _, level := range []int{-1, 4} {
		sc := &script{results: []result{
			ok(sampleOf(CPUTicks{}, 30, 0)),
			ok(sampleOf(CPUTicks{User: 10, Idle: 30}, 30, 1)),
			ok(sampleOf(CPUTicks{User: 50, Idle: 30}, 90, level)),
		}}
		s := NewSampler(WithReader(sc.read))
		for range 2 {
			if err := s.sample(); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.sample(); err == nil {
			t.Errorf("熱状態 %d がエラーにならない", level)
		}
		assertHost(t, s.Latest(), protocol.Host{CPU: 0.25, Mem: 0.3, Thermal: protocol.ThermalFair})
	}
}

func TestSamplerKeepsLastValueOnFailureThenGoesStale(t *testing.T) {
	results := []result{
		ok(sampleOf(CPUTicks{}, 30, 0)),
		ok(sampleOf(CPUTicks{User: 10, Idle: 30}, 30, 0)),
	}
	for range staleAfter {
		results = append(results, ng(errRead))
	}
	results = append(results,
		ok(sampleOf(CPUTicks{User: 1000, Idle: 1000}, 70, 0)),
		ok(sampleOf(CPUTicks{User: 1030, Idle: 1010}, 80, 0)),
	)
	sc := &script{results: results}
	s := NewSampler(WithReader(sc.read))
	for range 2 {
		if err := s.sample(); err != nil {
			t.Fatal(err)
		}
	}
	last := protocol.Host{CPU: 0.25, Mem: 0.3, Thermal: protocol.ThermalNominal}

	// 上限に届くまでは直前の値を保つ
	for i := 1; i < staleAfter; i++ {
		if err := s.sample(); !errors.Is(err, errRead) {
			t.Fatalf("失敗 %d 回目のエラー = %v, want %v", i, err, errRead)
		}
		assertHost(t, s.Latest(), last)
	}
	// 上限に届いたら値なし
	if err := s.sample(); !errors.Is(err, errRead) {
		t.Fatalf("エラー = %v, want %v", err, errRead)
	}
	assertNone(t, s.Latest())

	// 戻るときは最初と同じで、2 回取れてから値が出る。差は値なしになる前の計測とは取らない
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertNone(t, s.Latest())
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertHost(t, s.Latest(), protocol.Host{CPU: 0.75, Mem: 0.8, Thermal: protocol.ThermalNominal})
}

// 上限に届く前に取れたら失敗の数え直しになり、CPU の差は最後に取れた計測から取る。
func TestSamplerRecoversBeforeStale(t *testing.T) {
	results := []result{
		ok(sampleOf(CPUTicks{}, 30, 0)),
		ok(sampleOf(CPUTicks{User: 10, Idle: 30}, 30, 0)),
	}
	// 「失敗が上限の 1 つ手前まで続いてから取れる」を 2 巡。数え直していなければ 2 巡目で値なしになる
	cur := CPUTicks{User: 10, Idle: 30}
	for range 2 {
		for range staleAfter - 1 {
			results = append(results, ng(errRead))
		}
		cur.User += 30
		cur.Idle += 10
		results = append(results, ok(sampleOf(cur, 50, 0)))
	}
	sc := &script{results: results}
	s := NewSampler(WithReader(sc.read))
	for range results {
		_ = s.sample()
	}
	assertHost(t, s.Latest(), protocol.Host{CPU: 0.75, Mem: 0.5, Thermal: protocol.ThermalNominal})
}

// 1 回目から失敗し続けても値なしのままで、取れ始めたら 2 回目から値が出る。
func TestSamplerFailureBeforeFirstSample(t *testing.T) {
	sc := &script{results: []result{
		ng(errRead),
		ok(sampleOf(CPUTicks{}, 30, 0)),
		ok(sampleOf(CPUTicks{User: 10, Idle: 10}, 30, 0)),
	}}
	s := NewSampler(WithReader(sc.read))
	if err := s.sample(); !errors.Is(err, errRead) {
		t.Fatalf("エラー = %v, want %v", err, errRead)
	}
	assertNone(t, s.Latest())
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertNone(t, s.Latest())
	if err := s.sample(); err != nil {
		t.Fatal(err)
	}
	assertHost(t, s.Latest(), protocol.Host{CPU: 0.5, Mem: 0.3, Thermal: protocol.ThermalNominal})
}

func TestSamplerLatestReturnsCopy(t *testing.T) {
	sc := &script{results: []result{
		ok(sampleOf(CPUTicks{}, 30, 0)),
		ok(sampleOf(CPUTicks{User: 10, Idle: 10}, 30, 0)),
	}}
	s := NewSampler(WithReader(sc.read))
	for range 2 {
		if err := s.sample(); err != nil {
			t.Fatal(err)
		}
	}
	s.Latest().CPU = 9
	assertHost(t, s.Latest(), protocol.Host{CPU: 0.5, Mem: 0.3, Thermal: protocol.ThermalNominal})
}

// fakeTicker はテストが手で進める時計。
type fakeTicker struct {
	ticks    chan time.Time
	interval time.Duration
	stopped  bool
}

func newFakeTicker() *fakeTicker {
	// バッファ無し。tick を送れた時点で、Run はその前の周期の取得を終えている
	return &fakeTicker{ticks: make(chan time.Time)}
}

func (f *fakeTicker) new(d time.Duration) (<-chan time.Time, func()) {
	f.interval = d
	return f.ticks, func() { f.stopped = true }
}

func TestSamplerRunSamplesOnEachTickUntilCancelled(t *testing.T) {
	sc := &script{results: []result{
		ok(sampleOf(CPUTicks{}, 30, 0)),
		ng(errRead),
		ok(sampleOf(CPUTicks{User: 30, Idle: 10}, 40, 1)),
	}}
	ft := newFakeTicker()
	var reported []error
	s := NewSampler(
		WithReader(sc.read),
		WithTicker(ft.new),
		WithOnError(func(err error) { reported = append(reported, err) }),
	)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	// Run は tick を待たずに 1 回取り、以降は tick ごとに 1 回取る
	ft.ticks <- time.Time{}
	ft.ticks <- time.Time{}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run のエラー = %v, want context.Canceled", err)
	}

	if got := sc.count(); got != 3 {
		t.Errorf("読み取りが %d 回, want 3 (開始時 + tick 2 回)", got)
	}
	assertHost(t, s.Latest(), protocol.Host{CPU: 0.75, Mem: 0.4, Thermal: protocol.ThermalFair})
	// 取れた周期には nil が届く (失敗から戻ったことを、呼び出し側が知れるように)
	if len(reported) != 3 || reported[0] != nil || !errors.Is(reported[1], errRead) || reported[2] != nil {
		t.Errorf("WithOnError に届いたもの = %v, want [<nil> %v <nil>]", reported, errRead)
	}
	if ft.interval != DefaultInterval {
		t.Errorf("時計に渡した間隔 = %v, want %v", ft.interval, DefaultInterval)
	}
	if !ft.stopped {
		t.Error("Run が終わっても時計を止めていない")
	}
}

func TestSamplerRunStopsOnUnsupported(t *testing.T) {
	sc := &script{results: []result{ng(ErrUnsupported)}}
	ft := newFakeTicker()
	onErrorCalled := false
	s := NewSampler(WithReader(sc.read), WithTicker(ft.new), WithOnError(func(error) { onErrorCalled = true }))

	// tick を 1 つも送らなくても終わる (待っても取れるようにならないので、繰り返さない)
	if err := s.Run(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Run のエラー = %v, want ErrUnsupported", err)
	}
	assertNone(t, s.Latest())
	if got := sc.count(); got != 1 {
		t.Errorf("読み取りが %d 回, want 1", got)
	}
	if onErrorCalled {
		t.Error("ErrUnsupported が WithOnError に届いた")
	}
	if !ft.stopped {
		t.Error("Run が終わっても時計を止めていない")
	}
}

func TestSamplerInterval(t *testing.T) {
	if DefaultInterval != 2*time.Second {
		t.Errorf("DefaultInterval = %v, want 2s (state-protocol.md)", DefaultInterval)
	}
	tests := []struct {
		name string
		opts []Option
		want time.Duration
	}{
		{"既定", nil, DefaultInterval},
		{"差し替え", []Option{WithInterval(500 * time.Millisecond)}, 500 * time.Millisecond},
		// time.NewTicker は 0 以下で panic するので、通さない
		{"0 は無視", []Option{WithInterval(0)}, DefaultInterval},
		{"負は無視", []Option{WithInterval(-time.Second)}, DefaultInterval},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ft := newFakeTicker()
			sc := &script{results: []result{ng(ErrUnsupported)}}
			s := NewSampler(append(tt.opts, WithReader(sc.read), WithTicker(ft.new))...)
			_ = s.Run(context.Background())
			if ft.interval != tt.want {
				t.Errorf("時計に渡した間隔 = %v, want %v", ft.interval, tt.want)
			}
		})
	}
}

// 既定の時計 (time.NewTicker) で回しながら、別のゴルーチンから読む。-race で競合が無いことを確かめる。
func TestSamplerConcurrentLatest(t *testing.T) {
	var n uint32
	var mu sync.Mutex
	read := func() (Sample, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n%5 == 0 {
			return Sample{}, errRead
		}
		return sampleOf(CPUTicks{User: n * 3, Idle: n * 7}, uint64(n%100), int(n%4)), nil
	}
	s := NewSampler(WithReader(read), WithInterval(time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	var wg sync.WaitGroup
	seen := make(chan bool, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := false
			deadline := time.Now().Add(5 * time.Second)
			for i := 0; (i < 2000 || !got) && time.Now().Before(deadline); i++ {
				h := s.Latest()
				if h == nil {
					time.Sleep(100 * time.Microsecond)
					continue
				}
				got = true
				if h.CPU < 0 || h.CPU > 1 || h.Mem < 0 || h.Mem > 1 || !h.Thermal.Valid() {
					t.Errorf("範囲の外に出た: %+v", *h)
					break
				}
			}
			seen <- got
		}()
	}
	wg.Wait()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run のエラー = %v, want context.Canceled", err)
	}
	for range 4 {
		if !<-seen {
			t.Error("値が一度も読めなかった")
		}
	}
}

func TestOnSampleSkipsHeldValues(t *testing.T) {
	good := sampleOf(CPUTicks{}, 50, 0)
	bad := good
	bad.SwapErr = errRead
	seq := &script{results: []result{ok(good), ok(good), ok(bad), ng(errRead)}}
	var got []*protocol.Host
	n := 0
	s := NewSampler(WithReader(seq.read), WithWorkPaths("test"), WithWorkReader(func([]string) (WorkSpace, error) {
		n++
		if n == 3 {
			return WorkSpace{}, errRead
		}
		return WorkSpace{AvailBytes: 1}, nil
	}), WithOnSample(func(_ time.Time, h *protocol.Host) { got = append(got, h) }))
	for range 4 {
		_ = s.sample()
	}
	if len(got) != 4 || got[0] != nil || got[1] == nil || got[1].Work == nil || got[1].Swap == nil || got[2] == nil || got[2].Swap != nil || got[2].Work != nil || got[3] != nil {
		t.Fatalf("その周期の計測 = %+v", got)
	}
	if h := s.Latest(); h == nil || h.Swap == nil || h.Work == nil {
		t.Fatalf("表示用の直前の値を失った: %+v", h)
	}
}

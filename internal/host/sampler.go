package host

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// DefaultInterval は負荷を取る間隔 (docs/design/state-protocol.md の「負荷の値は 2 秒ごとに更新する」)。
const DefaultInterval = 2 * time.Second

// staleAfter 回続けて取得に失敗したら、直前の値を捨てて「値なし」にする。
// それまでは直前の値を保つ (1 回の失敗で表示が消えないように)。古い値を出し続けないための上限。
const staleAfter = 3

// Sampler は一定の間隔で負荷を取り、最新の値を保つ。
//
//   - CPU の使用率は 2 回の計測の差なので、最初の 1 回では値が出ない。2 回目が取れるまでは値なし
//   - 取得に失敗した周期は直前の値を保ち、staleAfter 回続いたら値なしにする。値なしから戻るときは最初と同じ扱い
//   - 対応していない OS (ErrUnsupported) では値なしのまま Run が終わる
//
// 値なしは Latest が nil を返すことで表し、snapshot では host が null になる。
type Sampler struct {
	interval  time.Duration
	read      func() (Sample, error)
	newTicker func(time.Duration) (ticks <-chan time.Time, stop func())
	onError   func(error)

	mu       sync.Mutex
	latest   *protocol.Host
	prev     CPUTicks
	hasPrev  bool
	failures int
}

// Option は NewSampler の既定を差し替える。
type Option func(*Sampler)

// WithInterval は取得の間隔を変える。0 以下は無視する。
func WithInterval(d time.Duration) Option {
	return func(s *Sampler) {
		if d > 0 {
			s.interval = d
		}
	}
}

// WithReader は生値の読み取り (既定は Read) を差し替える。
func WithReader(read func() (Sample, error)) Option {
	return func(s *Sampler) { s.read = read }
}

// WithTicker は周期を刻む時計 (既定は time.NewTicker) を差し替える。
// newTicker は間隔を受け取り、周期ごとに値が届くチャネルと、止める関数を返す。
func WithTicker(newTicker func(time.Duration) (ticks <-chan time.Time, stop func())) Option {
	return func(s *Sampler) { s.newTicker = newTicker }
}

// WithOnError は、周期ごとに取得の結果を受け取る関数を渡す (ログ用)。失敗した周期にはその誤りが、取れた周期には nil が届く
// (失敗から戻ったことを知れるように)。Run のゴルーチンから呼ばれる。
// ErrUnsupported は Run の戻り値で返すので、ここには来ない。
func WithOnError(onError func(error)) Option {
	return func(s *Sampler) { s.onError = onError }
}

// NewSampler は Sampler を作る。Run を呼ぶまでは何も取らない。
func NewSampler(opts ...Option) *Sampler {
	s := &Sampler{
		interval: DefaultInterval,
		read:     Read,
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Run はすぐに 1 回取り、以降は間隔ごとに取り続ける。ctx が終わったら ctx.Err() を返す。
// 対応していない OS では、値なしのまま ErrUnsupported を返してすぐに終わる (待っても取れるようにならないため)。
// 1 つの Sampler につき 1 回だけ呼ぶ。
func (s *Sampler) Run(ctx context.Context) error {
	ticks, stop := s.newTicker(s.interval)
	defer stop()
	for {
		err := s.sample()
		if errors.Is(err, ErrUnsupported) {
			return err
		}
		if s.onError != nil {
			s.onError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks:
		}
	}
}

// Latest は最新の負荷を返す。値が無いときは nil。
// 返すのは写しなので、呼び出し側が書き換えても Sampler には影響しない。どのゴルーチンから呼んでもよい。
func (s *Sampler) Latest() *protocol.Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest == nil {
		return nil
	}
	h := *s.latest
	return &h
}

// sample は 1 周期分の取得をして、最新の値を更新する。
func (s *Sampler) sample() error {
	cur, err := s.read()
	var thermal Thermal
	if err == nil {
		// 範囲外の熱状態は、その周期の取得に失敗したものとして扱う
		thermal, err = ThermalFromLevel(cur.ThermalLevel)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.failures++
		if s.failures >= staleAfter || errors.Is(err, ErrUnsupported) {
			s.latest = nil
			s.hasPrev = false
		}
		return err
	}
	s.failures = 0
	prev, hadPrev := s.prev, s.hasPrev
	s.prev, s.hasPrev = cur.CPU, true
	if !hadPrev {
		// 差を取る相手がまだ無い。次の周期から値が出る
		return nil
	}
	// 失敗した周期を挟んだときは、最後に取れた計測からの差 (その間の平均) になる
	s.latest = &protocol.Host{
		CPU:           CPUUsage(prev, cur.CPU),
		Mem:           MemoryUsage(cur.Memory),
		MemTotalBytes: cur.Memory.TotalBytes,
		Thermal:       thermal,
	}
	return nil
}

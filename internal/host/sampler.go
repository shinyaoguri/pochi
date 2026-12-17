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
//
// スワップ (swap) と作業先の空き (work) は、host の中の一部として別々に数える (docs/decisions/0051)。
//   - スワップの速さは累積の差なので、CPU と同じく 2 回目の計測から出す。累積が減ったら (OS を起こし直した)、その周期は出さずに基準を取り直す
//   - 一部だけが読めなかった周期は、その一部の直前の値を保ち、staleAfter 回続いたらその一部だけを省く (host 全体は null にしない)
//   - 本体 (CPU・メモリ・熱状態) が読めなかった周期は、一部も読まず、host 全体として数える
type Sampler struct {
	interval  time.Duration
	read      func() (Sample, error)
	newTicker func(time.Duration) (ticks <-chan time.Time, stop func())
	onError   func(error)
	now       func() time.Time
	workPaths []string
	readWork  func(paths []string) (WorkSpace, error)
	onPart    func(PartReport)
	onSample  func(time.Time, *protocol.Host)

	mu       sync.Mutex
	latest   *protocol.Host
	prev     CPUTicks
	hasPrev  bool
	failures int

	swap         *protocol.HostSwap
	swapPrev     SwapCounts
	swapPrevAt   time.Time
	swapHasPrev  bool
	swapFailures int

	work         *protocol.HostWork
	workFailures int
}

// Part は host の中で別々に数える一部。
type Part string

const (
	// PartSwap はスワップ (snapshot の host.swap)。
	PartSwap Part = "swap"
	// PartWork はジョブの作業先の空き (snapshot の host.work)。
	PartWork Part = "work"
)

// PartReport は、一部の 1 周期分の取得の結果 (ログ用)。
type PartReport struct {
	Part Part
	// Err は読めなかった周期の誤り。読めた周期は nil。
	Err error
	// SeparateVolumes は、作業先 (PartWork) のパスが 1 つのボリュームに収まっていなかったこと。空きの少ない方を配っている。
	SeparateVolumes bool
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

// WithClock は、スワップの速さを割る時間を測る時計 (既定は time.Now) を差し替える。
func WithClock(now func() time.Time) Option {
	return func(s *Sampler) { s.now = now }
}

// WithWorkPaths は、空きを読むジョブの作業先を渡す。別々のボリュームにあれば空きの少ない方を載せる。
// 渡さなければ作業先を読まない (snapshot の host.work は無い)。
func WithWorkPaths(paths ...string) Option {
	return func(s *Sampler) { s.workPaths = append([]string(nil), paths...) }
}

// WithWorkReader は、作業先の空きの読み取り (既定は ReadWorkSpace) を差し替える。WithWorkPaths が無ければ呼ばれない。
func WithWorkReader(read func(paths []string) (WorkSpace, error)) Option {
	return func(s *Sampler) { s.readWork = read }
}

// WithOnPart は、本体が読めた周期ごとに、一部 (スワップ・作業先の空き) の取得の結果を受け取る関数を渡す (ログ用)。
// 作業先を読まないときは PartWork は届かない。Run のゴルーチンから呼ばれる。
func WithOnPart(onPart func(PartReport)) Option {
	return func(s *Sampler) { s.onPart = onPart }
}

// WithOnSample は、表示用に保持した前回値を含めず、その周期の負荷を Run のゴルーチンで渡す。
// 本体が読めなければ nil、一部が読めなければその項目だけ nil。
func WithOnSample(f func(time.Time, *protocol.Host)) Option {
	return func(s *Sampler) { s.onSample = f }
}

// NewSampler は Sampler を作る。Run を呼ぶまでは何も取らない。
func NewSampler(opts ...Option) *Sampler {
	s := &Sampler{
		interval: DefaultInterval,
		read:     Read,
		now:      time.Now,
		readWork: ReadWorkSpace,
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
	return s.latest.Clone()
}

// sample は 1 周期分の取得をして、最新の値を更新する。本体の誤りを返し、一部の結果は onPart に渡す。
func (s *Sampler) sample() error {
	cur, err := s.read()
	var thermal Thermal
	if err == nil {
		// 範囲外の熱状態は、その周期の取得に失敗したものとして扱う
		thermal, err = ThermalFromLevel(cur.ThermalLevel)
	}
	var work WorkSpace
	var workErr error
	readWork := err == nil && len(s.workPaths) > 0
	if readWork {
		// ファイルシステムに触るので、鍵の外で読む
		work, workErr = s.readWork(s.workPaths)
	}
	at := s.now()

	reports := s.update(cur, thermal, err, at, readWork, work, workErr)
	if s.onSample != nil {
		var h *protocol.Host
		if err == nil {
			h = s.Latest()
			if h != nil {
				if cur.SwapErr != nil {
					h.Swap = nil
				}
				if workErr != nil {
					h.Work = nil
				}
			}
		}
		s.onSample(at, h)
	}
	if s.onPart != nil {
		for _, r := range reports {
			s.onPart(r)
		}
	}
	return err
}

// update は読んだ値で状態を進め、一部の結果を返す。
func (s *Sampler) update(cur Sample, thermal Thermal, err error, at time.Time, readWork bool, work WorkSpace, workErr error) []PartReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.failures++
		if s.failures >= staleAfter || errors.Is(err, ErrUnsupported) {
			s.latest = nil
			s.hasPrev = false
			// 一部の値はそのまま残す。戻った最初の周期に読み直し、host は 2 回目の計測から出るので、古い値は載らない
		}
		return nil
	}
	s.failures = 0
	reports := []PartReport{s.updateSwap(cur, at)}
	if readWork {
		reports = append(reports, s.updateWork(work, workErr))
	}

	prev, hadPrev := s.prev, s.hasPrev
	s.prev, s.hasPrev = cur.CPU, true
	if !hadPrev {
		// 差を取る相手がまだ無い。次の周期から値が出る
		return reports
	}
	// 失敗した周期を挟んだときは、最後に取れた計測からの差 (その間の平均) になる。
	// swap・work は置き換えるだけで書き換えないので、latest と共有してよい (Latest は写しを返す)
	s.latest = &protocol.Host{
		CPU:           CPUUsage(prev, cur.CPU),
		Mem:           MemoryUsage(cur.Memory),
		MemTotalBytes: cur.Memory.TotalBytes,
		Thermal:       thermal,
		Swap:          s.swap,
		Work:          s.work,
	}
	return reports
}

// updateSwap はスワップの値を進める。
func (s *Sampler) updateSwap(cur Sample, at time.Time) PartReport {
	if cur.SwapErr != nil {
		s.swapFailures++
		if s.swapFailures >= staleAfter {
			s.swap, s.swapHasPrev = nil, false
		}
		return PartReport{Part: PartSwap, Err: cur.SwapErr}
	}
	s.swapFailures = 0
	prev, prevAt, hadPrev := s.swapPrev, s.swapPrevAt, s.swapHasPrev
	s.swapPrev, s.swapPrevAt, s.swapHasPrev = cur.Swap, at, true
	elapsed := at.Sub(prevAt)
	switch {
	case !hadPrev:
		// 速さを出す相手がまだ無い。次の周期から出す
		s.swap = nil
	case cur.Swap.Ins < prev.Ins || cur.Swap.Outs < prev.Outs || elapsed <= 0:
		// 累積が減った (OS を起こし直した) か、時間が進んでいない。この周期は出さず、いまの値を基準にする
		s.swap = nil
	default:
		// 失敗した周期を挟んだときは、最後に読めた計測からの平均になる
		page := cur.Memory.PageSize
		s.swap = &protocol.HostSwap{
			UsedBytes:      cur.Swap.UsedBytes,
			InBytesPerSec:  BytesPerSec(cur.Swap.Ins-prev.Ins, page, elapsed),
			OutBytesPerSec: BytesPerSec(cur.Swap.Outs-prev.Outs, page, elapsed),
		}
	}
	return PartReport{Part: PartSwap}
}

// updateWork は作業先の空きを進める。
func (s *Sampler) updateWork(work WorkSpace, err error) PartReport {
	if err != nil {
		s.workFailures++
		if s.workFailures >= staleAfter {
			s.work = nil
		}
		return PartReport{Part: PartWork, Err: err}
	}
	s.workFailures = 0
	s.work = &protocol.HostWork{AvailBytes: work.AvailBytes, TotalBytes: work.TotalBytes}
	return PartReport{Part: PartWork, SeparateVolumes: work.Separate}
}

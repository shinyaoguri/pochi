package jobclean

// 片付けの所要時間のベンチマーク (#254・docs/decisions/0040 の「片付けの所要時間」)。
// 一時ディレクトリ (b.TempDir) の中だけに木を作って消す。`go test ./...` はベンチマークを走らせないので、CI の合否と時間には入らない。
//
//	go test -run '^$' -bench . -benchtime 3x -count 5 ./internal/jobclean
//
// 段ごとの時間 (area-ms/op・work-ms/op・toolcache-ms/op) と件数 (*-removed/op・toolcache-scanned/op) を出す。
// `-short` では 10,000 ファイル以上を飛ばす。Go の無い Mac では、`go test -c` で作ったテストバイナリを持っていって
// `./jobclean.test -test.run '^$' -test.bench . -test.benchtime 3x` で測れる (木は TMPDIR の下に作る)。

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// benchFilesPerDir は、深さが 2 以上の木で、1 つのディレクトリに入れるファイルの数 (node_modules の 1 つのパッケージくらい)。
const benchFilesPerDir = 10

// benchFileSize は、木に置くファイル 1 つの大きさ (バイト)。
const benchFileSize = 256

// benchTree は dir (あること) の中に、files 個の小さいファイルを、深さ depth で置き、作ったディレクトリの数を返す。
// 深さはファイルまでの段の数で、1 なら dir の直下に並べる。2 以上なら、ファイルを benchFilesPerDir 個ずつディレクトリに入れ、
// そのディレクトリを depth-1 段の木 (枝の数は足りる最小) の葉に置く。
func benchTree(tb testing.TB, dir string, files, depth int) int {
	tb.Helper()
	data := make([]byte, benchFileSize)
	write := func(d string, from, to int) {
		for i := from; i < to; i++ {
			if err := os.WriteFile(filepath.Join(d, "f"+strconv.Itoa(i)), data, 0o600); err != nil {
				tb.Fatal(err)
			}
		}
	}
	if depth <= 1 {
		write(dir, 0, files)
		return 0
	}
	leaves := (files + benchFilesPerDir - 1) / benchFilesPerDir
	levels := depth - 1
	branch := 1
	for pow(branch, levels) < leaves {
		branch++
	}
	made := map[string]bool{}
	for leaf := range leaves {
		d, rest := dir, leaf
		digits := make([]int, levels)
		for l := levels - 1; l >= 0; l-- {
			digits[l], rest = rest%branch, rest/branch
		}
		for _, digit := range digits {
			d = filepath.Join(d, "d"+strconv.Itoa(digit))
			if !made[d] {
				made[d] = true
				if err := os.Mkdir(d, 0o700); err != nil {
					tb.Fatal(err)
				}
			}
		}
		write(d, leaf*benchFilesPerDir, min((leaf+1)*benchFilesPerDir, files))
	}
	return len(made)
}

func pow(b, n int) int {
	r := 1
	for range n {
		r *= b
	}
	return r
}

// benchToolCache は、作業ディレクトリ work の tool cache に、合わせて files 個のファイルを持つ、期限内の道具を 3 つ入れる
// (actions/toolkit の書式。印の mtime はいま)。
func benchToolCache(tb testing.TB, work string, files int) {
	tb.Helper()
	tools := []string{"node/24.1.0/arm64", "go/1.27.0/arm64", "python/3.14.0/arm64"}
	for i, rel := range tools {
		dir := filepath.Join(work, ToolCacheDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			tb.Fatal(err)
		}
		n := files / len(tools)
		if i == 0 {
			n += files % len(tools)
		}
		benchTree(tb, dir, n, 4)
		if err := os.WriteFile(dir+completeSuffix, nil, 0o600); err != nil {
			tb.Fatal(err)
		}
	}
}

// benchSizes は、木のファイルの数。-short では 10,000 以上を飛ばす。
func benchSizes() []int {
	if testing.Short() {
		return []int{1000}
	}
	return []int{1000, 10000, 30000}
}

// statsReport は、ベンチマークの 1 回ごとの Stats を足し合わせ、1 回あたりで出す。
type statsReport struct {
	n   int
	sum Stats
}

func (r *statsReport) add(s Stats) {
	r.n++
	for _, p := range [][2]*StageStats{{&r.sum.Area, &s.Area}, {&r.sum.Work, &s.Work}, {&r.sum.ToolCache, &s.ToolCache}} {
		p[0].Elapsed += p[1].Elapsed
		p[0].Removed += p[1].Removed
		p[0].Scanned += p[1].Scanned
	}
}

func (r *statsReport) report(b *testing.B) {
	if r.n == 0 {
		return
	}
	n := float64(r.n)
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) / n }
	b.ReportMetric(ms(r.sum.Area.Elapsed), "area-ms/op")
	b.ReportMetric(ms(r.sum.Work.Elapsed), "work-ms/op")
	b.ReportMetric(ms(r.sum.ToolCache.Elapsed), "toolcache-ms/op")
	b.ReportMetric(float64(r.sum.Area.Removed)/n, "area-removed/op")
	b.ReportMetric(float64(r.sum.Work.Removed)/n, "work-removed/op")
	b.ReportMetric(float64(r.sum.ToolCache.Removed)/n, "toolcache-removed/op")
	b.ReportMetric(float64(r.sum.ToolCache.Scanned)/n, "toolcache-scanned/op")
}

func benchPolicy() *CachePolicy {
	p := DefaultToolCache(time.Now())
	return &p
}

// BenchmarkResetCompleted は、終了 hook 相当: 終わったジョブの作業ツリー (`_work/<p>/<w>` の下の files 個のファイル) を消す。
// tool cache は空。
func BenchmarkResetCompleted(b *testing.B) {
	for _, files := range benchSizes() {
		for _, depth := range []int{1, 8} {
			b.Run(fmt.Sprintf("files=%d/depth=%d", files, depth), func(b *testing.B) {
				f := newFixture(b)
				f.target.ToolCache = benchPolicy()
				ws := filepath.Join(f.target.Work, "repo", "repo")
				var r statsReport
				b.ResetTimer()
				for range b.N {
					b.StopTimer()
					f.mkdir(ws)
					benchTree(b, ws, files, depth)
					b.StartTimer()
					s, err := ResetWithStats(f.target)
					if err != nil {
						b.Fatal(err)
					}
					r.add(s)
				}
				r.report(b)
			})
		}
	}
}

// BenchmarkResetStarted は、開始 hook 相当: 前のジョブの終了 hook で片付いたあと、期限内の tool cache (合わせて files 個のファイル) を
// 残したまま、いまのジョブの作業ディレクトリの枠を残して片付ける。何も消さず、tool cache を調べる時間を見る。
func BenchmarkResetStarted(b *testing.B) {
	for _, files := range benchSizes() {
		b.Run(fmt.Sprintf("toolcache-files=%d", files), func(b *testing.B) {
			f := newFixture(b)
			f.target.Workspace = filepath.Join(f.target.Work, "repo", "repo")
			f.mkdir(f.target.Workspace)
			benchToolCache(b, f.target.Work, files)
			var r statsReport
			b.ResetTimer()
			for range b.N {
				f.target.ToolCache = benchPolicy()
				s, err := ResetWithStats(f.target)
				if err != nil {
					b.Fatal(err)
				}
				if s.ToolCache.Removed != 0 {
					b.Fatalf("期限内の道具を消した: %+v", s.ToolCache)
				}
				r.add(s)
			}
			r.report(b)
		})
	}
}

// BenchmarkResetConcurrent は、runners 個のランナーの終了 hook が同時に走る場合: それぞれ files 個 (深さ 8) の作業ツリーを、
// 同じボリュームの上で同時に消す。ns/op は全員が終わるまでの時間。work-ms/op はランナーごとの平均。
func BenchmarkResetConcurrent(b *testing.B) {
	for _, files := range benchSizes()[:min(2, len(benchSizes()))] {
		for _, runners := range []int{1, 2, 4} {
			b.Run(fmt.Sprintf("files=%d/runners=%d", files, runners), func(b *testing.B) {
				fixtures := make([]*fixture, runners)
				for i := range fixtures {
					fixtures[i] = newFixture(b)
					fixtures[i].target.ToolCache = benchPolicy()
				}
				var r statsReport
				b.ResetTimer()
				var mu sync.Mutex
				for range b.N {
					b.StopTimer()
					for _, f := range fixtures {
						ws := filepath.Join(f.target.Work, "repo", "repo")
						f.mkdir(ws)
						benchTree(b, ws, files, 8)
					}
					b.StartTimer()
					var wg sync.WaitGroup
					for _, f := range fixtures {
						wg.Go(func() {
							s, err := ResetWithStats(f.target)
							if err != nil {
								b.Error(err)
							}
							mu.Lock()
							r.add(s)
							mu.Unlock()
						})
					}
					wg.Wait()
				}
				r.report(b)
			})
		}
	}
}

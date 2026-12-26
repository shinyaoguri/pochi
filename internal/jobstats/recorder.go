package jobstats

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

// Options は Recorder の設定。
type Options struct {
	// Dir は記録の置き場。無ければ DirMode で作る。必須。
	Dir string
	// Now は現在時刻を返す。nil なら time.Now。
	Now func() time.Time
	// BootTime は OS の起動時刻。分からなければゼロ値。起動の記録に添え、終わりを見ていないジョブが再起動で終わったと見分けるのに使う。
	BootTime time.Time
	// MaxFileSize は 1 世代の大きさの上限。0 以下なら DefaultMaxFileSize。
	MaxFileSize int64
	// Retention は記録を集計に使う長さ。0 以下なら DefaultRetention。
	Retention time.Duration
	// Logf は、書けなかったことを記録する。同じ失敗が続く間は 1 回だけ呼ぶ。nil なら記録しない。
	Logf func(format string, args ...any)
}

// Recorder は、観測した事実を記録のファイルへ追記し、読むときに集計する。メソッドは並行に呼んでよい。
//
// 記録は FileName へ追記し、MaxFileSize を超えそうになったら FileName.1 へ退かす (2 世代)。
// 書けないときは、失敗を記録して動き続ける (集計が欠けるだけで、エージェントの本来の仕事は止めない)。
type Recorder struct {
	opts Options
	path string

	mu     sync.Mutex
	f      recordFile
	size   int64
	closed bool
	// unterminated は、ファイルの末尾が改行で終わっていないかもしれない (書きかけの行が残った)。次の行の前に改行を補う
	unterminated bool
	// failing は直前に記録した失敗。同じ失敗を続けて記録しない
	failing string

	// hooks と apis は、書いた hook と API の結果 (dedupWindow の間)。再起動後の読み直しで二重に書かない
	hooks map[hookKey]struct{}
	apis  map[apiKey]string
	// rev と revSet は、最後に書いた構成
	rev    record
	revSet bool

	// slot は積算中の 10 分。last は直前の観測
	slot *slotAcc
	last *observation
}

// recordFile は追記する記録のファイル (*os.File)。テストが書き込みの失敗を差し込む。
type recordFile interface {
	Write(p []byte) (int, error)
	Close() error
}

type hookKey struct {
	kind   string
	runner string
	job    string
	at     time.Time
}

// apiKey は API の結果を書き分ける鍵。組にした hook の開始 (無ければ終了) の時刻で、同じ試行の別のジョブと見分ける。
type apiKey struct {
	runner string
	job    string
	// anchor は hook の開始の時刻。開始を受けていなければ終了の時刻で、end が true。
	anchor time.Time
	end    bool
}

type slotAcc struct {
	start    time.Time
	measured float64
	runners  map[string]*[4]float64
	conc     []float64
	// load は同時に busy だった数ごとの負荷の積算 (添字が数)。swapMax はスワップの使用の最大 (どれかの SS が 0 より大きいときだけ意味がある)。
	// workSecs は作業先の空きを測れた秒数で、workMin はその間の空きの最小
	load     []loadBin
	swapMax  uint64
	workSecs float64
	workMin  uint64
}

type observation struct {
	at      time.Time
	runners []RunnerState
	// load は負荷。測れていなければ nil
	load *Load
}

// Open は、記録の置き場を用意し、残っている記録から書いたものを覚え直して、起動の記録を書く。
// 置き場を作れない・リンクになっている・ファイルを開けないときは誤りを返す。
func Open(opts Options) (*Recorder, error) {
	if opts.Dir == "" {
		return nil, errors.New("jobstats: 記録の置き場が無い")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MaxFileSize <= 0 {
		opts.MaxFileSize = DefaultMaxFileSize
	}
	if opts.Retention <= 0 {
		opts.Retention = DefaultRetention
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if err := ensureDir(opts.Dir); err != nil {
		return nil, err
	}
	r := &Recorder{
		opts:  opts,
		path:  filepath.Join(opts.Dir, FileName),
		hooks: map[hookKey]struct{}{},
		apis:  map[apiKey]string{},
	}
	now := opts.Now()
	// 1 世代前のファイルがまるごと保持の長さより古ければ、読まずに消す
	if info, err := os.Lstat(r.path + prevSuffix); err == nil && info.Mode().IsRegular() && now.Sub(info.ModTime()) > opts.Retention {
		os.Remove(r.path + prevSuffix)
	}
	files, err := r.openSnapshots()
	if err != nil {
		return nil, err
	}
	recs, err := readSnapshots(files, opts.MaxFileSize)
	closeSnapshots(files)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		r.remember(rec, now)
	}
	if err := r.openFile(); err != nil {
		return nil, err
	}
	r.write(record{K: kindBoot, T: now, OS: timePtr(opts.BootTime)})
	return r, nil
}

// ensureDir は置き場を DirMode で用意する。リンクやディレクトリでないものは使わない。
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return fmt.Errorf("jobstats: 記録の置き場を作れない: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("jobstats: 記録の置き場を確かめられない: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("jobstats: 記録の置き場 %s がディレクトリでない", dir)
	}
	if err := os.Chmod(dir, DirMode); err != nil {
		return fmt.Errorf("jobstats: 記録の置き場の権限を直せない: %w", err)
	}
	return nil
}

// openFile は記録のファイルを追記で開く。リンクはたどらない。mu を持って呼ぶか、ほかから触られる前に呼ぶ。
func (r *Recorder) openFile() error {
	// 末尾を確かめるために読み書きで開く (追記は O_APPEND なので、いつも末尾に書く)
	f, info, err := openRegular(r.path, os.O_RDWR|os.O_APPEND|os.O_CREATE, FileMode)
	if err != nil {
		return fmt.Errorf("jobstats: 記録のファイルを開けない: %w", err)
	}
	if info.Mode().Perm() != FileMode {
		f.Chmod(FileMode)
	}
	r.f, r.size, r.unterminated = f, info.Size(), false
	if r.size > 0 {
		// 電源断などで書きかけの行が残っていたら、次の行をその後ろにつなげない (つなげると 2 行とも読めなくなる)
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, r.size-1); err != nil || last[0] != '\n' {
			r.unterminated = true
		}
	}
	return nil
}

// snapshot は、記録のファイル 1 つを、開いた時点の大きさまで読むためのもの。
type snapshot struct {
	f    *os.File
	size int64
}

// openSnapshots は、2 世代のファイル (1 世代前・いま) を、いまの大きさまで読めるように開く。無いファイルは飛ばす。
// mu を持って呼ぶか、ほかから触られる前に呼ぶ。開くのは止まらない (openRegular) ので、ロックを持ったままでよい。
// 読むのはロックの外でよい (readSnapshots): 開いたあとで世代が回っても、開いたファイルは同じ中身を指し、
// 開いたあとに書き足された行 (積算中の 10 分を書いたものなど) は、大きさで切るので読まない。
func (r *Recorder) openSnapshots() ([]snapshot, error) {
	var out []snapshot
	for _, path := range []string{r.path + prevSuffix, r.path} {
		f, info, err := openRegular(path, os.O_RDONLY, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			closeSnapshots(out)
			return nil, fmt.Errorf("jobstats: 記録を読めない: %w", err)
		}
		out = append(out, snapshot{f: f, size: info.Size()})
	}
	return out, nil
}

func closeSnapshots(files []snapshot) {
	for _, s := range files {
		s.f.Close()
	}
}

// readSnapshots は、開いたファイルを古い世代から読み、記録の行にする。1 つのファイルは上限の 2 倍まで (新しいほうの末尾) を読む。
func readSnapshots(files []snapshot, limit int64) ([]record, error) {
	var recs []record
	for _, s := range files {
		data, err := readTail(s.f, s.size, 2*limit)
		if err != nil {
			return nil, err
		}
		recs = append(recs, parseRecords(data)...)
	}
	return recs, nil
}

// openRegular は path を開き、通常のファイルでなければ閉じて誤りにする。リンクはたどらない。
// FIFO などで開くのが止まらないよう、O_NONBLOCK を付けて開く (通常のファイルでは効き目が無い)。
func openRegular(path string, flag int, perm os.FileMode) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("%s が通常のファイルでない", path)
	}
	return f, info, nil
}

// readTail は、f の先頭から size バイトのうち、末尾の max バイトまでを読む。途中から読んだときは、最初の改行までを捨てる (行の途中から読んだ部分)。
func readTail(f io.ReaderAt, size, max int64) ([]byte, error) {
	off := size - max
	if off > 0 {
		// 1 バイト前から読み、行の始まりかどうかを見分ける
		off--
	} else {
		off = 0
	}
	data := make([]byte, size-off)
	n, err := f.ReadAt(data, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("jobstats: 記録を読めない: %w", err)
	}
	data = data[:n]
	if off > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return nil, nil
		}
		data = data[i+1:]
	}
	return data, nil
}

// parseRecords は記録の行を読む。壊れた行・版の違う行・種類の分からない行は飛ばす。
func parseRecords(data []byte) []record {
	var out []record
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec record
		if err := json.Unmarshal(line, &rec); err != nil || rec.V != recordVersion {
			continue
		}
		switch rec.K {
		case kindBoot, kindStart, kindEnd, kindAPI, kindSlots, kindRev, kindLoad:
			out = append(out, rec)
		}
	}
	return out
}

// remember は、読み直した記録から、二度書かないために覚えておくものを拾う。
func (r *Recorder) remember(rec record, now time.Time) {
	switch rec.K {
	case kindStart, kindEnd:
		if rec.At != nil && now.Sub(*rec.At) <= dedupWindow {
			r.hooks[hookKey{kind: rec.K, runner: rec.R, job: rec.J, at: *rec.At}] = struct{}{}
		}
	case kindAPI:
		key, ok := apiKeyOf(rec.R, rec.J, deref(rec.HS), deref(rec.HE))
		if ok && now.Sub(key.anchor) <= dedupWindow {
			r.apis[key] = apiSignature(rec)
		}
	case kindRev:
		r.rev, r.revSet = rec, true
	}
}

func apiKeyOf(runner, job string, hookStart, hookEnd time.Time) (apiKey, bool) {
	switch {
	case !hookStart.IsZero():
		return apiKey{runner: runner, job: job, anchor: hookStart}, true
	case !hookEnd.IsZero():
		return apiKey{runner: runner, job: job, anchor: hookEnd, end: true}, true
	}
	return apiKey{}, false
}

// apiSignature は、API の結果のうち、変われば書き直す部分。
func apiSignature(rec record) string {
	return fmt.Sprint(deref(rec.S).Unix(), deref(rec.E).Unix(), rec.C, rec.G)
}

// write は 1 行を追記する。上限を超えそうなら先に世代を回す。ファイルが開いていなければ開き直す。mu を持って呼ぶ。
func (r *Recorder) write(rec record) {
	rec.V = recordVersion
	rec.T = rec.T.UTC()
	if rec.K != kindSlots && rec.K != kindLoad {
		rec.T = rec.T.Truncate(time.Second)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		r.report(fmt.Errorf("jobstats: 記録を JSON にできない: %w", err))
		return
	}
	line = append(line, '\n')
	if r.f == nil {
		// 前に開き直せなかった。原因が消えていれば、ここから書き続ける
		if err := r.openFile(); err != nil {
			r.report(err)
			return
		}
	}
	ok := true
	if r.size > 0 && r.size+int64(len(line)) > r.opts.MaxFileSize {
		if ok = r.rotate(); r.f == nil {
			return
		}
	}
	if r.unterminated {
		n, err := r.f.Write([]byte{'\n'})
		r.size += int64(n)
		if err != nil {
			r.report(fmt.Errorf("jobstats: 記録を書けない: %w", err))
			return
		}
		r.unterminated = false
	}
	n, err := r.f.Write(line)
	r.size += int64(n)
	if err != nil {
		// 行の途中まで書けたなら、次の行の前に改行を補う
		r.unterminated = n > 0
		r.report(fmt.Errorf("jobstats: 記録を書けない: %w", err))
		return
	}
	if ok {
		r.report(nil)
	}
}

// rotate は、いまのファイルを 1 世代前へ退かし (それまでの 1 世代前は消える)、新しいファイルを開く。
// 最後に書いた構成は新しいファイルにも書き直す (集計が期間の始めの構成を知るため)。mu を持って呼ぶ。
//
// 退かせなければ、いまのファイルへの追記を続け (上限を超えて育つ)、次に書くときにまた試す。
// 退かしたあとで新しいファイルを開けなければ r.f は nil で、次に書くときに開き直す。どちらも回せたときだけ true を返す。
func (r *Recorder) rotate() bool {
	if err := os.Rename(r.path, r.path+prevSuffix); err != nil {
		r.report(fmt.Errorf("jobstats: 記録の世代を回せない (いまのファイルに書き続ける): %w", err))
		return false
	}
	r.f.Close()
	r.f = nil
	if err := r.openFile(); err != nil {
		r.report(err)
		return false
	}
	if r.revSet {
		rev := r.rev
		rev.T = r.opts.Now()
		r.write(rev)
	}
	return true
}

// report は書けなかったことを記録する。同じ失敗が続く間は 1 回だけ。nil なら、失敗が止んだものとして、
// 直前に失敗を記録していれば回復したことを 1 回記録し、次の失敗をまた記録する。
func (r *Recorder) report(err error) {
	if err == nil {
		if r.failing != "" {
			r.failing = ""
			r.opts.Logf("jobstats: 記録を書けるようになりました")
		}
		return
	}
	if msg := err.Error(); msg != r.failing {
		r.failing = msg
		r.opts.Logf("%v", err)
	}
}

// Hook は job hook のイベントを記録する。同じイベント (読み直し) は二度書かない。
// ランナーか時刻の無いイベントと、dedupWindow より古いイベントは書かない。
func (r *Recorder) Hook(events ...Hook) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	now := r.opts.Now()
	for _, ev := range events {
		if ev.Runner == "" || ev.At.IsZero() || now.Sub(ev.At) > dedupWindow {
			continue
		}
		kind := kindEnd
		if ev.Started {
			kind = kindStart
		}
		at := ev.At.UTC().Truncate(time.Second)
		key := hookKey{kind: kind, runner: ev.Runner, job: JobHash(ev.Repo, ev.RunID, ev.Attempt), at: at}
		if _, ok := r.hooks[key]; ok {
			continue
		}
		r.hooks[key] = struct{}{}
		r.write(record{K: kind, T: now, R: key.runner, J: key.job, At: &at, A: ev.Attempt})
	}
}

// API は API の補完の最終結果を記録する。結果も諦めた理由も無いもの (まだ途中) は書かない。
// 同じジョブの同じ結果は二度書かず、結果が変わったとき (諦めたあとに結果が出たとき) は書き足す。
func (r *Recorder) API(results ...APIResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	now := r.opts.Now()
	for _, res := range results {
		if res.Runner == "" || (res.Conclusion == "" && res.GaveUp == "") {
			continue
		}
		rec := record{
			K: kindAPI, T: now, R: res.Runner, J: JobHash(res.Repo, res.RunID, res.Attempt),
			HS: timePtr(res.HookStartedAt), HE: timePtr(res.HookCompletedAt),
			S: timePtr(res.StartedAt), E: timePtr(res.CompletedAt),
			C: res.Conclusion, G: res.GaveUp,
		}
		key, ok := apiKeyOf(rec.R, rec.J, deref(rec.HS), deref(rec.HE))
		if !ok || now.Sub(key.anchor) > dedupWindow {
			continue
		}
		sig := apiSignature(rec)
		if r.apis[key] == sig {
			continue
		}
		r.apis[key] = sig
		r.write(rec)
	}
}

// Config は、いま使っている設定のリビジョンと枠数 (runners[].count の合計) を記録する。変わったときだけ書く。
func (r *Recorder) Config(revision string, slots int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if r.revSet && r.rev.Rev == revision && r.rev.N != nil && *r.rev.N == slots {
		return
	}
	r.rev, r.revSet = record{K: kindRev, T: r.opts.Now(), Rev: revision, N: &slots}, true
	r.write(r.rev)
}

// Observe は、時刻 at のランナーの状態と負荷 (測れていなければ nil) を受け取る。直前の観測から at までを、
// 直前の状態と負荷として積算する (壁時計で測る)。負荷は、同時に busy だった数ごとに分けて積算する。
// 間が MaxGap より空いた (か、時計が戻った) ときは、その間を積算しない (計測不能)。
// 10 分の区切りを過ぎたら、積算した 10 分を書く (ランナーの状態の行と、負荷を測れていれば負荷の行)。
func (r *Recorder) Observe(at time.Time, runners []RunnerState, load *Load) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	// 間隔は壁時計で測る。darwin の単調時計はスリープ中に進まないので、単調時計の値を残すと、
	// 長いスリープの前後が MaxGap 以内に見え、スリープ中を直前の状態で積算してしまう。
	// 壁時計が前へ飛んだ (NTP) ときも、スリープと同じく計測不能にする
	at = at.Round(0)
	if r.last != nil {
		if dt := at.Sub(r.last.at); dt > 0 && dt <= MaxGap {
			r.accumulate(r.last.at, at, r.last.runners, r.last.load)
		}
	}
	if r.slot != nil && !at.Before(r.slot.start.Add(BucketSize)) {
		r.flush()
	}
	obs := &observation{at: at, runners: slices.Clone(runners)}
	if load != nil {
		l := *load
		obs.load = &l
	}
	r.last = obs
}

// accumulate は from から to までを、状態 runners と負荷 load として積算する。10 分の区切りをまたぐときは分ける。mu を持って呼ぶ。
func (r *Recorder) accumulate(from, to time.Time, runners []RunnerState, load *Load) {
	for from.Before(to) {
		start := floorBucket(from)
		end := start.Add(BucketSize)
		if to.Before(end) {
			end = to
		}
		if r.slot != nil && !r.slot.start.Equal(start) {
			r.flush()
		}
		if r.slot == nil {
			r.slot = &slotAcc{start: start, runners: map[string]*[4]float64{}}
		}
		secs := end.Sub(from).Seconds()
		r.slot.measured += secs
		busy := 0
		for _, rs := range runners {
			acc := r.slot.runners[rs.Name]
			if acc == nil {
				acc = &[4]float64{}
				r.slot.runners[rs.Name] = acc
			}
			i := statusIndex(rs.Status)
			acc[i] += secs
			if i == 1 {
				busy++
			}
		}
		for len(r.slot.conc) <= busy {
			r.slot.conc = append(r.slot.conc, 0)
		}
		r.slot.conc[busy] += secs
		if load != nil {
			r.slot.addLoad(busy, secs, load)
		}
		from = end
	}
}

// addLoad は、同時に busy だった数が busy の secs 秒を、負荷 l として積算する。
func (s *slotAcc) addLoad(busy int, secs float64, l *Load) {
	for len(s.load) <= busy {
		s.load = append(s.load, loadBin{})
	}
	b := &s.load[busy]
	b.S += secs
	b.C += l.CPU * secs
	b.M += l.Mem * secs
	if l.CPU >= HighLoad {
		b.CH += secs
	}
	if l.Mem >= HighLoad {
		b.MH += secs
	}
	b.MX = max(b.MX, l.Mem)
	switch l.Thermal {
	case "fair":
		b.TF += secs
	case "serious":
		b.TS += secs
	case "critical":
		b.TC += secs
	}
	if l.SwapMeasured {
		b.SS += secs
		b.SO += float64(l.SwapOutBytesPerSec) * secs
		b.IS += secs
		b.SI += float64(l.SwapInBytesPerSec) * secs
		s.swapMax = max(s.swapMax, l.SwapUsedBytes)
	}
	if l.WorkMeasured {
		if s.workSecs == 0 || l.WorkAvailBytes < s.workMin {
			s.workMin = l.WorkAvailBytes
		}
		s.workSecs += secs
	}
}

// flush は積算中の 10 分を書き、書いたものを覚えておく長さを過ぎた鍵を忘れる。mu を持って呼ぶ。
func (r *Recorder) flush() {
	if r.slot != nil && r.slot.measured > 0 {
		r.write(r.slot.record())
		if rec, ok := r.slot.loadRecord(); ok {
			r.write(rec)
		}
	}
	r.slot = nil
	cutoff := r.opts.Now().Add(-dedupWindow)
	for k := range r.hooks {
		if k.at.Before(cutoff) {
			delete(r.hooks, k)
		}
	}
	for k := range r.apis {
		if k.anchor.Before(cutoff) {
			delete(r.apis, k)
		}
	}
}

// record は積算した 10 分を、記録の 1 行にする。秒数はミリ秒で丸める。
func (s *slotAcc) record() record {
	rs := make(map[string][4]float64, len(s.runners))
	for name, acc := range s.runners {
		var v [4]float64
		for i := range acc {
			v[i] = roundMilli(acc[i])
		}
		rs[name] = v
	}
	cc := make([]float64, len(s.conc))
	for i, v := range s.conc {
		cc[i] = roundMilli(v)
	}
	return record{V: recordVersion, K: kindSlots, T: s.start, M: roundMilli(s.measured), RS: rs, CC: cc}
}

// loadRecord は積算した 10 分の負荷を、記録の 1 行にする。負荷を 1 秒も測れていなければ false。
func (s *slotAcc) loadRecord() (record, bool) {
	measured := false
	bins := make([]loadBin, len(s.load))
	for i, b := range s.load {
		bins[i] = b.rounded()
		measured = measured || b.S > 0
	}
	if !measured {
		return record{}, false
	}
	rec := record{V: recordVersion, K: kindLoad, T: s.start, L: bins, SX: s.swapMax}
	if s.workSecs > 0 {
		rec.WS, rec.WM = roundMilli(s.workSecs), s.workMin
	}
	return rec, true
}

// Close は積算中の 10 分を書いて、ファイルを閉じる。以後の記録は捨てる。集計 (Summarize) は続けて使える。
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.flush()
	r.closed = true
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// Summarize は、from から to までの期間を集計する。期間の端は 10 分の区切りへ広げる (from は切り下げ、to は切り上げ)。
// 積算中の 10 分も含める。
func (r *Recorder) Summarize(from, to time.Time) (Summary, error) {
	// ロックを持つのは、ファイルを開いて大きさを確かめ、積算中の 10 分を写す間だけ。読むのはロックの外で行い、
	// 読む間も hook とランナーの状態の記録を止めない
	r.mu.Lock()
	files, err := r.openSnapshots()
	var pending []record
	if r.slot != nil && r.slot.measured > 0 {
		pending = append(pending, r.slot.record())
		if rec, ok := r.slot.loadRecord(); ok {
			pending = append(pending, rec)
		}
	}
	now := r.opts.Now()
	r.mu.Unlock()
	if err != nil {
		return Summary{}, err
	}
	defer closeSnapshots(files)
	recs, err := readSnapshots(files, r.opts.MaxFileSize)
	if err != nil {
		return Summary{}, err
	}
	return summarize(append(recs, pending...), from, to, now, r.opts.Retention), nil
}

package jobhook

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

const (
	// inboxSuffix は受け口のファイルの接尾辞。hook はランナーのインスタンスごとに <ランナー名>.jsonl へ追記する。
	inboxSuffix = ".jsonl"
	// rotatedSuffix は読み終えて退かしたファイルに付ける接尾辞。1 世代だけ残す。
	rotatedSuffix = ".1"

	// defaultRotateSize を超えた受け口は、読み終えたら退かす。1 行は 300〜400 バイトなので、数千イベントぶん。
	defaultRotateSize = 1 << 20
	// 改行の無いまま maxLineSize を超えた行は、待たずに読み捨てる。hook が書く行はこれよりずっと短い。
	maxLineSize = 64 << 10
	// maxReadSize は 1 回の Poll で 1 つのファイルから読む上限。残りは次の Poll で読む。
	maxReadSize = 4 << 20
)

// InboxMode は受け口のディレクトリの権限。hook (ジョブのユーザー) が書き、エージェントが読んで回すので、
// 持ち主 (エージェント) とグループ (ランナーのグループ) が読み書きでき、ほかのユーザーは入れない (docs/decisions/0036)。
const InboxMode = 0o770

// EnsureInbox は受け口のディレクトリを InboxMode で用意し、gid が 0 以上ならグループを gid にする。
// すでにあるときも権限とグループを直す。エージェントが起動時に呼ぶ。
// gid には、hook を動かすユーザー (ランナーのユーザー) のグループを渡す。-1 なら変えない (同じユーザーで動かす手元の試し)。
func EnsureInbox(dir string, gid int) error {
	if err := os.MkdirAll(dir, InboxMode); err != nil {
		return fmt.Errorf("jobhook: 受け口を作れない: %w", err)
	}
	if gid >= 0 {
		if err := os.Lchown(dir, -1, gid); err != nil {
			return fmt.Errorf("jobhook: 受け口のグループを直せない: %w", err)
		}
	}
	if err := os.Chmod(dir, InboxMode); err != nil {
		return fmt.Errorf("jobhook: 受け口の権限を直せない: %w", err)
	}
	return nil
}

// Reader は受け口に追記された行を、前回の続きから読む。
//
// 受け口はディレクトリで、hook はランナーのインスタンスごとに別のファイル (<ランナー名>.jsonl) へ追記する。
// 1 つのランナーは hook を 1 つずつ順に走らせるので、1 つのファイルへ同時に書く hook は無い (docs/decisions/0018)。
//
// 読んだ位置はメモリにだけ持つ。作り直した Reader は残っている行を先頭から読み直すので、
// エージェントが再起動しても、実行中のジョブの開始を取り戻せる (古いイベントかどうかは Event.At で見分ける)。
//
// 受け口が育ち続けないよう、大きくなったファイルは読み終えたときに <ランナー名>.jsonl.1 へ退かす (1 世代だけ残る)。
// 退かした直後に hook が古いファイルへ書き足した行も、次の Poll で拾う。
//
// 複数の goroutine から同時に呼ばない。1 つの受け口を読む Reader は 1 つにする。
type Reader struct {
	dir string
	// streams はファイルごとの読んだ位置。キーは受け口のファイル名 (<ランナー名>.jsonl)。
	streams    map[string]*stream
	rotateSize int64
	skipped    int
}

// stream は 1 つのランナーのぶんの受け口。cur が hook の書き先、prev が退かした 1 世代。
type stream struct {
	cur, prev tail
}

// NewReader は受け口のディレクトリ dir を読む Reader を返す。ディレクトリやファイルがまだ無くてもよい。
func NewReader(dir string) *Reader {
	return &Reader{dir: dir, streams: map[string]*stream{}, rotateSize: defaultRotateSize}
}

// Poll は前回の Poll より後に書かれたイベントを返す。新しい行が無ければ空を返す。
//
// 1 つのランナーのイベントは書かれた順に並ぶ。ランナーをまたぐ順序は Event.At (秒単位) で決め、
// 同じ時刻ならファイル名の順にする。
//
// 壊れた行・種別の分からない行・長すぎる行は飛ばし (Skipped に数える)、書きかけの行 (改行がまだ無い) は
// 次の Poll まで待つ。受け口のディレクトリやファイルが無いのはエラーではない。
// エラーを返すときも、それまでに読めたイベントは返す。
func (r *Reader) Poll() ([]Event, error) {
	var errs []error
	names, err := r.inboxFiles()
	if err != nil {
		errs = append(errs, err)
	}

	var batches [][]Event
	for _, name := range names {
		s := r.streams[name]
		if s == nil {
			path := filepath.Join(r.dir, name)
			s = &stream{cur: tail{path: path}, prev: tail{path: path + rotatedSuffix}}
			r.streams[name] = s
		}
		events, err := r.pollStream(s)
		if err != nil {
			errs = append(errs, err)
		}
		if len(events) > 0 {
			batches = append(batches, events)
		}
		// ファイルがどちらも消えたら、読んだ位置も忘れる
		if err == nil && s.cur.info == nil && s.prev.info == nil {
			delete(r.streams, name)
		}
	}
	return mergeByTime(batches), errors.Join(errs...)
}

// Skipped は、これまでに飛ばした行の数を返す (壊れた行・種別の分からない行・長すぎる行)。診断用。
func (r *Reader) Skipped() int {
	return r.skipped
}

// inboxFiles は、読む対象の受け口のファイル名 (<ランナー名>.jsonl) を名前の順に返す。
// いまディレクトリにあるものと、前回まで読んでいたもの (消えたことに気付くため) を合わせる。
func (r *Reader) inboxFiles() ([]string, error) {
	seen := map[string]bool{}
	for name := range r.streams {
		seen[name] = true
	}
	entries, err := os.ReadDir(r.dir)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		err = fmt.Errorf("jobhook: 受け口を一覧できない: %w", err)
	}
	for _, entry := range entries {
		// 退かした世代しか残っていないランナーも読む
		name := strings.TrimSuffix(entry.Name(), rotatedSuffix)
		if strings.HasSuffix(name, inboxSuffix) {
			seen[name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, err
}

// pollStream は 1 つのランナーのぶんを読み、大きくなっていれば退かす。
func (r *Reader) pollStream(s *stream) ([]Event, error) {
	var events []Event
	var errs []error

	// 退かしたファイルが先 (古い)。前回の起動で退かしたものも、ここで読む
	prevDone, err := r.readTail(&s.prev, &events)
	if err != nil {
		errs = append(errs, err)
	}
	curDone, err := r.readTail(&s.cur, &events)
	if err != nil {
		errs = append(errs, err)
	}

	// どちらも末尾まで読み終えたときだけ退かす。読み残しのある世代を上書きしない。
	// rename は名前を付け替えるだけでリンクを辿らない。差し替えられたものを退かしても、次に開くときに openRegular が弾く
	if prevDone && curDone && s.cur.info != nil && s.cur.info.Size() >= r.rotateSize {
		if err := os.Rename(s.cur.path, s.prev.path); err != nil {
			errs = append(errs, fmt.Errorf("jobhook: 受け口を退かせない: %w", err))
		} else {
			// 読んだ位置ごと引き継ぐ。hook が開いたままのファイルへ書き足した行は、次の Poll で prev として拾う
			s.prev = tail{path: s.prev.path, info: s.cur.info, offset: s.cur.offset, skipping: s.cur.skipping}
			s.cur = tail{path: s.cur.path}
		}
	}
	return events, errors.Join(errs...)
}

// mergeByTime は、それぞれ書かれた順に並んだ batches を、At の古い順に 1 本へまとめる。
// batch の中の順序は崩さない (時計が戻っても、開始と終了が入れ替わらない)。同じ時刻なら先の batch を先にする。
func mergeByTime(batches [][]Event) []Event {
	var merged []Event
	for {
		pick := -1
		for i, b := range batches {
			if len(b) > 0 && (pick < 0 || b[0].At.Before(batches[pick][0].At)) {
				pick = i
			}
		}
		if pick < 0 {
			return merged
		}
		merged = append(merged, batches[pick][0])
		batches[pick] = batches[pick][1:]
	}
}

// readTail は t の新しい行を events に足す。done は、ファイルの末尾まで読み終えたか (無いファイルも読み終えた扱い)。
func (r *Reader) readTail(t *tail, events *[]Event) (done bool, err error) {
	lines, skipped, done, err := t.read()
	r.skipped += skipped
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		ev, ok := parseLine(line)
		if !ok {
			r.skipped++
			continue
		}
		*events = append(*events, ev)
	}
	return done, err
}

// tail は 1 つのファイルと、その読んだ位置。
type tail struct {
	path string
	// info は前回読んだときのファイル。別のファイルに替わっていたら先頭から読み直す。
	info os.FileInfo
	// offset は次に読む位置。完結した行 (改行まで) の直後を指す。
	offset int64
	// skipping は、長すぎる行の途中にいて、次の改行まで読み捨てる状態。
	skipping bool
}

// read は offset より後の完結した行を返し、offset を進める。
// done は末尾まで読み終えたか。末尾に書きかけの行が残っていても、それ以外を読み終えていれば true。
func (t *tail) read() (lines [][]byte, skipped int, done bool, err error) {
	f, st, err := openRegular(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		*t = tail{path: t.path}
		return nil, 0, true, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()

	// 別のファイルに替わった・切り詰められたときは、先頭から読み直す
	if (t.info != nil && !os.SameFile(t.info, st)) || st.Size() < t.offset {
		t.offset = 0
		t.skipping = false
	}
	t.info = st

	buf := make([]byte, min(st.Size()-t.offset, maxReadSize))
	n, err := f.ReadAt(buf, t.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, false, fmt.Errorf("jobhook: 受け口を読めない: %w", err)
	}
	buf = buf[:n]

	for len(buf) > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		line := buf[:i]
		buf = buf[i+1:]
		t.offset += int64(i) + 1
		if t.skipping {
			// 長すぎる行の残り。飛ばした数には、読み捨てを始めたときに数えてある
			t.skipping = false
			continue
		}
		lines = append(lines, line)
	}
	// 残りは改行の無い書きかけ。長すぎるなら待たずに読み捨て、次の改行から読み直す
	if len(buf) > 0 && (t.skipping || len(buf) > maxLineSize) {
		if !t.skipping {
			skipped++
		}
		t.skipping = true
		t.offset += int64(len(buf))
		buf = nil
	}
	return lines, skipped, t.offset+int64(len(buf)) >= st.Size(), nil
}

// openRegular は path を読むために開き、通常のファイルであることを開いたものについて確かめる。
//
// 受け口はジョブのユーザーも書けるので、確かめてから開く (Lstat → Open) と、その間に差し替えられうる (#89)。
// 名前付きパイプは書き手が現れるまで open が止まり、シンボリックリンクは、ジョブが読めずエージェントが読めるファイルを開かせる。
// そこで、リンクを辿らず (O_NOFOLLOW)、待たずに (O_NONBLOCK) 開いてから、開いたものを fstat で確かめる。
// 無いファイルは fs.ErrNotExist を包んで返す。
func openRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		// 最後の要素がシンボリックリンク
		return nil, nil, notRegular(path)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("jobhook: 受け口を開けない: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("jobhook: 受け口を調べられない: %w", err)
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, notRegular(path)
	}
	return f, st, nil
}

func notRegular(path string) error {
	return fmt.Errorf("jobhook: 受け口 %s が通常のファイルでない", path)
}

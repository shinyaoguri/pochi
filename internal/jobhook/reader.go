package jobhook

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	// inboxFile は受け口のファイル名。hook はここへ追記する。
	inboxFile = "events.jsonl"
	// rotatedSuffix は読み終えて退かしたファイルに付ける接尾辞。1 世代だけ残す。
	rotatedSuffix = ".1"

	// defaultRotateSize を超えた受け口は、読み終えたら退かす。1 行は 300〜400 バイトなので、数千イベントぶん。
	defaultRotateSize = 1 << 20
	// 改行の無いまま maxLineSize を超えた行は、待たずに読み捨てる。hook が書く行はこれよりずっと短い。
	maxLineSize = 64 << 10
	// maxReadSize は 1 回の Poll で 1 つのファイルから読む上限。残りは次の Poll で読む。
	maxReadSize = 4 << 20
)

// InboxPath は受け口のディレクトリ dir の中の、hook が追記するファイルのパスを返す。Install に渡す。
func InboxPath(dir string) string {
	return filepath.Join(dir, inboxFile)
}

// EnsureInbox は受け口のディレクトリを、持ち主だけが読み書きできる形 (0700) で用意する。
// すでにあるときも権限を 0700 に直す。エージェントが起動時に呼ぶ。
func EnsureInbox(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("jobhook: 受け口を作れない: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("jobhook: 受け口の権限を直せない: %w", err)
	}
	return nil
}

// Reader は受け口に追記された行を、前回の続きから読む。
//
// 読んだ位置はメモリにだけ持つ。作り直した Reader は残っている行を先頭から読み直すので、
// エージェントが再起動しても、実行中のジョブの開始を取り戻せる (古いイベントかどうかは Event.At で見分ける)。
//
// 受け口が育ち続けないよう、大きくなったファイルは読み終えたときに events.jsonl.1 へ退かす (1 世代だけ残る)。
// 退かした直後に hook が古いファイルへ書き足した行も、次の Poll で拾う。
//
// 複数の goroutine から同時に呼ばない。1 つの受け口を読む Reader は 1 つにする。
type Reader struct {
	cur, prev  tail
	rotateSize int64
	skipped    int
}

// NewReader は受け口のディレクトリ dir を読む Reader を返す。ディレクトリやファイルがまだ無くてもよい。
func NewReader(dir string) *Reader {
	path := InboxPath(dir)
	return &Reader{
		cur:        tail{path: path},
		prev:       tail{path: path + rotatedSuffix},
		rotateSize: defaultRotateSize,
	}
}

// Poll は前回の Poll より後に書かれたイベントを、書かれた順に返す。新しい行が無ければ空を返す。
//
// 壊れた行・種別の分からない行・長すぎる行は飛ばし (Skipped に数える)、書きかけの行 (改行がまだ無い) は
// 次の Poll まで待つ。受け口のファイルが無いのはエラーではない。
// エラーを返すときも、それまでに読めたイベントは返す。
func (r *Reader) Poll() ([]Event, error) {
	var events []Event
	var errs []error

	// 退かしたファイルが先 (古い)。前回の起動で退かしたものも、ここで読む
	prevDone, err := r.readTail(&r.prev, &events)
	if err != nil {
		errs = append(errs, err)
	}
	curDone, err := r.readTail(&r.cur, &events)
	if err != nil {
		errs = append(errs, err)
	}

	// どちらも末尾まで読み終えたときだけ退かす。読み残しのある世代を上書きしない
	if prevDone && curDone && r.cur.info != nil && r.cur.info.Size() >= r.rotateSize {
		if err := os.Rename(r.cur.path, r.prev.path); err != nil {
			errs = append(errs, fmt.Errorf("jobhook: 受け口を退かせない: %w", err))
		} else {
			// 読んだ位置ごと引き継ぐ。hook が開いたままのファイルへ書き足した行は、次の Poll で prev として拾う
			r.prev = tail{path: r.prev.path, info: r.cur.info, offset: r.cur.offset, skipping: r.cur.skipping}
			r.cur = tail{path: r.cur.path}
		}
	}
	return events, errors.Join(errs...)
}

// Skipped は、これまでに飛ばした行の数を返す (壊れた行・種別の分からない行・長すぎる行)。診断用。
func (r *Reader) Skipped() int {
	return r.skipped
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
	// 先に種類を確かめる。名前付きパイプなどを開くと、書き手が現れるまで止まってしまう
	st, err := os.Lstat(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		*t = tail{path: t.path}
		return nil, 0, true, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("jobhook: 受け口を調べられない: %w", err)
	}
	if !st.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("jobhook: 受け口 %s が通常のファイルでない", t.path)
	}
	f, err := os.Open(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		*t = tail{path: t.path}
		return nil, 0, true, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("jobhook: 受け口を開けない: %w", err)
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil {
		return nil, 0, false, fmt.Errorf("jobhook: 受け口を調べられない: %w", err)
	}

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
		switch {
		case t.skipping:
			// 長すぎる行の残り。飛ばした数には、読み捨てを始めたときに数えてある
			t.skipping = false
		default:
			lines = append(lines, line)
		}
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

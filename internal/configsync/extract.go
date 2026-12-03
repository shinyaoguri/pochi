package configsync

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
)

// Limits は tarball の展開の上限。設定リポジトリに書き込める人が、マシンのディスクを埋められないようにする。
type Limits struct {
	// MaxFiles は tarball に入っていてよい項目 (ファイルとディレクトリ) の数。
	MaxFiles int
	// MaxFileSize は、展開する 1 ファイルの大きさ。
	MaxFileSize int64
	// MaxTotalSize は、tarball そのものの大きさと、中のファイルの大きさの合計 (展開しないものも数える) の上限。
	MaxTotalSize int64
}

// 既定の上限。設定リポジトリに入るのは pochi.yaml とキャラクターパック (PNG) なので、余裕を持たせてもこの程度で足りる。
const (
	DefaultMaxFiles     = 10000
	DefaultMaxFileSize  = 16 << 20
	DefaultMaxTotalSize = 128 << 20
)

func (l Limits) withDefaults() Limits {
	if l.MaxFiles <= 0 {
		l.MaxFiles = DefaultMaxFiles
	}
	if l.MaxFileSize <= 0 {
		l.MaxFileSize = DefaultMaxFileSize
	}
	if l.MaxTotalSize <= 0 {
		l.MaxTotalSize = DefaultMaxTotalSize
	}
	return l
}

// reject は、tarball の中身を理由に受け付けないときの error を作る。
// 取り直しても同じ結果になるので、そのコミットは「検査を通らない」として扱う。
func reject(format string, args ...any) error {
	return &syncError{kind: FailureInvalid, message: "tarball を受け付けない: " + fmt.Sprintf(format, args...)}
}

// extract は、GitHub の tarball (gzip) を dir へ展開する。dir は空のディレクトリであること。
//
// 書き出すのは、検査と配信に使う pochi.yaml と display/ の下だけ。ほかのファイルは読み飛ばす。
// 次のものは tarball ごと受け付けない。
//
//   - 項目の名前が、展開先の外を指す (絶対パス・`..`)
//   - pochi.yaml と display/ の下に、通常のファイルとディレクトリ以外がある (シンボリックリンク・ハードリンク・デバイスなど)
//   - 同じ名前の項目が 2 つある
//   - 上限 (Limits) を超える
//
// 書き出しは os.Root を通すので、上の検査に漏れがあっても dir の外には書かれない。
// ファイルの権限は tarball の値を使わず、本人だけが読み書きできる形にする。
func extract(r io.Reader, dir string, limits Limits) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("展開先を開けない: %w", err)
	}
	defer root.Close()

	// 圧縮されたままの大きさと、伸長したあとの大きさの両方を抑える。
	// 伸長後の上限には、項目ごとのヘッダーと詰め物の分を足す (中身の合計は下で別に数える)
	gz, err := gzip.NewReader(&cappedReader{r: r, left: limits.MaxTotalSize})
	if err != nil {
		return wrapRead("tarball を伸長できない", err)
	}
	defer gz.Close()
	overhead := int64(limits.MaxFiles+2)*2048 + 4<<20
	tr := tar.NewReader(&cappedReader{r: gz, left: limits.MaxTotalSize + overhead})

	var entries int
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// tar の終わりのあとも最後まで読み、gzip の検査合計を確かめる (末尾が切れた tarball を通さない)
			if _, err := io.Copy(io.Discard, gz); err != nil {
				return wrapRead("tarball を読めない", err)
			}
			return nil
		}
		if err != nil {
			return wrapRead("tarball を読めない", err)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			// git archive が先頭に置く、コミットの SHA を持つだけの項目
			continue
		}
		if entries++; entries > limits.MaxFiles {
			return reject("項目が %d 個を超える", limits.MaxFiles)
		}
		name, err := entryName(hdr.Name)
		if err != nil {
			return err
		}
		if hdr.Size < 0 {
			return reject("%s の大きさが正しくない", name)
		}
		if total += hdr.Size; total > limits.MaxTotalSize {
			return reject("中身の合計が %d バイトを超える", limits.MaxTotalSize)
		}
		if !wanted(name) {
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return rejectExist(name, err)
			}
		case tar.TypeReg:
			if hdr.Size > limits.MaxFileSize {
				return reject("%s が %d バイトを超える", name, limits.MaxFileSize)
			}
			if err := writeFile(root, name, tr, hdr.Size); err != nil {
				return err
			}
		default:
			return reject("%s は通常のファイルでもディレクトリでもない (シンボリックリンクなどは置けない)", name)
		}
	}
}

// entryName は tarball の項目の名前を確かめ、先頭の 1 階層 (GitHub が付ける `<owner>-<repo>-<sha>/`) を外した、
// 展開先からの相対パスを返す。その 1 階層そのものを指す項目では空文字列を返す。
func entryName(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, "\x00\\") {
		return "", reject("項目の名前が正しくない")
	}
	if strings.HasPrefix(raw, "/") {
		return "", reject("項目の名前が絶対パス (%q)", raw)
	}
	parts := strings.Split(strings.TrimSuffix(raw, "/"), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", reject("項目の名前が展開先の外を指しうる (%q)", raw)
		}
	}
	name := path.Join(parts[1:]...)
	if name != "" && !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", reject("項目の名前が展開先の外を指しうる (%q)", raw)
	}
	return name, nil
}

// wanted は、展開する項目か (pochi.yaml と display/ の下) を返す。
func wanted(name string) bool {
	return name == config.FileName || name == config.DisplayDir || strings.HasPrefix(name, config.DisplayDir+"/")
}

// writeFile は r から size バイトを読み、root の下の name へ書く。
func writeFile(root *os.Root, name string, r io.Reader, size int64) error {
	if parent := path.Dir(name); parent != "." {
		if err := root.MkdirAll(parent, 0o700); err != nil {
			return rejectExist(name, err)
		}
	}
	// O_EXCL で、同じ名前の項目による上書きを弾く (大文字と小文字を区別しないファイルシステムでの衝突も含む)
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return rejectExist(name, err)
	}
	n, err := io.Copy(f, io.LimitReader(r, size))
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		// 差し替えの rename より前に、中身をディスクへ出しておく
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return wrapRead(name+" を書き出せない", err)
	}
	return nil
}

// rejectExist は、項目の作成の失敗を分ける。名前の衝突は tarball の問題、それ以外はディスクの側の失敗。
func rejectExist(name string, err error) error {
	if errors.Is(err, os.ErrExist) || errors.Is(err, errNotDir) {
		return reject("%s が、同じ名前のほかの項目と重なる", name)
	}
	return fmt.Errorf("%s を作れない: %w", name, err)
}

// wrapRead は読み書きの失敗を包む。上限を超えたことによる失敗 (syncError) はそのまま返す。
func wrapRead(what string, err error) error {
	var se *syncError
	if errors.As(err, &se) {
		return se
	}
	return fmt.Errorf("%s: %w", what, err)
}

// cappedReader は、読んだ量が left を超えたら「受け付けない」error を返す Reader。
// io.LimitReader と違い、黙って EOF にしない (途中で切れた tarball と見分けるため)。
type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, reject("大きすぎる")
	}
	// 上限ちょうどの入力を弾かないよう、1 バイト多く読めるようにして、超えたかどうかを見る
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return 0, reject("大きすぎる")
	}
	return n, err
}

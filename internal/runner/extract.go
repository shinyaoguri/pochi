package runner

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
)

// 展開の上限。actions/runner の配布物 (130 MB ほどの tar.gz) より十分に大きくとる。
// チェックサムを確かめた配布物しか展開しないが、壊れた入力でディスクを埋めないよう上限を置く。
const (
	maxExtractBytes   = 4 << 30
	maxExtractEntries = 200_000
)

// ErrUnsafeArchive は、展開先の外へ出る項目や、扱わない種類の項目が tar にあるときに返す。
var ErrUnsafeArchive = errors.New("runner: tar に展開できない項目がある")

// extract は tar.gz を dir (既にある空のディレクトリ) に展開する。
//
// 次の項目があれば、そこで止めて ErrUnsafeArchive を返す。
//   - 絶対パス、`..` で展開先の外を指す名前
//   - 展開先の外を指すシンボリックリンク・ハードリンク (絶対パスのリンク先を含む)
//   - 通常のファイル・ディレクトリ・リンク以外 (デバイス・FIFO など)
//   - 既にある名前への上書き
//
// 名前の検査に加えて、書き込みは os.Root 越しに行う。先に展開したシンボリックリンクをたどって
// 外へ書く経路が残っていても、OS への呼び出しの段で止まる。
// 権限は所有者の分だけを写す (group と other には何も与えない。docs/decisions/0017 の「本人だけ」)。
func extract(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("runner: 配布物を開けない: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("runner: 配布物を gzip として読めない: %w", err)
	}
	defer gz.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("runner: 展開先を開けない: %w", err)
	}
	defer root.Close()

	tr := tar.NewReader(gz)
	var total int64
	for entries := 0; ; entries++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("runner: 配布物を tar として読めない: %w", err)
		}
		if entries >= maxExtractEntries {
			return fmt.Errorf("%w: 項目が %d 個を超える", ErrUnsafeArchive, maxExtractEntries)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name, err := localName(hdr.Name)
		if err != nil {
			return err
		}
		if name == "." {
			// 展開先そのもの (`./`)。既にある
			continue
		}
		if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return fmt.Errorf("runner: %s を展開できない: %w", hdr.Name, err)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o700)
		case tar.TypeReg:
			total += hdr.Size
			if hdr.Size < 0 || total > maxExtractBytes {
				return fmt.Errorf("%w: 展開後の大きさが %d バイトを超える", ErrUnsafeArchive, int64(maxExtractBytes))
			}
			err = extractFile(root, name, tr, hdr)
		case tar.TypeSymlink:
			// リンク先は、リンクを置くディレクトリから見た相対パスで、展開先の中に収まるものだけ
			if !staysInside(filepath.Dir(name), hdr.Linkname) {
				return fmt.Errorf("%w: シンボリックリンク %s が展開先の外 (%s) を指す", ErrUnsafeArchive, hdr.Name, hdr.Linkname)
			}
			err = root.Symlink(filepath.FromSlash(hdr.Linkname), name)
		case tar.TypeLink:
			// ハードリンクのリンク先は、tar の中の名前 (展開先から見たパス)
			target, lerr := localName(hdr.Linkname)
			if lerr != nil {
				return fmt.Errorf("%w: ハードリンク %s が展開先の外 (%s) を指す", ErrUnsafeArchive, hdr.Name, hdr.Linkname)
			}
			err = root.Link(target, name)
		default:
			return fmt.Errorf("%w: %s は扱わない種類 (%q)", ErrUnsafeArchive, hdr.Name, hdr.Typeflag)
		}
		if err != nil {
			return fmt.Errorf("runner: %s を展開できない: %w", hdr.Name, err)
		}
	}
}

// extractFile は通常のファイル 1 つを書く。既にある名前には書かない (O_EXCL)。
func extractFile(root *os.Root, name string, r io.Reader, hdr *tar.Header) error {
	// 所有者の分だけを写し、あとで消したり更新したりできるよう読み書きは必ず付ける
	perm := hdr.FileInfo().Mode().Perm()&0o700 | 0o600
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(r, hdr.Size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// umask で実行ビットが落ちないよう、当て直す
	return root.Chmod(name, perm)
}

// localName は tar の中の名前を、展開先から見た OS のパスに直す。展開先の外を指す名前は誤りにする。
func localName(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return "", fmt.Errorf("%w: 名前 %q が使えない", ErrUnsafeArchive, name)
	}
	if path.IsAbs(name) {
		return "", fmt.Errorf("%w: %s が絶対パス", ErrUnsafeArchive, name)
	}
	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: %s が展開先の外を指す", ErrUnsafeArchive, name)
	}
	return filepath.FromSlash(clean), nil
}

// staysInside は、dir (展開先から見たパス) に置くシンボリックリンクのリンク先 target が、展開先の中に収まるかを返す。
func staysInside(dir, target string) bool {
	if target == "" || strings.ContainsRune(target, 0) || path.IsAbs(target) {
		return false
	}
	resolved := path.Join(filepath.ToSlash(dir), target)
	return resolved != ".." && !strings.HasPrefix(resolved, "../")
}

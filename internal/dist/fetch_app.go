package dist

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// FetchApp は rel の SHA256SUMS とその署名を取って確かめ、表示アプリの配布物を dir に取って照合してから、
// 中の pochi.app を dir に取り出して、その場所を返す (docs/decisions/0047)。
//
// dir は呼ぶ側が用意した、ほかのユーザーが書けない空のディレクトリ。取り出したバンドルの署名 (codesign) と Info.plist は
// 確かめない (マシンに触るので、置く側が確かめる)。誤りは Fetch と同じく ErrUnavailable・ErrNotFound・ErrBroken で見分けられる。
func (c *Client) FetchApp(ctx context.Context, rel Release, dir string) (string, error) {
	if err := rel.CheckApp(); err != nil {
		return "", err
	}
	want, err := c.verifiedSum(ctx, rel, AppArchiveName)
	if err != nil {
		return "", err
	}
	archive := filepath.Join(dir, AppArchiveName)
	f, err := os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("dist: 表示アプリの配布物を保存できない: %w", err)
	}
	got, err := c.download(ctx, rel.AppURL, AppArchiveName, f, rel.AppSize, rel.AppSize)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("dist: 表示アプリの配布物を保存できない: %w", cerr)
	}
	if err != nil {
		return "", err
	}
	if got != want {
		return "", fmt.Errorf("dist: %s の SHA-256 が %s (%s では %s): %w", AppArchiveName, got, SumsName, want, ErrBroken)
	}
	return extractApp(archive, dir)
}

// extractApp は、照合済みの表示アプリの配布物 archive を dir に展開し、pochi.app の場所を返す。
//
// 中身は、ちょうど pochi.app の下の通常ファイルとディレクトリだけでなければならない。リンクなどほかの種類・
// pochi.app の外を指す名前・同じ名前の 2 つ目があれば ErrBroken にする。展開は dir を根にした os.Root の上で行い、
// dir の外には書かない。権限は、実行できるファイルとディレクトリを 755、ほかを 644 にそろえる (配布物の記録には頼らない)。
func extractApp(archive, dir string) (string, error) {
	broken := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf("dist: %s: "+format+": %w", append(append([]any{AppArchiveName}, a...), ErrBroken)...)
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return broken("zip として読めない")
	}
	defer zr.Close()
	if len(zr.File) > maxAppEntries {
		return broken("項目が多すぎる (%d)", len(zr.File))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fmt.Errorf("dist: 表示アプリを取り出す場所を開けない: %w", err)
	}
	defer root.Close()

	seen := map[string]bool{}
	var total int64
	for _, zf := range zr.File {
		name, isDir, ok := appEntryName(zf.Name)
		if !ok {
			return broken("%q は %s の下の名前でない", zf.Name, AppBundleName)
		}
		if seen[name] {
			return broken("%q が 2 つある", name)
		}
		seen[name] = true
		mode := zf.Mode()
		switch {
		case isDir || mode.IsDir():
			if !isDir || !mode.IsDir() {
				return broken("%q がディレクトリか分からない", zf.Name)
			}
			if err := mkdirAllIn(root, name); err != nil {
				return "", err
			}
			continue
		case !mode.IsRegular():
			return broken("%q が通常のファイルでない (%s)", zf.Name, mode.Type())
		}
		if zf.UncompressedSize64 > maxAppSize || total+int64(zf.UncompressedSize64) > maxAppSize {
			return broken("展開した大きさが扱えない")
		}
		total += int64(zf.UncompressedSize64)
		if err := mkdirAllIn(root, path.Dir(name)); err != nil {
			return "", err
		}
		perm := fs.FileMode(0o644)
		if mode.Perm()&0o111 != 0 {
			perm = 0o755
		}
		if err := writeAppFile(root, zf, name, perm); err != nil {
			if errors.Is(err, ErrBroken) {
				return "", err
			}
			return "", fmt.Errorf("dist: %s を取り出せない: %w", name, err)
		}
	}
	for _, need := range []string{AppBundleName + "/Contents/Info.plist", AppBundleName + "/Contents/MacOS/PochiDisplay"} {
		if fi, err := root.Lstat(need); err != nil || !fi.Mode().IsRegular() {
			return broken("%s が入っていない", need)
		}
	}
	return filepath.Join(dir, AppBundleName), nil
}

// appEntryName は zip の項目の名前を確かめ、pochi.app から始まる正規の名前と、ディレクトリ (名前が / で終わる) かを返す。
// 絶対パス・`..`・`.`・空の要素・バックスラッシュを含む名前と、pochi.app の外の名前は ok が false。
func appEntryName(raw string) (name string, isDir, ok bool) {
	isDir = strings.HasSuffix(raw, "/")
	name = strings.TrimSuffix(raw, "/")
	if name == "" || strings.Contains(name, "\\") || path.Clean(name) != name || !fs.ValidPath(name) {
		return "", false, false
	}
	if name != AppBundleName && !strings.HasPrefix(name, AppBundleName+"/") {
		return "", false, false
	}
	return name, isDir, true
}

// mkdirAllIn は root の下に name までのディレクトリを作り、どれも 755 にする。途中にディレクトリでないものがあれば誤り。
func mkdirAllIn(root *os.Root, name string) error {
	if err := root.MkdirAll(name, 0o755); err != nil {
		if shapeError(err) {
			return fmt.Errorf("dist: %s: %s の途中にディレクトリでないものがある: %w", AppArchiveName, name, ErrBroken)
		}
		return fmt.Errorf("dist: %s を作れない: %w", name, err)
	}
	if err := root.Chmod(name, 0o755); err != nil {
		return fmt.Errorf("dist: %s の権限を変えられない: %w", name, err)
	}
	return nil
}

// shapeError は、ファイルを作る誤りのうち、配布物の中身の形 (同じ名前のファイルとディレクトリ) が原因のものか。
func shapeError(err error) bool {
	return errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTDIR)
}

func writeAppFile(root *os.Root, zf *zip.File, name string, perm fs.FileMode) error {
	rc, err := zf.Open()
	if err != nil {
		return fmt.Errorf("dist: %s: %q を読めない: %w", AppArchiveName, zf.Name, ErrBroken)
	}
	defer rc.Close()
	out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if shapeError(err) {
		return fmt.Errorf("dist: %s: %q と同じ名前のものが先にある: %w", AppArchiveName, zf.Name, ErrBroken)
	}
	if err != nil {
		return err
	}
	// 記録された大きさより 1 バイトだけ多く読み、記録と違う中身を際限なく書かない
	n, err := io.Copy(out, io.LimitReader(rc, int64(zf.UncompressedSize64)+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// 展開の誤り (CRC が合わないなど) は中身の破損
		return fmt.Errorf("dist: %s: %q を取り出せない (%v): %w", AppArchiveName, zf.Name, err, ErrBroken)
	}
	if n != int64(zf.UncompressedSize64) {
		return fmt.Errorf("dist: %s: %q の大きさが記録と違う: %w", AppArchiveName, zf.Name, ErrBroken)
	}
	return root.Chmod(name, perm)
}

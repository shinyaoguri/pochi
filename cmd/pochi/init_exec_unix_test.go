//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// root が chown してよいのは、期待する所有者の、ほかに名前を持たない通常のファイルだけ。
func TestOwnedSingleFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid())
	if !ownedSingleFile(file, me) {
		t.Error("自分の通常のファイルを弾いた")
	}
	if ownedSingleFile(file, me+1) {
		t.Error("所有者の違うファイルを通した")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, dir, filepath.Join(dir, "missing")} {
		if ownedSingleFile(path, me) {
			t.Errorf("%s を通した", path)
		}
	}
	if os.Getuid() != 0 && rootOwnedFile(file) {
		t.Error("root の所有でないファイルを通した")
	}
	// ほかに名前 (ハードリンク) があるファイルは通さない
	if err := os.Link(file, filepath.Join(dir, "hard")); err != nil {
		t.Fatal(err)
	}
	if ownedSingleFile(file, me) {
		t.Error("ハードリンクのあるファイルを通した")
	}
}

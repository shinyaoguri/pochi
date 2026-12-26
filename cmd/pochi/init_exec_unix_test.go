//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// setgroups(2) は macOS では 16 個までで、超えると EINVAL になる (#430)。
func TestLimitGroups(t *testing.T) {
	many := []uint32{20, 12, 61, 79, 80, 81, 98, 33, 100, 204, 250, 395, 398, 399, 400, 701, 702, 703}
	got := limitGroups(20, many)
	if want := []uint32{20, 80, 12, 61, 79, 81, 98, 33, 100, 204, 250, 395, 398, 399, 400, 701}; !slices.Equal(got, want) {
		t.Errorf("16 個までに収まっていない: %v (期待 %v)", got, want)
	}
	// 主グループと admin が 17 個目より後ろにあっても残る
	last := append(slices.Clone(many[5:]), 501, 502, 503, 504, 80, 20)
	if got := limitGroups(20, last); len(got) != 16 || got[0] != 20 || got[1] != 80 {
		t.Errorf("主グループと admin を残していない: %v", got)
	}
	// 入っていない admin は足さない
	if got := limitGroups(451, []uint32{12, 451, 450}); !slices.Equal(got, []uint32{451, 12, 450}) {
		t.Errorf("入っていないグループを足したか、落とした: %v", got)
	}
}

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

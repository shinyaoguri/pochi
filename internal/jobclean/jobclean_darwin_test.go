package jobclean

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// uchg (chflags uchg) は、持ち主でも消せない印。ジョブのユーザーが自分で付けられる。
const ufImmutable = 0x2

func TestResetReportsUndeletable(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	locked := filepath.Join(f.target.Home, "locked.txt")
	f.write(locked)
	if err := syscall.Chflags(locked, ufImmutable); err != nil {
		t.Skipf("uchg を付けられない: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(locked, 0) })

	err := Reset(f.target)
	if err == nil || !strings.Contains(err.Error(), locked) {
		t.Fatalf("消せないファイルを誤りにしなかった: %v", err)
	}
	// 消せたものは消えている
	assertTree(t, f.target.Root, []string{"home/", "home/Documents/", "home/Library/", "home/locked.txt", "tmp/"})
	assertTree(t, f.target.Work, managedWork)
}

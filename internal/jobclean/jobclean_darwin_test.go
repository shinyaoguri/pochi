package jobclean

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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

// 消せない道具があっても、ほかの期限切れ・入れかけは消し、消せなかったものを誤りにする。
func TestToolCacheReportsUndeletable(t *testing.T) {
	f := newFixture(t)
	f.installTool("node/20.0.0/arm64", 10, testNow.Add(-30*24*time.Hour))
	f.installTool("go/1.26.0/arm64", 10, testNow.Add(-30*24*time.Hour))
	f.installTool("node/24.1.0/arm64", 10, testNow)
	locked := filepath.Join(f.toolCacheDir(), "node", "20.0.0", "arm64", "bin", "tool")
	if err := syscall.Chflags(locked, ufImmutable); err != nil {
		t.Skipf("uchg を付けられない: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(locked, 0) })

	f.target.ToolCache = policy(1<<30, 7*24*time.Hour)
	err := Reset(f.target)
	if err == nil || !strings.Contains(err.Error(), locked) {
		t.Fatalf("消せないファイルを誤りにしなかった: %v", err)
	}
	// 印は先に消える (次の回収では入れかけとして扱う)。ほかの期限切れは消えている
	want := append(toolTree("node/24.1.0/arm64"), "node/20.0.0/", "node/20.0.0/arm64/", "node/20.0.0/arm64/bin/", "node/20.0.0/arm64/bin/tool")
	assertTree(t, f.toolCacheDir(), sortedCopy(want))
}

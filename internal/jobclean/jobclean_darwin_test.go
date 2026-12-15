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

// 消せないもので止まった片付けは、原因を外して呼び直すと、残りだけを消して済む (中断のあとの開始 hook と同じ)。
func TestResetResumesAfterFailure(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	locked := filepath.Join(f.target.Work, "paper", "paper", "node_modules", "x", "locked.js")
	f.write(locked)
	if err := syscall.Chflags(locked, ufImmutable); err != nil {
		t.Skipf("uchg を付けられない: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(locked, 0) })

	if err := Reset(f.target); err == nil || !strings.Contains(err.Error(), locked) {
		t.Fatalf("消せないファイルを誤りにしなかった: %v", err)
	}
	// 消せないものと、その親だけが残る
	assertTree(t, f.target.Work, sortedCopy(append([]string{
		"paper/", "paper/paper/", "paper/paper/node_modules/", "paper/paper/node_modules/x/", "paper/paper/node_modules/x/locked.js",
	}, managedWork...)))

	if err := syscall.Chflags(locked, 0); err != nil {
		t.Fatal(err)
	}
	s, err := ResetWithStats(f.target)
	if err != nil {
		t.Fatalf("原因を外したのに片付かない: %v", err)
	}
	if s.Work.Removed != 5 {
		t.Errorf("2 回目に作業ディレクトリで消した数 %d (残った 5 つのはず)", s.Work.Removed)
	}
	assertTree(t, f.target.Root, cleanArea)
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

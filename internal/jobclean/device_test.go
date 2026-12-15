//go:build unix

package jobclean

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 木の根と別のボリュームにあるディレクトリ (mount 先) には降りず、誤りにする。ほかのものは消し続ける。
// mount は使わず、cleaner が覚えている根のボリュームを差し替えて、中のディレクトリがすべて別のボリュームに見えるようにする。
func TestCleanerDoesNotDescendIntoOtherVolume(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.target.Work, "repo")
	f.write(filepath.Join(dir, "file.txt"))
	f.write(filepath.Join(dir, "mnt", "keep.txt"))
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dev, ok := rootDevice(r)
	if !ok {
		t.Skip("ボリュームを調べられない")
	}

	c := cleaner{dev: dev + 1, devOK: true}
	c.emptyExcept(r, dir, nil)
	assertTree(t, dir, []string{"mnt/", "mnt/keep.txt"})
	if c.removed != 1 || len(c.errs) != 1 || !strings.Contains(c.errs[0].Error(), filepath.Join(dir, "mnt")+" は別のボリュームの mount 先") {
		t.Errorf("消した数 %d・誤り %v", c.removed, c.errs)
	}

	// 作り直す側 (ensureDir) も、降りずに誤りにする。権限も変えない
	if err := os.Chmod(filepath.Join(dir, "mnt"), 0o755); err != nil {
		t.Fatal(err)
	}
	c = cleaner{dev: dev + 1, devOK: true}
	if sub, err := c.ensureDir(r, dir, "mnt"); err == nil {
		sub.Close()
		t.Error("別のボリュームのディレクトリを開いた")
	}
	if info, err := os.Lstat(filepath.Join(dir, "mnt")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("別のボリュームのディレクトリの権限を変えた: %v %v", info, err)
	}
}

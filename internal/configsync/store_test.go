package configsync

import (
	"os"
	"path/filepath"
	"testing"
)

// LoadCurrent は、保存済みの last-known-good を読むだけで返し、置き場に手を加えない。
func TestLoadCurrent(t *testing.T) {
	t.Run("置き場が無い", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "config")
		if _, ok := LoadCurrent(dir); ok {
			t.Error("ok = true。want false")
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("置き場を作った (err = %v)", err)
		}
	})

	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	dir := t.TempDir()
	mustSync(t, newSyncer(t, g, dir, nil))

	t.Run("正常", func(t *testing.T) {
		leftover := filepath.Join(dir, "incoming-leftover")
		if err := os.Mkdir(leftover, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(leftover) })
		rev, ok := LoadCurrent(dir)
		if !ok {
			t.Fatal("ok = false")
		}
		if rev.SHA != sha("a") || rev.Config == nil || rev.Config.ID == "" {
			t.Errorf("rev = %+v", rev)
		}
		if _, err := os.Stat(leftover); err != nil {
			t.Errorf("途中で残ったものを消した (err = %v)", err)
		}
	})

	t.Run("指す先が壊れている", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "revisions", sha("a"), "pochi.yaml"), []byte("version: 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := LoadCurrent(dir); ok {
			t.Error("ok = true。want false")
		}
	})

	t.Run("current が SHA の形でない", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, currentFile), []byte("../outside\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := LoadCurrent(dir); ok {
			t.Error("ok = true。want false")
		}
	})
}

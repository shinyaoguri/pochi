package lantoken

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	a, b := New(), New()
	if !pattern.MatchString(a) || a == b {
		t.Errorf("New() = %q, %q", a, b)
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	for range 2 { // 2 回目は置き換え
		want := New()
		if err := Save(path, want); err != nil {
			t.Fatal(err)
		}
		if got, err := Load(path); err != nil || got != want {
			t.Fatalf("Load = %q, %v、want %q", got, err, want)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("権限 = %v, %v", info.Mode(), err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("置き場に余分なファイルがある: %v", entries)
	}
	for range 2 { // 2 回目は、もう無い
		if err := Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(path); !errors.Is(err, ErrNotFound) {
		t.Errorf("消したあとの Load = %v", err)
	}
}

func TestSaveRejectsWeakToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if !Valid(New()) {
		t.Error("New の作るトークンを受け付けない")
	}
	for _, token := range []string{"", "himitsu", strings.ToLower(New()), New() + "\n", New() + "A"} {
		if err := Save(path, token); err == nil {
			t.Errorf("%q を書いた", token)
		}
		if Valid(token) {
			t.Errorf("Valid(%q) = true", token)
		}
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ファイルができている: %v", err)
	}
}

func TestLoadRejects(t *testing.T) {
	token := New()
	tests := map[string]struct {
		prepare func(t *testing.T, path string)
		want    string
	}{
		"ほかの人が読める": {func(t *testing.T, path string) { write(t, path, token+"\n", 0o640) }, "権限"},
		"空":        {func(t *testing.T, path string) { write(t, path, "", 0o600) }, "形でない"},
		"短い":       {func(t *testing.T, path string) { write(t, path, "himitsu\n", 0o600) }, "形でない"},
		"2 行ある":    {func(t *testing.T, path string) { write(t, path, token+"\n"+token+"\n", 0o600) }, "形でない"},
		"ディレクトリ": {func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "通常のファイルでない"},
		"シンボリックリンク": {func(t *testing.T, path string) {
			write(t, path+".real", token+"\n", 0o600)
			if err := os.Symlink(path+".real", path); err != nil {
				t.Skip(err)
			}
		}, "通常のファイルでない"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), FileName)
			tt.prepare(t, path)
			got, err := Load(path)
			if got != "" || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load = %q, %v", got, err)
			}
			if err != nil && strings.Contains(err.Error(), token) {
				t.Errorf("誤りにトークンが載っている: %v", err)
			}
		})
	}
}

// 動いている間の作り直し・削除・権限の緩みに、起こし直さずに追いつく。
func TestFileFollowsChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	var last error
	f := Open(path, func(err error) { last = err })
	if got := f.Token(); got != "" || !errors.Is(last, ErrNotFound) {
		t.Fatalf("無いとき = %q, %v", got, last)
	}
	for range 2 {
		want := New()
		if err := Save(path, want); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if got := f.Token(); got != want || last != nil {
				t.Fatalf("Token = %q, %v、want %q", got, last, want)
			}
		}
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := f.Token(); got != "" || last == nil {
		t.Errorf("ほかの人が読めるようになったとき = %q, %v", got, last)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := f.Token(); got == "" {
		t.Errorf("権限を直したのに読めない: %v", last)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := f.Token(); got != "" || !errors.Is(last, ErrNotFound) {
		t.Errorf("消したあと = %q, %v", got, last)
	}
}

func write(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

package runner

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledVersion(t *testing.T) {
	mkdir := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name   string
		marker string
		setup  func(t *testing.T, dir string)
		want   string // 空なら誤り
	}{
		{"展開したまま", "2.338.2", func(t *testing.T, dir string) { mkdir(t, filepath.Join(dir, "bin")) }, "2.338.2"},
		{"自分で更新したあと", "2.338.2", func(t *testing.T, dir string) {
			mkdir(t, filepath.Join(dir, "bin.2.338.2"))
			mkdir(t, filepath.Join(dir, "bin.2.340.0"))
			if err := os.Symlink(filepath.Join(dir, "bin.2.340.0"), filepath.Join(dir, "bin")); err != nil {
				t.Fatal(err)
			}
		}, "2.340.0"},
		{"知らない場所を指すリンク", "2.338.2", func(t *testing.T, dir string) {
			if err := os.Symlink(filepath.Join(dir, "current"), filepath.Join(dir, "bin")); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"bin がファイル", "2.338.2", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "bin"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"印の版が読めない", "latest", func(t *testing.T, dir string) { mkdir(t, filepath.Join(dir, "bin")) }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.setup(t, dir)
			got, err := (&Manager{}).InstalledVersion(Instance{Name: "mac-1", Dir: dir, RunnerVersion: tt.marker})
			if got != tt.want || (err == nil) != (tt.want != "") {
				t.Errorf("InstalledVersion = %q, %v。want %q", got, err, tt.want)
			}
		})
	}

	_, err := (&Manager{}).InstalledVersion(Instance{Name: "mac-1", Dir: t.TempDir(), RunnerVersion: "2.338.2"})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("bin が無いときの誤り = %v", err)
	}
}

func TestOlderVersion(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"2.338.2", "2.338.2", false},
		{"2.338.1", "2.338.2", true},
		{"2.99.0", "2.338.0", true}, // 文字列として比べると逆になる
		{"2.338.0", "2.99.0", false},
		{"2.338.9", "3.0.0", true},
		{"3.0.0", "2.338.9", false},
	} {
		if got, err := OlderVersion(tt.a, tt.b); err != nil || got != tt.want {
			t.Errorf("OlderVersion(%s, %s) = %v, %v。want %v", tt.a, tt.b, got, err, tt.want)
		}
	}
	for _, bad := range []string{"", "2.338", "v2.338.2", "2.338.99999999999999999999"} {
		if _, err := OlderVersion(bad, "2.338.2"); err == nil {
			t.Errorf("OlderVersion(%q, …) が誤りにならない", bad)
		}
		if _, err := OlderVersion("2.338.2", bad); err == nil {
			t.Errorf("OlderVersion(…, %q) が誤りにならない", bad)
		}
	}
}

package pochi

import (
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
)

// renderer/ にファイルやディレクトリを足したのに、埋め込み忘れていないこと。
func TestRendererHasEveryFile(t *testing.T) {
	want := files(t, os.DirFS("renderer"), func(name string) bool {
		return name == "test" || name == "dev" || name == "package.json" || strings.HasPrefix(name, ".")
	})
	got := files(t, Renderer(), func(string) bool { return false })
	if len(got) == 0 || !slices.Equal(got, want) {
		t.Errorf("埋め込んだファイルが renderer/ と違う:\n got: %v\nwant: %v", got, want)
	}
}

func files(t *testing.T, fsys fs.FS, skip func(name string) bool) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case name != "." && (skip(name) || d.Name() == ".DS_Store"):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case !d.IsDir():
			names = append(names, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

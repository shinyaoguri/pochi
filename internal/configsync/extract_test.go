package configsync

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// extractInto は entries の tarball を、親ディレクトリの中の dest へ展開する。
// 親ディレクトリを返すので、dest の外に何か書かれていないかを確かめられる。
func extractInto(t *testing.T, entries []entry, limits Limits) (parent, dest string, err error) {
	t.Helper()
	parent = t.TempDir()
	dest = filepath.Join(parent, "dest")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	return parent, dest, extract(bytes.NewReader(tarball(t, entries)), dest, limits.withDefaults())
}

// wantRejected は、err が「tarball を受け付けない」(FailureInvalid) であることを確かめる。
func wantRejected(t *testing.T, err error, contains string) {
	t.Helper()
	var se *syncError
	if !errors.As(err, &se) || se.kind != FailureInvalid {
		t.Fatalf("err = %v、tarball を受け付けない (FailureInvalid) はず", err)
	}
	if !strings.Contains(se.message, contains) {
		t.Errorf("message = %q、%q を含むはず", se.message, contains)
	}
}

func TestExtractWritesOnlyConfigFiles(t *testing.T) {
	_, dest, err := extractInto(t, []entry{
		{name: "pax_global_header", typeflag: tar.TypeXGlobalHeader},
		{name: "o-r-abc/"},
		{name: "o-r-abc/pochi.yaml", body: validYAML},
		{name: "o-r-abc/display/"},
		{name: "o-r-abc/display/characters/shiba/idle.png", body: "PNG"},
		{name: "o-r-abc/.github/workflows/validate.yml", body: "on: push"},
		{name: "o-r-abc/displayed.txt", body: "display/ ではない"},
		// 検査にも配信にも使わない場所のシンボリックリンクは、展開しないので害が無い
		{name: "o-r-abc/docs/link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
	}, Limits{})
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	var got []string
	err = filepath.WalkDir(dest, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dest, path)
			got = append(got, filepath.ToSlash(rel))
			info, err := d.Info()
			if err != nil {
				return err
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("%s の権限 = %o、tarball の値 (644) ではなく 600 のはず", rel, perm)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "display/characters/shiba/idle.png pochi.yaml"; strings.Join(got, " ") != want {
		t.Errorf("展開されたファイル = %v、欲しいのは %s", got, want)
	}
}

func TestExtractRejects(t *testing.T) {
	tests := []struct {
		name     string
		entries  []entry
		limits   Limits
		contains string
	}{
		{
			name:     "親ディレクトリへ出る名前",
			entries:  []entry{{name: "o-r-abc/../escaped.txt", body: "x"}},
			contains: "展開先の外",
		},
		{
			name:     "先頭の階層から外へ出る名前",
			entries:  []entry{{name: "../escaped.txt", body: "x"}},
			contains: "展開先の外",
		},
		{
			name:     "display の下から外へ出る名前",
			entries:  []entry{{name: "o-r-abc/display/../../escaped.txt", body: "x"}},
			contains: "展開先の外",
		},
		{
			name:     "絶対パス",
			entries:  []entry{{name: "/escaped.txt", body: "x"}},
			contains: "絶対パス",
		},
		{
			name:     "バックスラッシュを含む名前",
			entries:  []entry{{name: `o-r-abc/display\..\x`, body: "x"}},
			contains: "名前が正しくない",
		},
		{
			name:     "display の下のシンボリックリンク",
			entries:  []entry{{name: "o-r-abc/display/link", typeflag: tar.TypeSymlink, linkname: "../../escaped.txt"}},
			contains: "通常のファイルでもディレクトリでもない",
		},
		{
			name:     "pochi.yaml がシンボリックリンク",
			entries:  []entry{{name: "o-r-abc/pochi.yaml", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
			contains: "通常のファイルでもディレクトリでもない",
		},
		{
			name: "display がシンボリックリンクで、その下へ書かせる",
			entries: []entry{
				{name: "o-r-abc/display", typeflag: tar.TypeSymlink, linkname: ".."},
				{name: "o-r-abc/display/escaped.txt", body: "x"},
			},
			contains: "通常のファイルでもディレクトリでもない",
		},
		{
			name:     "ハードリンク",
			entries:  []entry{{name: "o-r-abc/display/hard", typeflag: tar.TypeLink, linkname: "o-r-abc/pochi.yaml"}},
			contains: "通常のファイルでもディレクトリでもない",
		},
		{
			name:     "デバイスファイル",
			entries:  []entry{{name: "o-r-abc/display/null", typeflag: tar.TypeChar}},
			contains: "通常のファイルでもディレクトリでもない",
		},
		{
			name:     "名前付きパイプ",
			entries:  []entry{{name: "o-r-abc/display/fifo", typeflag: tar.TypeFifo}},
			contains: "通常のファイルでもディレクトリでもない",
		},
		{
			name: "同じ名前のファイルが 2 つ",
			entries: []entry{
				{name: "o-r-abc/pochi.yaml", body: validYAML},
				{name: "o-r-abc/pochi.yaml", body: "version: 1\n"},
			},
			contains: "重なる",
		},
		{
			name: "ファイルの下にファイル",
			entries: []entry{
				{name: "o-r-abc/display/a", body: "x"},
				{name: "o-r-abc/display/a/b", body: "x"},
			},
			contains: "重なる",
		},
		{
			name:     "1 ファイルが大きすぎる",
			entries:  []entry{{name: "o-r-abc/display/big.png", body: strings.Repeat("x", 101)}},
			limits:   Limits{MaxFileSize: 100},
			contains: "display/big.png が 100 バイトを超える",
		},
		{
			name: "合計が大きすぎる (展開しないファイルも数える)",
			entries: []entry{
				{name: "o-r-abc/display/a.png", body: strings.Repeat("x", 2100)},
				{name: "o-r-abc/other/b.bin", body: strings.Repeat("x", 2100)},
			},
			limits:   Limits{MaxTotalSize: 4096},
			contains: "合計が 4096 バイトを超える",
		},
		{
			name: "項目が多すぎる",
			entries: []entry{
				{name: "o-r-abc/"},
				{name: "o-r-abc/a", body: "x"},
				{name: "o-r-abc/b", body: "x"},
			},
			limits:   Limits{MaxFiles: 2},
			contains: "項目が 2 個を超える",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, _, err := extractInto(t, tt.entries, tt.limits)
			wantRejected(t, err, tt.contains)
			// 展開先の外には何も書かれていない
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "dest" {
				t.Errorf("展開先の外に書かれている: %v", entries)
			}
		})
	}
}

// 上限ちょうどは通す。
func TestExtractAcceptsExactLimits(t *testing.T) {
	_, _, err := extractInto(t, []entry{
		{name: "o-r-abc/"},
		{name: "o-r-abc/display/a.png", body: strings.Repeat("x", 100)},
	}, Limits{MaxFiles: 2, MaxFileSize: 100, MaxTotalSize: 1 << 20})
	if err != nil {
		t.Errorf("extract: %v", err)
	}
}

// よく縮む中身で伸長後の大きさをごまかしても、読み進める量を抑える。
func TestExtractCapsCompressedAndDecompressedSize(t *testing.T) {
	t.Run("tarball そのものが大きい", func(t *testing.T) {
		// 縮まない中身にして、圧縮後も上限を超えるようにする
		var body strings.Builder
		for i := 0; body.Len() < 8<<10; i++ {
			body.WriteString(sha(string(rune('a' + i%6)))[:i%37+1])
			body.WriteByte(byte(i * 131))
		}
		_, _, err := extractInto(t, []entry{{name: "o-r-abc/other/a.bin", body: body.String()}},
			Limits{MaxTotalSize: 512})
		wantRejected(t, err, "")
	})
	t.Run("伸長すると大きい", func(t *testing.T) {
		entries := []entry{{name: "o-r-abc/"}}
		// 中身の合計は上限に収まるが、空の項目のヘッダーだけで伸長後の上限を超える
		for i := 0; i < 20000; i++ {
			entries = append(entries, entry{name: "o-r-abc/other/" + strings.Repeat("d", 90) + "/"})
		}
		_, _, err := extractInto(t, entries, Limits{MaxFiles: 1 << 30, MaxTotalSize: 1 << 10})
		wantRejected(t, err, "大きすぎる")
	})
}

// 途中で切れた tarball は「受け付けない」ではなく、読み取りの失敗 (取り直せば直りうる)。
func TestExtractTruncatedIsNotRejected(t *testing.T) {
	data := tarball(t, repoFiles(map[string]string{"pochi.yaml": validYAML, "display/a.png": strings.Repeat("x", 4096)}))
	for _, cut := range []int{0, 5, len(data) / 2, len(data) - 1} {
		err := extract(bytes.NewReader(data[:cut]), t.TempDir(), Limits{}.withDefaults())
		var se *syncError
		if err == nil || errors.As(err, &se) {
			t.Errorf("%d バイトで切れた tarball: err = %v、種類の付かない失敗のはず", cut, err)
		}
	}
}

// 展開で弾かれたコミットは「検査を通らない」として扱い、last-known-good で動き続ける。
func TestSyncRejectsUnsafeTarball(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	dir := t.TempDir()
	s := newSyncer(t, g, dir, nil)
	mustSync(t, s)

	g.pushEntries(t, sha("b"), []entry{
		{name: "o-r-abc/pochi.yaml", body: validYAML},
		{name: "o-r-abc/display/../../../escaped.txt", body: "x"},
	})
	err := s.Sync(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureInvalid || failure.Revision != sha("b") {
		t.Fatalf("Sync = %v、コミットつきの FailureInvalid のはず", err)
	}
	wantRevision(t, s, sha("a"))
	if st := s.Status(); st.State != StateError {
		t.Errorf("Status = %+v", st)
	}
	// 弾いた展開の残りを置き場に残さない
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "incoming-") {
			t.Errorf("展開の途中のものが残っている: %s", e.Name())
		}
	}
}

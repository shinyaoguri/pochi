package runner

import (
	"archive/tar"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// extractTo は data を一時ディレクトリの中の dest に展開し、dest と、その隣 (展開先の外) のディレクトリを返す。
func extractTo(t *testing.T, data []byte) (dest, outside string, err error) {
	t.Helper()
	outside = t.TempDir()
	dest = filepath.Join(outside, "dest")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(outside, "archive.tar.gz")
	if err := os.WriteFile(archive, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dest, outside, extract(archive, dest)
}

func TestExtract(t *testing.T) {
	dest, _, err := extractTo(t, makeTarGz(t,
		tarEntry{name: "./", typeflag: tar.TypeDir, mode: 0o755},
		tarEntry{name: "./config.sh", typeflag: tar.TypeReg, mode: 0o755, body: "#!/bin/bash\n"},
		tarEntry{name: "./bin/", typeflag: tar.TypeDir, mode: 0o755},
		tarEntry{name: "./bin/readonly", typeflag: tar.TypeReg, mode: 0o444, body: "ro"},
		// 親のディレクトリの項目が無くても作る
		file("externals/node/lib/cli.js", "js"),
		tarEntry{name: "externals/node/bin/", typeflag: tar.TypeDir, mode: 0o755},
		// 展開先の中を指すリンクは通す
		tarEntry{name: "externals/node/bin/npm", typeflag: tar.TypeSymlink, linkname: "../lib/cli.js"},
		tarEntry{name: "bin/hard", typeflag: tar.TypeLink, linkname: "./config.sh"},
	))
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	// 権限は所有者の分だけ。group と other には何も与えない
	for name, want := range map[string]os.FileMode{
		"config.sh":    0o700,
		"bin":          os.ModeDir | 0o700,
		"bin/readonly": 0o600,
		"externals":    os.ModeDir | 0o700,
	} {
		info, err := os.Lstat(filepath.Join(dest, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := info.Mode(); got != want {
			t.Errorf("%s の権限 = %v, want %v", name, got, want)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dest, "externals/node/bin/npm")); err != nil || string(got) != "js" {
		t.Errorf("リンク越しに読めない: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "bin/hard")); err != nil || string(got) != "#!/bin/bash\n" {
		t.Errorf("ハードリンクを読めない: %q, %v", got, err)
	}
}

func TestExtractRejectsUnsafeEntries(t *testing.T) {
	tests := []struct {
		name    string
		entries []tarEntry
	}{
		{"親を指す名前", []tarEntry{file("../escaped", "x")}},
		{"途中で親に出る名前", []tarEntry{file("a/../../escaped", "x")}},
		{"絶対パス", []tarEntry{file("/tmp/runner-escaped", "x")}},
		{"バックスラッシュ", []tarEntry{file(`a\..\escaped`, "x")}},
		{"絶対パスを指すリンク", []tarEntry{{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}}},
		{"外を指すリンク", []tarEntry{{name: "link", typeflag: tar.TypeSymlink, linkname: "../escaped"}}},
		{"深い所から外を指すリンク", []tarEntry{{name: "a/b/link", typeflag: tar.TypeSymlink, linkname: "../../../escaped"}}},
		{"外を指すハードリンク", []tarEntry{{name: "hard", typeflag: tar.TypeLink, linkname: "../archive.tar.gz"}}},
		{"絶対パスを指すハードリンク", []tarEntry{{name: "hard", typeflag: tar.TypeLink, linkname: "/etc/passwd"}}},
		{"デバイス", []tarEntry{{name: "dev", typeflag: tar.TypeChar}}},
		{"FIFO", []tarEntry{{name: "fifo", typeflag: tar.TypeFifo}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 弾く項目の前に通る項目を置き、そこで止まることを見る
			entries := append([]tarEntry{file("ok", "ok")}, tt.entries...)
			dest, outside, err := extractTo(t, makeTarGz(t, entries...))
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("extract のエラーが ErrUnsafeArchive でない: %v", err)
			}
			mustNotExist(t, filepath.Join(outside, "escaped"))
			mustNotExist(t, filepath.Join(dest, "link"))
			mustNotExist(t, filepath.Join(dest, "hard"))
		})
	}
}

// 外を指すリンクを、検査をすり抜けて置けたとしても、それ越しには書かない。
func TestExtractRootBlocksEscapeViaExistingSymlink(t *testing.T) {
	outside := t.TempDir()
	dest := filepath.Join(outside, "dest")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	// 展開先に、外を指すリンクが既にある (tar からは作れないので手で置く)
	if err := os.Symlink(outside, filepath.Join(dest, "out")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(outside, "archive.tar.gz")
	if err := os.WriteFile(archive, makeTarGz(t, file("out/escaped", "x")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extract(archive, dest); err == nil {
		t.Errorf("外を指すリンク越しの書き込みが誤りにならない")
	}
	mustNotExist(t, filepath.Join(outside, "escaped"))
}

func TestExtractRejectsOverwrite(t *testing.T) {
	_, _, err := extractTo(t, makeTarGz(t, file("a", "1"), file("a", "2")))
	if err == nil {
		t.Errorf("同じ名前の 2 つ目を上書きした")
	}
}

func TestExtractRejectsBrokenArchive(t *testing.T) {
	good := makeTarGz(t, file("a", "hello"), file("b", "world"))
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"gzip でない", []byte("not a gzip file"), "gzip として読めない"},
		{"途中で切れている", good[:len(good)/2], ""},
		{"空", nil, "gzip として読めない"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := extractTo(t, tt.data)
			mustContain(t, err, tt.want)
		})
	}
}

package dist

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// zipEntry は、テストの表示アプリの配布物に入れる 1 つ。名前が / で終わればディレクトリ。
type zipEntry struct {
	name string
	mode fs.FileMode
	body string
}

func makeAppZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
			if strings.HasSuffix(e.name, "/") {
				mode = fs.ModeDir | 0o755
			}
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// validApp は、ditto -c -k --keepParent が作る形 (ディレクトリの項目を先に並べる) の最小の pochi.app。
func validApp() []zipEntry {
	return []zipEntry{
		{name: "pochi.app/"},
		{name: "pochi.app/Contents/"},
		{name: "pochi.app/Contents/Info.plist", body: "<plist/>"},
		{name: "pochi.app/Contents/MacOS/"},
		{name: "pochi.app/Contents/MacOS/PochiDisplay", mode: 0o755, body: "display-binary"},
		{name: "pochi.app/Contents/Resources/renderer/"},
		{name: "pochi.app/Contents/Resources/renderer/index.html", mode: 0o600, body: "<html>"},
	}
}

func TestFetchApp(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	rel, err := f.client().Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(rel.AppURL, "/v0.3.0/"+AppArchiveName) || rel.AppSize != int64(len(f.app)) {
		t.Fatalf("リリースの情報 = %+v", rel)
	}
	dir := t.TempDir()
	app, err := f.client().FetchApp(context.Background(), rel, dir)
	if err != nil {
		t.Fatal(err)
	}
	if app != filepath.Join(dir, "pochi.app") {
		t.Errorf("場所 = %q", app)
	}
	got, err := os.ReadFile(filepath.Join(app, "Contents", "MacOS", "PochiDisplay"))
	if err != nil || string(got) != "display-binary" {
		t.Errorf("中身 = %q (%v)", got, err)
	}
	// 権限は配布物の記録に頼らず、実行できるものとディレクトリを 755、ほかを 644 にそろえる
	for name, want := range map[string]fs.FileMode{
		"Contents/MacOS/PochiDisplay":            0o755,
		"Contents/MacOS":                         fs.ModeDir | 0o755,
		"Contents/Info.plist":                    0o644,
		"Contents/Resources/renderer/index.html": 0o644,
		"Contents/Resources":                     fs.ModeDir | 0o755,
	} {
		info, err := os.Lstat(filepath.Join(app, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := info.Mode(); got != want {
			t.Errorf("%s の権限 = %v (期待は %v)", name, got, want)
		}
	}
}

// ディレクトリの項目を持たない zip (ditto 以外で作ったもの) も、途中のディレクトリを作って取り出す。
func TestFetchAppWithoutDirectoryEntries(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	f.app = makeAppZip(t,
		zipEntry{name: "pochi.app/Contents/Info.plist", body: "<plist/>"},
		zipEntry{name: "pochi.app/Contents/MacOS/PochiDisplay", mode: 0o755, body: "b"})
	rel, _ := f.client().Latest(context.Background())
	if _, err := f.client().FetchApp(context.Background(), rel, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestFetchAppErrors(t *testing.T) {
	withApp := func(extra ...zipEntry) func(t *testing.T, f *fakeGitHub) {
		return func(t *testing.T, f *fakeGitHub) { f.app = makeAppZip(t, append(validApp(), extra...)...) }
	}
	tests := []struct {
		name string
		prep func(t *testing.T, f *fakeGitHub)
		want error
	}{
		{"リリースに表示アプリが無い", func(_ *testing.T, f *fakeGitHub) { f.omitApp = true }, ErrNotFound},
		{"署名が無いリリース", func(_ *testing.T, f *fakeGitHub) { f.omitSig = true }, ErrBroken},
		{"大きすぎる配布物", func(_ *testing.T, f *fakeGitHub) { f.appSizeOverride = maxAppSize + 1 }, ErrBroken},
		{"大きさがリリースの情報と違う", func(_ *testing.T, f *fakeGitHub) { f.appSizeOverride = int64(len(f.app)) + 1 }, ErrBroken},
		{"チェックサム不一致", func(_ *testing.T, f *fakeGitHub) {
			f.sums = sha(f.archive) + "  " + ArchiveName + "\n" + strings.Repeat("a", 64) + "  " + AppArchiveName + "\n"
		}, ErrBroken},
		{"SHA256SUMS に表示アプリの行が無い", func(_ *testing.T, f *fakeGitHub) { f.sums = sha(f.archive) + "  " + ArchiveName + "\n" }, ErrBroken},
		{"知らない鍵の署名", func(t *testing.T, f *fakeGitHub) {
			f.sig = string(signSSH(newKey(t), SignatureNamespace, []byte(f.sumsBody())))
		}, ErrBroken},
		{"配信の障害", func(_ *testing.T, f *fakeGitHub) { f.assetStatus = http.StatusBadGateway }, ErrUnavailable},
		{"zip でない", func(_ *testing.T, f *fakeGitHub) { f.app = []byte("not zip") }, ErrBroken},
		{"リンクがある", withApp(zipEntry{name: "pochi.app/Contents/Resources/link", mode: fs.ModeSymlink | 0o777, body: "/etc/passwd"}), ErrBroken},
		{"pochi.app の外の名前", withApp(zipEntry{name: "other.app/x", body: "x"}), ErrBroken},
		{"上へ出る名前", withApp(zipEntry{name: "pochi.app/../evil", body: "x"}), ErrBroken},
		{"絶対パス", withApp(zipEntry{name: "/pochi.app/x", body: "x"}), ErrBroken},
		{"バックスラッシュ", withApp(zipEntry{name: `pochi.app\..\evil`, body: "x"}), ErrBroken},
		{"同じ名前が 2 つ", withApp(zipEntry{name: "pochi.app/Contents/Info.plist", body: "again"}), ErrBroken},
		{"ファイルの下に置く名前", withApp(zipEntry{name: "pochi.app/Contents/Info.plist/x", body: "x"}), ErrBroken},
		{"ディレクトリと同じ名前のファイル", func(t *testing.T, f *fakeGitHub) {
			f.app = makeAppZip(t, zipEntry{name: "pochi.app/Contents/MacOS/PochiDisplay", mode: 0o755, body: "b"},
				zipEntry{name: "pochi.app/Contents/Info.plist", body: "p"}, zipEntry{name: "pochi.app/Contents/MacOS", body: "x"})
		}, ErrBroken},
		{"名前と種類が食い違うディレクトリ", withApp(zipEntry{name: "pochi.app/Contents/Odd", mode: fs.ModeDir | 0o755}), ErrBroken},
		{"実行ファイルが無い", func(t *testing.T, f *fakeGitHub) {
			f.app = makeAppZip(t, zipEntry{name: "pochi.app/Contents/Info.plist", body: "p"})
		}, ErrBroken},
		{"Info.plist が無い", func(t *testing.T, f *fakeGitHub) {
			f.app = makeAppZip(t, zipEntry{name: "pochi.app/Contents/MacOS/PochiDisplay", mode: 0o755, body: "b"})
		}, ErrBroken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGitHub(t, "v0.3.0")
			tt.prep(t, f)
			rel, err := f.client().Latest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			parent := t.TempDir()
			dir := filepath.Join(parent, "work")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			_, err = f.client().FetchApp(context.Background(), rel, dir)
			if !errors.Is(err, tt.want) {
				t.Fatalf("誤り = %v (期待は %v)", err, tt.want)
			}
			// 取り出す場所の外には何も書かない
			if entries, _ := os.ReadDir(parent); len(entries) != 1 {
				t.Errorf("取り出す場所の外に書いた: %v", entries)
			}
		})
	}
}

// 照合する前の配布物は展開しない。
func TestFetchAppDoesNotExtractBeforeVerifying(t *testing.T) {
	f := newFakeGitHub(t, "v0.3.0")
	f.sums = sha(f.archive) + "  " + ArchiveName + "\n" + strings.Repeat("b", 64) + "  " + AppArchiveName + "\n"
	rel, _ := f.client().Latest(context.Background())
	dir := t.TempDir()
	if _, err := f.client().FetchApp(context.Background(), rel, dir); !errors.Is(err, ErrBroken) {
		t.Fatalf("誤り = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pochi.app")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pochi.app を取り出した: %v", err)
	}
}

// 展開した大きさの合計が上限を超える配布物は、zip の記録した大きさで、書く前に止める。
func TestExtractAppTooLarge(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, AppArchiveName)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{"pochi.app/a", "pochi.app/b"} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		// 圧縮すると小さいが、展開すると上限の半分を少し超える
		if _, err := w.Write(make([]byte, maxAppSize/2+1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := extractApp(archive, dir); !errors.Is(err, ErrBroken) {
		t.Fatalf("誤り = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pochi.app", "b")); err == nil {
		t.Error("上限を超えたものを書いた")
	}
}

// 本物の配布物 (scripts/build-release.sh が ditto -c -k --norsrc --noextattr --keepParent で作るもの) も取り出せること。
// 環境変数 POCHI_APP_ZIP で場所を渡したときだけ動く。
func TestExtractAppRealArchive(t *testing.T) {
	src := os.Getenv("POCHI_APP_ZIP")
	if src == "" {
		t.Skip("POCHI_APP_ZIP が無い")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, AppArchiveName)
	if err := os.WriteFile(archive, data, 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := extractApp(archive, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("取り出した: %s", app)
}

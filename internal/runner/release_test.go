package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlatformFor(t *testing.T) {
	for _, tt := range []struct{ goos, goarch, want string }{
		{"darwin", "arm64", "osx-arm64"},
		{"darwin", "amd64", "osx-x64"},
		{"linux", "amd64", ""},
		{"darwin", "riscv64", ""},
	} {
		got, err := platformFor(tt.goos, tt.goarch)
		if got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("platformFor(%s, %s) = %q, %v。want %q", tt.goos, tt.goarch, got, err, tt.want)
		}
	}
}

func TestLatestRelease(t *testing.T) {
	m, gh, _ := newTestManager(t)
	rel, err := m.LatestRelease(context.Background())
	if err != nil {
		t.Fatalf("LatestRelease: %v", err)
	}
	want := Release{
		Version:     testVersion,
		AssetName:   testAsset,
		URL:         gh.srv.URL + "/download",
		SHA256:      sha256Hex(gh.tarball),
		Size:        int64(len(gh.tarball)),
		PublishedAt: testPublishedAt,
	}
	if rel != want {
		t.Errorf("LatestRelease = %+v, want %+v", rel, want)
	}
}

// 公開された時刻は導入には使わないので、読めなくても配布物は選べる。
func TestParseReleaseWithoutPublishedAt(t *testing.T) {
	assets := `"assets":[{"name":"` + testAsset + `","size":10,"digest":"sha256:` + strings.Repeat("a", 64) + `","browser_download_url":"https://example.test/a"}]`
	for name, published := range map[string]string{
		"無い": ``, "null": `"published_at":null,`, "時刻でない": `"published_at":"きのう",`,
	} {
		rel, err := parseRelease([]byte(`{"tag_name":"v2.338.2",`+published+assets+`}`), testPlatform)
		if err != nil || rel.Version != testVersion || !rel.PublishedAt.IsZero() {
			t.Errorf("%s: parseRelease = %+v, %v", name, rel, err)
		}
	}
}

func TestParseReleaseErrors(t *testing.T) {
	sum := strings.Repeat("a", 64)
	asset := func(name, digest string) string {
		return `{"name":"` + name + `","size":10,"digest":"` + digest + `","browser_download_url":"https://example.test/a"}`
	}
	tests := []struct {
		name, body, want string
	}{
		{"JSON でない", `<html>`, "解釈できない"},
		{"タグが版でない", `{"tag_name":"v2.338.2/../x","assets":[]}`, "版として読めない"},
		{"このプラットフォームの配布物が無い", `{"tag_name":"v2.338.2","assets":[` + asset("actions-runner-osx-x64-2.338.2.tar.gz", "sha256:"+sum) + `]}`, testAsset + " が無い"},
		{"digest が無い", `{"tag_name":"v2.338.2","assets":[` + asset(testAsset, "") + `]}`, "SHA-256 がリリースの情報に無い"},
		{"digest が sha256 でない", `{"tag_name":"v2.338.2","assets":[` + asset(testAsset, "sha512:"+sum) + `]}`, "SHA-256 がリリースの情報に無い"},
		{"digest の長さが違う", `{"tag_name":"v2.338.2","assets":[` + asset(testAsset, "sha256:abc") + `]}`, "SHA-256 がリリースの情報に無い"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseRelease([]byte(tt.body), testPlatform)
			mustContain(t, err, tt.want)
		})
	}
}

func TestLatestReleaseHTTPError(t *testing.T) {
	m, gh, _ := newTestManager(t)
	m.ReleaseURL = gh.srv.URL + "/fail"
	_, err := m.LatestRelease(context.Background())
	mustContain(t, err, "502", "upstream is down")
}

func testRelease(gh *fakeGitHub) Release {
	return Release{
		Version:   testVersion,
		AssetName: testAsset,
		URL:       gh.srv.URL + "/download",
		SHA256:    sha256Hex(gh.tarball),
		Size:      int64(len(gh.tarball)),
	}
}

func TestFetchDownloadsVerifiesAndCaches(t *testing.T) {
	m, gh, _ := newTestManager(t)
	rel := testRelease(gh)
	cache := filepath.Join(m.Layout.RunnersDir, cacheDirName)
	// 古い版の配布物と、途中で止まった古い取得の残りは消える。動いているかもしれない新しい一時ファイルは残る
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(cache, "actions-runner-osx-arm64-2.300.0.tar.gz")
	stale := filepath.Join(cache, ".download-stale")
	fresh := filepath.Join(cache, ".download-fresh")
	for _, p := range []string{old, stale, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}

	path, err := m.fetch(context.Background(), rel)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if want := filepath.Join(cache, testAsset); path != want {
		t.Errorf("場所 = %s, want %s", path, want)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(gh.tarball) {
		t.Errorf("保存した中身が配布物と違う (err = %v)", err)
	}
	mustNotExist(t, old)
	mustNotExist(t, stale)
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("新しい一時ファイルが消えた: %v", err)
	}

	// 2 回目は取り直さない
	if _, err := m.fetch(context.Background(), rel); err != nil {
		t.Fatalf("2 回目の fetch: %v", err)
	}
	if n := gh.hit("/download"); n != 1 {
		t.Errorf("取得が %d 回。残してある配布物を使うので 1 回のはず", n)
	}

	// 残してある配布物が壊れていたら、取り直す
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.fetch(context.Background(), rel); err != nil {
		t.Fatalf("壊れたあとの fetch: %v", err)
	}
	if n := gh.hit("/download"); n != 2 {
		t.Errorf("取得が %d 回。壊れていたら取り直すので 2 回のはず", n)
	}
	if got, _ := os.ReadFile(path); string(got) != string(gh.tarball) {
		t.Errorf("取り直したあとの中身が配布物と違う")
	}
}

func TestFetchRejectsMismatch(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(rel *Release)
		want   string
	}{
		{"SHA-256 が違う", func(rel *Release) { rel.SHA256 = strings.Repeat("0", 64) }, "SHA-256"},
		{"言われたより大きい", func(rel *Release) { rel.Size-- }, "大きさ"},
		{"言われたより小さい", func(rel *Release) { rel.Size++ }, "大きさ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, gh, _ := newTestManager(t)
			rel := testRelease(gh)
			tt.mutate(&rel)
			_, err := m.fetch(context.Background(), rel)
			if !errors.Is(err, ErrChecksum) {
				t.Fatalf("fetch のエラーが ErrChecksum でない: %v", err)
			}
			mustContain(t, err, tt.want)
			// 確かめられなかった配布物を、置き場に残さない
			entries, err := os.ReadDir(filepath.Join(m.Layout.RunnersDir, cacheDirName))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("置き場に %d 個残っている: %v", len(entries), entries)
			}
		})
	}
}

func TestFetchRejectsBadName(t *testing.T) {
	m, gh, _ := newTestManager(t)
	for _, name := range []string{"", "../x.tar.gz", "a/b.tar.gz", ".hidden"} {
		rel := testRelease(gh)
		rel.AssetName = name
		if _, err := m.fetch(context.Background(), rel); err == nil {
			t.Errorf("名前 %q を受け付けた", name)
		}
	}
	if n := gh.hit("/download"); n != 0 {
		t.Errorf("名前が使えないのに取得した (%d 回)", n)
	}
}

func TestFetchHTTPError(t *testing.T) {
	m, gh, _ := newTestManager(t)
	rel := testRelease(gh)
	rel.URL = gh.srv.URL + "/fail"
	_, err := m.fetch(context.Background(), rel)
	mustContain(t, err, "502")
}

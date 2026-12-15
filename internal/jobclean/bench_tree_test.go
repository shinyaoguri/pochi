package jobclean

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ベンチマークの木の作り方が、言ったとおりの数と深さになっていること (ベンチマークは CI で回らないので、ここで腐らないよう見る)。
func TestBenchTree(t *testing.T) {
	for _, tt := range []struct {
		files, depth int
		dirs         []string
	}{
		{25, 1, nil},
		// 10 個ずつ 3 つの葉。2 段の木は枝 2 本で足りる
		{25, 3, []string{"d0/", "d0/d0/", "d0/d1/", "d1/", "d1/d0/"}},
		{7, 8, []string{"d0/", "d0/d0/", "d0/d0/d0/", "d0/d0/d0/d0/", "d0/d0/d0/d0/d0/", "d0/d0/d0/d0/d0/d0/", "d0/d0/d0/d0/d0/d0/d0/"}},
	} {
		dir := t.TempDir()
		dirs := benchTree(t, dir, tt.files, tt.depth)
		var gotFiles int
		var gotDirs []string
		for _, p := range tree(t, dir) {
			if strings.HasSuffix(p, "/") {
				gotDirs = append(gotDirs, p)
				continue
			}
			gotFiles++
			if depth := strings.Count(p, "/") + 1; depth != tt.depth {
				t.Errorf("files=%d depth=%d: %s の深さが %d", tt.files, tt.depth, p, depth)
			}
		}
		if gotFiles != tt.files || dirs != len(tt.dirs) || strings.Join(gotDirs, " ") != strings.Join(tt.dirs, " ") {
			t.Errorf("files=%d depth=%d: ファイル %d・ディレクトリ %d %q", tt.files, tt.depth, gotFiles, dirs, gotDirs)
		}
	}
}

// 作った作業ツリーを片付けると、ファイルとディレクトリ (と作業ディレクトリの 2 段) をすべて消す。作った tool cache は期限内なので何も消さない。
func TestBenchFixturesReset(t *testing.T) {
	f := newFixture(t)
	ws := filepath.Join(f.target.Work, "repo", "repo")
	f.mkdir(ws)
	dirs := benchTree(t, ws, 95, 8)
	benchToolCache(t, f.target.Work, 50)
	f.target.ToolCache = policy(DefaultToolCacheMaxBytes, DefaultToolCacheMaxAge)
	f.target.ToolCache.Now = time.Now()
	s, err := ResetWithStats(f.target)
	if err != nil {
		t.Fatal(err)
	}
	if want := 95 + dirs + 2; s.Work.Removed != want {
		t.Errorf("作業ディレクトリで消した数 %d (%d のはず)", s.Work.Removed, want)
	}
	if s.ToolCache.Removed != 0 || s.ToolCache.Scanned < 50 {
		t.Errorf("tool cache: %+v", s.ToolCache)
	}
	var files int
	for _, p := range tree(t, f.toolCacheDir()) {
		if !strings.HasSuffix(p, "/") && !strings.HasSuffix(p, completeSuffix) {
			files++
		}
	}
	if files != 50 {
		t.Errorf("tool cache のファイルの数 %d (50 のはず)", files)
	}
}

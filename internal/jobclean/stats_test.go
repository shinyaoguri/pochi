package jobclean

import (
	"path/filepath"
	"testing"
	"time"
)

// 段ごとに、消した名前の数を数え、時間を測る。道具のキャッシュに触らないときは、その段はゼロのまま。
func TestResetWithStatsCountsRemoved(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	s, err := ResetWithStats(f.target)
	if err != nil {
		t.Fatal(err)
	}
	// 作業領域: stray.txt (1)・.gitconfig (1)・.local/bin/mytool (3)・.npm/_cacache/index (3)・
	// Library/Caches/ms-playwright/chromium (4)・Documents/Processing/sketch.pde (3)・tmp/build.o (1)。
	// Documents と Library は消してから作り直すので、消した数に入る
	if s.Area.Removed != 16 {
		t.Errorf("作業領域で消した数 %d (16 のはず)", s.Area.Removed)
	}
	// 作業ディレクトリ: paper/ の 8 (paper/paper・main.tex・node_modules/x/index.js・extra-checkout/README)・
	// other/ の 4 (other/other/build/out.bin)・stray.txt の 1。ランナーが管理するものは数えない
	if s.Work.Removed != 13 {
		t.Errorf("作業ディレクトリで消した数 %d (13 のはず)", s.Work.Removed)
	}
	if s.Area.Elapsed <= 0 || s.Work.Elapsed <= 0 {
		t.Errorf("時間を測っていない: %+v", s)
	}
	if s.Area.Scanned != 0 || s.Work.Scanned != 0 {
		t.Errorf("調べた数は道具のキャッシュの段だけが数える: %+v", s)
	}
	if s.ToolCache != (StageStats{}) {
		t.Errorf("道具のキャッシュに触らないのに数えた: %+v", s.ToolCache)
	}

	// 片付いたあとは、作業ディレクトリでは何も消さない (作業領域は Documents と Library を作り直す)
	s, err = ResetWithStats(f.target)
	if err != nil {
		t.Fatal(err)
	}
	if s.Area.Removed != 2 || s.Work.Removed != 0 {
		t.Errorf("2 回目に消した数: %+v", s)
	}
}

// 道具のキャッシュの段は、作業ディレクトリの段とは別に数える。
func TestResetWithStatsToolCache(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.target.Work, "repo", "repo", "main.go"))
	f.installTool("node/20.0.0/arm64", 10, testNow.Add(-30*24*time.Hour))
	f.installTool("node/24.1.0/arm64", 10, testNow)
	f.target.ToolCache = policy(1<<30, 7*24*time.Hour)
	s, err := ResetWithStats(f.target)
	if err != nil {
		t.Fatal(err)
	}
	if s.Work.Removed != 3 {
		t.Errorf("作業ディレクトリで消した数 %d (repo・repo/repo・main.go の 3 のはず)", s.Work.Removed)
	}
	// 期限切れの node/20.0.0: 印・arm64・bin・tool と、空になった 20.0.0
	if s.ToolCache.Removed != 5 {
		t.Errorf("道具のキャッシュで消した数 %d (5 のはず)", s.ToolCache.Removed)
	}
	// 1 巡目: node (1)・20.0.0 と 24.1.0 (2)・各版の arm64 と印 (2 × 2)・各 arm64 の bin と tool (2 × 2)。
	// 空の段を消す 2 巡目: node (1)・20.0.0 と 24.1.0 (2)
	if s.ToolCache.Scanned != 14 {
		t.Errorf("道具のキャッシュで調べた数 %d (14 のはず)", s.ToolCache.Scanned)
	}
	if s.ToolCache.Elapsed <= 0 {
		t.Errorf("道具のキャッシュの時間を測っていない: %+v", s.ToolCache)
	}
	assertTree(t, f.toolCacheDir(), toolTree("node/24.1.0/arm64"))
}

// 片付けられないものがあっても、測れた分は返す。
func TestResetWithStatsOnFailure(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	f.target.Work = filepath.Join(filepath.Dir(f.target.Work)+"-missing", "_work")
	s, err := ResetWithStats(f.target)
	if err == nil {
		t.Fatal("誤りにならなかった")
	}
	if s.Area.Removed != 16 || s.Area.Elapsed <= 0 {
		t.Errorf("作業領域の段を返していない: %+v", s.Area)
	}

	// 形の誤りでは何も触らず、ゼロを返す
	f.target.Home = f.target.Tmp
	if s, err := ResetWithStats(f.target); err == nil || s != (Stats{}) {
		t.Errorf("形の誤り: %+v, %v", s, err)
	}
}

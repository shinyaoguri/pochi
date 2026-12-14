package jobclean

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// installTool は、tool cache に、actions/toolkit と同じ書式で道具を入れる: `<tool>/<version>/<arch>/` に size バイトのファイルを置き、
// 印 `<arch>.complete` (空) の mtime を installed にする。
func (f *fixture) installTool(rel string, size int, installed time.Time) {
	f.t.Helper()
	dir := filepath.Join(f.target.Work, ToolCacheDir, filepath.FromSlash(rel))
	f.mkdir(filepath.Join(dir, "bin"))
	if err := os.WriteFile(filepath.Join(dir, "bin", "tool"), make([]byte, size), 0o700); err != nil {
		f.t.Fatal(err)
	}
	marker := dir + completeSuffix
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chtimes(marker, installed, installed); err != nil {
		f.t.Fatal(err)
	}
}

// toolTree は、tool cache の中身のうち、入っている道具 (`<tool>/<version>/<arch>`) の一覧を返す。
func toolTree(rels ...string) []string {
	var want []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			want = append(want, p)
		}
	}
	for _, rel := range rels {
		parts := strings.Split(rel, "/")
		add(parts[0] + "/")
		add(parts[0] + "/" + parts[1] + "/")
		add(rel + "/")
		add(rel + "/bin/")
		add(rel + "/bin/tool")
		add(rel + completeSuffix)
	}
	return sortedCopy(want)
}

func sortedCopy(list []string) []string {
	return slices.Sorted(slices.Values(list))
}

func (f *fixture) toolCacheDir() string {
	return filepath.Join(f.target.Work, ToolCacheDir)
}

func policy(maxBytes int64, maxAge time.Duration) *CachePolicy {
	return &CachePolicy{MaxBytes: maxBytes, MaxAge: maxAge, Now: testNow}
}

func TestToolCacheExpires(t *testing.T) {
	f := newFixture(t)
	day := 24 * time.Hour
	f.installTool("node/24.1.0/arm64", 10, testNow.Add(-7*day))             // ちょうど期限: 残す
	f.installTool("node/22.0.0/arm64", 10, testNow.Add(-7*day-time.Second)) // 過ぎた: 消す
	f.installTool("go/1.27.0/arm64", 10, testNow.Add(-8*day))               // 過ぎた: 消し、空の go/ も消す
	f.installTool("uv/0.9.0/arm64", 10, testNow.Add(time.Hour))             // 未来の時刻 (時計のずれ): 残す
	f.target.ToolCache = policy(1<<30, 7*day)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.toolCacheDir(), toolTree("node/24.1.0/arm64", "uv/0.9.0/arm64"))
}

func TestToolCacheEvictsOldestOverLimit(t *testing.T) {
	f := newFixture(t)
	// 1 つの大きさは、ファイル 100 バイト + 空の印
	f.installTool("node/20.0.0/arm64", 100, testNow.Add(-3*time.Hour))
	f.installTool("go/1.26.0/arm64", 100, testNow.Add(-2*time.Hour))
	f.installTool("go/1.27.0/arm64", 100, testNow.Add(-2*time.Hour)) // 同じ時刻なら名前順 (go/1.26.0 が先)
	f.installTool("node/24.1.0/arm64", 100, testNow.Add(-time.Hour))
	f.target.ToolCache = policy(250, 24*time.Hour)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	// 400 → 古い node/20 と go/1.26 を消して 200 (上限以下)
	assertTree(t, f.toolCacheDir(), toolTree("go/1.27.0/arm64", "node/24.1.0/arm64"))

	// ちょうど上限なら消さない
	f.target.ToolCache = policy(200, 24*time.Hour)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.toolCacheDir(), toolTree("go/1.27.0/arm64", "node/24.1.0/arm64"))
}

// 上限を 0 にすると、それより前に入れた・中身のあるものは残らない。
func TestToolCacheZeroLimits(t *testing.T) {
	for name, p := range map[string]*CachePolicy{
		"容量 0": policy(0, 24*time.Hour),
		"期限 0": policy(1<<30, 0),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.installTool("node/24.1.0/arm64", 10, testNow.Add(-time.Minute))
			f.target.ToolCache = p
			if err := Reset(f.target); err != nil {
				t.Fatal(err)
			}
			assertTree(t, f.toolCacheDir(), nil)
		})
	}
}

func TestToolCacheRemovesMalformed(t *testing.T) {
	f := newFixture(t)
	tc := f.toolCacheDir()
	f.installTool("node/24.1.0/arm64", 10, testNow)
	// 入れかけ (印が無い)。同じ版の別の arch は残す
	f.write(filepath.Join(tc, "node", "24.1.0", "x64", "bin", "tool"))
	// ディレクトリの無い印
	f.write(filepath.Join(tc, "node", "20.0.0", "arm64.complete"))
	// 印がディレクトリ (ファイルでない)
	f.mkdir(filepath.Join(tc, "go", "1.27.0", "arm64", "bin"))
	f.mkdir(filepath.Join(tc, "go", "1.27.0", "arm64.complete"))
	// 各段のファイル
	f.write(filepath.Join(tc, "stray.txt"))
	f.write(filepath.Join(tc, "node", "stray.txt"))
	f.write(filepath.Join(tc, "node", "24.1.0", ".DS_Store"))
	f.target.ToolCache = policy(1<<30, 24*time.Hour)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, tc, toolTree("node/24.1.0/arm64"))
}

func TestToolCacheDoesNotFollowSymlinks(t *testing.T) {
	f := newFixture(t)
	tc := f.toolCacheDir()
	f.installTool("node/24.1.0/arm64", 10, testNow)
	// 各段に、外を指すリンクを置く
	f.symlink(f.outside, filepath.Join(tc, "linked-tool"))
	f.symlink(f.outside, filepath.Join(tc, "node", "20.0.0"))
	f.symlink(filepath.Join(f.outside, "dir"), filepath.Join(tc, "go", "1.27.0", "arm64"))
	f.write(filepath.Join(tc, "go", "1.27.0", "arm64.complete"))
	f.symlink(filepath.Join(f.outside, "keep.txt"), filepath.Join(tc, "uv", "0.9.0", "arm64.complete"))
	f.mkdir(filepath.Join(tc, "uv", "0.9.0", "arm64"))
	// 道具の中のリンク (npm → ../lib/...) は、道具の一部として残す。先の大きさは数えない
	f.symlink(filepath.Join(f.outside, "dir"), filepath.Join(tc, "node", "24.1.0", "arm64", "bin", "npm"))
	f.target.ToolCache = policy(1<<30, 24*time.Hour)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	want := append(toolTree("node/24.1.0/arm64"), "node/24.1.0/arm64/bin/npm@")
	assertTree(t, tc, sortedCopy(want))
	f.assertOutsideIntact()

	// 回収で消すときも、中のリンクの先には触らない
	f.target.ToolCache = policy(0, 24*time.Hour)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, tc, nil)
	f.assertOutsideIntact()
}

func TestToolCacheReplacesLinkedDir(t *testing.T) {
	f := newFixture(t)
	f.mkdir(f.target.Work)
	f.symlink(f.outside, f.toolCacheDir())
	f.target.ToolCache = policy(1<<30, 24*time.Hour)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.target.Work, []string{"_tool/"})
	assertMode(t, f.toolCacheDir(), DirMode)
	f.assertOutsideIntact()
}

// ToolCache が nil なら、tool cache には触らない (書式に合わないものも残す)。
func TestToolCacheUntouchedWithoutPolicy(t *testing.T) {
	f := newFixture(t)
	f.installTool("node/20.0.0/arm64", 10, testNow.Add(-365*24*time.Hour))
	f.write(filepath.Join(f.toolCacheDir(), "stray.txt"))
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.toolCacheDir(), sortedCopy(append(toolTree("node/20.0.0/arm64"), "stray.txt")))
}

// 並行して動く別のランナーの片付けは、互いの作業領域と tool cache に触らない。
// a と c は同時に片付け、b はその間もジョブを動かして、自分の tool cache と TMPDIR に書き込んでいる。
func TestToolCacheConcurrentRunners(t *testing.T) {
	a, b, c := newFixture(t), newFixture(t), newFixture(t)
	for _, f := range []*fixture{a, b, c} {
		f.dirty()
		f.installTool("node/24.1.0/arm64", 10, testNow)
		f.installTool("node/20.0.0/arm64", 10, testNow.Add(-30*24*time.Hour))
		f.target.ToolCache = policy(1<<30, 7*24*time.Hour)
	}
	beforeRoot, beforeWork := tree(t, b.target.Root), tree(t, b.target.Work)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, f := range []*fixture{a, c} {
		wg.Go(func() { errs <- Reset(f.target) })
	}
	var written []string
	wg.Go(func() {
		for i := range 10 {
			rel := fmt.Sprintf("go/1.27.%d/arm64", i)
			b.installTool(rel, 10, testNow)
			b.write(filepath.Join(b.target.Tmp, fmt.Sprintf("build-%d.o", i)))
			written = append(written, fmt.Sprintf("tmp/build-%d.o", i))
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []*fixture{a, c} {
		assertTree(t, f.target.Root, cleanArea)
		assertTree(t, f.toolCacheDir(), toolTree("node/24.1.0/arm64"))
		f.assertOutsideIntact()
	}
	// b は、前からあったもの (期限切れの node/20 も) と、ジョブが書き足したものがそのまま
	wantRoot := slices.Sorted(slices.Values(append(slices.Clone(beforeRoot), written...)))
	assertTree(t, b.target.Root, wantRoot)
	var gos []string
	for i := range 10 {
		gos = append(gos, fmt.Sprintf("go/1.27.%d/arm64", i))
	}
	wantWork := slices.Clone(beforeWork)
	for _, p := range toolTree(gos...) {
		wantWork = append(wantWork, "_tool/"+p)
	}
	assertTree(t, b.target.Work, slices.Sorted(slices.Values(wantWork)))
}

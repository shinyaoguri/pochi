package jobclean

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// fixture は、置き場・ランナーのディレクトリ・領域の外を一時ディレクトリに用意する。
type fixture struct {
	t       testing.TB
	target  Target
	outside string
}

func newFixture(t testing.TB) *fixture {
	t.Helper()
	base := t.TempDir()
	// macOS の一時ディレクトリは /var → /private/var のリンクの下にある。正規化済みのパスにそろえる
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "jobs", "mac-1")
	f := &fixture{
		t: t,
		target: Target{
			Root:     root,
			Home:     filepath.Join(root, "home"),
			Tmp:      filepath.Join(root, "tmp"),
			HomeDirs: []string{"Documents", "Library"},
			Work:     filepath.Join(base, "runners", "mac-1", "_work"),
		},
		outside: filepath.Join(base, "outside"),
	}
	for _, dir := range []string{filepath.Dir(root), filepath.Dir(f.target.Work), f.outside} {
		f.mkdir(dir)
	}
	f.write(filepath.Join(f.outside, "keep.txt"))
	f.mkdir(filepath.Join(f.outside, "dir"))
	f.write(filepath.Join(f.outside, "dir", "keep.txt"))
	return f
}

func (f *fixture) mkdir(path string) {
	f.t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(path string) {
	f.t.Helper()
	f.mkdir(filepath.Dir(path))
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) symlink(target, path string) {
	f.t.Helper()
	f.mkdir(filepath.Dir(path))
	if err := os.Symlink(target, path); err != nil {
		f.t.Fatal(err)
	}
}

// dirty は、前のジョブが残しそうなものを置く。
func (f *fixture) dirty() {
	tg := f.target
	for _, p := range []string{
		filepath.Join(tg.Home, ".gitconfig"),
		filepath.Join(tg.Home, ".local", "bin", "mytool"),
		filepath.Join(tg.Home, ".npm", "_cacache", "index"),
		filepath.Join(tg.Home, "Library", "Caches", "ms-playwright", "chromium"),
		filepath.Join(tg.Home, "Documents", "Processing", "sketch.pde"),
		filepath.Join(tg.Tmp, "build.o"),
		filepath.Join(tg.Root, "stray.txt"),
		filepath.Join(tg.Work, "paper", "paper", "main.tex"),
		filepath.Join(tg.Work, "paper", "paper", "node_modules", "x", "index.js"),
		filepath.Join(tg.Work, "paper", "extra-checkout", "README"),
		filepath.Join(tg.Work, "other", "other", "build", "out.bin"),
		filepath.Join(tg.Work, "stray.txt"),
		// ランナーが管理するもの
		filepath.Join(tg.Work, "_actions", "actions", "checkout", "v4", "action.yml"),
		filepath.Join(tg.Work, "_temp", "_runner_file_commands", "set_env"),
		filepath.Join(tg.Work, "_tool", "node", "22.0.0", "bin", "node"),
		filepath.Join(tg.Work, "_PipelineMapping", "mylab", "paper", "PipelineFolder.json"),
		filepath.Join(tg.Work, "_update", "x"),
	} {
		f.write(p)
	}
}

// tree は dir の下のすべてのパス (dir からの相対。リンクはたどらない) を名前順に返す。無ければ nil。
func tree(t testing.TB, dir string) []string {
	t.Helper()
	var list []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != dir {
			rel, _ := filepath.Rel(dir, path)
			if d.Type()&fs.ModeSymlink != 0 {
				rel += "@"
			} else if d.IsDir() {
				rel += "/"
			}
			list = append(list, rel)
		}
		return nil
	})
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(list)
	return list
}

func assertTree(t testing.TB, dir string, want []string) {
	t.Helper()
	if got := tree(t, dir); !slices.Equal(got, want) {
		t.Errorf("%s の中身:\n got  %q\n want %q", dir, got, want)
	}
}

// cleanArea は、片付けた後の作業領域の中身。
var cleanArea = []string{"home/", "home/Documents/", "home/Library/", "tmp/"}

// managedWork は、片付けた後に残るランナーの管理するもの。
var managedWork = []string{
	"_PipelineMapping/", "_PipelineMapping/mylab/", "_PipelineMapping/mylab/paper/", "_PipelineMapping/mylab/paper/PipelineFolder.json",
	"_actions/", "_actions/actions/", "_actions/actions/checkout/", "_actions/actions/checkout/v4/", "_actions/actions/checkout/v4/action.yml",
	"_temp/", "_temp/_runner_file_commands/", "_temp/_runner_file_commands/set_env",
	"_tool/", "_tool/node/", "_tool/node/22.0.0/", "_tool/node/22.0.0/bin/", "_tool/node/22.0.0/bin/node",
	"_update/", "_update/x",
}

func (f *fixture) assertOutsideIntact() {
	f.t.Helper()
	assertTree(f.t, f.outside, []string{"dir/", "dir/keep.txt", "keep.txt"})
}

func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() || info.Mode().Perm() != want {
		t.Errorf("%s: %s (0%o のディレクトリのはず)", path, info.Mode(), want)
	}
}

func TestResetAfterJob(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.target.Root, cleanArea)
	assertTree(t, f.target.Work, managedWork)
	for _, p := range []string{f.target.Root, f.target.Home, f.target.Tmp,
		filepath.Join(f.target.Home, "Documents"), filepath.Join(f.target.Home, "Library")} {
		assertMode(t, p, DirMode)
	}
	f.assertOutsideIntact()

	// 何度やっても同じ
	if err := Reset(f.target); err != nil {
		t.Fatalf("2 回目: %v", err)
	}
	assertTree(t, f.target.Root, cleanArea)
	assertTree(t, f.target.Work, managedWork)
}

func TestResetBeforeJobKeepsWorkspace(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	f.target.Workspace = filepath.Join(f.target.Work, "paper", "paper")
	before, err := os.Lstat(f.target.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	// ランナーが作ったディレクトリをそのまま使う (開始 hook の作業ディレクトリでもある。消して作り直さない)
	if after, err := os.Lstat(f.target.Workspace); err != nil || !os.SameFile(before, after) {
		t.Errorf("ジョブの作業ディレクトリを作り直した: %v", err)
	}
	assertTree(t, f.target.Root, cleanArea)
	// いまのジョブの作業ディレクトリは、枠だけ残して中身を消す
	want := append([]string{"paper/", "paper/paper/"}, managedWork...)
	sort.Strings(want)
	assertTree(t, f.target.Work, want)
}

func TestResetBeforeJobRecreatesMissingWorkspace(t *testing.T) {
	f := newFixture(t)
	f.mkdir(f.target.Work)
	// ジョブの作業ディレクトリがリンクに差し替わっていても、先には触らずに作り直す
	f.symlink(f.outside, filepath.Join(f.target.Work, "paper", "paper"))
	f.target.Workspace = filepath.Join(f.target.Work, "paper", "paper")
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.target.Work, []string{"paper/", "paper/paper/"})
	f.assertOutsideIntact()
}

func TestResetCreatesMissingArea(t *testing.T) {
	f := newFixture(t)
	// 作業領域が無く、作業ディレクトリもまだ無い (ランナーが最初のジョブで作る)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.target.Root, cleanArea)
	if _, err := os.Lstat(f.target.Work); !os.IsNotExist(err) {
		t.Errorf("作業ディレクトリを作った: %v", err)
	}
}

func TestResetDoesNotFollowSymlinks(t *testing.T) {
	f := newFixture(t)
	tg := f.target
	f.mkdir(tg.Home)
	f.symlink(f.outside, filepath.Join(tg.Home, "linked-dir"))
	f.symlink(filepath.Join(f.outside, "keep.txt"), filepath.Join(tg.Home, ".gitconfig"))
	f.symlink(filepath.Join(f.outside, "dir"), filepath.Join(tg.Home, "Library"))
	f.symlink(f.outside, tg.Tmp)
	f.symlink(f.outside, filepath.Join(tg.Work, "paper"))
	f.symlink("../../../outside", filepath.Join(tg.Work, "relative"))
	if err := Reset(tg); err != nil {
		t.Fatal(err)
	}
	assertTree(t, tg.Root, cleanArea)
	assertTree(t, tg.Work, nil)
	f.assertOutsideIntact()
}

func TestResetReplacesLinkedRootAndWork(t *testing.T) {
	f := newFixture(t)
	// 作業領域の根と作業ディレクトリそのものが、外を指すリンクに差し替わっている
	f.symlink(f.outside, f.target.Root)
	f.symlink(f.outside, f.target.Work)
	if err := Reset(f.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, f.target.Root, cleanArea)
	if _, err := os.Lstat(f.target.Work); !os.IsNotExist(err) {
		t.Errorf("作業ディレクトリのリンクが残った: %v", err)
	}
	f.assertOutsideIntact()
}

func TestResetRestoresPermissions(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root は権限に関係なく読めるので、確かめられない")
	}
	f := newFixture(t)
	tg := f.target
	f.write(filepath.Join(tg.Home, "locked", "deep", "file"))
	f.write(filepath.Join(tg.Work, "repo", "repo", "readonly", "file"))
	for path, mode := range map[string]fs.FileMode{
		filepath.Join(tg.Home, "locked", "deep"):           0o000,
		filepath.Join(tg.Home, "locked"):                   0o100,
		filepath.Join(tg.Work, "repo", "repo", "readonly"): 0o500,
		tg.Root: 0o755,
		tg.Tmp:  0o777,
	} {
		f.mkdir(path)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := Reset(tg); err != nil {
		t.Fatal(err)
	}
	assertTree(t, tg.Root, cleanArea)
	assertTree(t, tg.Work, nil)
	assertMode(t, tg.Root, DirMode)
	assertMode(t, tg.Tmp, DirMode)
}

func TestResetContinuesAfterFailure(t *testing.T) {
	f := newFixture(t)
	f.dirty()
	// ランナーのディレクトリが無い (作業ディレクトリを開けない)。作業領域は片付け終える
	if err := os.RemoveAll(filepath.Dir(f.target.Work)); err != nil {
		t.Fatal(err)
	}
	f.target.Work = filepath.Join(filepath.Dir(f.target.Work)+"-missing", "_work")
	err := Reset(f.target)
	if err == nil || !strings.Contains(err.Error(), "ランナーのディレクトリを開けない") {
		t.Fatalf("誤りにならなかった: %v", err)
	}
	assertTree(t, f.target.Root, cleanArea)
}

func TestResetRejectsMissingJobsDir(t *testing.T) {
	f := newFixture(t)
	if err := os.RemoveAll(filepath.Dir(f.target.Root)); err != nil {
		t.Fatal(err)
	}
	if err := Reset(f.target); err == nil || !strings.Contains(err.Error(), "作業領域の置き場を開けない") {
		t.Fatalf("置き場が無いのに誤りにならなかった: %v", err)
	}
}

func TestValidate(t *testing.T) {
	ok := Target{
		Root: "/var/pochi/jobs/mac-1", Home: "/var/pochi/jobs/mac-1/home", Tmp: "/var/pochi/jobs/mac-1/tmp",
		HomeDirs: []string{"Documents"}, Work: "/var/pochi/runners/mac-1/_work",
		Workspace: "/var/pochi/runners/mac-1/_work/paper/paper",
	}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	withCache := ok
	withCache.ToolCache = &CachePolicy{MaxBytes: DefaultToolCacheMaxBytes, MaxAge: DefaultToolCacheMaxAge, Now: testNow}
	if err := withCache.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Target){
		"相対パス":                func(t *Target) { t.Work = "runners/mac-1/_work" },
		"浅すぎる":                func(t *Target) { t.Work = "/_work" },
		"正規化されていない":           func(t *Target) { t.Root = "/var/pochi/jobs/../jobs/mac-1" },
		"HOME が根の直下でない":       func(t *Target) { t.Home = "/var/pochi/jobs/mac-1/a/home" },
		"HOME と TMPDIR が同じ":   func(t *Target) { t.Tmp = t.Home },
		"HOME に作る名前に区切り":      func(t *Target) { t.HomeDirs = []string{"../x"} },
		"workspace が 1 段":     func(t *Target) { t.Workspace = "/var/pochi/runners/mac-1/_work/paper" },
		"workspace が 3 段":     func(t *Target) { t.Workspace = "/var/pochi/runners/mac-1/_work/a/b/c" },
		"workspace が外":        func(t *Target) { t.Workspace = "/var/pochi/runners/mac-2/_work/paper/paper" },
		"workspace がランナーの管理下": func(t *Target) { t.Workspace = "/var/pochi/runners/mac-1/_work/_temp/x" },
		"キャッシュの容量が負":          func(t *Target) { t.ToolCache = &CachePolicy{MaxBytes: -1, MaxAge: time.Hour, Now: testNow} },
		"キャッシュの期限が負":          func(t *Target) { t.ToolCache = &CachePolicy{MaxBytes: 1, MaxAge: -time.Hour, Now: testNow} },
		"キャッシュの時刻が無い":         func(t *Target) { t.ToolCache = &CachePolicy{MaxBytes: 1, MaxAge: time.Hour} },
	} {
		t.Run(name, func(t *testing.T) {
			tg := ok
			tg.HomeDirs = slices.Clone(ok.HomeDirs)
			mutate(&tg)
			if err := tg.Validate(); err == nil {
				t.Error("誤りにならなかった")
			}
		})
	}
}

// ジョブの実行中に pochi が入れ替わると、開始の片付けと終了の片付けを別の版が行う (docs/decisions/0061)。
// 片付けは自分の印を残さず、前の呼び出しが残したものを当てにしないので、終了の片付けの結果は、開始を誰が片付けたかに依らない。
func TestResetDoesNotDependOnPreviousCall(t *testing.T) {
	// 開始の片付けは、ジョブの作業ディレクトリの枠と、作業領域の初期の形のほかに何も作らない (自分の印を残さない)
	started := newFixture(t)
	started.dirty()
	started.target.Workspace = filepath.Join(started.target.Work, "paper", "paper")
	if err := Reset(started.target); err != nil {
		t.Fatal(err)
	}
	assertTree(t, started.target.Root, cleanArea)
	want := append([]string{"paper/", "paper/paper/"}, managedWork...)
	sort.Strings(want)
	assertTree(t, started.target.Work, want)

	// そのあとジョブが散らかしてから終わる。終了の片付けは、開始の片付けを経ていない木を片付けたのと同じ結果になる
	started.dirty()
	completed := started.target
	completed.Workspace = ""
	if err := Reset(completed); err != nil {
		t.Fatal(err)
	}
	only := newFixture(t)
	only.dirty()
	if err := Reset(only.target); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []func(Target) string{func(t Target) string { return t.Root }, func(t Target) string { return t.Work }} {
		if got, want := tree(t, dir(completed)), tree(t, dir(only.target)); !slices.Equal(got, want) {
			t.Errorf("開始の片付けを経た木と経ていない木で、終了の片付けの結果が違う:\n got  %q\n want %q", got, want)
		}
	}
	started.assertOutsideIntact()
}

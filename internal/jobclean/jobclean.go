// Package jobclean は、ランナー 1 つのジョブの作業領域と作業ディレクトリを、ジョブの前後で初期状態に戻す (docs/decisions/0040)。
//
// job hooks (internal/jobhook の hook.sh) が、ジョブの終了時と、次のジョブの最初のステップの前に、`pochi job-clean` を通して
// Reset を呼ぶ。どちらも同じ処理で、何度呼んでも同じ状態になる。中断した片付けは、次に呼ばれたときに続きから済む。
//
// 消すのは Target が指す木の中だけで、外へは出ない。
//   - 木は os.Root で開く。シンボリックリンクはたどらずリンクそのものを消し、根の外へ出る名前は拒まれる
//   - 別のボリュームの mount 先には降りない (誤りにする)
//
// ジョブのユーザー (_pochirunner) として動く。消すものはすべてそのユーザーの持ち物なので、ジョブが権限を絞ったディレクトリは、
// 権限を戻してから消す。それでも消せないもの (chflags uchg など) は誤りとして返し、ほかのものは消し続ける。
package jobclean

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DirMode は、作り直すディレクトリの権限 (service.Layout.JobAreaDirs と同じ 0700)。
const DirMode fs.FileMode = 0o700

// RunnerManaged は、作業ディレクトリ (`_work`) の直下にある、actions/runner が自分で管理するもの。片付けでは残す。
//   - `_actions`: ジョブの開始時にランナーが丸ごと消して取り直す (ActionManager.PrepareActionsAsync)
//   - `_temp`: ジョブの開始時と終了時にランナーが中身を消す (TempDirectoryManager)。開始 hook の時点では、そのジョブのファイルがある
//   - `_tool` (ToolCacheDir): setup-* の action が使う道具のキャッシュ。ジョブをまたいで残し、Target.ToolCache の上限で回収する
//   - `_PipelineMapping`: リポジトリと作業ディレクトリの対応 (ランナーが読む)
//   - `_update`: ランナーの自己更新の置き場
var RunnerManaged = []string{"_actions", "_temp", "_tool", "_PipelineMapping", "_update"}

// Target は片付ける場所。パスはすべて正規化済みの絶対パスで渡す。
type Target struct {
	// Root はランナーの作業領域の根 (service.JobArea.Root)。親 (作業領域の置き場) はあること。
	// 根の中は Home と Tmp だけにする。
	Root string
	// Home はジョブの HOME (Root の直下)。中身を消し、HomeDirs を作り直す。
	Home string
	// Tmp はジョブの TMPDIR (Root の直下)。中身を消す。
	Tmp string
	// HomeDirs は Home の中に作り直すディレクトリの名前 (Documents・Library)。
	HomeDirs []string
	// Work はランナーの作業ディレクトリ (`<ランナーのディレクトリ>/_work`)。無ければ触らない (ランナーが作る)。
	// 直下の RunnerManaged のほかは消す。
	Work string
	// Workspace は、これから始まるジョブの作業ディレクトリ (GITHUB_WORKSPACE。`Work/<p>/<w>`)。
	// 空でなければ、そのディレクトリと親 (`Work/<p>`) を残して中身を消す。ランナーが開始 hook の前に作ったもので、
	// 消すとステップが作業ディレクトリを失う。空なら `Work/<p>` も丸ごと消す (ランナーが次のジョブで作り直す)。
	Workspace string
	// ToolCache は、作業ディレクトリの中の道具のキャッシュ (`Work/_tool`) を残す上限。nil なら tool cache には触らない。
	ToolCache *CachePolicy
}

// Validate は t のパスの形を確かめる。何も触らない。
func (t Target) Validate() error {
	for _, p := range []string{t.Root, t.Home, t.Tmp, t.Work} {
		if err := checkPath(p); err != nil {
			return err
		}
	}
	if filepath.Dir(t.Home) != t.Root || filepath.Dir(t.Tmp) != t.Root || t.Home == t.Tmp {
		return fmt.Errorf("jobclean: HOME (%s) と TMPDIR (%s) は作業領域 %s の直下の別の名前にする", t.Home, t.Tmp, t.Root)
	}
	for _, name := range t.HomeDirs {
		if !plainName(name) {
			return fmt.Errorf("jobclean: HOME に作るディレクトリの名前 %q は使えない", name)
		}
	}
	if t.Workspace != "" {
		if _, _, err := t.workspaceNames(); err != nil {
			return err
		}
	}
	if t.ToolCache != nil {
		return t.ToolCache.validate()
	}
	return nil
}

// workspaceNames は、Workspace の `Work/<p>/<w>` の p と w を返す。
func (t Target) workspaceNames() (pipeline, workspace string, err error) {
	if err := checkPath(t.Workspace); err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(t.Work, t.Workspace)
	parts := strings.Split(rel, string(filepath.Separator))
	if err != nil || len(parts) != 2 || !plainName(parts[0]) || !plainName(parts[1]) || slices.Contains(RunnerManaged, parts[0]) {
		return "", "", fmt.Errorf("jobclean: ジョブの作業ディレクトリ %s が、作業ディレクトリ %s の 2 段下 (<リポジトリ>/<リポジトリ>) でない", t.Workspace, t.Work)
	}
	return parts[0], parts[1], nil
}

// Stats は、片付けの段ごとの所要時間と件数 (#254)。名前やパスは持たない。
type Stats struct {
	// Area は作業領域 (HOME・TMPDIR) の片付け。
	Area StageStats
	// Work は作業ディレクトリ (`_work`) の片付け (道具のキャッシュを除く)。
	Work StageStats
	// ToolCache は道具のキャッシュ (`_work/_tool`) の回収。Target.ToolCache が nil か、作業ディレクトリが無ければゼロのまま。
	ToolCache StageStats
}

// StageStats は 1 つの段の所要時間と件数。
type StageStats struct {
	// Elapsed は、その段にかかった時間 (壁時計)。
	Elapsed time.Duration
	// Removed は、その段で消した名前 (ファイル・リンク・ディレクトリ) の数。
	Removed int
	// Scanned は、その段で調べた (Lstat した) 名前の延べ数。道具のキャッシュの段だけが数える。
	Scanned int
}

// Reset は t の作業領域と作業ディレクトリを初期状態に戻し、道具のキャッシュを上限に収める。消せないものがあっても、ほかのものは消し続け、最後にまとめて誤りを返す。
func Reset(t Target) error {
	_, err := ResetWithStats(t)
	return err
}

// ResetWithStats は Reset と同じことをして、段ごとの所要時間と件数も返す。誤りがあっても、それまでに測れた分を返す。
func ResetWithStats(t Target) (Stats, error) {
	var s Stats
	if err := t.Validate(); err != nil {
		return s, err
	}
	var errs []error
	if err := resetArea(t, &s.Area); err != nil {
		errs = append(errs, err)
	}
	if err := resetWork(t, &s); err != nil {
		errs = append(errs, err)
	}
	return s, errors.Join(errs...)
}

// resetArea は作業領域 (Root) を、空の Home (と HomeDirs) と空の Tmp だけにする。
func resetArea(t Target, s *StageStats) error {
	start := time.Now()
	c := cleaner{}
	defer func() { *s = StageStats{Elapsed: time.Since(start), Removed: c.removed} }()
	parent, err := os.OpenRoot(filepath.Dir(t.Root))
	if err != nil {
		return fmt.Errorf("jobclean: 作業領域の置き場を開けない: %w", err)
	}
	defer parent.Close()
	area, err := c.ensureDir(parent, filepath.Dir(t.Root), filepath.Base(t.Root))
	if err != nil {
		return err
	}
	defer area.Close()
	c.dev, c.devOK = rootDevice(area)

	home, tmp := filepath.Base(t.Home), filepath.Base(t.Tmp)
	c.emptyExcept(area, t.Root, func(name string) bool { return name == home || name == tmp })
	for _, name := range []string{home, tmp} {
		sub, err := c.ensureDir(area, t.Root, name)
		if err != nil {
			continue
		}
		c.emptyExcept(sub, filepath.Join(t.Root, name), nil)
		if name == home {
			for _, d := range t.HomeDirs {
				if dir, err := c.ensureDir(sub, t.Home, d); err == nil {
					dir.Close()
				}
			}
		}
		sub.Close()
	}
	return errors.Join(c.errs...)
}

// resetWork は作業ディレクトリ (Work) の、ランナーが管理するもの (と、あれば Workspace の枠) のほかを消す。
// s の Work と ToolCache に、それぞれの段の所要時間と件数を入れる。
func resetWork(t Target, s *Stats) error {
	start := time.Now()
	c := cleaner{}
	// 道具のキャッシュの段は中で測るので、その分を引く
	defer func() {
		s.Work = StageStats{Elapsed: time.Since(start) - s.ToolCache.Elapsed, Removed: c.removed - s.ToolCache.Removed}
	}()
	runnerDir, err := os.OpenRoot(filepath.Dir(t.Work))
	if err != nil {
		return fmt.Errorf("jobclean: ランナーのディレクトリを開けない: %w", err)
	}
	defer runnerDir.Close()
	base := filepath.Base(t.Work)
	info, err := runnerDir.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("jobclean: 作業ディレクトリ %s を調べられない: %w", t.Work, err)
	}
	c.dev, c.devOK = rootDevice(runnerDir)
	if !info.IsDir() {
		// ジョブが作業ディレクトリをリンクやファイルに差し替えた跡。リンクの先には触らず、名前だけ消す (ランナーが作り直す)
		c.remove(runnerDir, filepath.Dir(t.Work), base)
		return errors.Join(c.errs...)
	}
	work, err := runnerDir.OpenRoot(base)
	if err != nil {
		return fmt.Errorf("jobclean: 作業ディレクトリ %s を開けない: %w", t.Work, err)
	}
	defer work.Close()

	pipeline, workspace := "", ""
	if t.Workspace != "" {
		pipeline, workspace, _ = t.workspaceNames() // Validate が確かめてある
	}
	c.emptyExcept(work, t.Work, func(name string) bool {
		return slices.Contains(RunnerManaged, name) || (pipeline != "" && name == pipeline)
	})
	if pipeline != "" {
		dir := filepath.Join(t.Work, pipeline)
		if p, err := c.ensureDir(work, t.Work, pipeline); err == nil {
			c.emptyExcept(p, dir, func(name string) bool { return name == workspace })
			if w, err := c.ensureDir(p, dir, workspace); err == nil {
				c.emptyExcept(w, t.Workspace, nil)
				w.Close()
			}
			p.Close()
		}
	}
	if t.ToolCache != nil {
		cacheStart, removed := time.Now(), c.removed
		c.pruneToolCache(work, t.Work, *t.ToolCache)
		s.ToolCache = StageStats{Elapsed: time.Since(cacheStart), Removed: c.removed - removed, Scanned: c.scanned}
	}
	return errors.Join(c.errs...)
}

// cleaner は 1 つの木を片付ける間の、誤りと、木のボリューム (デバイス番号) を持つ。
type cleaner struct {
	errs  []error
	dev   uint64
	devOK bool
	// removed は消した名前の数、scanned は道具のキャッシュの中で調べた名前の延べ数 (Stats に写す)。
	removed int
	scanned int
}

func (c *cleaner) fail(err error) {
	c.errs = append(c.errs, err)
}

// ensureDir は、r の中の name を、ジョブのユーザーだけが入れるディレクトリにして開く。
// 無ければ作る。ディレクトリでないもの (リンク・ファイル) は、名前だけ消してから作る。dir は表示に使う r のパス。
func (c *cleaner) ensureDir(r *os.Root, dir, name string) (*os.Root, error) {
	path := filepath.Join(dir, name)
	info, err := r.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, c.failed(fmt.Errorf("jobclean: %s を調べられない: %w", path, err))
	case info.IsDir():
		if err := c.checkDevice(info, path); err != nil {
			return nil, err
		}
	default:
		if err := r.Remove(name); err != nil {
			return nil, c.failed(fmt.Errorf("jobclean: ディレクトリでない %s を消せない: %w", path, err))
		}
		c.removed++
		err = fs.ErrNotExist
	}
	if errors.Is(err, fs.ErrNotExist) {
		if err := r.Mkdir(name, DirMode); err != nil {
			return nil, c.failed(fmt.Errorf("jobclean: %s を作れない: %w", path, err))
		}
	}
	// umask に削られた分と、ジョブが変えた分を戻す
	if err := r.Chmod(name, DirMode); err != nil {
		return nil, c.failed(fmt.Errorf("jobclean: %s の権限を戻せない: %w", path, err))
	}
	sub, err := r.OpenRoot(name)
	if err != nil {
		return nil, c.failed(fmt.Errorf("jobclean: %s を開けない: %w", path, err))
	}
	return sub, nil
}

func (c *cleaner) failed(err error) error {
	c.fail(err)
	return err
}

// emptyExcept は、r の直下のうち keep が true を返さないものを消す。dir は表示に使う r のパス。
func (c *cleaner) emptyExcept(r *os.Root, dir string, keep func(name string) bool) {
	f, err := r.Open(".")
	if err != nil {
		c.fail(fmt.Errorf("jobclean: %s を読めない: %w", dir, err))
		return
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		c.fail(fmt.Errorf("jobclean: %s を読めない: %w", dir, err))
		return
	}
	for _, name := range names {
		if keep == nil || !keep(name) {
			c.remove(r, dir, name)
		}
	}
}

// remove は r の中の name を消す。ディレクトリなら中から消す。リンクはたどらない。消せた (もう無い) なら true。
func (c *cleaner) remove(r *os.Root, dir, name string) bool {
	path := filepath.Join(dir, name)
	info, err := r.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		c.fail(fmt.Errorf("jobclean: %s を調べられない: %w", path, err))
		return false
	}
	if info.IsDir() {
		if err := c.checkDevice(info, path); err != nil {
			return false
		}
		// 読めない・入れないよう絞ったディレクトリも消せるよう、先に権限を戻す。戻せなくても、開けるかどうかで分かる
		if info.Mode().Perm()&0o700 != 0o700 {
			_ = r.Chmod(name, DirMode)
		}
		sub, err := r.OpenRoot(name)
		if err != nil {
			c.fail(fmt.Errorf("jobclean: %s を開けない: %w", path, err))
			return false
		}
		c.emptyExcept(sub, path, nil)
		sub.Close()
	}
	if err := r.Remove(name); err != nil {
		c.fail(fmt.Errorf("jobclean: %s を消せない: %w", path, err))
		return false
	}
	c.removed++
	return true
}

// checkDevice は、ディレクトリ info が木と同じボリュームにあるかを確かめる。別のボリューム (mount 先) なら降りない。
func (c *cleaner) checkDevice(info fs.FileInfo, path string) error {
	if !c.devOK {
		return nil
	}
	if dev, ok := deviceOf(info); ok && dev != c.dev {
		return c.failed(fmt.Errorf("jobclean: %s は別のボリュームの mount 先なので、中を消さない (外してから片付け直す)", path))
	}
	return nil
}

// rootDevice は r の根のボリュームを返す。
func rootDevice(r *os.Root) (uint64, bool) {
	info, err := r.Lstat(".")
	if err != nil {
		return 0, false
	}
	return deviceOf(info)
}

func checkPath(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.Count(p, string(filepath.Separator)) < 2 {
		return fmt.Errorf("jobclean: %q は根から 2 段以上深い、正規化済みの絶対パスでない", p)
	}
	return nil
}

// plainName は、name が 1 段のふつうの名前 (区切り・`.`・`..` を含まない) かを返す。
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, filepath.Separator)
}

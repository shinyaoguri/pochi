package jobclean

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ToolCacheDir は、作業ディレクトリ (`_work`) の直下の、道具のキャッシュ (tool cache) の名前。
// actions/runner は、環境変数 RUNNER_TOOL_CACHE が無ければここを使い、setup-* の action が版ごとに道具を入れる。
const ToolCacheDir = "_tool"

// completeSuffix は、tool cache に入れ終わった印の名前の末尾。actions/toolkit の tool-cache は、
// `<tool>/<version>/<arch>/` を入れ終えてから `<tool>/<version>/<arch>.complete` を作り、印のあるものだけを使う。
const completeSuffix = ".complete"

// 道具のキャッシュの上限の既定値 (docs/decisions/0040)。ランナー 1 つあたり。
const (
	// DefaultToolCacheMaxBytes は容量の上限。Node・Go が 1 つ 200〜300 MB なので、ふつうは期限で入れ替わる。暴走の歯止め。
	DefaultToolCacheMaxBytes int64 = 5 << 30
	// DefaultToolCacheMaxAge は、入れてから残す長さ。使っていても過ぎたら消し、版の範囲指定 (`node-version: 24`) が
	// 古いパッチに留まり続けないようにする。
	DefaultToolCacheMaxAge = 7 * 24 * time.Hour
)

// CachePolicy は、道具のキャッシュを残す上限。
type CachePolicy struct {
	// MaxBytes は容量の上限 (ファイルの大きさの和)。超えていれば、入れた時刻の古いものから、上限以下になるまで消す。
	MaxBytes int64
	// MaxAge は、入れてから残す長さ。これを過ぎたもの (ちょうどは残す) を消す。
	MaxAge time.Duration
	// Now は、期限を判断する時刻。
	Now time.Time
}

// DefaultToolCache は、既定の上限で、now を基準に判断する CachePolicy を返す。
func DefaultToolCache(now time.Time) CachePolicy {
	return CachePolicy{MaxBytes: DefaultToolCacheMaxBytes, MaxAge: DefaultToolCacheMaxAge, Now: now}
}

func (p CachePolicy) validate() error {
	if p.MaxBytes < 0 || p.MaxAge < 0 || p.Now.IsZero() {
		return fmt.Errorf("jobclean: 道具のキャッシュの上限 (容量 %d・期限 %s・時刻 %s) が正しくない", p.MaxBytes, p.MaxAge, p.Now)
	}
	return nil
}

// toolEntry は、tool cache の回収の単位: `<tool>/<version>/<arch>` と、その印。
type toolEntry struct {
	// rel は tool cache の中の `<tool>/<version>/<arch>`。
	rel       string
	installed time.Time
	size      int64
}

// pruneToolCache は、作業ディレクトリ work の中の tool cache を、p の上限に収める (docs/decisions/0040)。
//   - 書式に合わないもの (印の無い入れかけ・ディレクトリの無い印・各段のファイルやリンク) を消す
//   - 期限を過ぎたものを消す
//   - 容量を超えていれば、入れた時刻の古いものから消す
//   - 空になった `<version>`・`<tool>` を消す
//
// 呼ぶのは hook の時点 (そのランナーのジョブがステップを動かしていない) で、入れかけのものは誰も入れていない。
func (c *cleaner) pruneToolCache(work *os.Root, workPath string, p CachePolicy) {
	dir := filepath.Join(workPath, ToolCacheDir)
	cache, err := c.ensureDir(work, workPath, ToolCacheDir)
	if err != nil {
		return
	}
	defer cache.Close()

	var entries []toolEntry
	for _, tool := range c.subdirs(cache, dir, ".") {
		for _, version := range c.subdirs(cache, dir, tool) {
			entries = append(entries, c.toolEntries(cache, dir, path.Join(tool, version))...)
		}
	}

	var kept []toolEntry
	var total int64
	for _, e := range entries {
		if p.Now.Sub(e.installed) > p.MaxAge {
			c.removeEntry(cache, dir, e)
			continue
		}
		kept = append(kept, e)
		total += e.size
	}
	// 古い順 (同じなら名前順) に、上限以下になるまで消す
	slices.SortFunc(kept, func(a, b toolEntry) int {
		return cmp.Or(a.installed.Compare(b.installed), strings.Compare(a.rel, b.rel))
	})
	for _, e := range kept {
		if total <= p.MaxBytes {
			break
		}
		if c.removeEntry(cache, dir, e) {
			total -= e.size
		}
	}

	// 空になった <version> と <tool> を消す
	for _, tool := range c.subdirs(cache, dir, ".") {
		for _, version := range c.subdirs(cache, dir, tool) {
			c.removeIfEmpty(cache, dir, path.Join(tool, version))
		}
		c.removeIfEmpty(cache, dir, tool)
	}
}

// subdirs は、r の中の rel の直下のディレクトリの名前を返す。ディレクトリでないもの (ファイル・リンク) は消す。
// 別のボリュームの mount 先は誤りにして返さない。
func (c *cleaner) subdirs(r *os.Root, dir, rel string) []string {
	names, ok := c.readNames(r, filepath.Join(dir, rel), rel)
	if !ok {
		return nil
	}
	var dirs []string
	for _, name := range names {
		child := path.Join(rel, name)
		c.scanned++
		info, err := r.Lstat(child)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			c.fail(fmt.Errorf("jobclean: %s を調べられない: %w", filepath.Join(dir, child), err))
			continue
		}
		if !info.IsDir() {
			c.remove(r, dir, child)
			continue
		}
		if c.checkDevice(info, filepath.Join(dir, child)) != nil {
			continue
		}
		dirs = append(dirs, name)
	}
	return dirs
}

// toolEntries は、`<tool>/<version>` (rel) の中から、印のそろった `<arch>` を返す。印の無い `<arch>`・ディレクトリの無い印・
// 知らないものは消す。
func (c *cleaner) toolEntries(r *os.Root, dir, rel string) []toolEntry {
	names, ok := c.readNames(r, filepath.Join(dir, rel), rel)
	if !ok {
		return nil
	}
	infos := map[string]fs.FileInfo{}
	for _, name := range names {
		c.scanned++
		info, err := r.Lstat(path.Join(rel, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			c.fail(fmt.Errorf("jobclean: %s を調べられない: %w", filepath.Join(dir, rel, name), err))
			continue
		}
		infos[name] = info
	}
	isMarker := func(name string) bool {
		info := infos[name]
		return info != nil && info.Mode().IsRegular()
	}
	var entries []toolEntry
	for _, name := range names {
		info := infos[name]
		if info == nil {
			continue
		}
		child := path.Join(rel, name)
		switch {
		case info.IsDir() && isMarker(name+completeSuffix):
			size, ok := c.treeSize(r, dir, child, info)
			if !ok {
				continue
			}
			marker := infos[name+completeSuffix]
			entries = append(entries, toolEntry{rel: child, installed: marker.ModTime(), size: size + marker.Size()})
		case info.Mode().IsRegular() && strings.HasSuffix(name, completeSuffix) &&
			infos[strings.TrimSuffix(name, completeSuffix)] != nil && infos[strings.TrimSuffix(name, completeSuffix)].IsDir():
			// 印。対になる <arch> と一緒に扱う
		default:
			// 入れかけ (印が無い)・ディレクトリの無い印・リンク・知らないファイル
			c.remove(r, dir, child)
		}
	}
	return entries
}

// treeSize は、r の中のディレクトリ rel (info はその Lstat) の中のファイルの大きさの和を返す。リンクはたどらず、リンクそのものの大きさを数える。
// 別のボリュームの mount 先があれば誤りにして false を返す (その単位は回収の対象から外す)。
func (c *cleaner) treeSize(r *os.Root, dir, rel string, info fs.FileInfo) (int64, bool) {
	if c.checkDevice(info, filepath.Join(dir, rel)) != nil {
		return 0, false
	}
	var size int64
	ok := true
	err := fs.WalkDir(r.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != rel {
			c.scanned++ // rel そのものは toolEntries が数えた
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			if c.checkDevice(fi, filepath.Join(dir, p)) != nil {
				ok = false
				return fs.SkipAll
			}
			return nil
		}
		size += fi.Size()
		return nil
	})
	if err != nil {
		c.fail(fmt.Errorf("jobclean: %s の大きさを調べられない: %w", filepath.Join(dir, rel), err))
		return 0, false
	}
	return size, ok
}

// removeEntry は e (<arch> と印) を消す。消せたら true。印を先に消し、途中で止まっても入れかけとして次に消えるようにする。
func (c *cleaner) removeEntry(r *os.Root, dir string, e toolEntry) bool {
	return c.remove(r, dir, e.rel+completeSuffix) && c.remove(r, dir, e.rel)
}

// removeIfEmpty は、r の中のディレクトリ rel が空なら消す。
func (c *cleaner) removeIfEmpty(r *os.Root, dir, rel string) {
	names, ok := c.readNames(r, filepath.Join(dir, rel), rel)
	if !ok || len(names) > 0 {
		return
	}
	switch err := r.Remove(rel); {
	case err == nil:
		c.removed++
	case !errors.Is(err, fs.ErrNotExist):
		c.fail(fmt.Errorf("jobclean: 空の %s を消せない: %w", filepath.Join(dir, rel), err))
	}
}

// readNames は、r の中のディレクトリ rel の直下の名前を返す。display は表示に使うパス。
func (c *cleaner) readNames(r *os.Root, display, rel string) ([]string, bool) {
	f, err := r.Open(rel)
	if err != nil {
		c.fail(fmt.Errorf("jobclean: %s を読めない: %w", display, err))
		return nil, false
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		c.fail(fmt.Errorf("jobclean: %s を読めない: %w", display, err))
		return nil, false
	}
	slices.Sort(names)
	return names, true
}

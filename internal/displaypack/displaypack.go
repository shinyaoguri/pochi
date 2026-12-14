// Package displaypack は、設定リポジトリの display/ が標準 renderer のパックの書式 (docs/design/character-pack.md) に
// 沿っているかを検査する。
//
// 呼ぶのは `pochi validate` だけ。エージェントは display/ を解釈しない (docs/decisions/0012) ので、同期の検査
// (internal/config の Load) にはつながない。パックの誤りで、ランナーの構成の反映を止めないため (docs/decisions/0030)。
//
// 書式の正本は schema/display/v1/ の JSON Schema。ここではそれと同じ構造の検査に加えて、スキーマでは表せないもの
// (知らないキー・参照する画像や Aseprite の書き出しがあるか・フレームの数と画像の大きさが合うか) を見る。
// レイヤーの with は、use が標準 renderer のプラグインのときだけ、そのプラグインの書き方 (renderer/plugins/<id>/with.schema.json) で見る。
// lottie が参照する Lottie の JSON の中身も見る (plugins.go・lottie.go)。
package displaypack

import (
	"errors"
	"fmt"
	"image/png"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
)

const (
	displayFile   = "display.json"
	charactersDir = "characters"
	scenesDir     = "scenes"
	characterFile = "character.json"
	sceneFile     = "scene.json"
)

// Result は検査の結果。
type Result struct {
	// Problems は直すべき問題。
	Problems config.Problems
	// Notes は、誤りとは言い切れないが、意図と違うかもしれないこと。
	Notes config.Problems
}

// Check は設定リポジトリ 1 リビジョン分 (fsys の直下が設定リポジトリの直下) の display/ を検査する。
//
// display/ が無ければ何も見ない。display/ のシンボリックリンクや秘密情報は config.Load が見るので、ここでは指摘しない。
// error は読み込みの失敗。
func Check(fsys fs.FS) (Result, error) {
	k := &packChecker{fsys: fsys, files: map[string]bool{}, found: map[string]bool{},
		atlases: map[string]*atlas{}, images: map[string]*imageSize{}, lotties: map[string]*lottieDoc{}}
	info, err := fs.Lstat(fsys, config.DisplayDir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return k.result, nil
	}
	if err != nil {
		return k.result, err
	}
	// ファイルの有無は、名前の一覧と突き合わせて調べる。開いて確かめると、大文字と小文字を区別しない macOS と、
	// 区別する Linux (CI) で結果が変わる
	err = fs.WalkDir(fsys, config.DisplayDir, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			k.files[name] = true
		}
		return err
	})
	if err != nil {
		return k.result, err
	}
	if err := k.checkAll(); err != nil {
		return k.result, err
	}
	return k.result, nil
}

// packChecker は display/ 全体の検査の途中経過を持つ。
type packChecker struct {
	fsys   fs.FS
	files  map[string]bool // display/ の下の通常のファイル (設定リポジトリの直下からのパス)
	found  map[string]bool // display/ にあるパック (characters/<名前> か scenes/<名前>)
	result Result

	// 同じファイルを何度も参照するので、読んだ結果を覚える。読めないファイルの問題は 1 度だけ出す
	atlases map[string]*atlas
	images  map[string]*imageSize
	lotties map[string]*lottieDoc
}

func (k *packChecker) checkAll() error {
	kinds := []struct {
		dir, file string
		check     func(*checker, *node)
	}{
		{charactersDir, characterFile, (*checker).character},
		{scenesDir, sceneFile, (*checker).scene},
	}
	// lottie が Lottie の JSON を探すのに、display.json より先にパックの一覧が要る
	for _, kind := range kinds {
		for _, name := range k.packNames(kind.dir) {
			k.found[path.Join(kind.dir, name)] = true
		}
	}

	var packs []packRef
	hasDisplay := k.files[path.Join(config.DisplayDir, displayFile)]
	if hasDisplay {
		c, err := k.checkJSON(path.Join(config.DisplayDir, displayFile), (*checker).display)
		if err != nil {
			return err
		}
		packs = c.packs
	}

	for _, kind := range kinds {
		for _, name := range k.packNames(kind.dir) {
			dir := path.Join(config.DisplayDir, kind.dir, name)
			if !namePattern.MatchString(name) {
				k.problem(config.Problem{File: dir, Message: fmt.Sprintf("パックの名前に使えません。display.json から指せない名前です (%s)", nameRule)})
			}
			file := path.Join(dir, kind.file)
			if !k.files[file] {
				k.problem(config.Problem{File: file, Message: "ファイルがありません" + k.caseHint(file)})
				continue
			}
			if _, err := k.checkJSON(file, kind.check); err != nil {
				return err
			}
		}
	}

	k.notePacks(hasDisplay, packs)
	return nil
}

// packNames は、display/<dir>/ の下の、ファイルの入っているディレクトリの名前を並べる (. で始まるものは除く)。
func (k *packChecker) packNames(dir string) []string {
	var names []string
	for file := range k.files {
		rest, ok := strings.CutPrefix(file, path.Join(config.DisplayDir, dir)+"/")
		if !ok {
			continue
		}
		name, _, isDir := strings.Cut(rest, "/")
		if isDir && !strings.HasPrefix(name, ".") && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// notePacks は、display.json とパックの食い違いのうち、renderer が別のもので描き続けるので誤りにしないものを知らせる。
//
// 同梱の標準素材の名前は renderer ごとに違い、監視側は知らない。display/ に無い名前が、同梱の素材を指しているのか、
// 綴りの間違いなのかは見分けられない (docs/decisions/0030)。
func (k *packChecker) notePacks(hasDisplay bool, packs []packRef) {
	file := path.Join(config.DisplayDir, displayFile)
	if !hasDisplay && len(k.found) > 0 {
		k.result.Notes = append(k.result.Notes, config.Problem{File: file,
			Message: "ファイルが無いので、display/ のパックは使われません (同梱の標準素材で描きます)" + k.caseHint(file)})
	}
	noted := map[string]bool{}
	for _, p := range packs {
		dir := path.Join(p.dir, p.name)
		if k.found[dir] || noted[dir] {
			continue
		}
		noted[dir] = true // 同じ名前は 1 度だけ知らせる
		k.result.Notes = append(k.result.Notes, config.Problem{File: file, Line: p.line, Field: p.field,
			Message: fmt.Sprintf("display/%s は無いので、renderer に同梱の %q を使います (同梱にも無ければ標準のもの)", dir, p.name)})
	}
}

func (k *packChecker) problem(p config.Problem) { k.result.Problems = append(k.result.Problems, p) }

// checkJSON は JSON のファイル 1 つを読んで check に渡し、続けて、そこから参照されるファイルを調べる。
func (k *packChecker) checkJSON(file string, check func(*checker, *node)) (*checker, error) {
	c := &checker{file: file}
	data, err := fs.ReadFile(k.fsys, file)
	if err != nil {
		return nil, err
	}
	root, perr := parseJSON(data)
	if perr != nil {
		c.add(perr.line, "", "%s", perr.msg)
	} else {
		check(c, root)
	}
	for _, a := range c.animations {
		if err := k.checkAnimation(c, path.Dir(file), a); err != nil {
			return nil, err
		}
	}
	for _, r := range c.lotties {
		if err := k.checkLottieRef(c, r); err != nil {
			return nil, err
		}
	}
	// 書かれた順に並べる
	sort.SliceStable(c.problems, func(i, j int) bool { return c.problems[i].Line < c.problems[j].Line })
	k.result.Problems = append(k.result.Problems, c.problems...)
	return c, nil
}

// caseHint は、大文字と小文字だけが違うファイルがあれば、そのことを伝える文を返す。
func (k *packChecker) caseHint(file string) string {
	for other := range k.files {
		if other != file && strings.EqualFold(other, file) {
			return fmt.Sprintf(" (大文字と小文字の違う %s があります)", other)
		}
	}
	return ""
}

// checkAnimation は、アニメーションが参照するファイルを調べる。dir はパックのディレクトリ。
func (k *packChecker) checkAnimation(c *checker, dir string, a animation) error {
	if a.atlas != "" {
		return k.checkAtlasRef(c, dir, a)
	}
	file := path.Join(dir, a.image)
	if !k.files[file] {
		c.add(a.line, join(a.field, "image"), "%s がありません%s", file, k.caseHint(file))
		return nil
	}
	size, err := k.imageSize(file)
	if err != nil || size == nil {
		return err
	}
	// 標準 renderer は、幅を frames で割って (端数は切り捨て) 1 フレームの幅にする (renderer/runtime/anim.js の stripFrames)。
	// 割り切れないと切り出す位置が 1 フレームごとにずれ、frames が幅より大きいと何も描かれない
	if size.width%a.frames != 0 {
		c.add(a.line, join(a.field, "frames"), "%s の幅 %d を %d 枚に等分できません (横一列に、同じ幅のフレームを隙間なく並べてください)", file, size.width, a.frames)
	}
	return nil
}

func (k *packChecker) checkAtlasRef(c *checker, dir string, a animation) error {
	file := path.Join(dir, a.atlas)
	if !k.files[file] {
		c.add(a.line, join(a.field, "atlas"), "%s がありません%s", file, k.caseHint(file))
		return nil
	}
	at, err := k.atlas(dir, file)
	if err != nil || at == nil || a.tag == nil {
		return err
	}
	// 同じ名前のタグが複数あれば、標準 renderer は先のものを使う
	i := slices.IndexFunc(at.tags, func(t tag) bool { return t.name == *a.tag })
	if i < 0 {
		names := make([]string, len(at.tags))
		for i, t := range at.tags {
			names[i] = t.name
		}
		have := "タグが 1 つもありません。書き出すときにタグを含めてください"
		if len(names) > 0 {
			have = "あるのは " + strings.Join(names, "・")
		}
		c.add(a.line, join(a.field, "tag"), "%s にタグ %q がありません (%s)", file, *a.tag, have)
		return nil
	}
	if t := at.tags[i]; !t.inRange(at.frames) {
		c.add(a.line, join(a.field, "tag"), "%s のタグ %q の範囲 (from・to) が、フレームの数 (%d) と合いません。書き出し直してください", file, *a.tag, at.frames)
	}
	return nil
}

// imageSize は PNG の大きさ。
type imageSize struct{ width, height int }

// imageSize は PNG のヘッダーを読む。PNG として読めなければ問題にして nil を返す。
func (k *packChecker) imageSize(file string) (*imageSize, error) {
	if size, ok := k.images[file]; ok {
		return size, nil
	}
	f, err := k.fsys.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	k.images[file] = nil
	header, err := png.DecodeConfig(f)
	if err != nil {
		k.problem(config.Problem{File: file, Message: fmt.Sprintf("PNG として読めません: %v", err)})
		return nil, nil
	}
	k.images[file] = &imageSize{header.Width, header.Height}
	return k.images[file], nil
}

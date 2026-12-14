package displaypack

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
)

// lottie プラグインが参照する Lottie の JSON の検査。renderer/plugins/lottie/params.js の inspectLottie と segmentOf を写したもの。
// 同じ例 (renderer/test/plugin-cases/lottie-files.json) を、ここと renderer/test/plugin-cases.test.js が読む。

// maxLottieProblems は、Lottie の JSON 1 つについて並べる問題の上限 (params.js の MAX_PROBLEMS)。
const maxLottieProblems = 20

// embeddedImagePattern は、素材として受け付ける埋め込みの形 (params.js の EMBEDDED_IMAGE_RE)。
var embeddedImagePattern = regexp.MustCompile(`^data:image/(png|jpeg|webp);base64,`)

// lottieDoc は、問題の無かった Lottie の JSON。
type lottieDoc struct {
	root   *object
	ip, op float64
}

// checkLottieRef は、lottie の再生の宣言が指す Lottie の JSON を調べる。
//
// パックが display/ に無ければ見ない。renderer に同梱の素材を指しているのかもしれない (notePacks が知らせる)。
func (k *packChecker) checkLottieRef(c *checker, r lottieRef) error {
	if !k.found[path.Join(charactersDir, r.pack)] {
		return nil
	}
	file := path.Join(config.DisplayDir, charactersDir, r.pack, r.file)
	if !k.files[file] {
		c.add(r.line, join(r.field, "file"), "%s がありません%s", file, k.caseHint(file))
		return nil
	}
	doc, err := k.lottie(file)
	if err != nil || doc == nil || r.mark == nil {
		return err
	}
	if msg := doc.segment(*r.mark); msg != "" {
		c.add(r.mline, join(r.field, "marker"), "%s %s", file, msg)
	}
	return nil
}

// lottie は Lottie の JSON を読んで検査する。問題があれば k に足して nil を返す。同じファイルは 1 度だけ読む。
func (k *packChecker) lottie(file string) (*lottieDoc, error) {
	if doc, ok := k.lotties[file]; ok {
		return doc, nil
	}
	k.lotties[file] = nil
	data, err := fs.ReadFile(k.fsys, file)
	if err != nil {
		return nil, err
	}
	root, perr := parseJSON(data)
	if perr != nil {
		k.problem(config.Problem{File: file, Line: perr.line, Message: perr.msg})
		return nil, nil
	}
	problems := inspectLottie(file, root)
	if len(problems) > 0 {
		k.result.Problems = append(k.result.Problems, problems...)
		return nil, nil
	}
	o := root.v.(*object)
	doc := &lottieDoc{root: o, ip: o.members["ip"].v.(float64), op: o.members["op"].v.(float64)}
	k.lotties[file] = doc
	return doc, nil
}

// inspectLottie は、標準 renderer が描けない Lottie の JSON の問題を返す。描けるだけの構造に加えて、宣言のままでなくなるもの (式) と、
// 外へ取りにいくもの (埋め込みでない素材・フォントのファイル) を問題にする。項目は params.js と同じ書き方の JSON の場所。
func inspectLottie(file string, root *node) config.Problems {
	var problems config.Problems
	add := func(n *node, field, format string, args ...any) {
		problems = append(problems, config.Problem{File: file, Line: n.line, Field: field, Message: fmt.Sprintf(format, args...)})
	}
	o, ok := root.v.(*object)
	if !ok {
		add(root, "", "Lottie の JSON (オブジェクト) ではありません")
		return problems
	}
	// at はキーの行 (無ければオブジェクトの行)
	at := func(key string) *node {
		if n, ok := o.members[key]; ok {
			return n
		}
		return root
	}
	positive := func(key string) bool {
		f, ok := number(o.members[key])
		return ok && f > 0
	}
	if !positive("fr") {
		add(at("fr"), "fr", "正の数 (1 秒あたりのフレーム数) が要ります")
	}
	ip, ipOK := number(o.members["ip"])
	op, opOK := number(o.members["op"])
	if !ipOK || !opOK || op <= ip {
		add(at("op"), "ip・op", "ip < op の数が要ります")
	}
	for _, key := range []string{"w", "h"} {
		if !positive(key) {
			add(at(key), key, "正の数 (合成の大きさ) が要ります")
		}
	}
	if n := o.members["layers"]; n == nil || !isList(n) {
		add(at("layers"), "layers", "配列が要ります")
	}
	if n, ok := o.members["assets"]; ok {
		assets, ok := n.v.([]*node)
		if !ok {
			add(n, "assets", "配列で書いてください")
		}
		for i, a := range assets {
			// p を持つのは画像・音などのファイルの素材。e が 1 なら p はそのまま読まれ、そうでなければ u + p の URL を取りにいく
			if asset, ok := a.v.(*object); ok && asset.members["p"] != nil && !isEmbedded(asset) {
				add(a, index("assets", i), "素材は PNG・JPEG・WebP の画像をファイルに埋め込んでください (外のファイルや URL は読みません)")
			}
		}
	}
	if fonts, ok := o.members["fonts"]; ok {
		if fo, ok := fonts.v.(*object); ok && fo.members["list"] != nil {
			list, _ := fo.members["list"].v.([]*node)
			for i, f := range list {
				font, ok := f.v.(*object)
				if !ok || font.members["fPath"] == nil {
					continue
				}
				if s, ok := font.members["fPath"].v.(string); ok && s != "" {
					add(font.members["fPath"], index("fonts.list", i)+".fPath", "フォントのファイルは読みません (fPath を空にし、文字はグリフ (chars) で書き出してください)")
				}
			}
		}
	}
	problems = append(problems, findExpressions(file, root, maxLottieProblems-len(problems))...)
	if len(problems) > maxLottieProblems {
		problems = problems[:maxLottieProblems]
	}
	return problems
}

func isList(n *node) bool {
	_, ok := n.v.([]*node)
	return ok
}

// isEmbedded は、素材がファイルに埋め込まれた画像かを返す。
func isEmbedded(asset *object) bool {
	embedded := false
	if e := asset.members["e"]; e != nil {
		embedded = e.v == 1.0 || e.v == true
	}
	p, ok := asset.members["p"].v.(string)
	return embedded && ok && embeddedImagePattern.MatchString(p)
}

// findExpressions は、式 (プロパティの x に書いた文字列) の場所を、深さ優先でキーの書かれた順に limit 件まで返す。
// 同梱の lottie_light は式を評価しないので、黙って別の動きになる。データの x (分割した位置の x 成分など) は
// オブジェクトなので、文字列だけを見る。
// params.js の findExpressions と同じ順だが、JS はオブジェクトの整数に見えるキー ("0" など) を先に並べるので、
// そういうキーがあるときだけ順 (20 件を超えたときは、どれを並べるかも) が変わりうる。書き出された Lottie には、そういうキーは無い。
func findExpressions(file string, root *node, limit int) config.Problems {
	var found config.Problems
	type item struct {
		n  *node
		at string
	}
	stack := []item{{root, ""}}
	for len(stack) > 0 && len(found) < limit {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch v := it.n.v.(type) {
		case []*node:
			for i := len(v) - 1; i >= 0; i-- {
				stack = append(stack, item{v[i], fmt.Sprintf("%s[%d]", it.at, i)})
			}
		case *object:
			if x := v.members["x"]; x != nil {
				if _, ok := x.v.(string); ok {
					found = append(found, config.Problem{File: file, Line: x.line, Field: join(strings.TrimPrefix(it.at, "."), "x"),
						Message: "式 (expressions) は使えません。書き出す前に、式をキーフレームに焼き込んでください"})
				}
			}
			for i := len(v.keys) - 1; i >= 0; i-- {
				child := v.members[v.keys[i]]
				switch child.v.(type) {
				case []*node, *object:
					stack = append(stack, item{child, it.at + "." + v.keys[i]})
				}
			}
		}
	}
	return found
}

// markerName は、マーカーの cm から名前を取り出す。lottie-web と同じく、JSON の { "name": ... } でもよい。
func markerName(cm *node) (string, bool) {
	if cm == nil {
		return "", false
	}
	s, ok := cm.v.(string)
	if !ok {
		return "", false
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err == nil {
		if o, ok := v.(map[string]any); ok {
			if name, ok := o["name"].(string); ok {
				return name, true
			}
		}
	}
	return s, true
}

// segment は、マーカー marker の区間を合成の中で再生できるかを調べ、できなければ理由を返す (params.js の segmentOf)。
func (d *lottieDoc) segment(marker string) string {
	var markers []*node
	if n := d.root.members["markers"]; n != nil {
		markers, _ = n.v.([]*node)
	}
	var names []string
	for _, m := range markers {
		mo, ok := m.v.(*object)
		if !ok {
			continue
		}
		name, ok := markerName(mo.members["cm"])
		if !ok {
			continue
		}
		if name != marker {
			names = append(names, fmt.Sprintf("%q", name))
			continue
		}
		// 同じ名前が複数あれば、標準 renderer は先のものを使う
		tm, tmOK := number(mo.members["tm"])
		dr, drOK := number(mo.members["dr"])
		switch {
		case !tmOK || !drOK || dr <= 0:
			return fmt.Sprintf("のマーカー %q の tm・dr が正しくありません (tm は数、dr は正の数)", marker)
		case tm < d.ip || tm+dr > d.op:
			return fmt.Sprintf("のマーカー %q の区間 (%g〜%g) が、合成の ip〜op (%g〜%g) からはみ出しています", marker, tm, tm+dr, d.ip, d.op)
		}
		return ""
	}
	have := "マーカーが 1 つもありません"
	if len(names) > 0 {
		have = "あるのは " + strings.Join(names, "・")
	}
	return fmt.Sprintf("にマーカー %q がありません (%s)", marker, have)
}

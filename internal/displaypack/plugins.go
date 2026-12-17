package displaypack

import (
	"strings"
)

// 標準 renderer に同梱のプラグイン (renderer/plugins/registry.js) ごとの with の検査。
//
// 正本はプラグインの横の JSON Schema (renderer/plugins/<id>/with.schema.json) と、プラグインの readParams。
// ここではそれと同じ判定を、行番号と項目を付けて手で書く (docs/decisions/0030)。3 つとも同じ例
// (renderer/test/plugin-cases/) でテストするので、1 つを変えるときは、ほかの 2 つと例を一緒に直す。
// 共通のキー (scene・character・when) は、プラグインによらず layer が見る。

// rendererDefaultCharacter は、display.json が character を省いたときに標準 renderer が使うキャラクターパックの名前
// (renderer/runtime/packs.js の DEFAULT_CHARACTER。テストが一致を確かめる)。display/ に同じ名前のパックがあれば、そちらを読む。
const rendererDefaultCharacter = "shiba"

// commonWithKeys は、どのプラグインの with にも書けるキー (ホストが読む)。
var commonWithKeys = []string{"scene", "character", "when"}

// plugin は、標準プラグイン 1 つの with の書き方。
type plugin struct {
	// keys は、共通のキーのほかに書けるキー
	keys []string
	// closed は、知らないキーを標準 renderer も誤りにする (そのレイヤーを描かない) か
	closed bool
	// check は、共通のキーのほかのキーを見る。o は with、line はその行
	check func(c *checker, o *object, line int, field string)
}

// plugins は、標準プラグインの id ごとの with の書き方。registry.js の id と一致させる (テストが確かめる)。
var plugins = map[string]plugin{
	"backdrop":  {keys: []string{"part"}, check: (*checker).backdropWith},
	"sprite":    {},
	"particles": {keys: []string{"kind", "offset", "rate"}, check: (*checker).particlesWith},
	"cards":     {},
	"usage":     {},
	"stats":     {},
	"doctor":    {},
	"lottie":    {keys: []string{"animations", "scale", "anchor"}, closed: true, check: (*checker).lottieWith},
}

// pluginWith は、use が標準プラグインなら、その with を見る。
func (c *checker) pluginWith(use string, o *object, line int, field string) {
	if p, ok := plugins[use]; ok && p.check != nil {
		p.check(c, o, line, field)
	}
}

func (c *checker) backdropWith(o *object, _ int, field string) {
	o.member(field, "part", func(n *node, field string) { c.oneOf(n, field, []string{"back", "front"}) })
}

// particleKinds は renderer/plugins/particles/index.js の KINDS の名前。
var particleKinds = []string{"steam", "sweat"}

func (c *checker) particlesWith(o *object, line int, field string) {
	c.required(o, line, field, "kind", strings.Join(particleKinds, "・")+" のどれかを書いてください", func(n *node, field string) {
		c.oneOf(n, field, particleKinds)
	})
	o.member(field, "offset", c.point)
	o.member(field, "rate", func(n *node, field string) {
		if f, ok := n.v.(float64); !ok || f < 0 {
			c.add(n.line, field, "0 以上の数で書いてください")
		}
	})
}

// lottieSpecKeys は、lottie の再生の宣言 1 つに書けるキー (renderer/plugins/lottie/params.js の SPEC_KEYS)。
var lottieSpecKeys = []string{"file", "marker", "weight", "loop", "speedBy"}

// lottieRef は、lottie の再生の宣言が Lottie の JSON を指しているところ。参照するファイルはあとで調べる。
type lottieRef struct {
	field string // 再生の宣言の項目
	pack  string // ファイルを探すキャラクターパック
	file  string
	line  int     // file の行
	mark  *string // marker。省くと合成全体
	mline int     // marker の行
}

func (c *checker) lottieWith(o *object, line int, field string) {
	// ファイルは、このレイヤーのキャラクターパック (with.character、無ければ display.json の character、それも無ければ標準 renderer の既定) から読む
	pack := c.defaultCharacter
	if n, ok := o.members["character"]; ok {
		pack, _ = n.v.(string)
		if !namePattern.MatchString(pack) {
			pack = ""
		}
	}
	const animationsMessage = "状態ごとのアニメーションを 1 つ以上書いてください"
	c.required(o, line, field, "animations", animationsMessage, func(n *node, field string) {
		c.byState(n, field, func(n *node, field string) { c.lottieSpecs(n, field, pack) })
		if o, ok := n.v.(*object); ok && len(o.keys) == 0 {
			c.add(n.line, field, animationsMessage)
		}
	})
	o.member(field, "scale", c.positive)
	o.member(field, "anchor", c.point)
}

// lottieSpecs は、1 つの状態の再生の宣言 (1 つか、その配列) を検査する。
func (c *checker) lottieSpecs(n *node, field, pack string) {
	list, ok := n.v.([]*node)
	if !ok {
		c.lottieSpec(n, field, pack)
		return
	}
	if len(list) == 0 {
		c.add(n.line, field, "空の配列は書けません")
	}
	for i, item := range list {
		c.lottieSpec(item, index(field, i), pack)
	}
}

func (c *checker) lottieSpec(n *node, field, pack string) {
	o := c.closedObject(n, field, lottieSpecKeys)
	if o == nil {
		return
	}
	ref := lottieRef{field: field, pack: pack}
	fileMessage := "キャラクターパックの中の Lottie の JSON のファイル名を書いてください (" + pathRule + "。拡張子は .json)"
	c.required(o, n.line, field, "file", fileMessage, func(n *node, field string) {
		s, ok := n.v.(string)
		if !ok || !isSafePath(s) || !strings.HasSuffix(s, ".json") {
			c.add(n.line, field, "%s", fileMessage)
			return
		}
		ref.file, ref.line = s, n.line
	})
	o.member(field, "marker", func(n *node, field string) {
		s, ok := n.v.(string)
		if !ok || s == "" {
			c.add(n.line, field, "マーカーの名前を文字列で書いてください")
			return
		}
		ref.mark, ref.mline = &s, n.line
	})
	o.member(field, "weight", c.positive)
	o.member(field, "loop", c.boolean)
	o.member(field, "speedBy", c.speedBy)
	if ref.file != "" && ref.pack != "" {
		c.lotties = append(c.lotties, ref)
	}
}

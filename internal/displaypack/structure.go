package displaypack

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/protocol"
)

// この構造の検査は、schema/display/v1/ の JSON Schema と、renderer/runtime/packs.js・conditions.js と同じ判定をする
// (3 つとも schema/display/v1/cases/ の例でテストする)。1 つを変えるときは、3 つと例を一緒に直す。

const (
	maxPath   = 256
	maxFrames = 512
	maxFPS    = 60
	maxStage  = 4096
)

var (
	namePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	pathPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*(/[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*)*$`)
	linePattern  = regexp.MustCompile(`^([^{}]|\{(actor|repo|workflow|count)\})*$`)
	timePattern  = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$`)
	colorPattern = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)

	renderings = []string{"pixelated", "smooth"}
	metrics    = []string{"cpu", "mem", "jobs"}
	states     = vocabulary(protocol.MachineStates())
	thermals   = vocabulary(protocol.Thermals())
	// renderer/runtime/activities.js の PERSONALITIES と同じ
	personalities = []string{"playful", "quiet", "curious"}
)

func vocabulary[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

// isSafePath は、パックの中のファイル名として書ける形かを返す。
func isSafePath(p string) bool { return len(p) <= maxPath && pathPattern.MatchString(p) }

// isImagePath は、パックの中の PNG のファイル名として書ける形かを返す。
func isImagePath(p string) bool { return isSafePath(p) && strings.HasSuffix(p, ".png") }

// checker は JSON のファイル 1 つの構造を検査し、問題と、ほかのファイルへの参照を集める。
type checker struct {
	file       string
	problems   config.Problems
	animations []animation
	packs      []packRef
	lotties    []lottieRef
	// defaultCharacter は、lottie がファイルを探すパックの既定。display.json の character で、省くと標準 renderer の既定
	// (rendererDefaultCharacter)。書き方が誤っていれば空 (探さない)
	defaultCharacter string
}

// animation は、書き方の正しいアニメーションの宣言 1 つ。参照するファイルはあとで調べる。
type animation struct {
	field  string
	line   int
	image  string // 横一列のシート。atlas と、どちらか一方だけが入る
	atlas  string // Aseprite の書き出し
	tag    *string
	frames int
}

// packRef は display.json がパックを名前で指しているところ。
type packRef struct {
	field string
	line  int
	dir   string // characters か scenes
	name  string
}

func (c *checker) add(line int, field, format string, args ...any) {
	c.problems = append(c.problems, config.Problem{File: c.file, Line: line, Field: field, Message: fmt.Sprintf(format, args...)})
}

// object は n をオブジェクトとして読む。オブジェクトでなければ問題にして nil を返す。
// known に無いキーは綴りの間違いとして問題にする。known が nil なら、呼ぶ側がキーを見る。
func (c *checker) object(n *node, field string, known []string) *object {
	return c.objectOf(n, field, known, "標準 renderer は読み飛ばします")
}

// closedObject は object と同じだが、知らないキーを標準 renderer も誤りにする (レイヤーを描かない) 場所に使う。
func (c *checker) closedObject(n *node, field string, known []string) *object {
	return c.objectOf(n, field, known, "標準 renderer はこのレイヤーを描きません")
}

// objectOf は object の本体。effect は、知らないキーを標準 renderer がどう扱うか。
func (c *checker) objectOf(n *node, field string, known []string, effect string) *object {
	obj, ok := n.v.(*object)
	if !ok {
		c.add(n.line, field, "オブジェクト ({ ... }) で書いてください")
		return nil
	}
	for _, d := range obj.duplicates {
		c.add(d.line, join(field, d.key), "同じキーが 2 回書かれています (最後のものだけが使われます)")
	}
	if known != nil {
		for _, key := range obj.keys {
			if !slices.Contains(known, key) {
				c.add(obj.members[key].line, join(field, key), "知らないキーです (%s。綴りを確かめてください。書けるのは %s)", effect, strings.Join(known, "・"))
			}
		}
	}
	return obj
}

// list は n を配列として読む。配列でなければ問題にする。
func (c *checker) list(n *node, field string) []*node {
	list, ok := n.v.([]*node)
	if !ok {
		c.add(n.line, field, "配列 ([ ... ]) で書いてください")
	}
	return list
}

func join(field, key string) string {
	if field == "" {
		return key
	}
	return field + "." + key
}

func index(field string, i int) string { return fmt.Sprintf("%s[%d]", field, i) }

// member は、obj にキーがあれば check を呼ぶ。
func (o *object) member(field, key string, check func(n *node, field string)) {
	if n, ok := o.members[key]; ok {
		check(n, join(field, key))
	}
}

// required は、キーが無ければ message を問題にし、あれば check を呼ぶ。line はオブジェクトの行。
func (c *checker) required(o *object, line int, field, key, message string, check func(n *node, field string)) {
	n, ok := o.members[key]
	if !ok {
		c.add(line, join(field, key), "%s", message)
		return
	}
	check(n, join(field, key))
}

func (c *checker) version(o *object, line int) {
	const message = "対応している版は 1 だけです (`\"version\": 1` と書いてください)"
	c.required(o, line, "", "version", message, func(n *node, field string) {
		if n.v != 1.0 {
			c.add(n.line, field, message)
		}
	})
}

func (c *checker) text(n *node, field string) {
	if _, ok := n.v.(string); !ok {
		c.add(n.line, field, "文字列で書いてください")
	}
}

func (c *checker) boolean(n *node, field string) {
	if _, ok := n.v.(bool); !ok {
		c.add(n.line, field, "true か false で書いてください")
	}
}

func (c *checker) number(n *node, field string) {
	if _, ok := n.v.(float64); !ok {
		c.add(n.line, field, "数で書いてください")
	}
}

// integer は min 以上 max 以下の整数かを確かめ、読めた値を返す。
func (c *checker) integer(n *node, field string, min, max int) (int, bool) {
	f, ok := n.v.(float64)
	if !ok || f != math.Trunc(f) || f < float64(min) || f > float64(max) {
		c.add(n.line, field, "%d 以上 %d 以下の整数で書いてください", min, max)
		return 0, false
	}
	return int(f), true
}

func (c *checker) oneOf(n *node, field string, vocabulary []string) {
	if s, ok := n.v.(string); !ok || !slices.Contains(vocabulary, s) {
		c.add(n.line, field, "%s のどれかを書いてください", strings.Join(vocabulary, "・"))
	}
}

// someOf は、vocabulary の語だけの、空でない配列かを確かめる。
func (c *checker) someOf(n *node, field string, vocabulary []string) {
	list, ok := n.v.([]*node)
	ok = ok && len(list) > 0
	for _, item := range list {
		s, isString := item.v.(string)
		ok = ok && isString && slices.Contains(vocabulary, s)
	}
	if !ok {
		c.add(n.line, field, "%s から 1 つ以上を配列で書いてください", strings.Join(vocabulary, "・"))
	}
}

func (c *checker) rendering(n *node, field string) { c.oneOf(n, field, renderings) }

func (c *checker) point(n *node, field string) {
	if o := c.object(n, field, []string{"x", "y"}); o != nil {
		c.xy(o, n.line, field)
	}
}

func (c *checker) xy(o *object, line int, field string) {
	for _, key := range []string{"x", "y"} {
		c.required(o, line, field, key, "数で書いてください", c.number)
	}
}

func (c *checker) packName(dir string) func(n *node, field string) {
	return func(n *node, field string) {
		name, ok := n.v.(string)
		if !ok || !namePattern.MatchString(name) {
			c.add(n.line, field, "パックの名前 (%s) を書いてください", nameRule)
			return
		}
		c.packs = append(c.packs, packRef{field: field, line: n.line, dir: dir, name: name})
	}
}

const nameRule = "英小文字・数字・_・- で 64 文字まで。先頭は英小文字か数字"

// display は display.json を検査する。
func (c *checker) display(n *node) {
	o := c.object(n, "", []string{"$schema", "version", "scene", "character", "personality", "layers"})
	if o == nil {
		return
	}
	o.member("", "$schema", c.text)
	c.version(o, n.line)
	o.member("", "scene", c.packName(scenesDir))
	o.member("", "character", c.packName(charactersDir))
	c.defaultCharacter = rendererDefaultCharacter
	if n, ok := o.members["character"]; ok {
		c.defaultCharacter = ""
		if name, ok := n.v.(string); ok && namePattern.MatchString(name) {
			c.defaultCharacter = name
		}
	}
	o.member("", "personality", func(n *node, field string) { c.oneOf(n, field, personalities) })
	o.member("", "layers", func(n *node, field string) {
		for i, layer := range c.list(n, field) {
			c.layer(layer, index(field, i))
		}
	})
}

// layer はレイヤー 1 枚を検査する。with のうち共通のキー (scene・character・when) のほかは、use が標準 renderer の
// プラグイン (plugins.go) のときだけ見る。知らない id は、差し替えた renderer のものとして通す。
func (c *checker) layer(n *node, field string) {
	o := c.object(n, field, []string{"use", "with"})
	if o == nil {
		return
	}
	const useMessage = "プラグインの id を書いてください"
	var use string
	c.required(o, n.line, field, "use", useMessage, func(n *node, field string) {
		s, ok := n.v.(string)
		if !ok || s == "" {
			c.add(n.line, field, useMessage)
		}
		use = s
	})
	with, ok := o.members["with"]
	if !ok {
		// 標準 renderer は with を省くと {} として渡す
		c.pluginWith(use, &object{members: map[string]*node{}}, n.line, join(field, "with"))
		return
	}
	c.with(use, with, join(field, "with"))
}

// with はレイヤーの with を検査する。use はプラグインの id。
func (c *checker) with(use string, n *node, field string) {
	var with *object
	switch p, ok := plugins[use]; {
	case !ok:
		with = c.object(n, field, nil)
	case p.closed:
		with = c.closedObject(n, field, slices.Concat(commonWithKeys, p.keys))
	default:
		with = c.object(n, field, slices.Concat(commonWithKeys, p.keys))
	}
	if with == nil {
		return
	}
	with.member(field, "scene", c.packName(scenesDir))
	with.member(field, "character", c.packName(charactersDir))
	with.member(field, "when", c.when)
	c.pluginWith(use, with, n.line, field)
}

// animationKeys は、どこに書いても同じ意味を持つアニメーションのキー。
var animationKeys = []string{"image", "frames", "fps", "atlas", "tag", "loop"}

// animation はアニメーションの書き方 (横一列のシート / Aseprite) を検査する。extra はその場所でだけ書けるキー。
func (c *checker) animation(n *node, field string, extra ...string) *object {
	o := c.object(n, field, slices.Concat(animationKeys, extra))
	if o == nil {
		return nil
	}
	a := animation{field: field, line: n.line, frames: 1}
	_, hasImage := o.members["image"]
	_, hasAtlas := o.members["atlas"]
	valid := hasImage != hasAtlas
	if !valid {
		c.add(n.line, field, "image か atlas のどちらか一方を書いてください")
	}
	o.member(field, "image", func(n *node, field string) {
		s, ok := n.v.(string)
		if !ok || !isImagePath(s) {
			valid = false
			c.add(n.line, field, "パックの中の PNG のファイル名を書いてください (%s。拡張子は .png)", pathRule)
		}
		a.image, a.line = s, n.line
	})
	o.member(field, "atlas", func(n *node, field string) {
		s, ok := n.v.(string)
		if !ok || !isSafePath(s) {
			valid = false
			c.add(n.line, field, "パックの中のファイル名を書いてください (%s)", pathRule)
		}
		a.atlas, a.line = s, n.line
	})
	o.member(field, "frames", func(n *node, field string) {
		frames, ok := c.integer(n, field, 1, maxFrames)
		valid = valid && ok
		a.frames = frames
	})
	o.member(field, "fps", func(n *node, field string) {
		if f, ok := n.v.(float64); !ok || f <= 0 || f > maxFPS {
			c.add(n.line, field, "0 より大きく %d 以下の数で書いてください", maxFPS)
		}
	})
	o.member(field, "tag", func(n *node, field string) {
		s, ok := n.v.(string)
		if !ok {
			valid = false
			c.text(n, field)
		}
		a.tag = &s
	})
	o.member(field, "loop", c.boolean)
	if valid {
		c.animations = append(c.animations, a)
	}
	return o
}

const pathRule = "使えるのは英数字と _・-・.・/ だけ。.. ・絶対パス・URL・. で始まる名前は書けません"

// character は character.json を検査する。
func (c *checker) character(n *node) {
	o := c.object(n, "", []string{"$schema", "version", "name", "displayName", "rendering", "anchor", "animations", "overlays", "lines"})
	if o == nil {
		return
	}
	o.member("", "$schema", c.text)
	c.version(o, n.line)
	o.member("", "name", c.text)
	o.member("", "displayName", c.text)
	o.member("", "rendering", c.rendering)
	o.member("", "anchor", c.point)
	const animationsMessage = "1 つ以上の状態のアニメーションを書いてください"
	c.required(o, n.line, "", "animations", animationsMessage, func(n *node, field string) {
		c.byState(n, field, c.stateAnimations)
		if o, ok := n.v.(*object); ok && len(o.keys) == 0 {
			c.add(n.line, field, animationsMessage)
		}
	})
	o.member("", "overlays", func(n *node, field string) {
		for i, item := range c.list(n, field) {
			field := index(field, i)
			if o := c.animation(item, field, "offset", "when"); o != nil {
				o.member(field, "offset", c.point)
				o.member(field, "when", c.when)
			}
		}
	})
	o.member("", "lines", func(n *node, field string) {
		c.byState(n, field, func(n *node, field string) {
			s, ok := n.v.(string)
			switch {
			case !ok:
				c.text(n, field)
			case !linePattern.MatchString(s):
				c.add(n.line, field, "使える差し込みは {actor}・{repo}・{workflow}・{count} だけです (波括弧はほかの用途に使えません)")
			}
		})
	})
}

// byState は、キーが状態の語彙のオブジェクトを検査する。
func (c *checker) byState(n *node, field string, check func(n *node, field string)) {
	o := c.object(n, field, nil)
	if o == nil {
		return
	}
	for _, state := range o.keys {
		if !slices.Contains(states, state) {
			c.add(o.members[state].line, join(field, state), "状態の語彙にありません (%s のどれか)", strings.Join(states, "・"))
			continue
		}
		o.member(field, state, check)
	}
}

// stateAnimations は、1 つの状態のアニメーション (1 つか、その配列) を検査する。
func (c *checker) stateAnimations(n *node, field string) {
	list, ok := n.v.([]*node)
	if !ok {
		c.stateAnimation(n, field)
		return
	}
	if len(list) == 0 {
		c.add(n.line, field, "空の配列は書けません")
	}
	for i, item := range list {
		c.stateAnimation(item, index(field, i))
	}
}

func (c *checker) stateAnimation(n *node, field string) {
	o := c.animation(n, field, "weight", "speedBy")
	if o == nil {
		return
	}
	o.member(field, "weight", c.positive)
	o.member(field, "speedBy", c.speedBy)
}

func (c *checker) positive(n *node, field string) {
	if f, ok := n.v.(float64); !ok || f <= 0 {
		c.add(n.line, field, "正の数で書いてください")
	}
}

// speedBy は、負荷に応じた再生速度の宣言を検査する。
func (c *checker) speedBy(n *node, field string) {
	o := c.object(n, field, []string{"metric", "range"})
	if o == nil {
		return
	}
	c.required(o, n.line, field, "metric", strings.Join(metrics, "・")+" のどれかを書いてください", func(n *node, field string) {
		c.oneOf(n, field, metrics)
	})
	const rangeMessage = "0 以上の数を 2 つ並べてください (負荷 0 と 1 のときの倍率)"
	c.required(o, n.line, field, "range", rangeMessage, func(n *node, field string) {
		list, ok := n.v.([]*node)
		ok = ok && len(list) == 2
		for _, item := range list {
			f, isNumber := item.v.(float64)
			ok = ok && isNumber && f >= 0
		}
		if !ok {
			c.add(n.line, field, rangeMessage)
		}
	})
}

// scene は scene.json を検査する。
func (c *checker) scene(n *node) {
	o := c.object(n, "", []string{"$schema", "version", "name", "stage", "character", "items"})
	if o == nil {
		return
	}
	o.member("", "$schema", c.text)
	c.version(o, n.line)
	o.member("", "name", c.text)
	c.required(o, n.line, "", "stage", "画面の座標の広さ (width と height) を書いてください", func(n *node, field string) {
		o := c.object(n, field, []string{"width", "height", "rendering", "background"})
		if o == nil {
			return
		}
		for _, key := range []string{"width", "height"} {
			c.required(o, n.line, field, key, fmt.Sprintf("1 以上 %d 以下の整数で書いてください", maxStage), func(n *node, field string) {
				c.integer(n, field, 1, maxStage)
			})
		}
		o.member(field, "rendering", c.rendering)
		o.member(field, "background", func(n *node, field string) {
			if s, ok := n.v.(string); !ok || !colorPattern.MatchString(s) {
				c.add(n.line, field, "色を #rrggbb の形で書いてください (#rgb・#rgba・#rrggbbaa も書けます)")
			}
		})
	})
	o.member("", "character", c.point)
	o.member("", "items", func(n *node, field string) {
		for i, item := range c.list(n, field) {
			field := index(field, i)
			if o := c.animation(item, field, "x", "y", "front", "when"); o != nil {
				c.xy(o, item.line, field)
				o.member(field, "front", c.boolean)
				o.member(field, "when", c.when)
			}
		}
	})
}

// when は表示条件を検査する。配列は 1 段だけ。
func (c *checker) when(n *node, field string) {
	list, ok := n.v.([]*node)
	if !ok {
		c.condition(n, field)
		return
	}
	if len(list) == 0 {
		c.add(n.line, field, "空の配列は書けません")
	}
	for i, item := range list {
		c.condition(item, index(field, i))
	}
}

func (c *checker) condition(n *node, field string) {
	known := []string{"state", "metric", "above", "below", "thermal", "time"}
	o := c.object(n, field, nil)
	if o == nil {
		return
	}
	if len(o.keys) == 0 {
		c.add(n.line, field, "条件がありません (%s のどれかを書いてください)", strings.Join(known, "・"))
	}
	for _, key := range o.keys {
		if !slices.Contains(known, key) {
			c.add(o.members[key].line, join(field, key), "知らない条件です (書けるのは %s)", strings.Join(known, "・"))
		}
	}
	o.member(field, "state", func(n *node, field string) { c.someOf(n, field, states) })
	o.member(field, "thermal", func(n *node, field string) { c.someOf(n, field, thermals) })
	o.member(field, "metric", func(n *node, field string) { c.oneOf(n, field, metrics) })
	o.member(field, "above", c.number)
	o.member(field, "below", c.number)
	_, hasMetric := o.members["metric"]
	_, hasAbove := o.members["above"]
	_, hasBelow := o.members["below"]
	switch {
	case hasMetric && !hasAbove && !hasBelow:
		c.add(n.line, field, "metric には above か below が要ります")
	case !hasMetric && (hasAbove || hasBelow):
		c.add(n.line, field, "above と below には metric が要ります")
	}
	o.member(field, "time", func(n *node, field string) {
		if s, ok := n.v.(string); !ok || !timePattern.MatchString(s) {
			c.add(n.line, field, `"18:00-06:00" の形で書いてください`)
		}
	})
}

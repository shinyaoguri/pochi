package displaypack

import (
	"io/fs"
	"path"
	"sort"
)

// atlas は Aseprite の書き出し (JSON) のうち、タグの検査に要る部分。
type atlas struct {
	frames int
	tags   []tag
}

type tag struct {
	name     string
	from, to *node
}

// inRange は、タグの範囲が frames 枚の中に収まるかを返す。
func (t tag) inRange(frames int) bool {
	from, fromOK := number(t.from)
	to, toOK := number(t.to)
	return fromOK && toOK && from >= 0 && from <= to && to < float64(frames)
}

func number(n *node) (float64, bool) {
	if n == nil {
		return 0, false
	}
	f, ok := n.v.(float64)
	return f, ok
}

// atlas は Aseprite の書き出しを読み、標準 renderer が描くのに使う部分 (renderer/runtime/anim.js の asepriteFrames) を調べる。
// 読めなければ問題にして nil を返す。Aseprite の書式は pochi のものではないので、知らないキーは見ない。
func (k *packChecker) atlas(dir, file string) (*atlas, error) {
	if at, ok := k.atlases[file]; ok {
		return at, nil
	}
	data, err := fs.ReadFile(k.fsys, file)
	if err != nil {
		return nil, err
	}
	c := &checker{file: file}
	at, err := k.readAtlas(c, dir, file, data)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(c.problems, func(i, j int) bool { return c.problems[i].Line < c.problems[j].Line })
	k.result.Problems = append(k.result.Problems, c.problems...)
	k.atlases[file] = at
	return at, nil
}

func (k *packChecker) readAtlas(c *checker, dir, file string, data []byte) (*atlas, error) {
	root, perr := parseJSON(data)
	if perr != nil {
		c.add(perr.line, "", "%s", perr.msg)
		return nil, nil
	}
	o := c.object(root, "", nil)
	if o == nil {
		return nil, nil
	}

	var frames []*node
	var names []string
	if n := o.members["frames"]; n != nil {
		switch v := n.v.(type) {
		case []*node:
			frames = v
			for i := range v {
				names = append(names, index("frames", i))
			}
		case *object:
			for _, key := range v.keys {
				frames = append(frames, v.members[key])
				names = append(names, join("frames", key))
			}
		}
	}
	if len(frames) == 0 {
		c.add(root.line, "frames", "フレームがありません (Aseprite のスプライトシートの書き出しで、JSON を Array か Hash にしたファイルを指してください)")
		return nil, nil
	}

	at := &atlas{frames: len(frames)}
	meta, _ := member(root, "meta").(*object)
	if meta == nil {
		c.add(root.line, "meta", "ありません (Aseprite の書き出しのファイルを指してください)")
		return at, nil
	}
	if n := meta.members["frameTags"]; n != nil {
		list, _ := n.v.([]*node)
		for _, item := range list {
			if t, ok := item.v.(*object); ok {
				name, _ := member(item, "name").(string)
				at.tags = append(at.tags, tag{name: name, from: t.members["from"], to: t.members["to"]})
			}
		}
	}

	size, err := k.atlasImage(c, dir, file, root.line, meta)
	if err != nil {
		return nil, err
	}
	for i, frame := range frames {
		if message := checkFrame(frame, size); message != "" {
			// 書き出しが壊れていれば、ほかのフレームも同じ理由で落ちる。最初の 1 つだけを出す
			c.add(frame.line, names[i], "%s", message)
			break
		}
	}
	return at, nil
}

// atlasImage は meta.image を調べ、その大きさを返す。分からなければ nil。名前は、JSON のあるディレクトリからの相対で読む。
func (k *packChecker) atlasImage(c *checker, dir, file string, line int, meta *object) (*imageSize, error) {
	n := meta.members["image"]
	if n != nil {
		line = n.line
	}
	name, _ := memberOf(meta, "image").(string)
	image := path.Join(path.Dir(file), name)
	// 先に path.Join でつぶすと .. が見えなくなるので、書かれたままの形で確かめる
	if !isImagePath(name) || !isSafePath(image[len(dir)+1:]) {
		c.add(line, "meta.image", "パックの中の PNG のファイル名ではありません (%s。書き出し先は、この JSON と同じディレクトリか、その下にしてください)", pathRule)
		return nil, nil
	}
	if !k.files[image] {
		c.add(line, "meta.image", "%s がありません%s", image, k.caseHint(image))
		return nil, nil
	}
	return k.imageSize(image)
}

// checkFrame はフレーム 1 つを調べ、問題があればその説明を返す。size は画像の大きさ (分からなければ nil)。
func checkFrame(n *node, size *imageSize) string {
	var rect [4]float64
	for i, key := range []string{"x", "y", "w", "h"} {
		frame, _ := member(n, "frame").(*object)
		f, ok := memberOf(frame, key).(float64)
		if !ok {
			return "frame に x・y・w・h の数がありません"
		}
		rect[i] = f
	}
	x, y, w, h := rect[0], rect[1], rect[2], rect[3]
	switch {
	case x < 0 || y < 0 || w <= 0 || h <= 0:
		return "frame の位置と大きさが正しくありません"
	case size != nil && (x+w > float64(size.width) || y+h > float64(size.height)):
		return "frame が画像の外にはみ出しています (JSON と画像を一緒に書き出し直してください)"
	case member(n, "rotated") == true:
		return "回転して詰めたフレーム (rotated) は描けません。回転なしで書き出してください"
	}
	return ""
}

// member は、n がオブジェクトなら key の値を返す。無ければ nil。
func member(n *node, key string) any {
	o, _ := n.v.(*object)
	return memberOf(o, key)
}

func memberOf(o *object, key string) any {
	if o == nil || o.members[key] == nil {
		return nil
	}
	return o.members[key].v
}

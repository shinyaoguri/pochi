package displaypack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// node は JSON の値 1 つと、それが書かれている行。
//
// encoding/json は値の行を返さないので、トークンを順に読んで自分で組み立てる。
type node struct {
	line int
	// v は nil・bool・float64・string・[]*node・*object のどれか
	v any
}

// object は JSON のオブジェクト。問題を書かれた順に並べられるよう、キーの順序を持つ。
type object struct {
	keys    []string
	members map[string]*node
	// duplicates は 2 回以上書かれたキーと、その行。値は最後のものを使う (JavaScript の JSON.parse と同じ)
	duplicates []duplicate
}

type duplicate struct {
	key  string
	line int
}

// parseError は JSON として読めなかったことと、その行。
type parseError struct {
	line int
	msg  string
}

// parseJSON は data を読む。BOM は、ブラウザ (Response.json) と同じく読み飛ばす。
func parseJSON(data []byte) (*node, *parseError) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	p := &reader{newlines: newlines(data)}
	// 先に全体の構文と数の範囲を確かめ、あとの読み取りが途中で失敗しないようにする
	var whole any
	if err := json.Unmarshal(data, &whole); err != nil {
		line := 0
		var syntax *json.SyntaxError
		var typ *json.UnmarshalTypeError
		switch {
		case errors.As(err, &syntax):
			line = p.lineAt(syntax.Offset)
		case errors.As(err, &typ):
			line = p.lineAt(typ.Offset)
		}
		return nil, &parseError{line: line, msg: fmt.Sprintf("JSON として読めません: %v", err)}
	}
	p.dec = json.NewDecoder(bytes.NewReader(data))
	n, err := p.value()
	if err != nil {
		return nil, &parseError{msg: fmt.Sprintf("JSON として読めません: %v", err)}
	}
	return n, nil
}

type reader struct {
	dec      *json.Decoder
	newlines []int // 改行の位置 (昇順)
}

func newlines(data []byte) []int {
	var at []int
	for i, b := range data {
		if b == '\n' {
			at = append(at, i)
		}
	}
	return at
}

// lineAt は、先頭から offset バイトを読み終えたところの行 (1 始まり) を返す。
func (p *reader) lineAt(offset int64) int {
	return 1 + sort.SearchInts(p.newlines, int(offset)-1)
}

// value は値を 1 つ読む。
func (p *reader) value() (*node, error) {
	token, err := p.dec.Token()
	if err != nil {
		return nil, err
	}
	n := &node{line: p.lineAt(p.dec.InputOffset()), v: token}
	switch token {
	case json.Delim('['):
		list := []*node{}
		for p.dec.More() {
			item, err := p.value()
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		n.v = list
	case json.Delim('{'):
		obj := &object{members: map[string]*node{}}
		for p.dec.More() {
			token, err := p.dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ := token.(string)
			line := p.lineAt(p.dec.InputOffset())
			member, err := p.value()
			if err != nil {
				return nil, err
			}
			if _, seen := obj.members[key]; seen {
				obj.duplicates = append(obj.duplicates, duplicate{key, line})
			} else {
				obj.keys = append(obj.keys, key)
			}
			obj.members[key] = member
		}
		n.v = obj
	default:
		return n, nil
	}
	// 閉じ括弧
	if _, err := p.dec.Token(); err != nil {
		return nil, err
	}
	return n, nil
}

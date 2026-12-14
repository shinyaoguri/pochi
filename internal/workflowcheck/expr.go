package workflowcheck

import (
	"fmt"
	"strconv"
	"strings"
)

// このファイルは `if:` の式を、pochi のランナー (macOS・ARM64) で評価する。
// 分かるのは `runner.os`・`runner.arch` とリテラルだけで、ほかの文脈 (github・matrix・inputs など) は「分からない」とする三値の評価。
// 「このステップは macOS では動かない」と言えるときだけ偽になる。

// tri は三値の真偽。
type tri int

const (
	triUnknown tri = iota
	triTrue
	triFalse
)

// pochiContext は、pochi のランナーで値が決まっている文脈。キーは小文字。
var pochiContext = map[string]string{
	"runner.os":   "macOS",
	"runner.arch": "ARM64",
}

// condResult は `if:` を評価した結果。
type condResult struct {
	value tri
	// osRelated は、式が OS や matrix に触れている (決めきれないときに、OS の分岐かもしれない) こと。
	osRelated bool
}

// evalCondition は `if:` の文字列を評価する。`${{ }}` で囲んでも囲まなくてもよい。読めない式は誤りを返す。
func evalCondition(s string) (condResult, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") && strings.Count(s, "${{") == 1 {
		s = strings.TrimSpace(s[3 : len(s)-2])
	} else if strings.Contains(s, "${{") {
		return condResult{}, fmt.Errorf("式の一部だけを ${{ }} で囲んだ形は読めません")
	}
	toks, err := lexExpr(s)
	if err != nil {
		return condResult{}, err
	}
	p := &exprParser{toks: toks}
	v, err := p.or()
	if err != nil {
		return condResult{}, err
	}
	if p.pos != len(p.toks) {
		return condResult{}, fmt.Errorf("式の後ろに余計なもの (%s) があります", p.toks[p.pos].text)
	}
	return condResult{value: v.truthy(), osRelated: p.osRelated}, nil
}

type exprTokKind int

const (
	eIdent exprTokKind = iota
	eString
	eNumber
	eOp
)

type exprTok struct {
	kind exprTokKind
	text string
}

func lexExpr(s string) ([]exprTok, error) {
	var toks []exprTok
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'':
			var b strings.Builder
			j := i + 1
			for {
				if j >= len(s) {
					return nil, fmt.Errorf("文字列の引用符が閉じていません")
				}
				if s[j] == '\'' {
					if j+1 < len(s) && s[j+1] == '\'' {
						b.WriteByte('\'')
						j += 2
						continue
					}
					break
				}
				b.WriteByte(s[j])
				j++
			}
			toks = append(toks, exprTok{eString, b.String()})
			i = j + 1
		case strings.HasPrefix(s[i:], "==") || strings.HasPrefix(s[i:], "!=") || strings.HasPrefix(s[i:], "<=") ||
			strings.HasPrefix(s[i:], ">=") || strings.HasPrefix(s[i:], "&&") || strings.HasPrefix(s[i:], "||"):
			toks = append(toks, exprTok{eOp, s[i : i+2]})
			i += 2
		case strings.IndexByte("!<>()[],.*", c) >= 0:
			toks = append(toks, exprTok{eOp, string(c)})
			i++
		case c >= '0' && c <= '9' || (c == '-' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9'):
			j := i + 1
			for j < len(s) && (isNameByte(s[j]) || s[j] == '.') {
				j++
			}
			toks = append(toks, exprTok{eNumber, s[i:j]})
			i = j
		case isNameByte(c):
			j := i
			for j < len(s) && (isNameByte(s[j]) || s[j] == '-') {
				j++
			}
			toks = append(toks, exprTok{eIdent, s[i:j]})
			i = j
		default:
			return nil, fmt.Errorf("式の中の %q が読めません", c)
		}
	}
	return toks, nil
}

// exprVal は式の値。known でなければ分からない。
type exprVal struct {
	known bool
	v     any // string・float64・bool・nil
}

func unknownVal() exprVal { return exprVal{} }

func (e exprVal) truthy() tri {
	if !e.known {
		return triUnknown
	}
	t := false
	switch v := e.v.(type) {
	case nil:
	case bool:
		t = v
	case float64:
		t = v != 0
	case string:
		t = v != ""
	}
	if t {
		return triTrue
	}
	return triFalse
}

func boolVal(b bool) exprVal { return exprVal{known: true, v: b} }

type exprParser struct {
	toks      []exprTok
	pos       int
	osRelated bool
}

func (p *exprParser) peekOp(op string) bool {
	return p.pos < len(p.toks) && p.toks[p.pos].kind == eOp && p.toks[p.pos].text == op
}

func (p *exprParser) or() (exprVal, error) {
	l, err := p.and()
	if err != nil {
		return l, err
	}
	for p.peekOp("||") {
		p.pos++
		r, err := p.and()
		if err != nil {
			return r, err
		}
		switch {
		case l.truthy() == triTrue:
		case l.truthy() == triFalse:
			l = r
		case r.truthy() == triTrue:
			l = r
		default:
			l = unknownVal()
		}
	}
	return l, nil
}

func (p *exprParser) and() (exprVal, error) {
	l, err := p.equality()
	if err != nil {
		return l, err
	}
	for p.peekOp("&&") {
		p.pos++
		r, err := p.equality()
		if err != nil {
			return r, err
		}
		switch {
		case l.truthy() == triFalse:
		case l.truthy() == triTrue:
			l = r
		case r.truthy() == triFalse:
			l = r
		default:
			l = unknownVal()
		}
	}
	return l, nil
}

func (p *exprParser) equality() (exprVal, error) {
	l, err := p.comparison()
	if err != nil {
		return l, err
	}
	for p.peekOp("==") || p.peekOp("!=") {
		op := p.toks[p.pos].text
		p.pos++
		r, err := p.comparison()
		if err != nil {
			return r, err
		}
		if !l.known || !r.known {
			l = unknownVal()
			continue
		}
		eq := exprEqual(l.v, r.v)
		l = boolVal(eq == (op == "=="))
	}
	return l, nil
}

func (p *exprParser) comparison() (exprVal, error) {
	l, err := p.unary()
	if err != nil {
		return l, err
	}
	for p.peekOp("<") || p.peekOp(">") || p.peekOp("<=") || p.peekOp(">=") {
		p.pos++
		if _, err := p.unary(); err != nil {
			return l, err
		}
		l = unknownVal() // 大小の比べは OS の判定に要らない
	}
	return l, nil
}

func (p *exprParser) unary() (exprVal, error) {
	if p.peekOp("!") {
		p.pos++
		v, err := p.unary()
		if err != nil {
			return v, err
		}
		switch v.truthy() {
		case triTrue:
			return boolVal(false), nil
		case triFalse:
			return boolVal(true), nil
		}
		return unknownVal(), nil
	}
	return p.primary()
}

func (p *exprParser) primary() (exprVal, error) {
	if p.pos >= len(p.toks) {
		return unknownVal(), fmt.Errorf("式が途中で終わっています")
	}
	t := p.toks[p.pos]
	p.pos++
	switch t.kind {
	case eString:
		return exprVal{known: true, v: t.text}, nil
	case eNumber:
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return unknownVal(), nil // 0x などの書き方は値を求めない
		}
		return exprVal{known: true, v: f}, nil
	case eOp:
		if t.text == "(" {
			v, err := p.or()
			if err != nil {
				return v, err
			}
			if !p.peekOp(")") {
				return v, fmt.Errorf("括弧が閉じていません")
			}
			p.pos++
			return v, nil
		}
		return unknownVal(), fmt.Errorf("式の中の %s が読めません", t.text)
	}
	// 識別子: リテラル・関数・文脈
	switch strings.ToLower(t.text) {
	case "true":
		return boolVal(true), nil
	case "false":
		return boolVal(false), nil
	case "null":
		return exprVal{known: true, v: nil}, nil
	}
	if p.peekOp("(") {
		return p.call(t.text)
	}
	return p.contextPath(t.text)
}

// contextPath は `runner.os`・`matrix['os']`・`github.event.inputs.x` のような文脈の参照を読む。
func (p *exprParser) contextPath(first string) (exprVal, error) {
	parts := []string{strings.ToLower(first)}
	dynamic := false
	for {
		switch {
		case p.peekOp("."):
			p.pos++
			if p.pos >= len(p.toks) {
				return unknownVal(), fmt.Errorf("式が途中で終わっています")
			}
			t := p.toks[p.pos]
			p.pos++
			if t.kind == eOp && t.text == "*" {
				dynamic = true
				continue
			}
			if t.kind != eIdent {
				return unknownVal(), fmt.Errorf("「.」の後ろが名前ではありません")
			}
			parts = append(parts, strings.ToLower(t.text))
		case p.peekOp("["):
			p.pos++
			idx, err := p.or()
			if err != nil {
				return idx, err
			}
			if !p.peekOp("]") {
				return unknownVal(), fmt.Errorf("[ が閉じていません")
			}
			p.pos++
			if s, ok := idx.v.(string); ok && idx.known {
				parts = append(parts, strings.ToLower(s))
			} else {
				dynamic = true
			}
		default:
			path := strings.Join(parts, ".")
			if parts[0] == "runner" || parts[0] == "matrix" || parts[0] == "strategy" {
				p.osRelated = true
			}
			if v, ok := pochiContext[path]; ok && !dynamic {
				return exprVal{known: true, v: v}, nil
			}
			return unknownVal(), nil
		}
	}
}

// call は関数の呼び出しを読む。文字列の関数は、引数が分かるときだけ値を求める。
func (p *exprParser) call(name string) (exprVal, error) {
	p.pos++ // (
	var args []exprVal
	for !p.peekOp(")") {
		v, err := p.or()
		if err != nil {
			return v, err
		}
		args = append(args, v)
		if p.peekOp(",") {
			p.pos++
			continue
		}
		if !p.peekOp(")") {
			return unknownVal(), fmt.Errorf("関数 %s の引数が読めません", name)
		}
	}
	p.pos++ // )
	allKnown := true
	for _, a := range args {
		if !a.known {
			allKnown = false
		}
	}
	str := func(i int) string { return strings.ToLower(exprString(args[i].v)) }
	switch strings.ToLower(name) {
	case "always", "success":
		// 前のステップが成功したとみなす (動くかどうかを OS で見るため)。
		return boolVal(true), nil
	case "startswith":
		if allKnown && len(args) == 2 {
			return boolVal(strings.HasPrefix(str(0), str(1))), nil
		}
	case "endswith":
		if allKnown && len(args) == 2 {
			return boolVal(strings.HasSuffix(str(0), str(1))), nil
		}
	case "contains":
		if allKnown && len(args) == 2 {
			if _, isStr := args[0].v.(string); isStr {
				return boolVal(strings.Contains(str(0), str(1))), nil
			}
		}
	}
	return unknownVal(), nil
}

// exprString は GitHub の式の文字列への変換。
func exprString(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return v
	}
	return ""
}

// exprNumber は GitHub の式の数への変換。
func exprNumber(v any) (float64, bool) {
	switch v := v.(type) {
	case nil:
		return 0, true
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	case float64:
		return v, true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, true
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	return 0, false
}

// exprEqual は GitHub の式の `==`。文字列同士は大文字と小文字を区別せず、型が違えば数にして比べる。
func exprEqual(a, b any) bool {
	as, aStr := a.(string)
	bs, bStr := b.(string)
	if aStr && bStr {
		return strings.EqualFold(as, bs)
	}
	if a == nil && b == nil {
		return true
	}
	an, ok1 := exprNumber(a)
	bn, ok2 := exprNumber(b)
	return ok1 && ok2 && an == bn
}

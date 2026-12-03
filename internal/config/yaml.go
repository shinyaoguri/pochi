package config

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// このファイルは、pochi.yaml に要る YAML の部分集合だけを読むパーサー (docs/decisions/0015)。
//
// 方針は「受理した文書は、本物の YAML パーサーで読んでも同じ値になる。それ以外はエラーにする」。
// 対応する構文は docs/design/config-repo.md の「対応する YAML の範囲」に書いてあり、変えるときは一緒に直す。

// nodeKind は読み取った値の種類。
type nodeKind int

const (
	nullNode nodeKind = iota // 値が書かれていない (`key:` だけ)
	scalarNode
	mapNode
	seqNode
)

// node は読み取った値。型の解釈 (文字列か整数か) はここではせず、スキーマを知っている decode に任せる。
type node struct {
	kind    nodeKind
	line    int     // 値が始まる行 (1 始まり)
	text    string  // scalarNode の中身 (引用符とエスケープを外したあと)
	quoted  bool    // scalarNode が引用符で囲まれていたか
	entries []entry // mapNode の中身 (書かれた順)
	items   []*node // seqNode の中身
}

// entry は mapNode の 1 項目。
type entry struct {
	key   string
	line  int
	value *node
}

// syntaxError は構文の誤りと、対応していない構文。
type syntaxError struct {
	line int
	msg  string
}

func (e *syntaxError) Error() string { return fmt.Sprintf("%d 行目: %s", e.line, e.msg) }

func errAt(line int, format string, args ...any) *syntaxError {
	return &syntaxError{line: line, msg: fmt.Sprintf(format, args...)}
}

// srcLine は空行とコメントだけの行を除いた 1 行。
type srcLine struct {
	num     int    // 元の行番号 (1 始まり)
	indent  int    // 先頭の空白の数
	content string // インデントを除いた中身 (行末のコメントはまだ付いている)
}

// keyPattern は対応するキーの形。引用符で囲んだキーや空白を含むキーは対応しない。
var keyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*`)

// parseYAML は data を読み、ルートの値を返す。
func parseYAML(data []byte) (*node, *syntaxError) {
	lines, err := splitLines(data)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errAt(1, "中身が空です")
	}
	p := &yamlParser{lines: lines}
	if first := lines[0]; first.indent != 0 {
		return nil, errAt(first.num, "最上位の行はインデントせずに書いてください")
	}
	root, err := p.parseBlock(0)
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.lines) {
		return nil, errAt(p.lines[p.pos].num, "インデントが前後の行と合っていません")
	}
	return root, nil
}

// splitLines は行に分け、空行とコメントだけの行を落とす。パーサーが扱わない文字はここで弾く。
func splitLines(data []byte) ([]srcLine, *syntaxError) {
	if !utf8.Valid(data) {
		return nil, errAt(1, "UTF-8 として読めません")
	}
	if strings.HasPrefix(string(data), "\xef\xbb\xbf") {
		return nil, errAt(1, "BOM 付きの UTF-8 には対応していません (BOM を外してください)")
	}
	var lines []srcLine
	for i, raw := range strings.Split(string(data), "\n") {
		num := i + 1
		raw = strings.TrimSuffix(raw, "\r")
		for _, r := range raw {
			if r == '\t' {
				return nil, errAt(num, "タブ文字には対応していません (空白を使ってください)")
			}
			if unicode.IsControl(r) {
				return nil, errAt(num, "制御文字 (U+%04X) は書けません", r)
			}
		}
		content := strings.TrimLeft(raw, " ")
		if content == "" || strings.HasPrefix(content, "#") {
			continue
		}
		indent := len(raw) - len(content)
		if indent == 0 {
			if content == "---" || strings.HasPrefix(content, "--- ") || content == "..." {
				return nil, errAt(num, "ドキュメントの区切り (%s) には対応していません (1 ファイルに 1 つの設定だけを書きます)", content[:3])
			}
			if strings.HasPrefix(content, "%") {
				return nil, errAt(num, "ディレクティブ (%%YAML など) には対応していません")
			}
		}
		lines = append(lines, srcLine{num: num, indent: indent, content: strings.TrimRight(content, " ")})
	}
	return lines, nil
}

type yamlParser struct {
	lines []srcLine
	pos   int
}

// peek は次に読む行を返す。
func (p *yamlParser) peek() (srcLine, bool) {
	if p.pos >= len(p.lines) {
		return srcLine{}, false
	}
	return p.lines[p.pos], true
}

// isSeqItem は content が列の項目 (`- ` か `-` だけ) で始まるかを返す。
func isSeqItem(content string) bool {
	return content == "-" || strings.HasPrefix(content, "- ")
}

// splitKey は content が `key:` か `key: 値` の形なら、キーと残り (コロンのあと) を返す。
func splitKey(content string) (key, rest string, ok bool) {
	key = keyPattern.FindString(content)
	if key == "" {
		return "", "", false
	}
	rest = content[len(key):]
	if rest == ":" {
		return key, "", true
	}
	if strings.HasPrefix(rest, ": ") {
		return key, strings.TrimLeft(rest[1:], " "), true
	}
	return "", "", false
}

// isBlankOrComment は s が空か、コメントだけかを返す。
func isBlankOrComment(s string) bool {
	return s == "" || strings.HasPrefix(s, "#")
}

// parseBlock は indent の深さに並ぶマップか列を読む。
func (p *yamlParser) parseBlock(indent int) (*node, *syntaxError) {
	l, _ := p.peek()
	if isSeqItem(l.content) {
		return p.parseSeq(indent)
	}
	return p.parseMap(indent)
}

// parseMap は indent の深さに並ぶ `key: 値` を読む。
func (p *yamlParser) parseMap(indent int) (*node, *syntaxError) {
	first, _ := p.peek()
	n := &node{kind: mapNode, line: first.num}
	seen := map[string]int{}
	for {
		l, ok := p.peek()
		if !ok || l.indent < indent {
			return n, nil
		}
		if l.indent > indent {
			return nil, errAt(l.num, "インデントが前後の行と合っていません")
		}
		if isSeqItem(l.content) {
			return nil, errAt(l.num, "マップの途中に列の項目 (-) は書けません")
		}
		key, rest, ok := splitKey(l.content)
		if !ok {
			return nil, unsupported(l.num, l.content, "`key: 値` の形で書いてください (キーに使えるのは英数字と _ と -)")
		}
		if prev, dup := seen[key]; dup {
			return nil, errAt(l.num, "キー %q が重複しています (%d 行目にもあります)", key, prev)
		}
		seen[key] = l.num
		p.pos++

		var value *node
		var err *syntaxError
		if isBlankOrComment(rest) {
			value, err = p.parseNested(l.num, indent, true)
		} else {
			value, err = parseInline(rest, l.num)
		}
		if err != nil {
			return nil, err
		}
		n.entries = append(n.entries, entry{key: key, line: l.num, value: value})
	}
}

// parseNested は、値が同じ行に無いときに続く行を読む。より深い行があればそのブロック、無ければ null。
// allowIndentless が真なら、同じ深さに並ぶ列 (`key:` の直下にインデント無しで `- ` を書く形) も受け付ける。
func (p *yamlParser) parseNested(line, indent int, allowIndentless bool) (*node, *syntaxError) {
	next, ok := p.peek()
	switch {
	case ok && next.indent > indent:
		return p.parseBlock(next.indent)
	case ok && allowIndentless && next.indent == indent && isSeqItem(next.content):
		return p.parseSeq(indent)
	default:
		return &node{kind: nullNode, line: line}, nil
	}
}

// parseSeq は indent の深さに並ぶ `- 項目` を読む。
func (p *yamlParser) parseSeq(indent int) (*node, *syntaxError) {
	first, _ := p.peek()
	n := &node{kind: seqNode, line: first.num}
	for {
		l, ok := p.peek()
		if !ok || l.indent < indent {
			return n, nil
		}
		if l.indent > indent {
			return nil, errAt(l.num, "インデントが前後の行と合っていません")
		}
		if !isSeqItem(l.content) {
			// インデント無しの列のあとに、親のマップの次のキーが続く場合
			return n, nil
		}
		rest := strings.TrimLeft(l.content[1:], " ")
		itemIndent := l.indent + len(l.content) - len(rest)

		var item *node
		var err *syntaxError
		switch {
		case isBlankOrComment(rest):
			p.pos++
			next, ok := p.peek()
			if ok && next.indent > indent && isSeqItem(next.content) {
				return nil, errAt(next.num, "列の中に列を入れ子にする書き方には対応していません")
			}
			item, err = p.parseNested(l.num, indent, false)
		case isSeqItem(rest):
			return nil, errAt(l.num, "列の中に列を入れ子にする書き方には対応していません")
		default:
			if _, _, isKey := splitKey(rest); isKey {
				// `- key: 値` はマップの 1 項目め。残りのキーは key と同じ桁に並ぶので、
				// この行を「その桁から始まるマップの行」に読み替えて parseMap に渡す
				p.lines[p.pos] = srcLine{num: l.num, indent: itemIndent, content: rest}
				item, err = p.parseMap(itemIndent)
			} else {
				p.pos++
				item, err = parseInline(rest, l.num)
			}
		}
		if err != nil {
			return nil, err
		}
		n.items = append(n.items, item)
	}
}

// unsupported は、対応していない構文で始まる値に、何が対応外かを添えたエラーを返す。
func unsupported(line int, s, fallback string) *syntaxError {
	switch s[0] {
	case '&':
		return errAt(line, "アンカー (&) には対応していません")
	case '*':
		return errAt(line, "エイリアス (*) には対応していません")
	case '!':
		return errAt(line, "タグ (!) には対応していません")
	case '|', '>':
		return errAt(line, "ブロックスカラー (| と >) には対応していません (1 行で書いてください)")
	case '{':
		return errAt(line, "フローマップ ({}) には対応していません (`key: 値` を行に分けて書いてください)")
	case '?':
		return errAt(line, "複合キー (?) には対応していません")
	case '<':
		if strings.HasPrefix(s, "<<:") {
			return errAt(line, "マージキー (<<) には対応していません")
		}
	case '"', '\'':
		return errAt(line, "引用符で囲んだキーには対応していません")
	}
	return errAt(line, "%s", fallback)
}

// parseInline は 1 行に収まる値 (スカラーか、スカラーだけのフロー列) を読む。s は空でなく、前の空白は除いてある。
func parseInline(s string, line int) (*node, *syntaxError) {
	switch s[0] {
	case '[':
		return parseFlowSeq(s, line)
	case '"', '\'':
		text, rest, err := parseQuoted(s, line)
		if err != nil {
			return nil, err
		}
		if err := checkTrailing(rest, line); err != nil {
			return nil, err
		}
		return &node{kind: scalarNode, line: line, text: text, quoted: true}, nil
	}
	if err := checkPlainStart(s, line); err != nil {
		return nil, err
	}
	// 行末のコメントは、空白のあとの # から
	if i := strings.Index(s, " #"); i >= 0 {
		s = strings.TrimRight(s[:i], " ")
	}
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") {
		return nil, errAt(line, "値の中に `: ` があります (文字列なら引用符で囲み、マップなら行を分けて書いてください)")
	}
	return &node{kind: scalarNode, line: line, text: s}, nil
}

// checkPlainStart は、引用符の無いスカラーの先頭に使えない文字 (YAML の指示子) を弾く。
func checkPlainStart(s string, line int) *syntaxError {
	switch s[0] {
	case '&', '*', '!', '|', '>', '{':
		return unsupported(line, s, "")
	case '?', '-', ':':
		// YAML では、直後が空白でなければ普通の文字として書ける。紛らわしいので空白が続く形だけ弾く
		if len(s) == 1 || s[1] == ' ' {
			return errAt(line, "値を %q で始めることはできません (文字列なら引用符で囲んでください)", s[:1])
		}
	case '}', ']', ',', '%', '@', '`', '#':
		return errAt(line, "値を %q で始めることはできません (文字列なら引用符で囲んでください)", s[:1])
	}
	return nil
}

// checkTrailing は、値のあとに残った文字列が空かコメントだけであることを確かめる。
func checkTrailing(rest string, line int) *syntaxError {
	trimmed := strings.TrimLeft(rest, " ")
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "#") && trimmed != rest {
		return nil
	}
	return errAt(line, "値のあとに余分な文字があります: %q", trimmed)
}

// parseQuoted は s の先頭にある引用符付きの文字列を読み、中身と残りを返す。
func parseQuoted(s string, line int) (text, rest string, err *syntaxError) {
	quote := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case quote == '\'' && c == '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), s[i+1:], nil
		case quote == '"' && c == '"':
			return b.String(), s[i+1:], nil
		case quote == '"' && c == '\\':
			if i+1 >= len(s) {
				return "", "", errAt(line, "引用符が閉じていません (複数行にまたがる文字列には対応していません)")
			}
			i++
			switch s[i] {
			case '\\', '"':
				b.WriteByte(s[i])
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				return "", "", errAt(line, `エスケープ \%c には対応していません (使えるのは \\ \" \n \t)`, s[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", "", errAt(line, "引用符が閉じていません (複数行にまたがる文字列には対応していません)")
}

// parseFlowSeq は `[a, "b", c]` の形の、スカラーだけの列を読む。
func parseFlowSeq(s string, line int) (*node, *syntaxError) {
	n := &node{kind: seqNode, line: line}
	rest := strings.TrimLeft(s[1:], " ")
	if strings.HasPrefix(rest, "]") {
		if err := checkTrailing(rest[1:], line); err != nil {
			return nil, err
		}
		return n, nil
	}
	for {
		if rest == "" {
			return nil, errAt(line, "[ が閉じていません (複数行にまたがるフロー列には対応していません)")
		}
		var item *node
		if rest[0] == '"' || rest[0] == '\'' {
			text, after, err := parseQuoted(rest, line)
			if err != nil {
				return nil, err
			}
			item = &node{kind: scalarNode, line: line, text: text, quoted: true}
			rest = strings.TrimLeft(after, " ")
		} else {
			end := strings.IndexAny(rest, ",]")
			if end < 0 {
				return nil, errAt(line, "[ が閉じていません (複数行にまたがるフロー列には対応していません)")
			}
			text := strings.TrimRight(rest[:end], " ")
			if text == "" {
				return nil, errAt(line, "フロー列に空の項目があります")
			}
			if strings.ContainsAny(text, "[{}#") || strings.Contains(text, ": ") || strings.HasSuffix(text, ":") {
				return nil, errAt(line, "フロー列の項目 %q には対応していません (入れ子は書けません。記号を含む文字列は引用符で囲んでください)", text)
			}
			if err := checkPlainStart(text, line); err != nil {
				return nil, err
			}
			item = &node{kind: scalarNode, line: line, text: text}
			rest = rest[end:]
		}
		n.items = append(n.items, item)
		switch {
		case strings.HasPrefix(rest, "]"):
			if err := checkTrailing(rest[1:], line); err != nil {
				return nil, err
			}
			return n, nil
		case strings.HasPrefix(rest, ","):
			rest = strings.TrimLeft(rest[1:], " ")
			if strings.HasPrefix(rest, "]") {
				return nil, errAt(line, "フロー列の最後の , には対応していません")
			}
		default:
			return nil, errAt(line, "フロー列の項目は , で区切ってください")
		}
	}
}

// YAML が文字列以外 (null・真偽値・数値・日付) として読む、引用符の無いスカラーの形。
// YAML 1.1 と 1.2 のどちらかで文字列以外になるものを広めに拾う。
var (
	nonStringWords = map[string]bool{
		"": true, "~": true, "null": true,
		"true": true, "false": true, "yes": true, "no": true, "on": true, "off": true, "y": true, "n": true,
	}
	nonStringPatterns = []*regexp.Regexp{
		regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9][0-9_]*(\.[0-9_]*)?)([eE][-+]?[0-9]+)?$`), // 10 進の整数・小数
		regexp.MustCompile(`^[-+]?0[xX][0-9a-fA-F_]+$`),                                    // 16 進
		regexp.MustCompile(`^[-+]?0[oO][0-7_]+$`),                                          // 8 進
		regexp.MustCompile(`^[-+]?0[bB][01_]+$`),                                           // 2 進
		regexp.MustCompile(`^[-+]?[0-9][0-9_]*(:[0-5]?[0-9])+(\.[0-9_]*)?$`),               // 60 進 (YAML 1.1)
		regexp.MustCompile(`^[-+]?\.(inf|Inf|INF)$|^\.(nan|NaN|NAN)$`),                     // 無限大・非数
		regexp.MustCompile(`^[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}([Tt ].*)?$`),                   // 日付 (YAML 1.1)
	}
)

// looksNonString は、引用符の無いスカラー s を本物の YAML パーサーが文字列以外として読みうるかを返す。
func looksNonString(s string) bool {
	if nonStringWords[strings.ToLower(s)] {
		return true
	}
	for _, re := range nonStringPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

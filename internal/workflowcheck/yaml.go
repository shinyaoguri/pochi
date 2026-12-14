package workflowcheck

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// このファイルは、GitHub Actions のワークフローと複合アクションの YAML を読む、部分集合のパーサー (docs/decisions/0042)。
//
// pochi.yaml のパーサー (internal/config。docs/decisions/0019) とは別に持つ。あちらはスキーマを知っていて狭く読むが、
// ワークフローはスキーマが大きく、人が書く書き方も広い (ブロックの文字列・フローの列・アンカー)。
// 方針は 0019 と同じく「受け付けた文書は、本物の YAML パーサーで読んでも同じ構造になる。それ以外は誤りにする」。
// 型は解釈せず、値はすべて文字列で持つ (`on` も `true` もそのまま)。誤りは診断でファイル単位の「要確認」になる。

// nodeKind は読み取った値の種類。
type nodeKind int

const (
	nullNode nodeKind = iota // 値が書かれていない (`key:` だけ)
	scalarNode
	mapNode
	seqNode
)

// node は読み取った値。エイリアス (`*name`) は、アンカーを付けた node をそのまま指す。
type node struct {
	kind    nodeKind
	line    int     // 値が始まる行 (1 始まり)
	text    string  // scalarNode の中身 (引用符とエスケープを外したあと)
	quoted  bool    // scalarNode が引用符で囲まれていたか
	block   bool    // scalarNode が `|`・`>` のブロックだった (中身は line の次の行から始まる)
	entries []entry // mapNode の中身 (書かれた順)
	items   []*node // seqNode の中身
}

// entry は mapNode の 1 項目。
type entry struct {
	key   string
	line  int
	value *node
}

// get は、マップのキー key の値を返す。マップでないか、キーが無ければ nil。
func (n *node) get(key string) *node {
	if n == nil || n.kind != mapNode {
		return nil
	}
	for _, e := range n.entries {
		if e.key == key {
			return e.value
		}
	}
	return nil
}

// scalar は、文字列の値とその有無を返す。
func (n *node) scalar() (string, bool) {
	if n == nil || n.kind != scalarNode {
		return "", false
	}
	return n.text, true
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

// maxDepth は入れ子の深さの上限。壊れた (か、わざと深くした) 文書でスタックを使い切らないため。
const maxDepth = 100

type yamlParser struct {
	lines   []string // 元の行 (改行と CR を除く)。列の項目を読むとき、`- ` を空白に置き換えることがある
	pos     int      // 次に読む行の添字
	anchors map[string]*node
	depth   int
}

// parseYAML は data を 1 つの文書として読み、ルートの値を返す。
func parseYAML(data []byte) (*node, error) {
	if !utf8.Valid(data) {
		return nil, errAt(1, "UTF-8 として読めません")
	}
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		for _, r := range l {
			if r != '\t' && (r < 0x20 || r == 0x7f) {
				return nil, errAt(i+1, "制御文字 (U+%04X) は書けません", r)
			}
		}
		lines[i] = l
	}
	p := &yamlParser{lines: lines, anchors: map[string]*node{}}

	idx, ok, err := p.nextContent()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errAt(1, "中身が空です")
	}
	if l := lines[idx]; strings.HasPrefix(l, "%") {
		return nil, errAt(idx+1, "ディレクティブ (%%YAML など) には対応していません")
	}
	if isDocMarker(lines[idx], "---") {
		if rest := strings.TrimSpace(lines[idx][3:]); rest != "" && !strings.HasPrefix(rest, "#") {
			return nil, errAt(idx+1, "--- と同じ行に値を書く形には対応していません")
		}
		p.pos = idx + 1
	}
	root, err := p.parseNode(0)
	if err != nil {
		return nil, err
	}
	if root.kind == nullNode {
		return nil, errAt(1, "中身が空です")
	}
	idx, ok, err = p.nextContent()
	if err != nil {
		return nil, err
	}
	if ok {
		if isDocMarker(lines[idx], "---") || isDocMarker(lines[idx], "...") {
			return nil, errAt(idx+1, "1 つのファイルに複数の文書を書く形には対応していません")
		}
		return nil, errAt(idx+1, "インデントが前後の行と合っていません")
	}
	return root, nil
}

func isDocMarker(line, marker string) bool {
	return line == marker || strings.HasPrefix(line, marker+" ")
}

// indentOf は先頭の空白の数を返す。
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// isBlank は、空白 (とタブ) だけの行かを返す。
func isBlank(line string) bool {
	return strings.Trim(line, " \t") == ""
}

// nextContent は、p.pos から空行とコメントだけの行を飛ばし、次に中身のある行の添字を返す (読み進めない)。
func (p *yamlParser) nextContent() (int, bool, error) {
	for i := p.pos; i < len(p.lines); i++ {
		l := p.lines[i]
		if isBlank(l) {
			continue
		}
		rest := strings.TrimLeft(l, " ")
		if strings.HasPrefix(rest, "#") {
			continue
		}
		if strings.HasPrefix(rest, "\t") {
			return 0, false, errAt(i+1, "タブ文字の字下げには対応していません (空白を使ってください)")
		}
		return i, true, nil
	}
	return 0, false, nil
}

// isSeqItem は content が列の項目 (`- ` か `-` だけ) で始まるかを返す。
func isSeqItem(content string) bool {
	return content == "-" || strings.HasPrefix(content, "- ")
}

// isEmptyOrComment は、値の位置に何も書かれていない (コメントだけを含む) かを返す。
func isEmptyOrComment(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || strings.HasPrefix(s, "#")
}

// parseNode は、次の中身のある行から 1 つの値を読む。その行の字下げが minIndent より浅ければ null を返す。
func (p *yamlParser) parseNode(minIndent int) (*node, error) {
	p.depth++
	defer func() { p.depth-- }()
	idx, ok, err := p.nextContent()
	if err != nil {
		return nil, err
	}
	if !ok {
		return &node{kind: nullNode, line: len(p.lines)}, nil
	}
	if p.depth > maxDepth {
		return nil, errAt(idx+1, "入れ子が深すぎます")
	}
	line := p.lines[idx]
	ind := indentOf(line)
	if ind < minIndent {
		return &node{kind: nullNode, line: idx + 1}, nil
	}
	content := line[ind:]
	if isSeqItem(content) {
		return p.parseSeq(ind)
	}
	_, _, isKey, err := splitMapKey(content, idx+1)
	if err != nil {
		return nil, err
	}
	if isKey {
		return p.parseMap(ind)
	}
	p.pos = idx + 1
	return p.parseValue(content, idx, minIndent-1)
}

// parseMap は、字下げ ind に並ぶ `key: 値` を読む。
func (p *yamlParser) parseMap(ind int) (*node, error) {
	n := &node{kind: mapNode}
	seen := map[string]bool{}
	for {
		idx, ok, err := p.nextContent()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		line := p.lines[idx]
		li := indentOf(line)
		if li < ind {
			break
		}
		if li > ind {
			return nil, errAt(idx+1, "インデントが前後の行と合っていません")
		}
		content := line[li:]
		if li == 0 && (isDocMarker(content, "---") || isDocMarker(content, "...")) {
			break // 文書の区切りは parseYAML が誤りにする
		}
		if isSeqItem(content) {
			return nil, errAt(idx+1, "マップの途中に列の項目 (- ) があります")
		}
		key, rest, isKey, err := splitMapKey(content, idx+1)
		if err != nil {
			return nil, err
		}
		if !isKey {
			return nil, errAt(idx+1, "「キー: 値」の形ではありません")
		}
		if key == "<<" {
			return nil, errAt(idx+1, "マージキー (<<) には対応していません")
		}
		if seen[key] {
			return nil, errAt(idx+1, "キー %q が重複しています", key)
		}
		seen[key] = true
		if n.line == 0 {
			n.line = idx + 1
		}
		p.pos = idx + 1
		val, err := p.parseMapValue(rest, idx, ind)
		if err != nil {
			return nil, err
		}
		n.entries = append(n.entries, entry{key: key, line: idx + 1, value: val})
	}
	return n, nil
}

// parseMapValue は、字下げ ind のキーのコロンの後ろ (rest) から値を読む。
func (p *yamlParser) parseMapValue(rest string, idx, ind int) (*node, error) {
	if isEmptyOrComment(rest) {
		return p.blockAfter(idx, ind)
	}
	return p.parseValue(rest, idx, ind)
}

// blockAfter は、行 idx のキーに続く行から値を読む。キーと同じ字下げの列 (`steps:` の下の `- `) も値として読む。
func (p *yamlParser) blockAfter(idx, ind int) (*node, error) {
	nidx, ok, err := p.nextContent()
	if err != nil {
		return nil, err
	}
	if ok {
		nl := p.lines[nidx]
		ni := indentOf(nl)
		if ni == ind && isSeqItem(nl[ni:]) {
			return p.parseSeq(ind)
		}
		if ni > ind {
			return p.parseNode(ind + 1)
		}
	}
	return &node{kind: nullNode, line: idx + 1}, nil
}

// parseSeq は、字下げ ind に並ぶ `- 値` を読む。
func (p *yamlParser) parseSeq(ind int) (*node, error) {
	n := &node{kind: seqNode}
	for {
		idx, ok, err := p.nextContent()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		line := p.lines[idx]
		li := indentOf(line)
		if li < ind {
			break
		}
		if li > ind {
			return nil, errAt(idx+1, "インデントが前後の行と合っていません")
		}
		content := line[li:]
		if !isSeqItem(content) {
			// 親のマップの、次のキー (`steps:` と同じ字下げの列の後ろ)。
			break
		}
		if n.line == 0 {
			n.line = idx + 1
		}
		rest := content[1:]
		trimmed := strings.TrimLeft(rest, " ")
		var item *node
		if isEmptyOrComment(trimmed) {
			p.pos = idx + 1
			item, err = p.parseNode(ind + 1)
		} else {
			// `- ` を空白に置き換え、項目の中身を、その列から始まる行として読み直す
			// (`- uses: x` の次の行の `  with:` が、同じマップの続きになる)。
			col := li + 1 + len(rest) - len(trimmed)
			p.lines[idx] = strings.Repeat(" ", col) + trimmed
			p.pos = idx
			item, err = p.parseNode(ind + 1)
		}
		if err != nil {
			return nil, err
		}
		n.items = append(n.items, item)
	}
	return n, nil
}

// splitMapKey は content が `key:` か `key: 値` の形なら、キーと残り (コロンの後ろ) を返す。
func splitMapKey(content string, line int) (key, rest string, ok bool, err error) {
	if content == "" {
		return "", "", false, nil
	}
	switch content[0] {
	case '"', '\'':
		v, after, qerr := parseQuoted(content, line)
		if qerr != nil {
			// 閉じない引用符は、値として読むときに誤りにする。
			return "", "", false, nil
		}
		after = strings.TrimLeft(after, " ")
		if after == ":" || strings.HasPrefix(after, ": ") {
			return v, strings.TrimLeft(after[1:], " "), true, nil
		}
		return "", "", false, nil
	case '?':
		if content == "?" || strings.HasPrefix(content, "? ") {
			return "", "", false, errAt(line, "複合キー (? ) には対応していません")
		}
	case '[', ']', '{', '}', ',', '#', '&', '*', '!', '|', '>', '%', '@', '`':
		return "", "", false, nil
	}
	for i := 0; i < len(content); i++ {
		switch content[i] {
		case '#':
			if i > 0 && content[i-1] == ' ' {
				return "", "", false, nil
			}
		case ':':
			if i+1 == len(content) || content[i+1] == ' ' {
				key = strings.TrimRight(content[:i], " ")
				if key == "" {
					return "", "", false, errAt(line, "キーが空です")
				}
				return key, strings.TrimLeft(content[i+1:], " "), true, nil
			}
		}
	}
	return "", "", false, nil
}

// parseValue は、行 idx の text (キーの後ろか、それだけの行) から値を 1 つ読む。p.pos は idx の次の行を指している。
// parentIndent は親の字下げで、複数行の平文とブロックの文字列は、それより深い行だけを続きとして読む。
func (p *yamlParser) parseValue(text string, idx, parentIndent int) (*node, error) {
	line := idx + 1
	switch text[0] {
	case '&':
		name, after := cutName(text[1:])
		if name == "" {
			return nil, errAt(line, "アンカーの名前がありません")
		}
		after = strings.TrimLeft(after, " ")
		var v *node
		var err error
		if isEmptyOrComment(after) {
			v, err = p.blockAfter(idx, parentIndent)
		} else {
			if _, _, isKey, _ := splitMapKey(after, line); isKey {
				return nil, errAt(line, "キーにアンカーを付ける形には対応していません")
			}
			v, err = p.parseValue(after, idx, parentIndent)
		}
		if err != nil {
			return nil, err
		}
		p.anchors[name] = v
		return v, nil
	case '*':
		name, after := cutName(text[1:])
		if !isEmptyOrComment(after) {
			return nil, errAt(line, "エイリアスの後ろに値は書けません")
		}
		v, ok := p.anchors[name]
		if !ok {
			return nil, errAt(line, "アンカー %q がありません", name)
		}
		return v, nil
	case '!':
		return nil, errAt(line, "タグ (!) には対応していません")
	case '|', '>':
		return p.parseBlockScalar(text, idx, parentIndent)
	case '[', '{':
		return p.parseFlow(text, idx)
	case '"', '\'':
		v, after, err := parseQuoted(text, line)
		if err != nil {
			return nil, err
		}
		if !isEmptyOrComment(after) || (after != "" && !strings.HasPrefix(after, " ")) {
			return nil, errAt(line, "引用符の後ろに余計なものがあります")
		}
		return &node{kind: scalarNode, line: line, text: v, quoted: true}, nil
	case '%', '@', '`':
		return nil, errAt(line, "%q で始まる値は引用符で囲んでください", text[0])
	case '-', '?', ':':
		if len(text) == 1 || text[1] == ' ' {
			return nil, errAt(line, "値の位置に %q は書けません", text[:1])
		}
	}
	return p.parsePlain(text, idx, parentIndent)
}

// cutName は、アンカーかエイリアスの名前と、その後ろを返す。
func cutName(s string) (name, after string) {
	i := strings.IndexAny(s, " ,[]{}")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}

// cutPlainComment は、平文の行末のコメント (空白の後ろの #) を落とす。平文の中の引用符は区切りにならない。
func cutPlainComment(s string) (string, bool) {
	if i := strings.Index(s, " #"); i >= 0 {
		return strings.TrimRight(s[:i], " "), true
	}
	return strings.TrimRight(s, " "), false
}

// checkPlain は、平文の中に YAML が許さない (か、ほかのパーサーと読みが分かれる) 書き方が無いかを確かめる。
func checkPlain(s string, line int) error {
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") {
		return errAt(line, "値の中に「: 」があります (値を引用符で囲むか、| のブロックにしてください)")
	}
	return nil
}

// parsePlain は引用符の無い文字列を読む。次の行から、parentIndent より深い行を続きとして畳む (空行は改行になる)。
func (p *yamlParser) parsePlain(text string, idx, parentIndent int) (*node, error) {
	line := idx + 1
	s, commented := cutPlainComment(text)
	if err := checkPlain(s, line); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString(s)
	blanks := 0
	for !commented && p.pos < len(p.lines) {
		l := p.lines[p.pos]
		if isBlank(l) {
			blanks++
			p.pos++
			continue
		}
		li := indentOf(l)
		c := strings.TrimSpace(l)
		if li <= parentIndent || strings.HasPrefix(c, "#") {
			break
		}
		if strings.HasPrefix(l[li:], "\t") {
			return nil, errAt(p.pos+1, "タブ文字の字下げには対応していません (空白を使ってください)")
		}
		if isSeqItem(c) {
			return nil, errAt(p.pos+1, "複数行の値の続きが「- 」で始まっています (値を引用符で囲むか、| のブロックにしてください)")
		}
		c, commented = cutPlainComment(c)
		if err := checkPlain(c, p.pos+1); err != nil {
			return nil, err
		}
		if blanks > 0 {
			b.WriteString(strings.Repeat("\n", blanks))
		} else {
			b.WriteByte(' ')
		}
		b.WriteString(c)
		blanks = 0
		p.pos++
	}
	return &node{kind: scalarNode, line: line, text: b.String()}, nil
}

// parseQuoted は s の先頭の引用符の文字列を読み、中身と、閉じる引用符の後ろを返す。同じ行で閉じなければ誤り。
func parseQuoted(s string, line int) (string, string, error) {
	q := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if q == '\'' {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				return b.String(), s[i+1:], nil
			}
			b.WriteByte(c)
			continue
		}
		switch c {
		case '"':
			return b.String(), s[i+1:], nil
		case '\\':
			if i+1 >= len(s) {
				return "", "", errAt(line, "複数行にわたる引用符の文字列には対応していません")
			}
			i++
			n, err := unescape(s[i:], &b, line)
			if err != nil {
				return "", "", err
			}
			i += n - 1
		default:
			b.WriteByte(c)
		}
	}
	return "", "", errAt(line, "引用符が閉じていません (複数行にわたる引用符の文字列には対応していません)")
}

// unescape は、二重引用符の中の \ の後ろ (s) を 1 つ読んで b に書き、使ったバイト数を返す。
func unescape(s string, b *strings.Builder, line int) (int, error) {
	simple := map[byte]string{
		'0': "\x00", 'a': "\a", 'b': "\b", 't': "\t", '\t': "\t", 'n': "\n", 'v': "\v", 'f': "\f",
		'r': "\r", 'e': "\x1b", ' ': " ", '"': "\"", '/': "/", '\\': "\\",
		'N': "\u0085", '_': " ", 'L': " ", 'P': " ",
	}
	if r, ok := simple[s[0]]; ok {
		b.WriteString(r)
		return 1, nil
	}
	width := map[byte]int{'x': 2, 'u': 4, 'U': 8}[s[0]]
	if width == 0 || len(s) < 1+width {
		return 0, errAt(line, "知らないエスケープ (\\%c) です", s[0])
	}
	v, err := strconv.ParseUint(s[1:1+width], 16, 32)
	if err != nil || !utf8.ValidRune(rune(v)) {
		return 0, errAt(line, "エスケープ (\\%s) が読めません", s[:1+width])
	}
	b.WriteRune(rune(v))
	return 1 + width, nil
}

// parseBlockScalar は `|`・`>` のブロックの文字列を読む。
func (p *yamlParser) parseBlockScalar(text string, idx, parentIndent int) (*node, error) {
	line := idx + 1
	folded := text[0] == '>'
	chomp := byte(0) // 0: clip、'-': strip、'+': keep
	explicit := 0
	i := 1
indicators:
	for ; i < len(text) && i <= 2; i++ {
		c := text[i]
		switch {
		case (c == '-' || c == '+') && chomp == 0:
			chomp = c
		case c >= '1' && c <= '9' && explicit == 0:
			explicit = int(c - '0')
		default:
			break indicators
		}
	}
	if rest := text[i:]; rest != "" && !(strings.HasPrefix(rest, " ") && isEmptyOrComment(rest)) {
		return nil, errAt(line, "ブロックの文字列の見出し (%s) が読めません", text)
	}

	contentIndent := 0
	if explicit > 0 {
		contentIndent = max(parentIndent, 0) + explicit
	} else {
		for j := p.pos; j < len(p.lines); j++ {
			if !isBlank(p.lines[j]) {
				contentIndent = indentOf(p.lines[j])
				break
			}
		}
		if contentIndent <= parentIndent {
			contentIndent = -1 // 中身が無い
		}
	}

	var lines []string
	for contentIndent > 0 && p.pos < len(p.lines) {
		l := p.lines[p.pos]
		if strings.Trim(l, " ") == "" {
			if len(l) > contentIndent {
				lines = append(lines, l[contentIndent:])
			} else {
				lines = append(lines, "")
			}
			p.pos++
			continue
		}
		if indentOf(l) < contentIndent {
			break
		}
		lines = append(lines, l[contentIndent:])
		p.pos++
	}
	// 後ろの空行は chomp で扱う。
	trail := 0
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
		trail++
	}
	var body string
	if folded {
		body = foldLines(lines)
	} else {
		body = strings.Join(lines, "\n")
	}
	if body != "" {
		switch chomp {
		case 0:
			body += "\n"
		case '+':
			body += "\n" + strings.Repeat("\n", trail)
		}
	} else if chomp == '+' {
		body = strings.Repeat("\n", trail)
	}
	return &node{kind: scalarNode, line: line, text: body, block: true}, nil
}

// foldLines は `>` の中身を畳む。続く普通の行は空白でつなぎ、空行は改行にし、深く字下げした行はそのまま残す。
func foldLines(lines []string) string {
	var b strings.Builder
	first := true
	prevNormal := false
	empties := 0
	for _, l := range lines {
		if l == "" {
			empties++
			continue
		}
		more := l[0] == ' ' || l[0] == '\t'
		switch {
		case first:
			b.WriteString(strings.Repeat("\n", empties))
		case prevNormal && !more && empties == 0:
			b.WriteByte(' ')
		case prevNormal && !more:
			b.WriteString(strings.Repeat("\n", empties))
		default:
			b.WriteString(strings.Repeat("\n", empties+1))
		}
		b.WriteString(l)
		first = false
		prevNormal = !more
		empties = 0
	}
	return b.String()
}

// parseFlow は `[...]`・`{...}` を読む。括弧が閉じるまで次の行もつなぐ。
func (p *yamlParser) parseFlow(text string, idx int) (*node, error) {
	line := idx + 1
	s := cutFlowComment(text)
	for !flowBalanced(s) {
		if p.pos >= len(p.lines) {
			return nil, errAt(line, "括弧が閉じていません")
		}
		next := p.lines[p.pos]
		p.pos++
		if isBlank(next) || strings.HasPrefix(strings.TrimSpace(next), "#") {
			continue
		}
		s += " " + strings.TrimSpace(cutFlowComment(next))
	}
	f := &flowParser{s: s, line: line, anchors: p.anchors}
	v, err := f.value(0)
	if err != nil {
		return nil, err
	}
	f.space()
	if f.i != len(f.s) {
		return nil, errAt(line, "括弧の後ろに余計なものがあります")
	}
	return v, nil
}

// cutFlowComment は、引用符の外の「空白の後ろの #」から後ろを落とす。
func cutFlowComment(s string) string {
	var q byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			} else if c == '\\' && q == '"' {
				i++
			}
		case (c == '"' || c == '\'') && flowTokenStart(s, i):
			q = c
		case c == '#' && i > 0 && s[i-1] == ' ':
			return strings.TrimRight(s[:i], " ")
		}
	}
	return strings.TrimRight(s, " ")
}

// flowTokenStart は、s[i] が値の始まりの位置 (引用符で始まる文字列になりうる位置) かを返す。
func flowTokenStart(s string, i int) bool {
	j := i - 1
	for j >= 0 && s[j] == ' ' {
		j--
	}
	return j < 0 || strings.IndexByte("[{,:", s[j]) >= 0
}

// flowBalanced は、引用符の外の括弧が閉じているかを返す。
func flowBalanced(s string) bool {
	depth := 0
	var q byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			} else if c == '\\' && q == '"' {
				i++
			}
		case (c == '"' || c == '\'') && flowTokenStart(s, i):
			q = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		}
	}
	return depth <= 0 && q == 0
}

// flowParser は 1 つにつないだフローの文字列を読む。
type flowParser struct {
	s       string
	i       int
	line    int
	anchors map[string]*node
}

func (f *flowParser) space() {
	for f.i < len(f.s) && f.s[f.i] == ' ' {
		f.i++
	}
}

func (f *flowParser) value(depth int) (*node, error) {
	if depth > maxDepth {
		return nil, errAt(f.line, "入れ子が深すぎます")
	}
	f.space()
	if f.i >= len(f.s) {
		return nil, errAt(f.line, "括弧の中の値がありません")
	}
	switch c := f.s[f.i]; c {
	case '[':
		return f.seq(depth)
	case '{':
		return f.mapping(depth)
	case '"', '\'':
		v, after, err := parseQuoted(f.s[f.i:], f.line)
		if err != nil {
			return nil, err
		}
		f.i = len(f.s) - len(after)
		return &node{kind: scalarNode, line: f.line, text: v, quoted: true}, nil
	case '&', '*', '!', '|', '>', '%', '@', '`':
		return nil, errAt(f.line, "括弧の中の %q には対応していません", c)
	}
	start := f.i
	for f.i < len(f.s) {
		c := f.s[f.i]
		if strings.IndexByte(",[]{}", c) >= 0 {
			break
		}
		if c == ':' && (f.i+1 == len(f.s) || strings.IndexByte(" ,[]{}", f.s[f.i+1]) >= 0) {
			break
		}
		f.i++
	}
	text := strings.TrimRight(f.s[start:f.i], " ")
	if text == "" {
		return nil, errAt(f.line, "括弧の中の値がありません")
	}
	return &node{kind: scalarNode, line: f.line, text: text}, nil
}

func (f *flowParser) seq(depth int) (*node, error) {
	n := &node{kind: seqNode, line: f.line}
	f.i++ // [
	for {
		f.space()
		if f.i >= len(f.s) {
			return nil, errAt(f.line, "括弧が閉じていません")
		}
		if f.s[f.i] == ']' {
			f.i++
			return n, nil
		}
		v, err := f.value(depth + 1)
		if err != nil {
			return nil, err
		}
		f.space()
		if f.i < len(f.s) && f.s[f.i] == ':' {
			return nil, errAt(f.line, "[ ] の中の「キー: 値」には対応していません")
		}
		n.items = append(n.items, v)
		if err := f.sep(']'); err != nil {
			return nil, err
		}
	}
}

func (f *flowParser) mapping(depth int) (*node, error) {
	n := &node{kind: mapNode, line: f.line}
	seen := map[string]bool{}
	f.i++ // {
	for {
		f.space()
		if f.i >= len(f.s) {
			return nil, errAt(f.line, "括弧が閉じていません")
		}
		if f.s[f.i] == '}' {
			f.i++
			return n, nil
		}
		k, err := f.value(depth + 1)
		if err != nil {
			return nil, err
		}
		if k.kind != scalarNode {
			return nil, errAt(f.line, "{ } のキーは文字列にしてください")
		}
		if seen[k.text] {
			return nil, errAt(f.line, "キー %q が重複しています", k.text)
		}
		seen[k.text] = true
		f.space()
		val := &node{kind: nullNode, line: f.line}
		if f.i < len(f.s) && f.s[f.i] == ':' {
			f.i++
			f.space()
			if f.i < len(f.s) && f.s[f.i] != ',' && f.s[f.i] != '}' {
				if val, err = f.value(depth + 1); err != nil {
					return nil, err
				}
			}
		}
		n.entries = append(n.entries, entry{key: k.text, line: f.line, value: val})
		if err := f.sep('}'); err != nil {
			return nil, err
		}
	}
}

// sep は、値の後ろの `,` か閉じ括弧を確かめる。閉じ括弧は読まずに残す。
func (f *flowParser) sep(end byte) error {
	f.space()
	if f.i >= len(f.s) {
		return errAt(f.line, "括弧が閉じていません")
	}
	switch f.s[f.i] {
	case ',':
		f.i++
		return nil
	case end:
		return nil
	}
	return errAt(f.line, "括弧の中の区切り (,) がありません")
}

package workflowcheck

import (
	"regexp"
	"strings"
)

// このファイルは、`run:` とシェルスクリプトの文面から、呼んでいるコマンドを取り出す。
// シェルを実行も完全な構文解析もせず、コマンドの位置にある語を拾うだけ (docs/decisions/0042)。
// 読み切れない書き方 (閉じない引用符など) は incomplete として返し、診断では「要確認」にする。

// shellWord はシェルの語 1 つ。
type shellWord struct {
	text string // 引用符とエスケープを外した中身
	// dynamic は、中身が変数・式・コマンド置換で決まる (`$X`・`${{ }}`・`$(...)`) ことを表す。
	dynamic bool
}

// shellCmd はコマンド 1 つ。代入 (`A=1`) と包むコマンド (`sudo`・`env`・`time` など) を外したあとの語を持つ。
type shellCmd struct {
	words []shellWord
	line  int // 文面の中の行 (1 始まり)
	// sudo は `sudo` を付けて呼んでいる。
	sudo bool
}

func (c shellCmd) name() string { return c.words[0].text }

func (c shellCmd) args() []string {
	out := make([]string, 0, len(c.words)-1)
	for _, w := range c.words[1:] {
		out = append(out, w.text)
	}
	return out
}

// shellScan は文面から取り出した結果。
type shellScan struct {
	cmds []shellCmd
	// incomplete は、閉じない引用符・括弧などで、途中から読めなかったこと。badLine はその始まりの行。
	incomplete bool
	badLine    int
	// funcs は文面の中で定義した関数の名前 (コマンドとして呼んでも、外の道具は要らない)。
	funcs map[string]bool
}

// scanShell は script からコマンドを取り出す。
func scanShell(script string) shellScan {
	s := shellScan{funcs: map[string]bool{}}
	scanShellInto(script, 0, &s, 0)
	return s
}

const maxShellDepth = 8

func scanShellInto(script string, lineOffset int, out *shellScan, depth int) {
	if depth > maxShellDepth {
		if !out.incomplete {
			out.incomplete = true
			out.badLine = lineOffset + 1
		}
		return
	}
	lx := &shellLexer{s: script, line: 1}
	toks := lx.lex()
	if lx.incomplete && !out.incomplete {
		out.incomplete = true
		out.badLine = lx.badLine + lineOffset
	}
	parseShellTokens(toks, lineOffset, out)
	for _, sub := range lx.subs {
		scanShellInto(sub.text, lineOffset+sub.line-1, out, depth+1)
	}
}

type tokKind int

const (
	tWord tokKind = iota
	tOp
	tRedirect // 後ろの語はリダイレクトの先で、コマンドの語ではない
)

type shellTok struct {
	kind tokKind
	text string
	word shellWord
	line int
}

// subScript はコマンド置換 (`$(...)`・“ `...` “) の中身。外の語とは別に、コマンドを取り出す。
type subScript struct {
	text string
	line int
}

type shellLexer struct {
	s          string
	i          int
	line       int
	toks       []shellTok
	subs       []subScript
	incomplete bool
	badLine    int

	cur      strings.Builder
	curDyn   bool
	inWord   bool
	wordLine int
	heredocs []heredoc // 次の改行の後ろから読み飛ばすヒアドキュメント
}

type heredoc struct {
	delim     string
	stripTabs bool
	line      int // `<<` を書いた行
}

// fail は、ここから先を読み切れないことを覚える (最初の行だけ)。
func (lx *shellLexer) fail() {
	if !lx.incomplete {
		lx.incomplete = true
		lx.badLine = lx.line
	}
}

func (lx *shellLexer) startWord() {
	if !lx.inWord {
		lx.inWord = true
		lx.wordLine = lx.line
	}
}

func (lx *shellLexer) endWord() {
	if !lx.inWord {
		return
	}
	lx.toks = append(lx.toks, shellTok{kind: tWord, word: shellWord{text: lx.cur.String(), dynamic: lx.curDyn}, line: lx.wordLine})
	lx.cur.Reset()
	lx.curDyn = false
	lx.inWord = false
}

func (lx *shellLexer) op(text string) {
	lx.endWord()
	lx.toks = append(lx.toks, shellTok{kind: tOp, text: text, line: lx.line})
}

func (lx *shellLexer) peek(n int) string {
	if lx.i+n > len(lx.s) {
		return lx.s[lx.i:]
	}
	return lx.s[lx.i : lx.i+n]
}

func (lx *shellLexer) lex() []shellTok {
	for lx.i < len(lx.s) {
		c := lx.s[lx.i]
		switch {
		case c == ' ' || c == '\t':
			lx.endWord()
			lx.i++
		case c == '\n':
			lx.op("\n")
			lx.i++
			lx.line++
			lx.skipHeredocs()
		case c == '\\':
			if lx.i+1 < len(lx.s) && lx.s[lx.i+1] == '\n' {
				lx.i += 2
				lx.line++
				continue
			}
			lx.startWord()
			if lx.i+1 < len(lx.s) {
				lx.cur.WriteByte(lx.s[lx.i+1])
			}
			lx.i += 2
		case c == '#' && !lx.inWord:
			for lx.i < len(lx.s) && lx.s[lx.i] != '\n' {
				lx.i++
			}
		case c == '\'':
			lx.startWord()
			end := strings.IndexByte(lx.s[lx.i+1:], '\'')
			if end < 0 {
				lx.fail()
				return lx.finish()
			}
			text := lx.s[lx.i+1 : lx.i+1+end]
			lx.cur.WriteString(text)
			lx.line += strings.Count(text, "\n")
			lx.i += end + 2
		case c == '"':
			lx.startWord()
			if !lx.doubleQuoted() {
				lx.fail()
				return lx.finish()
			}
		case c == '`':
			lx.startWord()
			lx.curDyn = true
			end := strings.IndexByte(lx.s[lx.i+1:], '`')
			if end < 0 {
				lx.fail()
				return lx.finish()
			}
			text := lx.s[lx.i+1 : lx.i+1+end]
			lx.subs = append(lx.subs, subScript{text: text, line: lx.line})
			lx.line += strings.Count(text, "\n")
			lx.i += end + 2
		case c == '$':
			lx.startWord()
			if !lx.dollar() {
				lx.fail()
				return lx.finish()
			}
		case c == ';':
			switch {
			case strings.HasPrefix(lx.s[lx.i:], ";;&"):
				lx.op(";;")
				lx.i += 3
			case strings.HasPrefix(lx.s[lx.i:], ";;"), strings.HasPrefix(lx.s[lx.i:], ";&"):
				lx.op(";;")
				lx.i += 2
			default:
				lx.op(";")
				lx.i++
			}
		case c == '&':
			if lx.peek(2) == "&&" {
				lx.op("&&")
				lx.i += 2
			} else if lx.peek(2) == "&>" {
				lx.redirect(2)
			} else {
				lx.op("&")
				lx.i++
			}
		case c == '|':
			if lx.peek(2) == "||" {
				lx.op("||")
				lx.i += 2
			} else {
				lx.op("|")
				if lx.peek(2) == "|&" {
					lx.i++
				}
				lx.i++
			}
		case c == '(' && lx.inWord && strings.HasSuffix(lx.cur.String(), "="):
			// 配列の代入 `a=(x y)`・`a+=(z)`。括弧の中はコマンドではない。
			end := matchParen(lx.s[lx.i:], 0)
			if end < 0 {
				lx.fail()
				return lx.finish()
			}
			text := lx.s[lx.i : lx.i+end+1]
			lx.cur.WriteString(text)
			lx.line += strings.Count(text, "\n")
			lx.i += end + 1
		case c == '(' && !lx.inWord && lx.peek(2) == "((":
			// 算術 `(( ... ))`・`for (( ... ))`。コマンドではないので、1 つの語にまとめる。
			end := matchParen(lx.s[lx.i:], 0)
			if end < 0 {
				lx.fail()
				return lx.finish()
			}
			lx.startWord()
			lx.cur.WriteString(lx.s[lx.i : lx.i+end+1])
			lx.curDyn = true
			lx.line += strings.Count(lx.s[lx.i:lx.i+end+1], "\n")
			lx.i += end + 1
		case c == '(' || c == ')':
			lx.op(string(c))
			lx.i++
		case (c == '<' || c == '>') && lx.peek(2)[1:] == "(" && len(lx.peek(2)) == 2:
			// プロセス置換 `<(...)`。中身は別にコマンドを取り出し、語としては中身で決まるものにする。
			end := matchParen(lx.s[lx.i:], 1)
			if end < 0 {
				lx.fail()
				return lx.finish()
			}
			text := lx.s[lx.i+2 : lx.i+end]
			lx.startWord()
			lx.cur.WriteString(lx.s[lx.i : lx.i+end+1])
			lx.curDyn = true
			lx.subs = append(lx.subs, subScript{text: text, line: lx.line})
			lx.line += strings.Count(text, "\n")
			lx.i += end + 1
		case c == '<' || c == '>':
			// `2>` の 2 は語ではなくファイル記述子。
			if lx.inWord && !lx.curDyn && isDigits(lx.cur.String()) {
				lx.cur.Reset()
				lx.inWord = false
			}
			if lx.peek(3) == "<<<" {
				lx.redirect(3)
			} else if lx.peek(2) == "<<" {
				lx.heredocStart()
			} else {
				n := 1
				for _, p := range []string{">>", ">&", "<&", ">|", "<>"} {
					if lx.peek(2) == p {
						n = 2
					}
				}
				lx.redirect(n)
			}
		default:
			lx.startWord()
			lx.cur.WriteByte(c)
			lx.i++
		}
	}
	return lx.finish()
}

func (lx *shellLexer) finish() []shellTok {
	lx.endWord()
	return lx.toks
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (lx *shellLexer) redirect(n int) {
	lx.endWord()
	lx.toks = append(lx.toks, shellTok{kind: tRedirect, text: lx.s[lx.i : lx.i+n], line: lx.line})
	lx.i += n
}

// heredocStart は `<<DELIM`・`<<-DELIM` を読み、次の改行の後ろを読み飛ばすよう覚える。
func (lx *shellLexer) heredocStart() {
	lx.endWord()
	lx.i += 2
	strip := false
	if lx.i < len(lx.s) && lx.s[lx.i] == '-' {
		strip = true
		lx.i++
	}
	for lx.i < len(lx.s) && (lx.s[lx.i] == ' ' || lx.s[lx.i] == '\t') {
		lx.i++
	}
	start := lx.i
	for lx.i < len(lx.s) && !strings.ContainsRune(" \t\n;&|<>()", rune(lx.s[lx.i])) {
		lx.i++
	}
	delim := strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(lx.s[start:lx.i])
	if delim == "" {
		lx.fail()
		return
	}
	lx.heredocs = append(lx.heredocs, heredoc{delim: delim, stripTabs: strip, line: lx.line})
}

// skipHeredocs は、改行の直後に、覚えておいたヒアドキュメントの本文を読み飛ばす。
func (lx *shellLexer) skipHeredocs() {
	for _, h := range lx.heredocs {
		found := false
		for lx.i < len(lx.s) {
			end := strings.IndexByte(lx.s[lx.i:], '\n')
			var l string
			if end < 0 {
				l = lx.s[lx.i:]
				lx.i = len(lx.s)
			} else {
				l = lx.s[lx.i : lx.i+end]
				lx.i += end + 1
				lx.line++
			}
			if h.stripTabs {
				l = strings.TrimLeft(l, "\t")
			}
			if l == h.delim {
				found = true
				break
			}
		}
		if !found && !lx.incomplete {
			lx.incomplete = true
			lx.badLine = h.line
		}
	}
	lx.heredocs = nil
}

// doubleQuoted は `"..."` を読む。中の `$` は語を dynamic にし、`$(...)` の中身は別に取り出す。
func (lx *shellLexer) doubleQuoted() bool {
	lx.i++ // "
	for lx.i < len(lx.s) {
		c := lx.s[lx.i]
		switch c {
		case '"':
			lx.i++
			return true
		case '\\':
			if lx.i+1 < len(lx.s) {
				n := lx.s[lx.i+1]
				if strings.IndexByte("$`\"\\\n", n) >= 0 {
					if n != '\n' {
						lx.cur.WriteByte(n)
					} else {
						lx.line++
					}
					lx.i += 2
					continue
				}
			}
			lx.cur.WriteByte(c)
			lx.i++
		case '$':
			if !lx.dollar() {
				return false
			}
		case '`':
			lx.curDyn = true
			end := strings.IndexByte(lx.s[lx.i+1:], '`')
			if end < 0 {
				return false
			}
			lx.subs = append(lx.subs, subScript{text: lx.s[lx.i+1 : lx.i+1+end], line: lx.line})
			lx.i += end + 2
		default:
			if c == '\n' {
				lx.line++
			}
			lx.cur.WriteByte(c)
			lx.i++
		}
	}
	return false
}

// dollar は `$` で始まるもの (`${{ }}`・`$(...)`・`$((...))`・`${...}`・`$NAME`) を読み、語を dynamic にする。
func (lx *shellLexer) dollar() bool {
	rest := lx.s[lx.i:]
	switch {
	case strings.HasPrefix(rest, "${{"):
		end := strings.Index(rest, "}}")
		if end < 0 {
			return false
		}
		lx.cur.WriteString(rest[:end+2])
		lx.curDyn = true
		lx.i += end + 2
	case strings.HasPrefix(rest, "$(("):
		end := matchParen(rest, 1)
		if end < 0 {
			return false
		}
		lx.cur.WriteString(rest[:end+1])
		lx.curDyn = true
		lx.i += end + 1
	case strings.HasPrefix(rest, "$("):
		end := matchParen(rest, 1)
		if end < 0 {
			return false
		}
		text := rest[2:end]
		lx.subs = append(lx.subs, subScript{text: text, line: lx.line})
		lx.cur.WriteString(rest[:end+1])
		lx.curDyn = true
		lx.line += strings.Count(text, "\n")
		lx.i += end + 1
	case strings.HasPrefix(rest, "${"):
		end := matchPair(rest, 1, '{', '}')
		if end < 0 {
			return false
		}
		lx.cur.WriteString(rest[:end+1])
		lx.curDyn = true
		lx.i += end + 1
	default:
		n := 1
		switch {
		case len(rest) > 1 && (rest[1] == '_' || (rest[1]|0x20 >= 'a' && rest[1]|0x20 <= 'z')):
			for n < len(rest) && isNameByte(rest[n]) {
				n++
			}
		case len(rest) > 1 && strings.IndexByte("@*#?$!-0123456789", rest[1]) >= 0:
			n = 2
		}
		if n == 1 {
			lx.cur.WriteByte('$') // ただの $
		} else {
			lx.cur.WriteString(rest[:n])
			lx.curDyn = true
		}
		lx.i += n
	}
	return true
}

func isNameByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// matchParen は s[open] の `(` に対応する `)` の位置を返す。引用符の中は数えない。無ければ -1。
func matchParen(s string, open int) int {
	return matchPair(s, open, '(', ')')
}

// matchPair は s[open] の開き括弧 o に対応する閉じ括弧 c の位置を返す。引用符の中は数えない。無ければ -1。
func matchPair(s string, open int, o, cl byte) int {
	depth := 0
	var q byte
	for i := open; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			if c == '\\' && q == '"' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '\\':
			i++
		case o == '(' && c == '#' && (i == open+1 || strings.IndexByte(" \t\n;(", s[i-1]) >= 0):
			// コマンド置換の中のコメントの括弧や引用符は数えない。
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case o == '(' && strings.HasPrefix(s[i:], "<<<"):
			i += 2 // ヒアストリング
		case o == '(' && c == '<' && strings.HasPrefix(s[i:], "<<"):
			// コマンド置換の中のヒアドキュメントの本文は数えない。
			end := skipHeredocBody(s, i)
			if end < 0 {
				return -1
			}
			i = end - 1
		case c == '\'' || c == '"':
			q = c
		case c == o:
			depth++
		case c == cl:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// skipHeredocBody は、s[i] から始まる `<<DELIM` の、本文の終わりの行の次の位置を返す。読めなければ -1。
// 区切りの行の後ろ (同じ行の残り) は呼んだ側が読むよう、本文だけを飛ばしたうえで、区切りの行の後ろへ戻す。
func skipHeredocBody(s string, i int) int {
	j := i + 2
	strip := false
	if j < len(s) && s[j] == '-' {
		strip = true
		j++
	}
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	start := j
	for j < len(s) && !strings.ContainsRune(" \t\n;&|<>()", rune(s[j])) {
		j++
	}
	delim := strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(s[start:j])
	if delim == "" {
		return -1
	}
	nl := strings.IndexByte(s[j:], '\n')
	if nl < 0 {
		return -1
	}
	// 区切りの行の残り (`)"` など) は本文の後ろで読むので、本文を飛ばしたあとに、その残りを前に置き直すことはできない。
	// 残りに括弧が来る書き方 (`$(cat <<EOF` の後ろが改行) だけを受け付け、本文の終わりの行の次から読み続ける。
	if strings.TrimSpace(s[j:j+nl]) != "" {
		return -1
	}
	k := j + nl + 1
	for k <= len(s) {
		e := strings.IndexByte(s[k:], '\n')
		var line string
		next := len(s)
		if e < 0 {
			line = s[k:]
		} else {
			line = s[k : k+e]
			next = k + e + 1
		}
		if strip {
			line = strings.TrimLeft(line, "\t")
		}
		if line == delim {
			return next
		}
		if e < 0 {
			return -1
		}
		k = next
	}
	return -1
}

// assignPattern は、コマンドの前に置く代入 (`NAME=value`・`NAME+=value`・`arr[0]=x`)。
var assignPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[^\]]*\])?\+?=`)

// reservedPrefix は、後ろにコマンドが続く予約語。
var reservedPrefix = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true,
	"!": true, "{": true, "time": true,
}

// reservedEnd は、それだけで終わる予約語 (後ろにコマンドは続かない)。
var reservedEnd = map[string]bool{"fi": true, "done": true, "}": true, "esac": true}

// parseShellTokens は語と演算子の並びを、コマンドごとに分ける。
func parseShellTokens(toks []shellTok, lineOffset int, out *shellScan) {
	var seg []shellTok
	casePattern := false // case の `in` か `;;` の後ろで、`)` までのパターンを読んでいる
	inCase := 0

	flush := func(next string) {
		words := seg
		seg = nil
		if len(words) == 0 {
			return
		}
		if casePattern {
			if words[0].word.text == "esac" {
				casePattern = false
				inCase--
				return
			}
			if next == ")" {
				casePattern = false
			}
			return
		}
		// `name() {` は関数の定義。
		if next == "(" && len(words) == 1 {
			out.funcs[words[0].word.text] = true
			return
		}
		emitCommand(words, lineOffset, out, &inCase, &casePattern)
	}

	inTest := false // `[[ ... ]]` の中。括弧や && はコマンドの区切りではない
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if inTest {
			if t.kind == tWord && t.word.text == "]]" && !t.word.dynamic {
				inTest = false
			}
			continue
		}
		if t.kind == tWord && t.word.text == "[[" && !t.word.dynamic {
			inTest = true
			seg = append(seg, t)
			continue
		}
		switch t.kind {
		case tRedirect:
			if i+1 < len(toks) && toks[i+1].kind == tWord {
				i++ // リダイレクトの先
			}
		case tWord:
			seg = append(seg, t)
		case tOp:
			flush(t.text)
			if t.text == ";;" && inCase > 0 {
				casePattern = true
			}
			if t.text == "(" && i+1 < len(toks) && toks[i+1].kind == tOp && toks[i+1].text == ")" {
				i++ // `name()` の括弧
			}
		}
	}
	flush("")
}

// emitCommand は 1 つのコマンドの語から、代入・予約語・包むコマンドを外し、残りを out に足す。
func emitCommand(toks []shellTok, lineOffset int, out *shellScan, inCase *int, casePattern *bool) {
	words := make([]shellWord, len(toks))
	for i, t := range toks {
		words[i] = t.word
	}
	line := toks[0].line + lineOffset
	sudo := false
	for len(words) > 0 {
		w := words[0]
		if strings.HasPrefix(w.text, "((") {
			return // 算術
		}
		// 代入は、値が変数で決まっても (名前の側は) 代入のまま。
		if assignPattern.MatchString(w.text) {
			words = words[1:]
			continue
		}
		if w.dynamic {
			break
		}
		switch {
		case reservedPrefix[w.text]:
			words = words[1:]
			continue
		case reservedEnd[w.text]:
			if w.text == "esac" && *inCase > 0 {
				*inCase--
			}
			words = words[1:]
			continue
		case w.text == "for" || w.text == "select":
			return
		case w.text == "case":
			*inCase++
			*casePattern = true
			return
		case w.text == "function":
			if len(words) > 1 {
				out.funcs[words[1].text] = true
			}
			return
		}
		break
	}
	words, sudo = unwrap(words)
	if len(words) == 0 {
		if sudo {
			out.cmds = append(out.cmds, shellCmd{words: []shellWord{{text: "sudo"}}, line: line, sudo: true})
		}
		return
	}
	// `bash -c '...'`・`sh -c "..."` は、その文字列の中も見る。
	if n := words[0].text; (n == "bash" || n == "sh" || n == "zsh") && len(words) >= 3 && words[1].text == "-c" && !words[2].dynamic {
		scanShellInto(words[2].text, line-1, out, 1)
		if sudo {
			out.cmds = append(out.cmds, shellCmd{words: []shellWord{{text: "sudo"}}, line: line, sudo: true})
		}
		return
	}
	out.cmds = append(out.cmds, shellCmd{words: words, line: line, sudo: sudo})
}

// wrapperOptsWithArg は、包むコマンドのうち、引数を取るオプション。
var wrapperOptsWithArg = map[string]map[string]bool{
	"sudo":     {"-u": true, "-g": true, "-p": true, "-C": true, "-D": true, "-h": true, "-r": true, "-t": true, "-U": true},
	"env":      {"-u": true, "-S": true, "-P": true},
	"nice":     {"-n": true},
	"xargs":    {"-I": true, "-n": true, "-P": true, "-L": true, "-s": true, "-d": true, "-E": true, "-J": true},
	"timeout":  {"-s": true, "-k": true},
	"gtimeout": {"-s": true, "-k": true},
}

// unwrap は `sudo`・`env`・`time`・`xargs` などの包むコマンドを外し、後ろのコマンドを返す。
func unwrap(words []shellWord) ([]shellWord, bool) {
	sudo := false
	for len(words) > 0 && !words[0].dynamic {
		name := words[0].text
		switch name {
		case "sudo", "env", "nice", "nohup", "time", "exec", "builtin", "xargs", "timeout", "gtimeout", "caffeinate":
		case "command":
			// `command -v x` は在るかを確かめるだけで、呼んではいない。
			if len(words) > 1 && (words[1].text == "-v" || words[1].text == "-V") {
				return nil, sudo
			}
		default:
			return words, sudo
		}
		if name == "sudo" {
			sudo = true
		}
		words = words[1:]
		opts := wrapperOptsWithArg[name]
		for len(words) > 0 && !words[0].dynamic {
			w := words[0].text
			switch {
			case w == "--":
				words = words[1:]
			case strings.HasPrefix(w, "-") && len(w) > 1:
				words = words[1:]
				if opts[w] && len(words) > 0 {
					words = words[1:]
				}
				continue
			case name == "env" && assignPattern.MatchString(w):
				words = words[1:]
				continue
			}
			break
		}
		// timeout は、オプションの後ろの時間も外す。
		if (name == "timeout" || name == "gtimeout") && len(words) > 0 {
			words = words[1:]
		}
	}
	return words, sudo
}

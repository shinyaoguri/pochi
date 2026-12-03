package config

import (
	"strings"
	"testing"
)

// dump は node を比べやすい文字列にする。引用符付きのスカラーは "..." 、無いものはそのまま出す。
func dump(n *node) string {
	switch n.kind {
	case nullNode:
		return "<null>"
	case scalarNode:
		if n.quoted {
			return `"` + n.text + `"`
		}
		return n.text
	case mapNode:
		parts := make([]string, len(n.entries))
		for i, e := range n.entries {
			parts[i] = e.key + "=" + dump(e.value)
		}
		return "{" + strings.Join(parts, " ") + "}"
	default:
		parts := make([]string, len(n.items))
		for i, item := range n.items {
			parts[i] = dump(item)
		}
		return "[" + strings.Join(parts, " ") + "]"
	}
}

func TestParseYAML(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"スカラー", "a: 1\nb: x y\n", "{a=1 b=x y}"},
		{"入れ子のマップ", "a:\n  b:\n    c: 1\nd: 2\n", "{a={b={c=1}} d=2}"},
		{"値の無いキーは null", "a:\nb: 1\n", "{a=<null> b=1}"},
		{"末尾の値の無いキー", "a: 1\nb:\n", "{a=1 b=<null>}"},
		{"コメントと空行", "# 先頭\n\na: 1 # 行末\n  # インデントしたコメント\nb: 2\n", "{a=1 b=2}"},
		{"# の前に空白が無ければ値の一部", "a: x#y\n", "{a=x#y}"},
		{"引用符", "a: \"x # y\"\nb: 'it''s'\nc: \"q\\\"\\\\\\n\\t\"\n", "{a=\"x # y\" b=\"it's\" c=\"q\"\\\n\t\"}"},
		{"引用符のあとのコメント", "a: \"x\" # c\n", `{a="x"}`},
		{"コロンを含む値", "scope: org:mylab\nurl: http://example.com/a\n", "{scope=org:mylab url=http://example.com/a}"},
		{"日本語", "display_name: ぽち 1 号\n", "{display_name=ぽち 1 号}"},
		{"スカラーの列", "a:\n  - x\n  - \"y\"\n", `{a=[x "y"]}`},
		{"インデントしない列", "a:\n- x\n- y\nb: 1\n", "{a=[x y] b=1}"},
		{"マップの列", "a:\n  - k: 1\n    l: 2\n  - k: 3\n", "{a=[{k=1 l=2} {k=3}]}"},
		{"マップの列 (- のあとの空白が多い)", "a:\n  -   k: 1\n      l: 2\n", "{a=[{k=1 l=2}]}"},
		{"マップの列 (- だけの行)", "a:\n  -\n    k: 1\n  - x\n", "{a=[{k=1} x]}"},
		{"列の中のマップに入れ子", "a:\n  - k:\n      m: 1\n    l:\n    - p\n    n: 2\n", "{a=[{k={m=1} l=[p] n=2}]}"},
		{"フロー列", "a: [x, \"y, z\", 'w']\nb: []\nc: [ p ] # c\n", `{a=[x "y, z" "w"] b=[] c=[p]}`},
		{"CRLF", "a: 1\r\nb:\r\n  - x\r\n", "{a=1 b=[x]}"},
		{"末尾に改行が無い", "a: 1", "{a=1}"},
		{"最上位の列", "- a\n- b\n", "[a b]"},
		{"ハイフンや符号で始まる値", "a: -1\nb: -x\nc: ?x\n", "{a=-1 b=-x c=?x}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, err := parseYAML([]byte(tt.in))
			if err != nil {
				t.Fatalf("parseYAML: %v", err)
			}
			if got := dump(root); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// 対応していない構文と壊れた構文は、黙って別の意味に読まずにエラーにする。
func TestParseYAMLRejects(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantLine int
		wantMsg  string // エラーに含まれるべき文字列
	}{
		{"空", "", 1, "空"},
		{"コメントだけ", "# x\n\n", 1, "空"},
		{"アンカー", "a: &x 1\n", 1, "アンカー"},
		{"エイリアス", "a: 1\nb: *x\n", 2, "エイリアス"},
		{"マージキー", "a:\n  <<: *x\n", 2, "マージキー"},
		{"タグ", "a: !!str 1\n", 1, "タグ"},
		{"ブロックスカラー |", "a: |\n  x\n", 1, "ブロックスカラー"},
		{"ブロックスカラー >-", "a: >-\n  x\n", 1, "ブロックスカラー"},
		{"フローマップ", "a: {b: 1}\n", 1, "フローマップ"},
		{"列の項目のフローマップ", "a:\n  - {b: 1}\n", 2, "フローマップ"},
		{"ドキュメントの開始", "---\na: 1\n", 1, "ドキュメントの区切り"},
		{"複数ドキュメント", "a: 1\n---\nb: 2\n", 2, "ドキュメントの区切り"},
		{"ドキュメントの終了", "a: 1\n...\n", 2, "ドキュメントの区切り"},
		{"ディレクティブ", "%YAML 1.2\na: 1\n", 1, "ディレクティブ"},
		{"複合キー", "? a\n: 1\n", 1, "複合キー"},
		{"引用符で囲んだキー", "\"a\": 1\n", 1, "引用符で囲んだキー"},
		{"空白を含むキー", "a b: 1\n", 1, "key: 値"},
		{"コロンの前に空白", "a : 1\n", 1, "key: 値"},
		{"キーだけでコロンが無い", "a: 1\nb\n", 2, "key: 値"},
		{"重複したキー", "a: 1\nb: 2\na: 3\n", 3, "重複"},
		{"列の中のマップで重複したキー", "a:\n  - k: 1\n    k: 2\n", 3, "重複"},
		{"タブのインデント", "a:\n\tb: 1\n", 2, "タブ"},
		{"複数行にまたがる値", "a: x\n  y\n", 2, "インデント"},
		{"複数行にまたがる列の項目", "a:\n  - x\n    y\n", 3, "インデント"},
		{"深すぎるインデント", "a: 1\n  b: 2\n", 2, "インデント"},
		{"浅すぎるインデント", "a:\n    b: 1\n  c: 2\n", 3, "インデント"},
		{"先頭の行のインデント", "  a: 1\n", 1, "最上位"},
		{"マップの途中の列", "a: 1\n- x\n", 2, "列の項目"},
		{"列の途中のマップ", "a:\n  - x\n  b: 1\n", 3, "インデント"},
		{"列の入れ子", "a:\n  - - x\n", 2, "入れ子"},
		{"列の入れ子 (行を分ける)", "a:\n  -\n    - x\n", 3, "入れ子"},
		{"閉じていない二重引用符", "a: \"x\n", 1, "引用符が閉じていません"},
		{"閉じていない一重引用符", "a: 'x\n", 1, "引用符が閉じていません"},
		{"対応していないエスケープ", "a: \"\\x41\"\n", 1, "エスケープ"},
		{"引用符のあとの余分な文字", "a: \"x\" y\n", 1, "余分な文字"},
		{"引用符の直後の #", "a: \"x\"#y\n", 1, "余分な文字"},
		{"値の中の `: `", "a: b: c\n", 1, "`: `"},
		{"値の末尾のコロン", "a: b:\n", 1, "`: `"},
		{"閉じていないフロー列", "a: [x, y\n", 1, "[ が閉じていません"},
		{"複数行のフロー列", "a: [x,\n  y]\n", 1, "[ が閉じていません"},
		{"入れ子のフロー列", "a: [[x]]\n", 1, "対応していません"},
		{"フロー列の中のマップ", "a: [k: v]\n", 1, "対応していません"},
		{"フロー列の空の項目", "a: [x, , y]\n", 1, "空の項目"},
		{"フロー列の末尾の ,", "a: [x, ]\n", 1, "最後の ,"},
		{"フロー列の区切り忘れ", "a: [\"x\" \"y\"]\n", 1, ", で区切"},
		{"フロー列のあとの余分な文字", "a: [x] y\n", 1, "余分な文字"},
		{"フロー列の中のアンカー", "a: [&x y]\n", 1, "アンカー"},
		{"値の先頭の指示子 @", "a: @x\n", 1, "始めることはできません"},
		{"値の先頭の指示子 `", "a: `x`\n", 1, "始めることはできません"},
		{"値の先頭の ]", "a: ]\n", 1, "始めることはできません"},
		{"BOM", "\xef\xbb\xbfa: 1\n", 1, "BOM"},
		{"UTF-8 でない", "a: \xff\n", 1, "UTF-8"},
		{"制御文字", "a: x\x00y\n", 1, "制御文字"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, err := parseYAML([]byte(tt.in))
			if err == nil {
				t.Fatalf("エラーになるはずが読めた: %s", dump(root))
			}
			if err.line != tt.wantLine {
				t.Errorf("行 = %d, want %d (%s)", err.line, tt.wantLine, err.msg)
			}
			if !strings.Contains(err.msg, tt.wantMsg) {
				t.Errorf("エラー %q が %q を含まない", err.msg, tt.wantMsg)
			}
		})
	}
}

func TestLooksNonString(t *testing.T) {
	nonStrings := []string{
		"~", "null", "Null", "NULL", "true", "False", "yes", "No", "on", "OFF", "y", "N",
		"0", "12", "-1", "+1", "1_000", "012", "1.5", ".5", "1e3", "1.", "0x1F", "0o17", "0b101",
		".inf", "-.Inf", ".NaN", "1:30", "190:20:30", "2026-12-04", "2026-12-04T10:00:00Z",
	}
	for _, s := range nonStrings {
		if !looksNonString(s) {
			t.Errorf("looksNonString(%q) = false, want true", s)
		}
	}
	stringsOK := []string{
		"mac-mini-1", "60s", "1h30m", "org:mylab", "arm64", "1f-mac", "v1", "x86_64", "macos-26",
		"Default", "ぽち 1 号", "truthy", "nullable", "1.2.3", "2026-12", "e3", "0xZZ", "-", "none",
	}
	for _, s := range stringsOK {
		if looksNonString(s) {
			t.Errorf("looksNonString(%q) = true, want false", s)
		}
	}
}

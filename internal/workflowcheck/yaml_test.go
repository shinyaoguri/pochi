package workflowcheck

import (
	"strconv"
	"strings"
	"testing"
)

// dump は node を比べやすい 1 行の文字列にする。文字列は Go の引用、null は null。
func dump(n *node) string {
	switch n.kind {
	case scalarNode:
		return strconv.Quote(n.text)
	case mapNode:
		parts := make([]string, len(n.entries))
		for i, e := range n.entries {
			parts[i] = strconv.Quote(e.key) + ":" + dump(e.value)
		}
		return "{" + strings.Join(parts, ",") + "}"
	case seqNode:
		parts := make([]string, len(n.items))
		for i, it := range n.items {
			parts[i] = dump(it)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	return "null"
}

func TestParseYAMLAccepts(t *testing.T) {
	// 期待値は、Ruby の Psych (YAML 1.1) で読んだ構造と同じにしてある (型は文字列に揃えて比べた)。
	tests := []struct {
		name, src, want string
	}{
		{
			name: "ワークフローの骨組み",
			src: `name: CI
on:
  push:
    branches: [main]
  pull_request:
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          lfs: true
      - name: Build
        run: |
          npm ci
          npm test
`,
			want: `{"name":"CI","on":{"push":{"branches":["main"]},"pull_request":null},"jobs":{"test":{"runs-on":"ubuntu-latest","steps":[{"uses":"actions/checkout@v7","with":{"lfs":"true"}},{"name":"Build","run":"npm ci\nnpm test\n"}]}}}`,
		},
		{
			name: "キーと同じ字下げの列",
			src: `steps:
- run: a
- uses: b
  with:
    x: 1
after: z
`,
			want: `{"steps":[{"run":"a"},{"uses":"b","with":{"x":"1"}}],"after":"z"}`,
		},
		{
			name: "コメントと先頭の ---",
			src: `# 先頭のコメント
---
a: 1 # 行末
# 途中
b: "x # y" # 引用符の中は残る
c: echo "q # r"
`,
			want: `{"a":"1","b":"x # y","c":"echo \"q"}`,
		},
		{
			name: "ブロックの文字列の chomp",
			src:  "clip: |\n  a\n\n  b\n\n\nstrip: |-\n  a\nkeep: |+\n  a\n\n\nlast: x\n",
			want: `{"clip":"a\n\nb\n","strip":"a","keep":"a\n\n\n","last":"x"}`,
		},
		{
			name: "畳むブロック",
			src:  "f: >\n  one\n  two\n\n  three\n    deep\n  four\n",
			want: `{"f":"one two\nthree\n  deep\nfour\n"}`,
		},
		{
			name: "ブロックの中のコメント風の行と浅い行",
			src:  "run: |\n  # これは中身\n    x\n#これはコメント\nnext: y\n",
			want: `{"run":"# これは中身\n  x\n","next":"y"}`,
		},
		{
			name: "字下げを指定したブロック",
			src:  "a: |2\n    x\n  y\n",
			want: `{"a":"  x\ny\n"}`,
		},
		{
			name: "複数行の平文",
			src:  "if: github.event_name == 'push' &&\n  github.ref == 'refs/heads/main'\n\n  || always()\nnext: 1\n",
			want: `{"if":"github.event_name == 'push' && github.ref == 'refs/heads/main'\n|| always()","next":"1"}`,
		},
		{
			name: "フローの列とマップ",
			src:  "a: [self-hosted, \"macOS\", 'AR''M64']\nb: { node-version: 24, cache: npm }\nc: []\nd: {}\ne: {k: [1, {x: y}], u: https://x.example/a:b}\n",
			want: `{"a":["self-hosted","macOS","AR'M64"],"b":{"node-version":"24","cache":"npm"},"c":[],"d":{},"e":{"k":["1",{"x":"y"}],"u":"https://x.example/a:b"}}`,
		},
		{
			name: "複数行のフロー",
			src:  "matrix:\n  os: [\n    ubuntu-latest, # 行末\n    macos-latest,\n  ]\n  n: 1\n",
			want: `{"matrix":{"os":["ubuntu-latest","macos-latest"],"n":"1"}}`,
		},
		{
			name: "二重引用符のエスケープ",
			src:  `a: "x\ty\n\"z\" \u00e9 \\"` + "\n" + `"quoted key": v` + "\n",
			want: `{"a":"x\ty\n\"z\" é \\","quoted key":"v"}`,
		},
		{
			name: "アンカーとエイリアス",
			src:  "base: &env\n  A: 1\njob:\n  env: *env\nlist:\n  - &item one\n  - *item\n",
			want: `{"base":{"A":"1"},"job":{"env":{"A":"1"}},"list":["one","one"]}`,
		},
		{
			name: "入れ子の列と、値の無い項目",
			src:  "a:\n  - - x\n    - y\n  -\n  - z\n",
			want: `{"a":[["x","y"],null,"z"]}`,
		},
		{
			name: "キーの後ろの行に置いた値",
			src:  "a:\n  plain\n  more\nb:\n  \"q\"\n",
			want: `{"a":"plain more","b":"q"}`,
		},
		{
			name: "CRLF と BOM",
			src:  "\xef\xbb\xbfa: 1\r\nb:\r\n  - x\r\n",
			want: `{"a":"1","b":["x"]}`,
		},
		{
			name: "列の項目の中のブロックの文字列",
			src:  "steps:\n  - run: |\n      echo a\n    shell: bash\n",
			want: `{"steps":[{"run":"echo a\n","shell":"bash"}]}`,
		},
		{
			name: "値の中のコロン (空白が続かない)",
			src:  "uses: docker://alpine:3\nurl: http://x\n",
			want: `{"uses":"docker://alpine:3","url":"http://x"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, err := parseYAML([]byte(tt.src))
			if err != nil {
				t.Fatalf("parseYAML: %v", err)
			}
			if got := dump(n); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestParseYAMLLines(t *testing.T) {
	src := "jobs:\n  build:\n    steps:\n      - uses: a\n\n      - run: |\n          x\n"
	n, err := parseYAML([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	steps := n.get("jobs").get("build").get("steps")
	if steps.line != 4 {
		t.Errorf("steps の行 = %d、4 のはず", steps.line)
	}
	if l := steps.items[1].line; l != 6 {
		t.Errorf("2 つ目のステップの行 = %d、6 のはず", l)
	}
	if l := steps.items[1].get("run").line; l != 6 {
		t.Errorf("run の行 = %d、6 のはず", l)
	}
	if v, ok := steps.items[0].get("uses").scalar(); !ok || v != "a" {
		t.Errorf("uses = %q, %v", v, ok)
	}
	if n.get("missing") != nil || steps.get("x") != nil {
		t.Error("無いキーやマップでないものの get は nil のはず")
	}
}

func TestParseYAMLRejects(t *testing.T) {
	tests := []struct {
		name, src string
		line      int
		msg       string
	}{
		{"空", "# だけ\n\n", 1, "空"},
		{"タブの字下げ", "a:\n\tb: 1\n", 2, "タブ"},
		{"重複したキー", "a: 1\nb: 2\na: 3\n", 3, "重複"},
		{"タグ", "a: !!str 1\n", 1, "タグ"},
		{"複数の文書", "a: 1\n---\nb: 2\n", 2, "複数の文書"},
		{"閉じない二重引用符", "a: \"x\n  y\"\n", 1, "引用符"},
		{"閉じない括弧", "a: [x, y\nb: 1\n", 1, "括弧"},
		{"知らないアンカー", "a: *nope\n", 1, "アンカー"},
		{"浅すぎる続き", "a:\n    b: 1\n  c: 2\n", 3, "インデント"},
		{"値の中の「: 」", "run: echo a: b\n", 1, ": "},
		{"マージキー", "a: &x\n  k: v\nb:\n  <<: *x\n", 4, "マージキー"},
		{"複合キー", "? a\n: b\n", 1, "複合キー"},
		{"キーの形でない行", "a: 1\njust text\n", 2, "キー: 値"},
		{"マップの途中の列", "a:\n  b: 1\n  - c\n", 3, "列の項目"},
		{"続きが列の項目", "a: x\n  - y\n", 2, "- "},
		{"知らないエスケープ", `a: "\q"` + "\n", 1, "エスケープ"},
		{"引用符の後ろの余計なもの", `a: "x" y` + "\n", 1, "余計"},
		{"フローの列の中のキー", "a: [x: 1]\n", 1, "キー: 値"},
		{"ブロックの見出し", "a: |x\n  y\n", 1, "見出し"},
		{"ディレクティブ", "%YAML 1.2\n---\na: 1\n", 1, "ディレクティブ"},
		{"制御文字", "a: \x01\n", 1, "制御文字"},
		{"UTF-8 でない", "a: \xff\n", 1, "UTF-8"},
		{"入れ子が深すぎる", "a: " + strings.Repeat("[", 200) + strings.Repeat("]", 200) + "\n", 1, "深すぎ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, err := parseYAML([]byte(tt.src))
			if err == nil {
				t.Fatalf("誤りにならず %s を返した", dump(n))
			}
			se, ok := err.(*syntaxError)
			if !ok {
				t.Fatalf("誤りの型 = %T", err)
			}
			if se.line != tt.line || !strings.Contains(se.msg, tt.msg) {
				t.Errorf("got %v、%d 行目の %q を含む誤りのはず", err, tt.line, tt.msg)
			}
		})
	}
}

func TestParseYAMLDeepBlockNesting(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 300; i++ {
		b.WriteString(strings.Repeat(" ", i) + "k:\n")
	}
	if _, err := parseYAML([]byte(b.String())); err == nil || !strings.Contains(err.Error(), "深すぎ") {
		t.Errorf("深い入れ子が誤りにならない: %v", err)
	}
}

package workflowcheck

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// names は取り出したコマンドを「行:名前 引数…」で並べる (sudo は先頭に印)。
func names(s shellScan) []string {
	var out []string
	for _, c := range s.cmds {
		prefix := ""
		if c.sudo {
			prefix = "sudo "
		}
		ws := []string{}
		for _, w := range c.words {
			ws = append(ws, w.text)
		}
		out = append(out, fmt.Sprintf("%d:%s%s", c.line, prefix, strings.Join(ws, " ")))
	}
	return out
}

func TestScanShell(t *testing.T) {
	tests := []struct {
		name   string
		script string
		want   []string
	}{
		{"区切り", "npm ci && npm test; echo ok | tee log || exit 1 &\nmake", []string{
			"1:npm ci", "1:npm test", "1:echo ok", "1:tee log", "1:exit 1", "2:make"}},
		{"代入と予約語", "FOO=1 BAR=\"$X\" node a.js\nif [ -f x ]; then gh pr list; else jq . f; fi\nwhile read -r l; do ffmpeg -i \"$l\"; done", []string{
			"1:node a.js", "2:[ -f x ]", "2:gh pr list", "2:jq . f", "3:read -r l", "3:ffmpeg -i $l"}},
		{"for と case は値を読まない", "for f in a b c; do git add \"$f\"; done\ncase \"$x\" in\n  a|b) brew list ;;\n  *.go) go vet ;;\nesac\nmake", []string{
			"1:git add $f", "3:brew list", "4:go vet", "6:make"}},
		{"包むコマンド", "sudo -u root apt-get install -y ffmpeg\nenv -i A=1 python3 x.py\ntime xargs -n 1 gtar -x\ntimeout 10 curl x\ncommand -v gh\nnohup sudo", []string{
			"1:sudo apt-get install -y ffmpeg", "2:python3 x.py", "3:gtar -x", "4:curl x", "6:sudo sudo"}},
		{"コマンド置換とプロセス置換", "v=$(gh api x | jq .a)\necho \"`git rev-parse HEAD`\"\ndiff <(sort a) b", []string{
			"2:echo ", "3:diff <(sort a) b", "1:gh api x", "1:jq .a", "2:git rev-parse HEAD", "3:sort a"}},
		{"ヒアドキュメント", "cat <<'EOF' > f\nffmpeg is not a command here\n  npm too\nEOF\ncat <<-END\n\tbrew install x\n\tEND\nmake", []string{
			"1:cat", "5:cat", "8:make"}},
		{"コメントと継続行", "# npm install\nnpm \\\n  ci # gh\necho '#not' \"a # b\"", []string{
			"2:npm ci", "4:echo #not a # b"}},
		{"リダイレクトの先はコマンドではない", "go test 2>&1 > out.txt\nnode < in.json >> log", []string{
			"1:go test", "2:node"}},
		{"関数の定義", "build() {\n  make all\n}\nfunction deploy {\n  gh release create\n}\nbuild", []string{
			"2:make all", "5:gh release create", "7:build"}},
		{"bash -c の中", "bash -c 'npm ci && npx tsc'", []string{"1:npm ci", "1:npx tsc"}},
		{"配列と算術と [[ ]]", "a=(x y \"z w\")\na+=(\"v: $x\")\nfor ((i = 0; i < 3; i++)); do node a; done\n(( n++ ))\nif [[ -n $x && ( $y == z ) ]]; then gh x; fi", []string{
			"3:node a", "5:[[", "5:gh x"}},
		{"式と変数", "${{ inputs.cmd }} --flag\n$TOOL run\nnode ${{ matrix.v }}", []string{
			"1:${{ inputs.cmd }} --flag", "2:$TOOL run", "3:node ${{ matrix.v }}"}},
		{"中括弧の中の # と入れ子の引用符", "for p in ${a[@]+\"${a[@]}\"}; do echo; done\nif [ ${#a[@]} -gt 0 ]; then jq; fi", []string{
			"1:echo", "2:[ ${#a[@]} -gt 0 ]", "2:jq"}},
		{"コマンド置換の中のコメントとヒアドキュメント", "x=$(cat <<'EOF'\nit's ) not code\nEOF\n)\ny=$(\n  # a ) in a comment\n  gh api z\n)\nz=$(jq -r . <<<\"$y\")", []string{
			"1:cat", "7:gh api z", "9:jq -r ."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := scanShell(tt.script)
			if s.incomplete {
				t.Fatalf("incomplete (行 %d)", s.badLine)
			}
			if got := names(s); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestScanShellDynamicAndFuncs(t *testing.T) {
	s := scanShell("$TOOL x\nnode $X\nhelper() { :; }\n")
	if !s.cmds[0].words[0].dynamic || s.cmds[1].words[0].dynamic || !s.cmds[1].words[1].dynamic {
		t.Errorf("dynamic の印が違う: %+v", s.cmds)
	}
	if !s.funcs["helper"] {
		t.Errorf("関数 helper を覚えていない: %v", s.funcs)
	}
}

func TestScanShellIncomplete(t *testing.T) {
	for _, tt := range []struct {
		script string
		line   int
	}{
		{"echo ok\necho 'unterminated\nnpm ci", 2},
		{"echo \"x", 1},
		{"a\nb=$(gh api\n", 2},
		{"cat <<EOF\nno end", 1},
	} {
		s := scanShell(tt.script)
		if !s.incomplete || s.badLine != tt.line {
			t.Errorf("%q: incomplete=%v 行 %d、%d 行目で読み切れないはず", tt.script, s.incomplete, s.badLine, tt.line)
		}
	}
}

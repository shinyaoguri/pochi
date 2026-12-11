package displaypack

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
)

func file(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }

// renderer に同梱の標準素材は、display/ に写せばそのまま pochi validate を通る。
func TestBuiltinPacksAreValid(t *testing.T) {
	builtin := os.DirFS(filepath.Join(schematest.RepoRoot(t), "renderer", "builtin"))
	fsys := fstest.MapFS{"display/display.json": file(`{"version": 1, "scene": "room", "character": "shiba"}`)}
	err := fs.WalkDir(builtin, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(builtin, name)
		fsys["display/"+name] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Check(fsys)
	if err != nil {
		t.Fatal(err)
	}
	// お知らせも出ないこと = room と shiba を実際に見つけて検査したこと
	if len(result.Problems) > 0 || len(result.Notes) > 0 {
		t.Errorf("問題:\n%v\nお知らせ:\n%v", result.Problems, result.Notes)
	}
}

// character-pack.md に載せた、version から始まる例は、そのまま検査を通る (文書と書式を食い違わせない)。
func TestDocsExamplesAreValid(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join(schematest.RepoRoot(t), "docs", "design", "character-pack.md"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i, part := range strings.Split(string(doc), "```json\n") {
		example, _, closed := strings.Cut(part, "```")
		if i == 0 || !closed {
			continue
		}
		var keys map[string]json.RawMessage
		if err := json.Unmarshal([]byte(example), &keys); err != nil {
			t.Errorf("JSON として読めない例がある: %v\n%s", err, example)
			continue
		}
		if keys["version"] == nil {
			continue // 一部だけの例
		}
		kind := displayFile
		if keys["animations"] != nil {
			kind = characterFile
		} else if keys["stage"] != nil {
			kind = sceneFile
		}
		seen[kind]++
		if problems := checkStructure(t, kind, []byte(example)); len(problems) > 0 {
			t.Errorf("文書の %s の例が検査を通らない:\n%v", kind, problems)
		}
	}
	for kind := range kinds {
		if seen[kind] == 0 {
			t.Errorf("character-pack.md に %s の例が無い", kind)
		}
	}
}

// この検査を呼ぶのは pochi validate だけ。エージェントとその同期は display/ を解釈しない (docs/decisions/0012・0030)。
// ほかから import されたら、パックの誤りでランナーの構成の反映が止まりうる。
func TestOnlyValidateImportsThisPackage(t *testing.T) {
	const self = "github.com/shinyaoguri/pochi/internal/displaypack"
	root := schematest.RepoRoot(t)
	var importers []string
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range parsed.Imports {
				if imported, _ := strconv.Unquote(spec.Path.Value); imported == self {
					rel, _ := filepath.Rel(root, name)
					importers = append(importers, filepath.ToSlash(rel))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"cmd/pochi/validate.go"}; !reflect.DeepEqual(importers, want) {
		t.Errorf("displaypack を import しているのは %v, want %v", importers, want)
	}
}

func TestCheckWithoutDisplay(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"display/ が無い":            {"pochi.yaml": file("")},
		"display がファイル":           {"display": file("x")},
		"display/ に README だけがある": {"display/README.md": file("x")},
	} {
		result, err := Check(fsys)
		if err != nil || len(result.Problems) > 0 || len(result.Notes) > 0 {
			t.Errorf("%s: 何も見つからないはず: %+v, %v", name, result, err)
		}
	}
}

// 問題には、JSON の中の行と項目が付き、行の順に並ぶ。
func TestProblemLines(t *testing.T) {
	fsys := fstest.MapFS{
		"display/display.json": file(`{"version": 1}`),
		"display/characters/neko/character.json": file(`{
  "version": 1,
  "animations": {
    "idle": [
      { "image": "idle.png" },
      { "image": "../x.png",
        "fsp": 4 }
    ],
    "idle": { "image": "gone.png" }
  },
  "lines": {
    "working":
      "{name}"
  }
}
`),
	}
	result, err := Check(fsys)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range result.Problems {
		got = append(got, strconv.Itoa(p.Line)+" "+p.Field)
	}
	// 同じキーを 2 回書くと、JavaScript と同じく最後のものだけが使われる
	want := []string{"9 animations.idle", "9 animations.idle.image", "13 lines.working"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("問題 = %q, want %q\n%v", got, want, result.Problems)
	}
	const first = "display/characters/neko/character.json:9: animations.idle: "
	if s := result.Problems[0].String(); !strings.HasPrefix(s, first) {
		t.Errorf("表示の形が違う: %q", s)
	}
}

func TestParseJSON(t *testing.T) {
	tests := []struct {
		name     string
		data     string
		wantLine int // 0 なら読める
	}{
		{"BOM は読み飛ばす", "\ufeff{}", 0},
		{"途中で終わる", "{\n\"a\": 1,\n", 2},
		{"末尾のカンマ", "{\n\"a\": 1,\n}", 3},
		{"コメント", "{\n// x\n}", 2},
		{"値のあとに余計なもの", "{}\n{}", 2},
		{"読めない大きさの数", "{\n\n\"a\": 1e999}", 3},
		{"空のファイル", "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseJSON([]byte(tt.data))
			got := 0
			if err != nil {
				got = err.line
			}
			if got != tt.wantLine {
				t.Errorf("行 = %d, want %d (%+v)", got, tt.wantLine, err)
			}
		})
	}
}

// シンボリックリンクはたどらない (リンクそのものの指摘は config.Load がする)。
func TestSymlinkIsNotFollowed(t *testing.T) {
	fsys := fstest.MapFS{
		"display/display.json":                   file(`{"version": 1}`),
		"display/characters/neko/character.json": file(`{"version": 1, "animations": {"idle": {"image": "a.png"}}}`),
		"display/characters/neko/a.png":          {Data: []byte("../../../secret"), Mode: fs.ModeSymlink},
		"secret":                                 file("x"),
	}
	result, err := Check(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if got := places(result.Problems); !reflect.DeepEqual(got, []string{"characters/neko/character.json: animations.idle.image"}) {
		t.Errorf("問題 = %v", result.Problems)
	}
}

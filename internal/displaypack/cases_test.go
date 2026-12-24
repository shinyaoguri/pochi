package displaypack

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
)

const schemaDir = "schema/display/v1"

// structureCase は、JSON 1 つの構造の例 (schema/display/v1/cases/<種類>.json)。
// 同じ例を、ここ (Go の検査と JSON Schema) と renderer/test/pack-cases.test.js (JS の検査) が読む。
type structureCase struct {
	Name string `json:"name"`
	// Result は判定。valid はどの検査でも通る。invalid はどの検査でも落ちる。
	// unknown_key は知らないキーだけが誤りの例で、pochi validate では落ち、renderer と JSON Schema では通る
	Result string `json:"result"`
	// At は問題の項目。1 つの例に問題は 1 つだけ
	At  string          `json:"at"`
	Doc json.RawMessage `json:"doc"`
}

// filesCase は、display/ のファイル一式の例 (cases/files.json)。構造はどれも正しく、参照するファイルの側に問題がある。
type filesCase struct {
	Name  string `json:"name"`
	Files map[string]struct {
		JSON json.RawMessage `json:"json"`
		Text *string         `json:"text"`
		PNG  []int           `json:"png"` // 幅と高さ
	} `json:"files"`
	Problems []string `json:"problems"` // 「ファイル」か「ファイル: 項目」
	Notes    []string `json:"notes"`
}

func readCases[T any](t *testing.T, name string) []T {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(schematest.RepoRoot(t), filepath.FromSlash(schemaDir), "cases", name))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cases []T
	if err := dec.Decode(&cases); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(cases) == 0 {
		t.Fatalf("%s: 例が 1 つも無い", name)
	}
	return cases
}

// kinds は、JSON の種類ごとの検査。
var kinds = map[string]func(*checker, *node){
	displayFile:   (*checker).display,
	characterFile: (*checker).character,
	sceneFile:     (*checker).scene,
}

func loadSchema(t *testing.T, kind string) *schematest.Schema {
	t.Helper()
	return schematest.Load(t, path.Join(schemaDir, strings.TrimSuffix(kind, ".json")+".schema.json"))
}

func checkStructure(t *testing.T, kind string, doc []byte) config.Problems {
	t.Helper()
	root, perr := parseJSON(doc)
	if perr != nil {
		t.Fatal(perr.msg)
	}
	c := &checker{file: kind}
	kinds[kind](c, root)
	return c.problems
}

func TestStructureCases(t *testing.T) {
	for kind := range kinds {
		schema := loadSchema(t, kind)
		counts := map[string]int{}
		for _, tt := range readCases[structureCase](t, kind) {
			counts[tt.Result]++
			t.Run(kind+"/"+tt.Name, func(t *testing.T) {
				problems := checkStructure(t, kind, tt.Doc)
				loose, strict := schema.Validate(tt.Doc), schema.ValidateStrict(tt.Doc)
				switch tt.Result {
				case "valid":
					if len(problems) > 0 {
						t.Errorf("Go の検査で落ちた:\n%v", problems)
					}
					if len(strict) > 0 {
						t.Errorf("JSON Schema に合わない: %v", strict)
					}
					return
				case "unknown_key":
					if len(loose) > 0 {
						t.Errorf("JSON Schema は知らないキーを許すはず: %v", loose)
					}
					if len(strict) == 0 {
						t.Error("JSON Schema に書いてあるキーだった")
					}
				case "invalid":
					if len(loose) == 0 {
						t.Error("JSON Schema で弾かれなかった")
					}
				default:
					t.Fatalf("知らない result: %q", tt.Result)
				}
				if len(problems) != 1 || problems[0].Field != tt.At {
					t.Errorf("Go の検査の問題は %q の 1 件のはず:\n%v", tt.At, problems)
				}
			})
		}
		for _, result := range []string{"valid", "unknown_key", "invalid"} {
			if counts[result] == 0 {
				t.Errorf("%s に %s の例が無い", kind, result)
			}
		}
	}
}

func fakePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFilesCases(t *testing.T) {
	for _, tt := range readCases[filesCase](t, "files.json") {
		t.Run(tt.Name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for name, f := range tt.Files {
				var data []byte
				switch {
				case f.JSON != nil:
					data = f.JSON
					// 構造はどれも正しい例にする (ここで試すのは、参照するファイルの検査)
					if kind := path.Base(name); kinds[kind] != nil {
						if problems := loadSchema(t, kind).ValidateStrict(data); len(problems) > 0 {
							t.Errorf("%s が JSON Schema に合わない: %v", name, problems)
						}
					}
				case f.Text != nil:
					data = []byte(*f.Text)
				case len(f.PNG) == 2:
					data = fakePNG(t, f.PNG[0], f.PNG[1])
				default:
					t.Fatalf("%s: json・text・png のどれかを書く", name)
				}
				fsys["display/"+name] = &fstest.MapFile{Data: data}
			}
			result, err := Check(fsys)
			if err != nil {
				t.Fatal(err)
			}
			if got := places(result.Problems); !reflect.DeepEqual(got, tt.Problems) {
				t.Errorf("問題 = %q, want %q\n%v", got, tt.Problems, result.Problems)
			}
			if got := places(result.Notes); !reflect.DeepEqual(got, tt.Notes) {
				t.Errorf("お知らせ = %q, want %q\n%v", got, tt.Notes, result.Notes)
			}
		})
	}
}

// places は問題の場所を、例に書く形 (display/ からのパスと項目) にする。
func places(problems config.Problems) []string {
	var out []string
	for _, p := range problems {
		place := strings.TrimPrefix(p.File, "display/")
		if p.Field != "" {
			place += ": " + p.Field
		}
		out = append(out, place)
	}
	return out
}

// JSON Schema の語彙は、状態プロトコルの語彙と一致している (状態を足したら、パックの書式にも足す)。
func TestSchemaVocabulary(t *testing.T) {
	read := func(name string) map[string]any {
		data, err := os.ReadFile(filepath.Join(schematest.RepoRoot(t), filepath.FromSlash(schemaDir), name))
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	dig := func(v any, keys ...string) any {
		for _, key := range keys {
			v = v.(map[string]any)[key]
		}
		return v
	}
	common, character := read("common.schema.json"), read("character.schema.json")

	toSet := func(list []any) map[string]bool {
		set := map[string]bool{}
		for _, v := range list {
			set[v.(string)] = true
		}
		return set
	}
	keys := func(v any) map[string]bool {
		set := map[string]bool{}
		for key := range v.(map[string]any) {
			set[key] = true
		}
		return set
	}
	wantStates, wantThermals := map[string]bool{}, map[string]bool{}
	for _, s := range protocol.MachineStates() {
		wantStates[string(s)] = true
	}
	for _, s := range protocol.Thermals() {
		wantThermals[string(s)] = true
	}
	for name, got := range map[string]map[string]bool{
		"when の state": toSet(dig(common, "$defs", "state", "enum").([]any)),
		"animations":   keys(dig(character, "properties", "animations", "properties")),
		"lines":        keys(dig(character, "properties", "lines", "properties")),
	} {
		if !reflect.DeepEqual(got, wantStates) {
			t.Errorf("%s の状態の語彙 = %v, want %v", name, got, wantStates)
		}
	}
	wantPersonalities := map[string]bool{}
	for _, p := range personalities {
		wantPersonalities[p] = true
	}
	if got := toSet(dig(read("display.schema.json"), "properties", "personality", "enum").([]any)); !reflect.DeepEqual(got, wantPersonalities) {
		t.Errorf("personality の語彙 = %v, want %v", got, wantPersonalities)
	}
	if got := toSet(dig(common, "$defs", "condition", "properties", "thermal", "items", "enum").([]any)); !reflect.DeepEqual(got, wantThermals) {
		t.Errorf("thermal の語彙 = %v, want %v", got, wantThermals)
	}
}

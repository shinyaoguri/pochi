package displaypack

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shinyaoguri/pochi"
	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
)

// 標準プラグインの with の例 (renderer/test/plugin-cases/<id>.json) と、Lottie の JSON の例 (lottie-files.json)。
// 同じ例を renderer/test/plugin-cases.test.js (プラグインの readParams と inspectLottie) も読む。
const pluginCasesDir = "renderer/test/plugin-cases"

// pluginCase は with 1 つの例。Result の意味は structureCase と同じ。At は "with" からの項目
type pluginCase struct {
	Name   string          `json:"name"`
	Result string          `json:"result"`
	At     string          `json:"at"`
	With   json.RawMessage `json:"with"`
}

// lottieFileCase は Lottie の JSON 1 つの例。
type lottieFileCase struct {
	Name     string          `json:"name"`
	JSON     json.RawMessage `json:"json"`
	Problems []string        `json:"problems"` // 問題の項目 (JSON の場所。根なら空文字列)
	Markers  map[string]bool `json:"markers"`  // マーカーの名前 → その区間を再生できるか
}

func readRepoJSON[T any](t *testing.T, name string) T {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(schematest.RepoRoot(t), filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var v T
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return v
}

// pluginSchema は、バイナリに埋め込んだ renderer (pochi.Renderer) からプラグインの with のスキーマを読む。
// 別の端末に配る renderer にもスキーマが入っていることを、ここで一緒に確かめる。
func pluginSchema(t *testing.T, id string) (*schematest.Schema, map[string]any) {
	t.Helper()
	data, err := fs.ReadFile(pochi.Renderer(), path.Join("plugins", id, "with.schema.json"))
	if err != nil {
		t.Fatalf("埋め込んだ renderer に %s の with.schema.json が無い: %v", id, err)
	}
	schema, err := schematest.Parse(data)
	if err != nil {
		t.Fatalf("%s/with.schema.json: %v", id, err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return schema, raw
}

func checkWith(t *testing.T, id string, doc []byte) config.Problems {
	t.Helper()
	root, perr := parseJSON(doc)
	if perr != nil {
		t.Fatal(perr.msg)
	}
	c := &checker{file: displayFile}
	c.with(id, root, "with")
	return c.problems
}

func TestPluginCases(t *testing.T) {
	for _, id := range slices.Sorted(maps.Keys(plugins)) {
		schema, _ := pluginSchema(t, id)
		counts := map[string]int{}
		cases := readRepoJSON[[]pluginCase](t, path.Join(pluginCasesDir, id+".json"))
		for _, tt := range cases {
			counts[tt.Result]++
			t.Run(id+"/"+tt.Name, func(t *testing.T) {
				problems := checkWith(t, id, tt.With)
				loose, strict := schema.Validate(tt.With), schema.ValidateStrict(tt.With)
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
				t.Errorf("%s に %s の例が無い", id, result)
			}
		}
	}
}

// 知らないキーの言い方は、標準 renderer がそのキーをどう扱うかに合わせる。
func TestPluginUnknownKeyMessage(t *testing.T) {
	for _, tt := range []struct {
		id, with, want string
	}{
		{"particles", `{"kind": "steam", "rat": 1}`, "読み飛ばします"},
		{"lottie", `{"animations": {"idle": {"file": "a.json"}}, "scael": 1}`, "このレイヤーを描きません"},
		{"lottie", `{"animations": {"idle": {"file": "a.json", "makrer": "x"}}}`, "このレイヤーを描きません"},
		{"lottie", `{"animations": {"idle": {"file": "a.json"}}, "anchor": {"x": 0, "y": 0, "z": 0}}`, "読み飛ばします"},
	} {
		problems := checkWith(t, tt.id, []byte(tt.with))
		if len(problems) != 1 || !strings.Contains(problems[0].Message, tt.want) {
			t.Errorf("%s %s: %q を含む問題が 1 件のはず: %v", tt.id, tt.with, tt.want, problems)
		}
	}
}

// 検査するプラグインの id は、renderer の登録表・with.schema.json のあるディレクトリ・例のファイルと一致する。
// 書けるキーと、知らないキーの扱いも、スキーマと一致する。
func TestPluginTable(t *testing.T) {
	root := schematest.RepoRoot(t)
	registry, err := os.ReadFile(filepath.Join(root, "renderer", "plugins", "registry.js"))
	if err != nil {
		t.Fatal(err)
	}
	var registered []string
	for _, m := range regexp.MustCompile(`(?m)^\s+([a-z0-9_-]+): \(\) => import\(`).FindAllSubmatch(registry, -1) {
		registered = append(registered, string(m[1]))
	}
	slices.Sort(registered)
	table := slices.Sorted(maps.Keys(plugins))
	if !reflect.DeepEqual(registered, table) {
		t.Errorf("registry.js の id = %v, 検査の表 = %v", registered, table)
	}

	schemas, err := filepath.Glob(filepath.Join(root, "renderer", "plugins", "*", "with.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var withSchema []string
	for _, s := range schemas {
		withSchema = append(withSchema, filepath.Base(filepath.Dir(s)))
	}
	slices.Sort(withSchema)
	if !reflect.DeepEqual(withSchema, table) {
		t.Errorf("with.schema.json のあるディレクトリ = %v, 検査の表 = %v", withSchema, table)
	}

	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(pluginCasesDir)))
	if err != nil {
		t.Fatal(err)
	}
	var cases []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && name != "lottie-files" {
			cases = append(cases, name)
		}
	}
	if !reflect.DeepEqual(cases, table) {
		t.Errorf("例のファイル = %v, 検査の表 = %v", cases, table)
	}

	for _, id := range table {
		_, raw := pluginSchema(t, id)
		props := slices.Sorted(maps.Keys(raw["properties"].(map[string]any)))
		want := slices.Sorted(slices.Values(slices.Concat(commonWithKeys, plugins[id].keys)))
		if !reflect.DeepEqual(props, want) {
			t.Errorf("%s: スキーマのキー = %v, 検査の表 = %v", id, props, want)
		}
		if closed := raw["additionalProperties"] == false; closed != plugins[id].closed {
			t.Errorf("%s: スキーマの additionalProperties: false = %v, 検査の表の closed = %v", id, closed, plugins[id].closed)
		}
	}
}

// スキーマの語彙は、Go の検査の語彙と一致する。
func TestPluginSchemaVocabulary(t *testing.T) {
	enum := func(v any) []string {
		var out []string
		for _, s := range v.([]any) {
			out = append(out, s.(string))
		}
		slices.Sort(out)
		return out
	}
	dig := func(v any, keys ...string) any {
		for _, key := range keys {
			v = v.(map[string]any)[key]
		}
		return v
	}
	sorted := func(s []string) []string { return slices.Sorted(slices.Values(s)) }

	_, particles := pluginSchema(t, "particles")
	if got := enum(dig(particles, "properties", "kind", "enum")); !reflect.DeepEqual(got, sorted(particleKinds)) {
		t.Errorf("particles の kind = %v, want %v", got, particleKinds)
	}
	_, backdrop := pluginSchema(t, "backdrop")
	if got := enum(dig(backdrop, "properties", "part", "enum")); !reflect.DeepEqual(got, []string{"back", "front"}) {
		t.Errorf("backdrop の part = %v", got)
	}
	_, lottie := pluginSchema(t, "lottie")
	if got := slices.Sorted(maps.Keys(dig(lottie, "properties", "animations", "properties").(map[string]any))); !reflect.DeepEqual(got, sorted(vocabulary(protocol.MachineStates()))) {
		t.Errorf("lottie の animations の状態 = %v, want %v", got, protocol.MachineStates())
	}
	spec := dig(lottie, "$defs", "spec", "properties")
	if got := slices.Sorted(maps.Keys(spec.(map[string]any))); !reflect.DeepEqual(got, sorted(lottieSpecKeys)) {
		t.Errorf("lottie の再生の宣言のキー = %v, want %v", got, lottieSpecKeys)
	}
	if got := enum(dig(spec, "speedBy", "properties", "metric", "enum")); !reflect.DeepEqual(got, sorted(metrics)) {
		t.Errorf("lottie の speedBy.metric = %v, want %v", got, metrics)
	}
}

func TestLottieFileCases(t *testing.T) {
	for _, tt := range readRepoJSON[[]lottieFileCase](t, path.Join(pluginCasesDir, "lottie-files.json")) {
		t.Run(tt.Name, func(t *testing.T) {
			root, perr := parseJSON(tt.JSON)
			if perr != nil {
				t.Fatal(perr.msg)
			}
			problems := inspectLottie("a.json", root)
			got := []string{}
			for _, p := range problems {
				got = append(got, p.Field)
			}
			if !reflect.DeepEqual(got, tt.Problems) {
				t.Errorf("問題 = %q, want %q\n%v", got, tt.Problems, problems)
			}
			if len(tt.Markers) > 0 && len(problems) > 0 {
				t.Fatal("マーカーを試す例は、問題の無い Lottie にする")
			}
			for marker, want := range tt.Markers {
				o := root.v.(*object)
				doc := &lottieDoc{root: o, ip: o.members["ip"].v.(float64), op: o.members["op"].v.(float64)}
				if msg := doc.segment(marker); (msg == "") != want {
					t.Errorf("マーカー %q: 再生できる = %v, want %v (%s)", marker, msg == "", want, msg)
				}
			}
		})
	}
}

// 式は 20 件まで並べる (params.js の MAX_PROBLEMS と同じ)。
func TestLottieProblemLimit(t *testing.T) {
	var layers []string
	for range 30 {
		layers = append(layers, `{"ks": {"o": {"a": 0, "k": 100, "x": "1"}}}`)
	}
	doc := `{"fr": 30, "ip": 0, "op": 60, "w": 1, "h": 1, "layers": [` + strings.Join(layers, ",") + `]}`
	root, perr := parseJSON([]byte(doc))
	if perr != nil {
		t.Fatal(perr.msg)
	}
	problems := inspectLottie("a.json", root)
	if len(problems) != maxLottieProblems || problems[19].Field != "layers[19].ks.o.x" {
		t.Errorf("問題は layers[0]〜[19] の 20 件のはず: %d 件\n%v", len(problems), problems)
	}
	// 構造の問題も合わせて 20 件まで
	root, _ = parseJSON([]byte(`{"layers": [` + strings.Join(layers, ",") + `]}`))
	if got := inspectLottie("a.json", root); len(got) != maxLottieProblems || got[0].Field != "fr" {
		t.Errorf("構造の問題を先に、合わせて 20 件のはず: %v", got)
	}
}

// lottieBlob は、マーカー idle (0〜30)・wave (30〜60) を持つ小さな Lottie。
const lottieBlob = `{"fr": 30, "ip": 0, "op": 60, "w": 100, "h": 80, "layers": [],
 "markers": [{"tm": 0, "cm": "idle", "dr": 30}, {"tm": 30, "cm": "wave", "dr": 30}]}`

const lottieCharacter = `{"version": 1, "animations": {"idle": {"image": "still.png"}}}`

// character を省いたときの既定は、標準 renderer (packs.js の DEFAULT_CHARACTER) と一致する。
func TestRendererDefaultCharacter(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(schematest.RepoRoot(t), "renderer", "runtime", "packs.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^export const DEFAULT_CHARACTER = "([^"]+)";$`).FindSubmatch(data)
	if m == nil {
		t.Fatal("packs.js に DEFAULT_CHARACTER が無い")
	}
	if got := string(m[1]); got != rendererDefaultCharacter {
		t.Errorf("packs.js の DEFAULT_CHARACTER = %q, Go = %q", got, rendererDefaultCharacter)
	}
}

// display/ の中身と、lottie の参照する Lottie の JSON の検査。
func TestLottieFiles(t *testing.T) {
	display := func(with string) string {
		return `{"version": 1, "character": "blob", "layers": [{"use": "lottie", "with": ` + with + `}]}`
	}
	pack := map[string]string{
		"characters/blob/character.json": lottieCharacter,
		"characters/blob/blob.json":      lottieBlob,
	}
	with := func(files map[string]string) map[string]string {
		out := maps.Clone(pack)
		maps.Copy(out, files)
		return out
	}
	for _, tt := range []struct {
		name     string
		files    map[string]string
		problems []string
		contains string // 最初の問題の文に含まれる語
		notes    []string
	}{
		{
			name:  "描ける",
			files: with(map[string]string{"display.json": display(`{"animations": {"idle": {"file": "blob.json", "marker": "idle"}, "working": [{"file": "blob.json", "marker": "wave"}, {"file": "blob.json"}]}}`)}),
		},
		{
			name:     "ファイルが無い",
			files:    with(map[string]string{"display.json": display(`{"animations": {"idle": {"file": "walk.json"}}}`)}),
			problems: []string{"display.json: layers[0].with.animations.idle.file"},
			contains: "display/characters/blob/walk.json がありません",
		},
		{
			name:     "大文字と小文字だけが違う",
			files:    with(map[string]string{"display.json": display(`{"animations": {"idle": {"file": "Blob.json"}}}`)}),
			problems: []string{"display.json: layers[0].with.animations.idle.file"},
			contains: "大文字と小文字の違う display/characters/blob/blob.json があります",
		},
		{
			name:     "マーカーが無い",
			files:    with(map[string]string{"display.json": display(`{"animations": {"idle": {"file": "blob.json", "marker": "walk"}}}`)}),
			problems: []string{"display.json: layers[0].with.animations.idle.marker"},
			contains: `マーカー "walk" がありません (あるのは "idle"・"wave")`,
		},
		{
			name: "式を使っている (同じファイルの問題は 1 度だけ。マーカーは見ない)",
			files: with(map[string]string{
				"display.json":              display(`{"animations": {"idle": {"file": "blob.json", "marker": "nope"}, "working": {"file": "blob.json"}}}`),
				"characters/blob/blob.json": `{"fr": 30, "ip": 0, "op": 60, "w": 100, "h": 80, "layers": [{"ks": {"o": {"a": 0, "k": 100, "x": "time"}}}]}`,
			}),
			problems: []string{"characters/blob/blob.json: layers[0].ks.o.x"},
			contains: "式 (expressions)",
		},
		{
			name: "JSON として読めない",
			files: with(map[string]string{
				"display.json":              display(`{"animations": {"idle": {"file": "blob.json", "marker": "idle"}}}`),
				"characters/blob/blob.json": `{"fr": 30,`,
			}),
			problems: []string{"characters/blob/blob.json"},
			contains: "JSON として読めません",
		},
		{
			name: "with.character のパックから探す",
			files: with(map[string]string{
				"display.json":                    display(`{"character": "other", "animations": {"idle": {"file": "blob.json"}}}`),
				"characters/other/character.json": lottieCharacter,
			}),
			problems: []string{"display.json: layers[0].with.animations.idle.file"},
			contains: "display/characters/other/blob.json がありません",
		},
		{
			name: "パックが display/ に無ければ見ない (同梱の素材かもしれない)",
			files: map[string]string{
				"display.json": display(`{"animations": {"idle": {"file": "walk.json", "marker": "walk"}}}`),
			},
			notes: []string{"display.json: character"},
		},
		{
			name: "character を省くと、標準 renderer の既定のパックが display/ に無ければ見ない",
			files: with(map[string]string{
				"display.json": `{"version": 1, "layers": [{"use": "lottie", "with": {"animations": {"idle": {"file": "walk.json"}}}}]}`,
			}),
		},
		{
			name: "character を省くと、標準 renderer の既定のパックから探す",
			files: with(map[string]string{
				"display.json":                    `{"version": 1, "layers": [{"use": "lottie", "with": {"animations": {"idle": {"file": "walk.json"}}}}]}`,
				"characters/shiba/character.json": lottieCharacter,
			}),
			problems: []string{"display.json: layers[0].with.animations.idle.file"},
			contains: "display/characters/shiba/walk.json がありません",
		},
		{
			name: "character の書き方が誤っていれば見ない",
			files: with(map[string]string{
				"display.json":                    `{"version": 1, "character": "Shiba", "layers": [{"use": "lottie", "with": {"animations": {"idle": {"file": "walk.json"}}}}]}`,
				"characters/shiba/character.json": lottieCharacter,
			}),
			problems: []string{"display.json: character"},
		},
		{
			name: "知らない id のプラグインは見ない",
			files: with(map[string]string{
				"display.json": `{"version": 1, "character": "blob", "layers": [{"use": "my-lottie", "with": {"animations": {"idle": {"file": "walk.json"}}, "scael": 1}}]}`,
			}),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for name, data := range tt.files {
				fsys["display/"+name] = &fstest.MapFile{Data: []byte(data)}
				if path.Base(name) == characterFile {
					fsys[path.Join("display", path.Dir(name), "still.png")] = &fstest.MapFile{Data: fakePNG(t, 8, 8)}
				}
			}
			result, err := Check(fsys)
			if err != nil {
				t.Fatal(err)
			}
			if got := places(result.Problems); !reflect.DeepEqual(got, tt.problems) {
				t.Errorf("問題 = %q, want %q\n%v", got, tt.problems, result.Problems)
			}
			if tt.contains != "" && len(result.Problems) > 0 && !strings.Contains(result.Problems[0].Message, tt.contains) {
				t.Errorf("問題の文に %q が無い: %s", tt.contains, result.Problems[0].Message)
			}
			var notes []string
			for _, p := range places(result.Notes) {
				if strings.HasPrefix(p, "display.json") {
					notes = append(notes, p)
				}
			}
			if !reflect.DeepEqual(notes, tt.notes) {
				t.Errorf("display.json のお知らせ = %q, want %q\n%v", notes, tt.notes, result.Notes)
			}
		})
	}
}

// renderer/dev/displays/lottie (lottie のモック) を display/ として置いても、問題は出ない。
func TestDevLottieDisplay(t *testing.T) {
	dir := filepath.Join(schematest.RepoRoot(t), "renderer", "dev", "displays", "lottie")
	fsys := fstest.MapFS{}
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, name)
		fsys[path.Join("display", filepath.ToSlash(rel))] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Check(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Problems) > 0 {
		t.Errorf("問題が出た:\n%v", result.Problems)
	}

	// Lottie の JSON を実際に読んでいる (パックを見落として素通りしていない): マーカーを無い名前にすると落ちる
	file := fsys["display/display.json"]
	broken := bytes.Replace(file.Data, []byte(`"marker": "jump"`), []byte(`"marker": "jumps"`), 1)
	if bytes.Equal(broken, file.Data) {
		t.Fatal("display.json に marker jump が無い")
	}
	fsys["display/display.json"] = &fstest.MapFile{Data: broken}
	result, err = Check(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if got := places(result.Problems); !reflect.DeepEqual(got, []string{"display.json: layers[1].with.animations.success.marker"}) {
		t.Errorf("無いマーカーの問題 = %q", got)
	}
}

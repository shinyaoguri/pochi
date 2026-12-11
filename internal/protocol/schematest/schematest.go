// Package schematest は、リポジトリの JSON Schema に JSON が合うかを、テストの中で確かめる。
// 対象は、状態プロトコル (schema/v1/) と、パックの書式 (schema/display/v1/ — docs/decisions/0030)。
//
// 標準ライブラリに JSON Schema の検証器は無く、監視側は依存を持たない (docs/design/overview.md) ので、
// スキーマが使う語彙を絞り、その部分集合だけを見る (docs/decisions/0023)。
// **知らないキーワードがスキーマにあれば、黙って無視せず誤りにする。** スキーマに語彙を足すときは、ここにも足す。
//
// 対応するキーワード: type・const・enum・required・properties・additionalProperties・minProperties・dependentSchemas・
// items・minItems・maxItems・anyOf・oneOf・$ref (#/$defs/<名前> と、同じディレクトリの <ファイル名>#/$defs/<名前> だけ)・
// minimum・exclusiveMinimum・maximum・minLength・maxLength・pattern (Go と JavaScript で同じ意味になるものだけを書く)・
// format (date-time だけ)。$schema・$id・title・description・$defs は読み飛ばす。
//
// テスト専用。製品のコードからは import しない。
package schematest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// SnapshotPath は、リポジトリの根から見た snapshot のスキーマの場所。
const SnapshotPath = "schema/v1/snapshot.schema.json"

// ExamplesDir は、リポジトリの根から見た snapshot の例 (表示側が fixture に使う) の場所。
const ExamplesDir = "schema/v1/examples"

// Schema は読み込んだスキーマ。
type Schema struct {
	root map[string]any
	// files は、$ref でたどった別のファイルの根 (ファイル名 → 中身)
	files map[string]map[string]any
	// read は、スキーマと同じディレクトリのファイルを読む。1 つの文書だけを渡されたときは nil
	read     func(name string) ([]byte, error)
	patterns map[string]*regexp.Regexp
}

// RepoRoot は、テストの作業ディレクトリから上へたどって go.mod のあるディレクトリを返す。
func RepoRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("作業ディレクトリが分からない: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod が見つからない")
		}
		dir = parent
	}
}

// LoadSnapshot はリポジトリに置いた snapshot のスキーマを読む。
func LoadSnapshot(t testing.TB) *Schema {
	t.Helper()
	return Load(t, SnapshotPath)
}

// Load は、リポジトリの根から見た path のスキーマを読む。$ref は、同じディレクトリのスキーマも指せる。
func Load(t testing.TB, path string) *Schema {
	t.Helper()
	full := filepath.Join(RepoRoot(t), filepath.FromSlash(path))
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("スキーマを読めない: %v", err)
	}
	s, err := parse(data, func(name string) ([]byte, error) {
		return os.ReadFile(filepath.Join(filepath.Dir(full), name))
	})
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return s
}

// Parse はスキーマを読み、対応していないキーワードや形があれば誤りにする。別のファイルへの $ref は使えない。
func Parse(data []byte) (*Schema, error) {
	return parse(data, nil)
}

func parse(data []byte, read func(string) ([]byte, error)) (*Schema, error) {
	s := &Schema{files: map[string]map[string]any{}, read: read, patterns: map[string]*regexp.Regexp{}}
	root, err := decodeRoot(data)
	if err != nil {
		return nil, err
	}
	s.root = root
	if err := s.check(root, root, "#"); err != nil {
		return nil, err
	}
	return s, nil
}

func decodeRoot(data []byte) (map[string]any, error) {
	v, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("スキーマが JSON でない: %w", err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("スキーマの根がオブジェクトでない")
	}
	return root, nil
}

// Validate は doc がスキーマに合うかを確かめ、合わない箇所を「場所: 理由」の形で返す。合えば空。
func (s *Schema) Validate(doc []byte) []string {
	return s.validate(doc, false)
}

// ValidateStrict は Validate に加えて、スキーマの properties に無いキーも誤りにする。
// スキーマそのものは知らないキーを許す (フィールドの追加は同じ版のまま行う) が、監視側が送るメッセージは
// すべてのキーがスキーマに書かれているべきなので、自分の出力の検査にはこちらを使う。
// additionalProperties を書いたノードは、その指定に従う (true なら何を足してもよい)。
func (s *Schema) ValidateStrict(doc []byte) []string {
	return s.validate(doc, true)
}

func (s *Schema) validate(doc []byte, strict bool) []string {
	v, err := decode(doc)
	if err != nil {
		return []string{"$: JSON でない: " + err.Error()}
	}
	c := &checker{schema: s, strict: strict}
	c.value(s.root, s.root, v, "$", false)
	return c.problems
}

// decode は数を json.Number のまま読む (整数と小数を取り違えないため)。値のあとに余計なものがあれば誤り。
func decode(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("値のあとに余計なものがある")
	}
	return v, nil
}

// ignoredKeywords は検証に関わらないキーワード。
var ignoredKeywords = map[string]bool{"$schema": true, "$id": true, "title": true, "description": true}

const defsPrefix = "#/$defs/"

// check は、スキーマが対応している語彙だけで書かれているかを確かめる。doc は node の入っている文書の根。
func (s *Schema) check(doc, node map[string]any, at string) error {
	for key, raw := range node {
		here := at + "/" + key
		switch key {
		case "type":
			names, err := typeNames(raw)
			if err != nil {
				return fmt.Errorf("%s: %w", here, err)
			}
			for _, name := range names {
				switch name {
				case "object", "array", "string", "number", "integer", "boolean", "null":
				default:
					return fmt.Errorf("%s: 知らない型 %q", here, name)
				}
			}
		case "const":
			if !isScalar(raw) {
				return fmt.Errorf("%s: 配列とオブジェクトの const には対応していない", here)
			}
		case "enum":
			list, ok := raw.([]any)
			if !ok || len(list) == 0 {
				return fmt.Errorf("%s: 空でない配列でない", here)
			}
			for _, item := range list {
				if !isScalar(item) {
					return fmt.Errorf("%s: 配列とオブジェクトの要素には対応していない", here)
				}
			}
		case "required":
			list, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("%s: 配列でない", here)
			}
			for _, item := range list {
				if _, ok := item.(string); !ok {
					return fmt.Errorf("%s: 文字列でない要素がある", here)
				}
			}
		case "properties", "$defs", "dependentSchemas":
			children, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: オブジェクトでない", here)
			}
			for name, child := range children {
				if err := s.checkChild(doc, child, here+"/"+name); err != nil {
					return err
				}
			}
		case "additionalProperties":
			if _, ok := raw.(bool); ok {
				continue
			}
			if err := s.checkChild(doc, raw, here); err != nil {
				return err
			}
		case "items":
			if err := s.checkChild(doc, raw, here); err != nil {
				return err
			}
		case "anyOf", "oneOf":
			list, ok := raw.([]any)
			if !ok || len(list) == 0 {
				return fmt.Errorf("%s: 空でない配列でない", here)
			}
			for i, item := range list {
				if err := s.checkChild(doc, item, fmt.Sprintf("%s/%d", here, i)); err != nil {
					return err
				}
			}
		case "$ref":
			ref, _ := raw.(string)
			if _, _, err := s.resolve(doc, ref); err != nil {
				return fmt.Errorf("%s: %w", here, err)
			}
		case "minimum", "maximum", "exclusiveMinimum":
			if _, ok := raw.(json.Number); !ok {
				return fmt.Errorf("%s: 数でない", here)
			}
		case "minItems", "maxItems", "minProperties", "minLength", "maxLength":
			n, ok := raw.(json.Number)
			if !ok {
				return fmt.Errorf("%s: 数でない", here)
			}
			if i, err := n.Int64(); err != nil || i < 0 {
				return fmt.Errorf("%s: 0 以上の整数でない", here)
			}
		case "pattern":
			expr, ok := raw.(string)
			if !ok {
				return fmt.Errorf("%s: 文字列でない", here)
			}
			// Go の正規表現に無い書き方 (先読みなど) は、ここで誤りになる
			re, err := regexp.Compile(expr)
			if err != nil {
				return fmt.Errorf("%s: %w", here, err)
			}
			s.patterns[expr] = re
		case "format":
			if raw != "date-time" {
				return fmt.Errorf("%s: 対応していない format %v", here, raw)
			}
		default:
			if !ignoredKeywords[key] {
				return fmt.Errorf("%s: 対応していないキーワード (internal/protocol/schematest に足す)", here)
			}
		}
	}
	return nil
}

func (s *Schema) checkChild(doc map[string]any, raw any, at string) error {
	sub, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: オブジェクトでない", at)
	}
	return s.check(doc, sub, at)
}

// resolve は参照 (#/$defs/<名前> か <ファイル名>#/$defs/<名前>) をたどり、参照先と、それが入っている文書の根を返す。
func (s *Schema) resolve(doc map[string]any, ref string) (map[string]any, map[string]any, error) {
	file, fragment, _ := strings.Cut(ref, "#")
	name, ok := strings.CutPrefix("#"+fragment, defsPrefix)
	if !ok || name == "" || strings.Contains(name, "/") || strings.ContainsAny(file, `/\:`) || (file != "" && s.read == nil) {
		return nil, nil, fmt.Errorf("対応していない参照 %q (%s<名前> か、同じディレクトリの <ファイル名>%s<名前> だけ)", ref, defsPrefix, defsPrefix)
	}
	if file != "" {
		other, err := s.loadFile(file)
		if err != nil {
			return nil, nil, fmt.Errorf("参照先 %q: %w", ref, err)
		}
		doc = other
	}
	defs, _ := doc["$defs"].(map[string]any)
	sub, ok := defs[name].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("参照先 %q が無い", ref)
	}
	return doc, sub, nil
}

// loadFile は、$ref が指す同じディレクトリのスキーマを 1 度だけ読み、語彙を確かめる。
func (s *Schema) loadFile(name string) (map[string]any, error) {
	if root, ok := s.files[name]; ok {
		return root, nil
	}
	data, err := s.read(name)
	if err != nil {
		return nil, err
	}
	root, err := decodeRoot(data)
	if err != nil {
		return nil, err
	}
	s.files[name] = root
	if err := s.check(root, root, name+"#"); err != nil {
		return nil, err
	}
	return root, nil
}

func typeNames(raw any) ([]string, error) {
	switch v := raw.(type) {
	case string:
		return []string{v}, nil
	case []any:
		names := make([]string, 0, len(v))
		for _, item := range v {
			name, ok := item.(string)
			if !ok {
				return nil, errors.New("文字列でない要素がある")
			}
			names = append(names, name)
		}
		return names, nil
	}
	return nil, errors.New("文字列でも配列でもない")
}

type checker struct {
	schema   *Schema
	strict   bool
	problems []string
}

func (c *checker) fail(at, format string, args ...any) {
	c.problems = append(c.problems, at+": "+fmt.Sprintf(format, args...))
}

// value は v が node に合うかを確かめる。スキーマの形は Parse で確かめてあるので、ここでは型の検査を繰り返さない。
//
// doc は node の入っている文書の根。part は、同じ値を見ている別のノードの一部として呼ばれたか ($ref の参照先など)。
// 知らないキーは、part でないノードが、参照先のキーも合わせてまとめて見る。
func (c *checker) value(doc, node map[string]any, v any, at string, part bool) {
	if ref, ok := node["$ref"].(string); ok {
		// Parse で解決できることを確かめてある
		targetDoc, target, _ := c.schema.resolve(doc, ref)
		c.value(targetDoc, target, v, at, true)
	}
	if raw, ok := node["type"]; ok {
		names, _ := typeNames(raw)
		matched := false
		for _, name := range names {
			if hasType(v, name) {
				matched = true
			}
		}
		if !matched {
			c.fail(at, "型が %s でない (%s)", strings.Join(names, " | "), describe(v))
		}
	}
	if want, ok := node["const"]; ok && !equal(want, v) {
		c.fail(at, "%s でない (%s)", describe(want), describe(v))
	}
	if list, ok := node["enum"].([]any); ok {
		found := false
		for _, want := range list {
			if equal(want, v) {
				found = true
			}
		}
		if !found {
			c.fail(at, "enum に無い値 (%s)", describe(v))
		}
	}
	if list, ok := node["anyOf"].([]any); ok {
		matched := false
		var tried []string
		for _, item := range list {
			sub := &checker{schema: c.schema, strict: c.strict}
			sub.value(doc, item.(map[string]any), v, at, false)
			if len(sub.problems) == 0 {
				matched = true
				break
			}
			tried = append(tried, sub.problems...)
		}
		if !matched {
			c.fail(at, "anyOf のどれにも合わない [%s]", strings.Join(tried, "; "))
		}
	}
	if list, ok := node["oneOf"].([]any); ok {
		matched := 0
		for _, item := range list {
			sub := &checker{schema: c.schema, strict: c.strict}
			sub.value(doc, item.(map[string]any), v, at, false)
			if len(sub.problems) == 0 {
				matched++
			}
		}
		if matched != 1 {
			c.fail(at, "oneOf のちょうど 1 つに合わない (%d 個に合う)", matched)
		}
	}
	if n, ok := v.(json.Number); ok {
		got, _ := n.Float64()
		if limit, ok := node["minimum"].(json.Number); ok {
			if lower, _ := limit.Float64(); got < lower {
				c.fail(at, "%s が minimum %s より小さい", n, limit)
			}
		}
		if limit, ok := node["exclusiveMinimum"].(json.Number); ok {
			if lower, _ := limit.Float64(); got <= lower {
				c.fail(at, "%s が exclusiveMinimum %s 以下", n, limit)
			}
		}
		if limit, ok := node["maximum"].(json.Number); ok {
			if upper, _ := limit.Float64(); got > upper {
				c.fail(at, "%s が maximum %s より大きい", n, limit)
			}
		}
	}
	if str, ok := v.(string); ok {
		if node["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, str); err != nil {
				c.fail(at, "date-time (RFC 3339) でない (%q)", str)
			}
		}
		if expr, ok := node["pattern"].(string); ok && !c.schema.patterns[expr].MatchString(str) {
			c.fail(at, "pattern %s に合わない (%q)", expr, str)
		}
		c.size(node, "minLength", "maxLength", utf8.RuneCountInString(str), at)
	}
	if obj, ok := v.(map[string]any); ok {
		if list, ok := node["required"].([]any); ok {
			for _, item := range list {
				if _, present := obj[item.(string)]; !present {
					c.fail(at, "必須のキー %q が無い", item)
				}
			}
		}
		c.size(node, "minProperties", "", len(obj), at)
		props, _ := node["properties"].(map[string]any)
		dependents, _ := node["dependentSchemas"].(map[string]any)
		additional, hasAdditional := node["additionalProperties"]
		// 報告の順序を安定させる
		keys := make([]string, 0, len(obj))
		for key := range obj {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if sub, ok := dependents[key].(map[string]any); ok {
				c.value(doc, sub, v, at, true)
			}
			if sub, ok := props[key].(map[string]any); ok {
				c.value(doc, sub, obj[key], at+"."+key, false)
				continue
			}
			if sub, ok := additional.(map[string]any); ok {
				c.value(doc, sub, obj[key], at+"."+key, false)
			} else if hasAdditional && additional == false {
				c.fail(at, "additionalProperties が許さないキー %q", key)
			}
		}
		if c.strict && !part {
			known := map[string]bool{}
			if declared, open := c.declared(doc, node, known); declared && !open {
				for _, key := range keys {
					if !known[key] {
						c.fail(at, "スキーマに無いキー %q", key)
					}
				}
			}
		}
	}
	if arr, ok := v.([]any); ok {
		c.size(node, "minItems", "maxItems", len(arr), at)
		if sub, ok := node["items"].(map[string]any); ok {
			for i, item := range arr {
				c.value(doc, sub, item, fmt.Sprintf("%s[%d]", at, i), false)
			}
		}
	}
}

// size は、長さや個数 n が node の下限 (キーワード lower) と上限 (upper。無ければ空文字列) に収まるかを確かめる。
func (c *checker) size(node map[string]any, lower, upper string, n int, at string) {
	if limit, ok := node[lower].(json.Number); ok {
		if least, _ := limit.Int64(); int64(n) < least {
			c.fail(at, "%d が %s %d より小さい", n, lower, least)
		}
	}
	if limit, ok := node[upper].(json.Number); ok {
		if most, _ := limit.Int64(); int64(n) > most {
			c.fail(at, "%d が %s %d より大きい", n, upper, most)
		}
	}
}

// declared は、node と、その $ref の参照先が properties に挙げたキーを known に集める。
// declared はオブジェクトの中身を決めているノードがあったか、open は additionalProperties を書いたノードがあったか
// (あれば、知らないキーの扱いはそちらが決める)。anyOf・oneOf の枝は、枝ごとに見るのでここでは数えない。
func (c *checker) declared(doc, node map[string]any, known map[string]bool) (declared, open bool) {
	declared = declaresObject(node)
	_, open = node["additionalProperties"]
	props, _ := node["properties"].(map[string]any)
	for key := range props {
		known[key] = true
	}
	if ref, ok := node["$ref"].(string); ok {
		targetDoc, target, _ := c.schema.resolve(doc, ref)
		d, o := c.declared(targetDoc, target, known)
		declared, open = declared || d, open || o
	}
	return declared, open
}

// declaresObject は、node がオブジェクトの中身を自分で決めているか (properties を持つか、型に object を挙げているか) を返す。
func declaresObject(node map[string]any) bool {
	if node["properties"] != nil {
		return true
	}
	names, _ := typeNames(node["type"])
	for _, name := range names {
		if name == "object" {
			return true
		}
	}
	return false
}

func hasType(v any, name string) bool {
	switch name {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		f, err := n.Float64()
		return err == nil && f == float64(int64(f))
	}
	return false
}

// equal は JSON の値として等しいかを返す。数は値で比べる (1 と 1.0 は等しい)。
func equal(a, b any) bool {
	an, aok := a.(json.Number)
	bn, bok := b.(json.Number)
	if aok || bok {
		if !aok || !bok {
			return false
		}
		af, aerr := an.Float64()
		bf, berr := bn.Float64()
		return aerr == nil && berr == nil && af == bf
	}
	switch av := a.(type) {
	case nil:
		return b == nil
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	}
	// 配列とオブジェクトの const / enum は Parse で弾いてある
	return false
}

func isScalar(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return false
	}
	return true
}

func describe(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}

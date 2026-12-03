// Package schematest は、状態プロトコルの JSON Schema (schema/v1/snapshot.schema.json) に JSON が合うかを、テストの中で確かめる。
//
// 標準ライブラリに JSON Schema の検証器は無く、監視側は依存を持たない (docs/design/overview.md) ので、
// スキーマが使う語彙を絞り、その部分集合だけを見る (docs/decisions/0023)。
// **知らないキーワードがスキーマにあれば、黙って無視せず誤りにする。** スキーマに語彙を足すときは、ここにも足す。
//
// 対応するキーワード: type・const・enum・required・properties・items・anyOf・$ref (文書内の #/$defs/<名前> だけ)・
// minimum・maximum・format (date-time だけ)。$schema・$id・title・description・$defs は読み飛ばす。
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
	"sort"
	"strings"
	"testing"
	"time"
)

// SnapshotPath は、リポジトリの根から見た snapshot のスキーマの場所。
const SnapshotPath = "schema/v1/snapshot.schema.json"

// ExamplesDir は、リポジトリの根から見た snapshot の例 (表示側が fixture に使う) の場所。
const ExamplesDir = "schema/v1/examples"

// Schema は読み込んだスキーマ。
type Schema struct {
	root map[string]any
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
	data, err := os.ReadFile(filepath.Join(RepoRoot(t), filepath.FromSlash(SnapshotPath)))
	if err != nil {
		t.Fatalf("スキーマを読めない: %v", err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatalf("%s: %v", SnapshotPath, err)
	}
	return s
}

// Parse はスキーマを読み、対応していないキーワードや形があれば誤りにする。
func Parse(data []byte) (*Schema, error) {
	v, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("スキーマが JSON でない: %w", err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("スキーマの根がオブジェクトでない")
	}
	s := &Schema{root: root}
	if err := s.check(root, "#"); err != nil {
		return nil, err
	}
	return s, nil
}

// Validate は doc がスキーマに合うかを確かめ、合わない箇所を「場所: 理由」の形で返す。合えば空。
func (s *Schema) Validate(doc []byte) []string {
	return s.validate(doc, false)
}

// ValidateStrict は Validate に加えて、スキーマの properties に無いキーも誤りにする。
// スキーマそのものは知らないキーを許す (フィールドの追加は同じ版のまま行う) が、監視側が送るメッセージは
// すべてのキーがスキーマに書かれているべきなので、自分の出力の検査にはこちらを使う。
func (s *Schema) ValidateStrict(doc []byte) []string {
	return s.validate(doc, true)
}

func (s *Schema) validate(doc []byte, strict bool) []string {
	v, err := decode(doc)
	if err != nil {
		return []string{"$: JSON でない: " + err.Error()}
	}
	c := &checker{schema: s, strict: strict}
	c.value(s.root, v, "$")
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

// check は、スキーマが対応している語彙だけで書かれているかを確かめる。
func (s *Schema) check(node map[string]any, at string) error {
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
		case "properties", "$defs":
			children, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: オブジェクトでない", here)
			}
			for name, child := range children {
				sub, ok := child.(map[string]any)
				if !ok {
					return fmt.Errorf("%s/%s: オブジェクトでない", here, name)
				}
				if err := s.check(sub, here+"/"+name); err != nil {
					return err
				}
			}
		case "items":
			sub, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: オブジェクトでない", here)
			}
			if err := s.check(sub, here); err != nil {
				return err
			}
		case "anyOf":
			list, ok := raw.([]any)
			if !ok || len(list) == 0 {
				return fmt.Errorf("%s: 空でない配列でない", here)
			}
			for i, item := range list {
				sub, ok := item.(map[string]any)
				if !ok {
					return fmt.Errorf("%s/%d: オブジェクトでない", here, i)
				}
				if err := s.check(sub, fmt.Sprintf("%s/%d", here, i)); err != nil {
					return err
				}
			}
		case "$ref":
			ref, _ := raw.(string)
			if _, err := s.resolve(ref); err != nil {
				return fmt.Errorf("%s: %w", here, err)
			}
		case "minimum", "maximum":
			if _, ok := raw.(json.Number); !ok {
				return fmt.Errorf("%s: 数でない", here)
			}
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

// resolve は文書内の参照 (#/$defs/<名前>) をたどる。
func (s *Schema) resolve(ref string) (map[string]any, error) {
	name, ok := strings.CutPrefix(ref, defsPrefix)
	if !ok || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("対応していない参照 %q (%s<名前> だけ)", ref, defsPrefix)
	}
	defs, _ := s.root["$defs"].(map[string]any)
	sub, ok := defs[name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("参照先 %q が無い", ref)
	}
	return sub, nil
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
func (c *checker) value(node map[string]any, v any, at string) {
	if ref, ok := node["$ref"].(string); ok {
		// Parse で解決できることを確かめてある
		target, _ := c.schema.resolve(ref)
		c.value(target, v, at)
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
			sub.value(item.(map[string]any), v, at)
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
	if n, ok := v.(json.Number); ok {
		got, _ := n.Float64()
		if limit, ok := node["minimum"].(json.Number); ok {
			if lower, _ := limit.Float64(); got < lower {
				c.fail(at, "%s が minimum %s より小さい", n, limit)
			}
		}
		if limit, ok := node["maximum"].(json.Number); ok {
			if upper, _ := limit.Float64(); got > upper {
				c.fail(at, "%s が maximum %s より大きい", n, limit)
			}
		}
	}
	if str, ok := v.(string); ok && node["format"] == "date-time" {
		if _, err := time.Parse(time.RFC3339, str); err != nil {
			c.fail(at, "date-time (RFC 3339) でない (%q)", str)
		}
	}
	if obj, ok := v.(map[string]any); ok {
		if list, ok := node["required"].([]any); ok {
			for _, item := range list {
				if _, present := obj[item.(string)]; !present {
					c.fail(at, "必須のキー %q が無い", item)
				}
			}
		}
		props, _ := node["properties"].(map[string]any)
		// 報告の順序を安定させる
		keys := make([]string, 0, len(obj))
		for key := range obj {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			sub, known := props[key].(map[string]any)
			switch {
			case known:
				c.value(sub, obj[key], at+"."+key)
			case c.strict && declaresObject(node):
				// $ref や anyOf だけのノードは、中身を参照先が決めるのでここでは見ない
				c.fail(at, "スキーマに無いキー %q", key)
			}
		}
	}
	if arr, ok := v.([]any); ok {
		if sub, ok := node["items"].(map[string]any); ok {
			for i, item := range arr {
				c.value(sub, item, fmt.Sprintf("%s[%d]", at, i))
			}
		}
	}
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

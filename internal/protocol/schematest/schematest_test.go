package schematest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// examples は schema/v1/examples の例を名前 → 中身で返す。
func examples(t *testing.T) map[string][]byte {
	t.Helper()
	dir := filepath.Join(RepoRoot(t), filepath.FromSlash(ExamplesDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[entry.Name()] = data
	}
	if len(out) == 0 {
		t.Fatal("例が 1 つも無い")
	}
	return out
}

func TestExamplesMatchSchema(t *testing.T) {
	schema := LoadSnapshot(t)
	for name, data := range examples(t) {
		// 例はスキーマに書いたキーだけで作る (知らないキーの例を fixture に混ぜない)
		if problems := schema.ValidateStrict(data); len(problems) > 0 {
			t.Errorf("%s がスキーマに合わない:\n  %s", name, strings.Join(problems, "\n  "))
		}
	}
}

// スキーマが緩すぎないこと (壊した snapshot を通さないこと) を確かめる。検証器が何も見ていなければ、ここが赤くなる。
func TestBrokenSnapshotsAreRejected(t *testing.T) {
	schema := LoadSnapshot(t)
	working := string(examples(t)["working.json"])
	if working == "" {
		t.Fatal("working.json が無い")
	}
	tests := []struct {
		name      string
		old, new  string
		wantAt    string // 問題の場所に含まれるべき文字列
		strict    bool   // ValidateStrict でだけ弾かれる
		wantClean bool   // Validate では通る
	}{
		{name: "type が違う", old: `"type": "snapshot"`, new: `"type": "delta"`, wantAt: "$.type"},
		{name: "v が違う", old: `"v": 1`, new: `"v": 2`, wantAt: "$.v"},
		{name: "v が文字列", old: `"v": 1`, new: `"v": "1"`, wantAt: "$.v"},
		{name: "state が語彙に無い", old: `"state": "working"`, new: `"state": "sleeping"`, wantAt: "$.state"},
		{name: "必須のキーが無い", old: `"state": "working",`, new: ``, wantAt: `"state"`},
		{name: "runners が null", old: `"recent": [`, new: `"runners": null, "recent": [`, wantAt: "$.runners"},
		{name: "ランナーの status が語彙に無い", old: `"status": "busy"`, new: `"status": "running"`, wantAt: "$.runners[0].status"},
		{name: "job のキーが欠けている", old: `"job": "latex",`, new: ``, wantAt: "$.runners[0].job"},
		{name: "startedAt が時刻でない", old: `"startedAt": "2026-12-02T12:34:56Z"`, new: `"startedAt": "12:34"`, wantAt: "$.runners[0].job"},
		{name: "url が数", old: `"url": "https://github.com/mylab/paper/actions/runs/1/job/2"`, new: `"url": 2`, wantAt: "$.runners[0].job"},
		{name: "conclusion が文字列でも null でもない", old: `"conclusion": "success"`, new: `"conclusion": true`, wantAt: "$.recent[0].conclusion"},
		{name: "cpu が範囲の外", old: `"cpu": 0.82`, new: `"cpu": 1.5`, wantAt: "$.host"},
		{name: "host のキーが欠けている", old: `"mem": 0.61, `, new: ``, wantAt: "$.host"},
		{name: "host が配列", old: `"host": { "cpu": 0.82, "mem": 0.61, "thermal": "nominal" }`, new: `"host": []`, wantAt: "$.host"},
		{name: "thermal が語彙に無い", old: `"thermal": "nominal"`, new: `"thermal": "hot"`, wantAt: "$.host"},
		{name: "sync.status が語彙に無い", old: `"status": "ok"`, new: `"status": "stale"`, wantAt: "$.sync.status"},
		{name: "checkedAt が時刻でない", old: `"checkedAt": "2026-12-02T12:35:00Z"`, new: `"checkedAt": "today"`, wantAt: "$.sync.checkedAt"},
		{name: "知らないキーは通す (strict では弾く)", old: `"v": 1,`, new: `"v": 1, "mood": "happy",`, wantAt: `"mood"`, strict: true, wantClean: true},
		{name: "入れ子の知らないキー", old: `"cpu": 0.82,`, new: `"cpu": 0.82, "gpu": 0.1,`, wantAt: `"gpu"`, strict: true, wantClean: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(working, tt.old) {
				t.Fatalf("例に %q が無い (例を変えたらこのテストも直す)", tt.old)
			}
			doc := []byte(strings.Replace(working, tt.old, tt.new, 1))
			problems := schema.Validate(doc)
			if tt.wantClean != (len(problems) == 0) {
				t.Fatalf("Validate の結果が期待と違う: %v", problems)
			}
			if tt.strict {
				problems = schema.ValidateStrict(doc)
			}
			if len(problems) == 0 {
				t.Fatal("弾かれなかった")
			}
			if joined := strings.Join(problems, "\n"); !strings.Contains(joined, tt.wantAt) {
				t.Errorf("問題の場所が違う: %q を含むはず:\n%s", tt.wantAt, joined)
			}
		})
	}
}

func TestValidateRejectsNonJSON(t *testing.T) {
	schema := LoadSnapshot(t)
	for _, doc := range []string{``, `{`, `{} {}`, `[]`, `null`} {
		if problems := schema.Validate([]byte(doc)); len(problems) == 0 {
			t.Errorf("%q が弾かれなかった", doc)
		}
	}
}

// 対応していない語彙をスキーマに書いたら、黙って無視せず読み込みで止める。
func TestParseRejectsUnsupportedVocabulary(t *testing.T) {
	tests := []struct {
		name   string
		schema string
		want   string
	}{
		{"知らないキーワード", `{"type": "object", "additionalProperties": false}`, "additionalProperties"},
		{"入れ子の知らないキーワード", `{"properties": {"a": {"pattern": "^a$"}}}`, "pattern"},
		{"items の中", `{"items": {"minLength": 1}}`, "minLength"},
		{"anyOf の中", `{"anyOf": [{"oneOf": []}]}`, "oneOf"},
		{"$defs の中", `{"$defs": {"a": {"not": {}}}}`, "not"},
		{"知らない型", `{"type": "date"}`, "date"},
		{"知らない format", `{"format": "uri"}`, "format"},
		{"文書の外への参照", `{"$ref": "https://example.com/a.json"}`, "$ref"},
		{"無い参照先", `{"$ref": "#/$defs/nope"}`, "nope"},
		{"オブジェクトの const", `{"const": {}}`, "const"},
		{"配列を含む enum", `{"enum": [[1]]}`, "enum"},
		{"根がオブジェクトでない", `true`, "根"},
		{"JSON でない", `{`, "JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.schema))
			if err == nil {
				t.Fatal("誤りにならなかった")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("誤り %q が %q を含まない", err, tt.want)
			}
		})
	}
}

func TestValidateKeywords(t *testing.T) {
	tests := []struct {
		name   string
		schema string
		doc    string
		ok     bool
	}{
		{"integer に整数", `{"type": "integer"}`, `3`, true},
		{"integer に小数", `{"type": "integer"}`, `3.5`, false},
		{"number に整数", `{"type": "number"}`, `3`, true},
		{"型の配列", `{"type": ["string", "null"]}`, `null`, true},
		{"型の配列に無い型", `{"type": ["string", "null"]}`, `1`, false},
		{"boolean", `{"type": "boolean"}`, `true`, true},
		{"const の数は値で比べる", `{"const": 1}`, `1.0`, true},
		{"const の文字列と数", `{"const": 1}`, `"1"`, false},
		{"enum の null", `{"enum": ["a", null]}`, `null`, true},
		{"enum に無い", `{"enum": ["a", null]}`, `"b"`, false},
		{"minimum の境界", `{"minimum": 0}`, `0`, true},
		{"minimum より小さい", `{"minimum": 0}`, `-0.1`, false},
		{"maximum の境界", `{"maximum": 1}`, `1`, true},
		{"maximum より大きい", `{"maximum": 1}`, `1.1`, false},
		{"minimum は数以外を見ない", `{"minimum": 0}`, `"a"`, true},
		{"date-time", `{"format": "date-time"}`, `"2026-12-02T12:34:56+09:00"`, true},
		{"date-time でない", `{"format": "date-time"}`, `"2026-12-02"`, false},
		{"date-time は文字列以外を見ない", `{"format": "date-time"}`, `null`, true},
		{"required は オブジェクト以外を見ない", `{"required": ["a"]}`, `[]`, true},
		{"items", `{"items": {"type": "string"}}`, `["a", 1]`, false},
		{"anyOf のどれか", `{"anyOf": [{"type": "null"}, {"type": "string"}]}`, `"a"`, true},
		{"anyOf のどれでもない", `{"anyOf": [{"type": "null"}, {"type": "string"}]}`, `1`, false},
		{"$ref", `{"$ref": "#/$defs/a", "$defs": {"a": {"type": "string"}}}`, `1`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema, err := Parse([]byte(tt.schema))
			if err != nil {
				t.Fatal(err)
			}
			problems := schema.Validate([]byte(tt.doc))
			if tt.ok != (len(problems) == 0) {
				t.Errorf("ok = %v のはず: %v", tt.ok, problems)
			}
		})
	}
}

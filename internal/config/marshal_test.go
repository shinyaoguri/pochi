package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// sample は、すべての項目を埋めた設定。
func sample() *Config {
	return &Config{
		Version:     Version,
		ID:          "mac-mini-1",
		DisplayName: "ぽち 1 号",
		Sync:        Sync{Interval: 90 * time.Second},
		GitHub:      GitHub{AppID: 123456},
		Runners: []Runner{
			{Scope: "org:mylab", Group: "lab-default", Count: 2, Labels: []string{"macos", "arm64", "gpu"}},
			{Scope: "org:mylab", Group: DefaultRunnerGroup, Count: 1},
		},
	}
}

// exported は、読み取りの付帯情報 (行番号など) を除いた、設定の中身だけを返す。空の列は nil にそろえる。
func exported(c *Config) Config {
	out := Config{Version: c.Version, ID: c.ID, DisplayName: c.DisplayName, Sync: c.Sync, GitHub: c.GitHub}
	for _, r := range c.Runners {
		if len(r.Labels) == 0 {
			r.Labels = nil
		}
		out.Runners = append(out.Runners, r)
	}
	return out
}

// roundTrip は c を書き出して読み直し、中身が変わらないことと、もう一度書き出しても同じ文面になることを確かめる。
func roundTrip(t *testing.T, c *Config) string {
	t.Helper()
	data, err := c.Marshal()
	if err != nil {
		t.Fatalf("書き出せない: %v", err)
	}
	parsed, problems := Parse(data)
	if problems != nil {
		t.Fatalf("書き出した結果を読めない:\n%v\n---\n%s", problems, data)
	}
	if got, want := exported(parsed), exported(c); !reflect.DeepEqual(got, want) {
		t.Errorf("往復で値が変わった:\n got: %+v\nwant: %+v\n---\n%s", got, want, data)
	}
	again, err := parsed.Marshal()
	if err != nil {
		t.Fatalf("読み直した設定を書き出せない: %v", err)
	}
	if string(again) != string(data) {
		t.Errorf("もう一度書き出すと文面が変わった:\n%s\n---\n%s", data, again)
	}
	if found := ScanSecrets(FileName, data); found != nil {
		t.Errorf("書き出した結果が秘密情報の検査に掛かった: %v", found)
	}
	return string(data)
}

func TestMarshal(t *testing.T) {
	got := roundTrip(t, sample())
	want := `version: 1
id: mac-mini-1
display_name: ぽち 1 号
sync:
  interval: 90s
github:
  app_id: 123456
runners:
  - scope: org:mylab
    group: lab-default
    count: 2
    labels: [macos, arm64, gpu]
  - scope: org:mylab
    group: Default
    count: 1
`
	if got != want {
		t.Errorf("書き出した文面が違う:\n%s\n--- want ---\n%s", got, want)
	}
}

// ランナーを置かない設定は、キーを省かずに空の列を書く (省くと Parse が弾く)。
func TestMarshalNoRunners(t *testing.T) {
	c := sample()
	c.Runners, c.DisplayName = nil, ""
	got := roundTrip(t, c)
	if !strings.HasSuffix(got, "\nrunners: []\n") {
		t.Errorf("空の列になっていない:\n%s", got)
	}
	if strings.Contains(got, "display_name") {
		t.Errorf("空の display_name を書いている:\n%s", got)
	}
}

// 引用符なしでは別の意味になる文字列も、往復で変わらない。
func TestMarshalStrings(t *testing.T) {
	texts := []string{
		"plain", "ぽち", "with space", " lead", "trail ", "a: b", "a:", "a #b", "#lead", "- dash", "-", "-x", "?", ":x", "x:y",
		"true", "Yes", "null", "~", "123", "1.5", "0x1F", "1e3", "2026-12-04", "12:30",
		`say "hi"`, `back\slash`, "it's", "'quoted'", `"`, "[a, b]", "{a}", "a,b", "&anchor", "*alias", "!tag",
		"|", ">", "%", "@home", "`tick`", "tab-less  double  space", "末尾コロン:", "日本語: 値", "a b", "é",
	}
	for _, text := range texts {
		t.Run(text, func(t *testing.T) {
			c := sample()
			c.DisplayName = text
			c.Runners[0].Group = text
			roundTrip(t, c)
		})
	}
	// id とラベルは文字種が限られるが、数値や真偽値に見える形はありうる
	for _, id := range []string{"123", "true", "1e3", "0", "a-1"} {
		t.Run("id "+id, func(t *testing.T) {
			c := sample()
			c.ID = id
			c.Runners[0].Labels = []string{id, "1.0", "-", "-x", ".", "_", "no", "v1.2-rc_3"}
			roundTrip(t, c)
		})
	}
}

func TestMarshalInterval(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Second:        "10s",
		60 * time.Second:        "1m",
		90 * time.Second:        "90s",
		90 * time.Minute:        "90m",
		24 * time.Hour:          "24h",
		1500 * time.Millisecond: "1.5s",
	} {
		if got := formatInterval(d); got != want {
			t.Errorf("formatInterval(%v) = %q, want %q", d, got, want)
		}
	}
	// 秒より細かい間隔も、範囲の中なら往復する
	c := sample()
	c.Sync.Interval = 10*time.Second + 500*time.Millisecond
	roundTrip(t, c)
}

// 制約を満たさない設定は書き出さない (壊れた pochi.yaml を作らない)。
func TestMarshalRejectsInvalid(t *testing.T) {
	tests := map[string]func(c *Config){
		"id が無い":          func(c *Config) { c.ID = "" },
		"App ID が無い":      func(c *Config) { c.GitHub.AppID = 0 },
		"間隔を埋めていない":       func(c *Config) { c.Sync.Interval = 0 },
		"count を埋めていない":   func(c *Config) { c.Runners[0].Count = 0 },
		"group を埋めていない":   func(c *Config) { c.Runners[0].Group = "" },
		"名前に改行":           func(c *Config) { c.DisplayName = "a\nb" },
		"repo 単位の scope":  func(c *Config) { c.Runners[0].Scope = "repo:mylab/paper" },
		"ラベルに使えない文字":      func(c *Config) { c.Runners[0].Labels = []string{"a b"} },
		"対応していない version": func(c *Config) { c.Version = 2 },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			c := sample()
			breakIt(c)
			data, err := c.Marshal()
			var problems Problems
			if !errors.As(err, &problems) || len(problems) == 0 {
				t.Fatalf("Problems にならない: err = %v", err)
			}
			if data != nil {
				t.Errorf("問題があるのに書き出した:\n%s", data)
			}
		})
	}
}

// 設定リポジトリの雛形を読んで書き出しても、中身は変わらない。
func TestMarshalTemplate(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "templates", "config", FileName))
	if err != nil {
		t.Fatal(err)
	}
	cfg, problems := Parse(data)
	if problems != nil {
		t.Fatal(problems)
	}
	roundTrip(t, cfg)
}

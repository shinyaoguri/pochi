package config

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// full は、すべての項目を書いた設定 (docs/design/config-repo.md の例と同じ形)。
const full = `version: 1
id: mac-mini-1                 # マシン ID
display_name: ぽち 1 号
sync:
  interval: 5m
github:
  app_id: 123456
runners:
  - scope: org:mylab
    group: lab-default
    count: 2
    labels: [macos, arm64, gpu]
  - scope: org:other-lab
`

// minimal は、省略できる項目をすべて省いた設定。
const minimal = `version: 1
id: m
github:
  app_id: 1
runners: []
`

func TestParse(t *testing.T) {
	cfg, problems := Parse([]byte(full))
	if problems != nil {
		t.Fatalf("Parse: %v", problems)
	}
	want := &Config{
		Version:     1,
		ID:          "mac-mini-1",
		DisplayName: "ぽち 1 号",
		Sync:        Sync{Interval: 5 * time.Minute},
		GitHub:      GitHub{AppID: 123456},
		Runners: []Runner{
			{Scope: "org:mylab", Group: "lab-default", Count: 2, Labels: []string{"macos", "arm64", "gpu"}},
			{Scope: "org:other-lab", Group: DefaultRunnerGroup, Count: DefaultRunnerCount},
		},
	}
	// 行の記録は比べない
	cfg.lines, cfg.invalid = nil, nil
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got  %+v\nwant %+v", cfg, want)
	}
	if org, ok := cfg.Runners[0].Scope.Org(); !ok || org != "mylab" {
		t.Errorf("Scope.Org() = %q, %v", org, ok)
	}
}

func TestParseDefaults(t *testing.T) {
	cfg, problems := Parse([]byte(minimal))
	if problems != nil {
		t.Fatalf("Parse: %v", problems)
	}
	if cfg.Sync.Interval != DefaultSyncInterval {
		t.Errorf("Sync.Interval = %s, want %s", cfg.Sync.Interval, DefaultSyncInterval)
	}
	if cfg.DisplayName != "" || len(cfg.Runners) != 0 {
		t.Errorf("省略した項目に値が入っている: %+v", cfg)
	}
}

// replace は full の old を new に置き換えた設定を返す。old が無ければテストの書き間違いなので止める。
func replace(t *testing.T, old, new string) string {
	t.Helper()
	if !strings.Contains(full, old) {
		t.Fatalf("full に %q が無い", old)
	}
	return strings.Replace(full, old, new, 1)
}

func TestParseProblems(t *testing.T) {
	tests := []struct {
		name      string
		old, new  string // full のこの部分を置き換える
		wantLine  int
		wantField string
		wantMsg   string
	}{
		{"構文の誤り", "sync:\n", "sync: &a\n", 4, "", "アンカー"},
		{"知らないキー", "display_name:", "displayname:", 3, "displayname", "知らないキー"},
		{"入れ子の知らないキー", "  interval:", "  intervall:", 5, "sync.intervall", "知らないキー"},
		{"ランナーの知らないキー", "    count:", "    counts:", 11, "runners[0].counts", "知らないキー"},
		{"display/ へ移った character", "sync:\n", "character: shiba\nsync:\n", 4, "character", "display/display.json"},

		{"version が無い", "version: 1\n", "", 0, "version", "version: 1"},
		{"version が 2", "version: 1", "version: 2", 1, "version", "対応している版"},
		{"version が文字列", "version: 1", "version: \"1\"", 1, "version", "引用符で囲まず"},
		{"version が小数", "version: 1", "version: 1.0", 1, "version", "整数"},

		{"id が無い", "id: mac-mini-1 ", "# ", 0, "id", "マシン ID"},
		{"id が空", "id: mac-mini-1 ", "id: \"\" ", 2, "id", "マシン ID"},
		{"id に値が無い", "id: mac-mini-1 ", "id: ", 2, "id", "値が書かれていません"},
		{"id が数値に読める", "id: mac-mini-1 ", "id: 123 ", 2, "id", "引用符で囲んで"},
		{"id が真偽値に読める", "id: mac-mini-1 ", "id: yes ", 2, "id", "引用符で囲んで"},
		{"id に大文字", "id: mac-mini-1 ", "id: Mac-Mini ", 2, "id", "英小文字"},
		{"id にアンダースコア", "id: mac-mini-1 ", "id: mac_mini ", 2, "id", "英小文字"},
		{"id の先頭がハイフン", "id: mac-mini-1 ", "id: \"-mac\" ", 2, "id", "英小文字"},
		{"id の末尾がハイフン", "id: mac-mini-1 ", "id: mac- ", 2, "id", "英小文字"},
		{"id がハイフンだけ", "id: mac-mini-1 ", "id: \"-\" ", 2, "id", "英小文字"},
		{"id が長すぎる (25 文字)", "id: mac-mini-1 ", "id: " + strings.Repeat("a", MaxIDLength+1) + " ", 2, "id", "24 文字以内"},
		{"id がマップ", "id: mac-mini-1 ", "id:\n  name: x ", 2, "id", "文字列"},

		{"display_name が空", "display_name: ぽち 1 号", "display_name: \"\"", 3, "display_name", "空には"},
		{"display_name が空白だけ", "display_name: ぽち 1 号", "display_name: \"  \"", 3, "display_name", "空には"},
		{"display_name が長すぎる", "display_name: ぽち 1 号", "display_name: " + strings.Repeat("ぽ", 65), 3, "display_name", "64 文字以内"},
		{"display_name に改行", "display_name: ぽち 1 号", "display_name: \"a\\nb\"", 3, "display_name", "制御文字"},

		{"sync がスカラー", "sync:\n  interval: 5m", "sync: 5m", 4, "sync", "マップ"},
		{"interval に単位が無い", "interval: 5m", "interval: 60", 5, "sync.interval", "単位"},
		{"interval が読めない", "interval: 5m", "interval: 5 minutes", 5, "sync.interval", "間隔として読めません"},
		{"interval が短すぎる", "interval: 5m", "interval: 9s", 5, "sync.interval", "10s 以上"},
		{"interval が負", "interval: 5m", "interval: \"-60s\"", 5, "sync.interval", "10s 以上"},
		{"interval が長すぎる", "interval: 5m", "interval: 24h1s", 5, "sync.interval", "24h0m0s 以下"},

		{"github が無い", "github:\n  app_id: 123456\n", "", 0, "github.app_id", "GitHub App の ID"},
		{"app_id が 0", "app_id: 123456", "app_id: 0", 7, "github.app_id", "正の整数"},
		{"app_id が負", "app_id: 123456", "app_id: -1", 7, "github.app_id", "10 進数"},
		{"app_id の先頭が 0", "app_id: 123456", "app_id: 0123", 7, "github.app_id", "10 進数"},
		{"app_id が 16 進", "app_id: 123456", "app_id: 0x1F", 7, "github.app_id", "10 進数"},
		{"app_id が大きすぎる", "app_id: 123456", "app_id: 99999999999999999999", 7, "github.app_id", "大きすぎ"},
		{"app_id が文字列", "app_id: 123456", "app_id: abc", 7, "github.app_id", "10 進数"},

		{"runners が無い", full[strings.Index(full, "runners:"):], "", 0, "runners", "runners: []"},
		{"runners に値が無い", full[strings.Index(full, "runners:"):], "runners:\n", 8, "runners", "runners: []"},
		{"runners がスカラー", full[strings.Index(full, "runners:"):], "runners: none\n", 8, "runners", "列"},
		{"ランナーがスカラー", "  - scope: org:other-lab", "  - org:other-lab", 13, "runners[1]", "マップ"},
		{"scope が無い", "  - scope: org:other-lab", "  - count: 1", 13, "runners[1].scope", "org:<org>"},
		{"scope が repo 単位", "scope: org:mylab", "scope: repo:mylab/app", 9, "runners[0].scope", "org:<org> だけ"},
		{"scope に接頭辞が無い", "scope: org:mylab", "scope: mylab", 9, "runners[0].scope", "org:<org> だけ"},
		{"scope の org が空", "scope: org:mylab", "scope: \"org:\"", 9, "runners[0].scope", "organization の名前"},
		{"scope の org にスラッシュ", "scope: org:mylab", "scope: org:mylab/app", 9, "runners[0].scope", "organization の名前"},
		{"scope の org が長すぎる (40 文字)", "scope: org:mylab", "scope: org:" + strings.Repeat("a", 40), 9, "runners[0].scope", "organization の名前"},
		{"scope の大文字の接頭辞", "scope: org:mylab", "scope: ORG:mylab", 9, "runners[0].scope", "org:<org> だけ"},
		{"group が空", "group: lab-default", "group: \"\"", 10, "runners[0].group", "空には"},
		{"count が 0", "count: 2", "count: 0", 11, "runners[0].count", "1 以上 32 以下"},
		{"count が上限を超える", "count: 2", "count: 33", 11, "runners[0].count", "1 以上 32 以下"},
		{"count が文字列", "count: 2", "count: two", 11, "runners[0].count", "10 進数"},
		{"count が int に収まらない", "count: 2", "count: 4294967296", 11, "runners[0].count", "大きすぎ"},
		{"labels がスカラー", "labels: [macos, arm64, gpu]", "labels: macos", 12, "runners[0].labels", "列"},
		{"ラベルに空白", "labels: [macos, arm64, gpu]", "labels: [macos, \"arm 64\"]", 12, "runners[0].labels[1]", "英数字"},
		{"ラベルが空", "labels: [macos, arm64, gpu]", "labels: [\"\"]", 12, "runners[0].labels[0]", "英数字"},
		{"ラベルが数値に読める", "labels: [macos, arm64, gpu]", "labels: [macos, 14]", 12, "runners[0].labels[1]", "引用符で囲んで"},
		{"ラベルが重複 (大文字と小文字は区別しない)", "labels: [macos, arm64, gpu]", "labels: [macos, arm64, MacOS]", 12, "runners[0].labels[2]", "重複"},
		{"ラベルが長すぎる", "labels: [macos, arm64, gpu]", "labels: [" + strings.Repeat("a", 65) + "]", 12, "runners[0].labels[0]", "64 文字以内"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, problems := Parse([]byte(replace(t, tt.old, tt.new)))
			if cfg != nil {
				t.Errorf("問題があるのに Config が返った: %+v", cfg)
			}
			if len(problems) != 1 {
				t.Fatalf("問題は 1 件のはず: %d 件\n%v", len(problems), problems)
			}
			p := problems[0]
			if p.File != FileName || p.Line != tt.wantLine || p.Field != tt.wantField {
				t.Errorf("場所 = %s:%d %q, want %s:%d %q", p.File, p.Line, p.Field, FileName, tt.wantLine, tt.wantField)
			}
			if !strings.Contains(p.Message, tt.wantMsg) {
				t.Errorf("メッセージ %q が %q を含まない", p.Message, tt.wantMsg)
			}
		})
	}
}

// 境界値のうち、通る側。
func TestParseBoundaries(t *testing.T) {
	tests := []struct {
		name     string
		old, new string
	}{
		{"id が上限の長さ", "id: mac-mini-1 ", "id: " + strings.Repeat("a", MaxIDLength) + " "},
		{"id が数字で始まる", "id: mac-mini-1 ", "id: 1f-mac "},
		{"id のハイフンが連続", "id: mac-mini-1 ", "id: mac--mini "},
		{"id が 1 文字", "id: mac-mini-1 ", "id: m "},
		{"id が引用符付き", "id: mac-mini-1 ", "id: \"123\" "},
		{"interval が下限", "interval: 5m", "interval: 10s"},
		{"interval が上限", "interval: 5m", "interval: 24h"},
		{"count が上限", "count: 2", "count: 32"},
		{"count が下限", "count: 2", "count: 1"},
		{"org が上限の長さ", "scope: org:mylab", "scope: org:" + strings.Repeat("a", 39)},
		{"labels が空", "labels: [macos, arm64, gpu]", "labels: []"},
		{"labels をブロックで書く", "labels: [macos, arm64, gpu]", "labels:\n      - macos\n      - \"14\""},
		{"display_name が上限の長さ", "display_name: ぽち 1 号", "display_name: " + strings.Repeat("ぽ", 64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, problems := Parse([]byte(replace(t, tt.old, tt.new))); problems != nil {
				t.Errorf("通るはず: %v", problems)
			}
		})
	}
}

// id の文字種の規則は、`pochi app create` (internal/ghapp。#4) が検査するマシン ID の正規表現と一致させる。
// 片方だけが通す ID があると、App は作れるのに設定が通らない (またはその逆) になる。
func TestIDRuleMatchesMachineIDRule(t *testing.T) {
	machineID := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	ids := []string{
		"m", "1", "mac-mini-1", "1f-mac", "mac--mini", "a-b-c", "0",
		"", "-", "--", "-mac", "mac-", "Mac", "mac_mini", "mac.mini", "mac mini", "ぽち", "mac-\n",
	}
	for _, id := range ids {
		cfg := &Config{Version: Version, ID: id, Sync: Sync{Interval: DefaultSyncInterval}, GitHub: GitHub{AppID: 1}}
		got := cfg.Validate() == nil
		if want := machineID.MatchString(id); got != want {
			t.Errorf("id %q: 設定の検査 = %v, マシン ID の規則 = %v", id, got, want)
		}
	}
}

// 問題が複数あるときは、1 件で止まらずに行の順で列挙する。
func TestParseListsAllProblems(t *testing.T) {
	in := `version: 2
id: Bad_ID
github:
  app_id: abc
runners:
  - scope: repo:a/b
    count: 0
  - nope
`
	_, problems := Parse([]byte(in))
	var got []string
	for _, p := range problems {
		got = append(got, p.Field)
	}
	want := []string{"version", "id", "github.app_id", "runners[0].scope", "runners[0].count", "runners[1]"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("問題の項目 = %v, want %v\n%v", got, want, problems)
	}
	for i := 1; i < len(problems); i++ {
		if problems[i-1].Line > problems[i].Line {
			t.Errorf("行の順に並んでいない: %v", problems)
		}
	}
}

func TestParseRootMustBeMap(t *testing.T) {
	_, problems := Parse([]byte("- a\n- b\n"))
	if len(problems) != 1 || !strings.Contains(problems[0].Message, "マップ") {
		t.Errorf("最上位が列なら問題 1 件のはず: %v", problems)
	}
}

// コードで組み立てた Config も Validate で検査できる (行は分からないので 0)。
func TestValidateBuiltConfig(t *testing.T) {
	ok := &Config{
		Version: Version, ID: "mac-1", Sync: Sync{Interval: DefaultSyncInterval}, GitHub: GitHub{AppID: 1},
		Runners: []Runner{{Scope: "org:mylab", Group: DefaultRunnerGroup, Count: 1}},
	}
	if problems := ok.Validate(); problems != nil {
		t.Errorf("通るはず: %v", problems)
	}

	bad := *ok
	bad.Runners = []Runner{{Scope: "repo:a/b", Group: DefaultRunnerGroup, Count: 1}}
	problems := bad.Validate()
	if len(problems) != 1 || problems[0].Field != "runners[0].scope" || problems[0].Line != 0 {
		t.Errorf("scope の問題 1 件のはず: %v", problems)
	}
}

func TestProblemString(t *testing.T) {
	tests := []struct {
		p    Problem
		want string
	}{
		{Problem{File: "pochi.yaml", Line: 3, Field: "id", Message: "だめ"}, "pochi.yaml:3: id: だめ"},
		{Problem{File: "pochi.yaml", Field: "id", Message: "だめ"}, "pochi.yaml: id: だめ"},
		{Problem{File: "display/a.json", Line: 2, Message: "だめ"}, "display/a.json:2: だめ"},
	}
	for _, tt := range tests {
		if got := tt.p.String(); got != tt.want {
			t.Errorf("String() = %q, want %q", got, tt.want)
		}
	}
	ps := Problems{tests[0].p, tests[2].p}
	if got, want := ps.Error(), "pochi.yaml:3: id: だめ\ndisplay/a.json:2: だめ"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// update (docs/decisions/0045): 書かなければ手動、manual・latest・v<版> を受け付ける。
func TestParseUpdate(t *testing.T) {
	withUpdate := func(body string) string { return minimal + body }
	tests := []struct {
		name       string
		body       string
		wantPinned string
		wantLatest bool
	}{
		{"書かない (手動)", "", "", false},
		{"manual", "update:\n  version: manual\n", "", false},
		{"latest", "update:\n  version: latest\n", "", true},
		{"固定", "update:\n  version: v0.3.1\n", "0.3.1", false},
		{"引用符で囲んだ固定", "update:\n  version: \"v1.10.0\"\n", "1.10.0", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, problems := Parse([]byte(withUpdate(tt.body)))
			if problems != nil {
				t.Fatalf("Parse: %v", problems)
			}
			pinned, ok := cfg.Update.Pinned()
			if pinned != tt.wantPinned || ok != (tt.wantPinned != "") || cfg.Update.Latest() != tt.wantLatest {
				t.Errorf("Pinned = %q, %v / Latest = %v", pinned, ok, cfg.Update.Latest())
			}
			// 書き出しても同じ値に戻る
			out, err := cfg.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			again, problems := Parse(out)
			if problems != nil || again.Update != cfg.Update {
				t.Errorf("書き出して読み直すと %+v (%v)\n%s", again.Update, problems, out)
			}
		})
	}

	bad := []struct {
		name, body, field, msg string
		line                   int
	}{
		{"版に v が無い", "update:\n  version: 0.3.1\n", "update.version", "v<版>", 7},
		{"2 桁の版", "update:\n  version: v0.3\n", "update.version", "v<版>", 7},
		{"prerelease の版", "update:\n  version: v0.3.1-rc1\n", "update.version", "v<版>", 7},
		{"知らない値", "update:\n  version: stable\n", "update.version", "manual・latest・v<版>", 7},
		{"大文字", "update:\n  version: Latest\n", "update.version", "manual・latest・v<版>", 7},
		{"空", "update:\n  version: \"\"\n", "update.version", "manual・latest・v<版>", 7},
		{"version が無い", "update:\n  channel: latest\n", "update.channel", "知らないキー", 7},
		{"update がスカラー", "update: latest\n", "update", "マップ", 6},
		{"version が数値", "update:\n  version: 1\n", "update.version", "引用符で囲んで", 7},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, problems := Parse([]byte(withUpdate(tt.body)))
			found := false
			for _, p := range problems {
				found = found || (p.Field == tt.field && p.Line == tt.line && strings.Contains(p.Message, tt.msg))
			}
			if !found {
				t.Errorf("%s:%d の %q を含む問題が無い: %v", tt.field, tt.line, tt.msg, problems)
			}
		})
	}
	// version を書かずに update だけを書くと、何を書くかを示す
	_, problems := Parse([]byte(withUpdate("update:\n  # version: latest\n  {}\n")))
	if problems == nil {
		t.Error("中身の無い update が通る")
	}
}

func TestAdmission(t *testing.T) {
	for _, tt := range []struct {
		mode string
		min  int
	}{{"observe", 1}, {"observe", 3}, {"\"off\"", 1}} {
		input := full + "admission:\n  mode: " + tt.mode + "\n"
		if tt.min != 1 {
			input += "  min_count: 3\n"
		}
		c, ps := Parse([]byte(input))
		if ps != nil {
			t.Fatal(ps)
		}
		b, err := c.Marshal()
		if err != nil || !strings.Contains(string(b), "mode: "+tt.mode+"\n") {
			t.Fatalf("Marshal: %s %v", b, err)
		}
		if c.Admission.MinCount != tt.min || c.Admission.Mode != strings.Trim(tt.mode, `"`) {
			t.Fatalf("min_count: %s", b)
		}
		if again, ps := Parse(b); ps != nil || again.Admission != c.Admission {
			t.Fatalf("再読込: %s %v", b, ps)
		}
	}
	for _, tt := range []struct{ base, body, key string }{
		{full, "mode: auto", "mode"}, {full, "min_count: 1", "mode"},
		{full, "mode: observe\n  min_count: 0", "min_count"},
		{full, "mode: observe\n  min_count: 4", "min_count"},
		{full, "mode: observe\n  min_count: '1'", "min_count"},
		{minimal, "mode: observe", "min_count"},
		{full, "mode: observe\n  min: 1", "min"},
	} {
		_, ps := Parse([]byte(tt.base + "admission:\n  " + tt.body + "\n"))
		if len(ps) != 1 || ps[0].Field != "admission."+tt.key {
			t.Errorf("%s: %v", tt.body, ps)
		}
	}
}

func TestSlotCount(t *testing.T) {
	cfg := &Config{Runners: []Runner{{Count: 2}, {Count: 3}}}
	if got := cfg.SlotCount(); got != 5 {
		t.Errorf("SlotCount = %d", got)
	}
	if got := (&Config{}).SlotCount(); got != 0 {
		t.Errorf("SlotCount (空) = %d", got)
	}
}

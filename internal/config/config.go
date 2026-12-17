// Package config は、設定リポジトリ (docs/design/config-repo.md) の pochi.yaml を読み、検証する。
//
// スキーマを変えるときは config-repo.md の表と、templates/config/ の雛形を一緒に直す。
// YAML は標準ライブラリだけで、必要な部分集合を自前で読む (docs/decisions/0019)。
package config

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// FileName は設定リポジトリの直下に置く設定ファイルの名前。
	FileName = "pochi.yaml"
	// DisplayDir は表示側のファイルを置くディレクトリ。監視側は中身を解釈しない (docs/decisions/0012)。
	DisplayDir = "display"

	// Version は対応するスキーマの版。
	Version = 1

	// DefaultSyncInterval は sync.interval を省いたときの間隔。
	DefaultSyncInterval = 60 * time.Second
	// MinSyncInterval と MaxSyncInterval は sync.interval に書ける範囲。
	MinSyncInterval = 10 * time.Second
	MaxSyncInterval = 24 * time.Hour

	// DefaultRunnerGroup は group を省いたときの runner group (GitHub が最初から持っているグループ)。
	DefaultRunnerGroup = "Default"
	// DefaultRunnerCount は count を省いたときのランナーの数。
	DefaultRunnerCount = 1
	// MaxRunnerCount は 1 つの項目の count に書ける上限。
	MaxRunnerCount = 32

	// MaxIDLength はマシン ID の長さの上限。ランナー名 (<id>-<連番>) に使うので短く保つ。値は pochi が決めたもの。
	MaxIDLength = 24

	maxDisplayNameLength = 64
	maxGroupLength       = 64
	maxLabelLength       = 64
	maxOrgLength         = 39
	scopeOrgPrefix       = "org:"
)

// Config は pochi.yaml の中身。Parse が返す値は、省略された項目に既定値が入っている。
type Config struct {
	// Version はスキーマの版。
	Version int
	// ID はマシン ID。ランナー名 (<id>-<連番>) と、GitHub App の名前の既定に使う。
	ID string
	// DisplayName は人が読む名前。省略すると空 (使う側は ID で代える)。
	DisplayName string
	Sync        Sync
	GitHub      GitHub
	// Update は pochi 本体の更新のしかた (docs/decisions/0045)。update を書かなければゼロ値 (手動)。
	Update Update
	// Admission はこの Mac 全体の受付枠の試算。ゼロ値なら試算しない。
	Admission Admission
	// Runners はこのマシンに置くランナー。空なら、pochi が作ったランナーをすべて外す。
	Runners []Runner

	lines   map[string]int  // 項目のパス → pochi.yaml の行。コードで組み立てた Config では空
	invalid map[string]bool // 型が合わず読めなかった項目。Validate で二重に指摘しない
}

// Admission は受付枠の試算の設定 (ADR-0063)。実際の受付は変えない。
type Admission struct {
	Mode     string
	MinCount int
}

const (
	AdmissionOff     = "off"
	AdmissionObserve = "observe"
)

// SlotCount はこの Mac に登録する枠数の合計。
func (c *Config) SlotCount() int {
	total := 0
	for _, r := range c.Runners {
		total += r.Count
	}
	return total
}

// Sync は設定の取得のしかた。
type Sync struct {
	// Interval は設定を取りに行く間隔。
	Interval time.Duration
}

// Update は pochi 本体 (CLI とエージェント) をどの版にするか (docs/decisions/0045)。
type Update struct {
	// Version は update.version に書いた値そのまま: UpdateManual・UpdateLatest・`vX.Y.Z`。
	// update を書かなければ空 (手動と同じ)。
	Version string
}

const (
	// UpdateManual は、自動では版を変えないこと。update を書かないのと同じ。
	UpdateManual = "manual"
	// UpdateLatest は、GitHub Releases の最新の版 (prerelease を除く) に追従すること。古い版へは下げない。
	UpdateLatest = "latest"
)

// updateVersionPattern は、update.version に固定の版として書ける形 (先頭に v を付けた 3 桁)。
// internal/dist の版の形 (X.Y.Z) と同じ数字の並び。
var updateVersionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// Pinned は、固定した版 (先頭の v を外したもの) を返す。固定していなければ ok が false。
func (u Update) Pinned() (version string, ok bool) {
	if !updateVersionPattern.MatchString(u.Version) {
		return "", false
	}
	return u.Version[1:], true
}

// Latest は、最新の版に追従するかを返す。
func (u Update) Latest() bool {
	return u.Version == UpdateLatest
}

// GitHub は GitHub との接続。
type GitHub struct {
	// AppID はこのマシンの GitHub App の ID。秘密鍵は設定リポジトリに書かない。
	AppID int64
}

// Runner は、同じ登録先・同じラベルで並べるランナーのまとまり。
type Runner struct {
	// Scope は登録先。v1 は org:<org> だけ (docs/decisions/0010)。
	Scope Scope
	// Group は runner group。
	Group string
	// Count は並列に動かす数。
	Count int
	// Labels はランナーに付ける追加のラベル。
	Labels []string
}

// Scope はランナーの登録先。値は pochi.yaml に書く文字列そのもの (org:<org>)。
type Scope string

var orgPattern = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)*$`)

// Org は登録先の organization を返す。org:<org> の形でなければ ok が false になる。
func (s Scope) Org() (org string, ok bool) {
	org, found := strings.CutPrefix(string(s), scopeOrgPrefix)
	if !found || len(org) > maxOrgLength || !orgPattern.MatchString(org) {
		return "", false
	}
	return org, true
}

// Problem は検証で見つかった問題 1 件。
type Problem struct {
	// File は設定リポジトリの直下からの相対パス (区切りは /)。
	File string
	// Line は行番号 (1 始まり)。分からないときは 0。
	Line int
	// Field は項目のパス (例: runners[0].scope)。項目に結び付かない問題では空。
	Field string
	// Message は何が悪いか。
	Message string
}

// String は「ファイル:行: 項目: 何が悪いか」の形にする。
func (p Problem) String() string {
	var b strings.Builder
	b.WriteString(p.File)
	if p.Line > 0 {
		fmt.Fprintf(&b, ":%d", p.Line)
	}
	b.WriteString(": ")
	if p.Field != "" {
		b.WriteString(p.Field)
		b.WriteString(": ")
	}
	b.WriteString(p.Message)
	return b.String()
}

// Problems は検証で見つかった問題の一覧。1 件以上あるときだけ error として返す。
type Problems []Problem

// Error は問題を 1 行に 1 件ずつ並べる。
func (ps Problems) Error() string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = p.String()
	}
	return strings.Join(lines, "\n")
}

// Parse は pochi.yaml の中身を読み、スキーマに沿って検証する。省略された項目には既定値を入れる。
// 問題があれば Problems を返し、そのとき Config は nil になる。秘密情報の検査はしない (ScanSecrets)。
func Parse(data []byte) (*Config, Problems) {
	root, err := parseYAML(data)
	if err != nil {
		return nil, Problems{{File: FileName, Line: err.line, Message: err.msg}}
	}
	d := &decoder{cfg: &Config{lines: map[string]int{}, invalid: map[string]bool{}}}
	d.decodeRoot(root)
	problems := append(d.problems, d.cfg.Validate()...)
	sortByLine(problems)
	if len(problems) > 0 {
		return nil, problems
	}
	return d.cfg, nil
}

var (
	// idPattern はマシン ID の文字種。`pochi app create` (internal/ghapp) が検査するマシン ID と同じ規則に保つ
	idPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	labelPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Validate は c がスキーマの制約を満たすかを調べ、問題を返す。満たしていれば nil。
// Parse は既定値を入れてからこれを呼ぶ。コードで組み立てた Config を書き出す前にも使える
// (既定値は入れないので、Sync.Interval・Group・Count は埋めておく)。
func (c *Config) Validate() Problems {
	v := &validator{cfg: c}

	v.check("version", c.Version == Version,
		"対応している版は %d だけです (`version: %d` と書いてください)", Version, Version)

	switch {
	case c.ID == "":
		v.add("id", "マシン ID を書いてください (例: mac-mini-1)")
	case len(c.ID) > MaxIDLength:
		v.add("id", "%d 文字以内にしてください (いま %d 文字)", MaxIDLength, len(c.ID))
	case !idPattern.MatchString(c.ID):
		v.add("id", "使えるのは英小文字・数字・ハイフンだけです (先頭と末尾は英小文字か数字): %q", c.ID)
	}

	if _, written := c.lines["display_name"]; written || c.DisplayName != "" {
		v.checkText("display_name", c.DisplayName, maxDisplayNameLength)
	}

	v.check("sync.interval", c.Sync.Interval >= MinSyncInterval && c.Sync.Interval <= MaxSyncInterval,
		"%s 以上 %s 以下にしてください (いま %s)", MinSyncInterval, MaxSyncInterval, c.Sync.Interval)

	v.check("github.app_id", c.GitHub.AppID > 0, "GitHub App の ID (正の整数) を書いてください")

	if _, written := c.lines["update"]; written || c.Update.Version != "" {
		_, pinned := c.Update.Pinned()
		v.check("update.version", pinned || c.Update.Version == UpdateManual || c.Update.Latest(),
			"%s・%s・v<版> (例: v0.3.1) のどれかを書いてください (いま %q)", UpdateManual, UpdateLatest, c.Update.Version)
	}

	if _, written := c.lines["admission"]; written || c.Admission != (Admission{}) {
		a := c.Admission
		v.check("admission.mode", a.Mode == AdmissionOff || a.Mode == AdmissionObserve, `"off"・observe のどちらかを書いてください`)
		total := c.SlotCount()
		if a.Mode == AdmissionObserve && total == 0 {
			v.add("admission.min_count", "試算にはランナーが 1 枠以上必要です")
		} else if a.MinCount < 1 || (total > 0 && a.MinCount > total) {
			v.add("admission.min_count", "1 以上で、登録する枠の合計 (%d) を超えない整数を書いてください", total)
		}
	}

	for i, r := range c.Runners {
		path := fmt.Sprintf("runners[%d]", i)
		v.checkScope(path+".scope", r.Scope)
		v.checkText(path+".group", r.Group, maxGroupLength)
		v.check(path+".count", r.Count >= 1 && r.Count <= MaxRunnerCount,
			"1 以上 %d 以下にしてください (いま %d)", MaxRunnerCount, r.Count)
		seen := map[string]bool{}
		for j, label := range r.Labels {
			labelPath := fmt.Sprintf("%s.labels[%d]", path, j)
			switch key := strings.ToLower(label); {
			case len(label) > maxLabelLength:
				v.add(labelPath, "%d 文字以内にしてください", maxLabelLength)
			case !labelPattern.MatchString(label):
				v.add(labelPath, "使えるのは英数字と . _ - だけです: %q", label)
			case seen[key]:
				// GitHub はラベルの大文字と小文字を区別しない
				v.add(labelPath, "ラベル %q が重複しています", label)
			default:
				seen[key] = true
			}
		}
	}
	return v.problems
}

// CheckOrg は、runners[].scope がどれも organization org を指しているかを調べ、指していない項目を問題として返す。
// 大文字と小文字は区別しない (GitHub が区別しない)。
//
// v1 のマシンが登録できるのは、マシン側の設定の organization 1 つだけ (docs/decisions/0026)。
// スキーマの外の制約なので Validate には含めず、organization が分かるところ (設定リポジトリの CI の
// `pochi validate --org`) から呼ぶ。
func (c *Config) CheckOrg(org string) Problems {
	v := &validator{cfg: c}
	for i, r := range c.Runners {
		got, ok := r.Scope.Org()
		if !ok || strings.EqualFold(got, org) {
			// org:<org> の形でないものは、Validate が指摘する
			continue
		}
		v.add(fmt.Sprintf("runners[%d].scope", i),
			"organization %s を指してください (このマシンが登録できるのは %s だけです): %q", org, org, r.Scope)
	}
	return v.problems
}

type validator struct {
	cfg      *Config
	problems Problems
}

// add は path の項目の問題を足す。型が合わず読めなかった項目は、decode が指摘済みなので足さない。
func (v *validator) add(path, format string, args ...any) {
	for bad := range v.cfg.invalid {
		// 親 (runners[0] や github) が読めなかったときは、その下の項目も指摘しない
		if bad == "" || path == bad || strings.HasPrefix(path, bad+".") || strings.HasPrefix(path, bad+"[") {
			return
		}
	}
	v.problems = append(v.problems, Problem{
		File: FileName, Line: v.cfg.lines[path], Field: path, Message: fmt.Sprintf(format, args...),
	})
}

func (v *validator) check(path string, ok bool, format string, args ...any) {
	if !ok {
		v.add(path, format, args...)
	}
}

// checkText は、人が読む名前 (display_name・group) が空でなく、長すぎず、制御文字を含まないことを確かめる。
func (v *validator) checkText(path, s string, maxLength int) {
	switch {
	case strings.TrimSpace(s) == "":
		v.add(path, "空にはできません")
	case utf8.RuneCountInString(s) > maxLength:
		v.add(path, "%d 文字以内にしてください", maxLength)
	case strings.ContainsFunc(s, unicode.IsControl):
		v.add(path, "制御文字 (改行やタブ) は書けません")
	}
}

func (v *validator) checkScope(path string, s Scope) {
	if s == "" {
		v.add(path, "登録先を org:<org> の形で書いてください")
		return
	}
	if _, ok := s.Org(); ok {
		return
	}
	if !strings.HasPrefix(string(s), scopeOrgPrefix) {
		v.add(path, "v1 で書けるのは org:<org> だけです (repo 単位のランナーには対応していません): %q", string(s))
		return
	}
	v.add(path, "organization の名前として読めません (英数字とハイフン、%d 文字まで): %q", maxOrgLength, string(s))
}

package config

import (
	"bytes"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Marshal は c を pochi.yaml の形に書き出す。`pochi init` が、そのマシンの pochi.yaml の雛形を作るのに使う。
//
// 書き出す前に Validate にかけ、問題があれば Problems を返す (既定値は入れないので、Sync.Interval・Group・Count は
// 埋めておく)。書き出した結果は Parse がそのまま読め、読んだ値を書き出すと同じ内容に戻る。
// 使うのは、対応する YAML の範囲 (docs/design/config-repo.md) の中の書き方だけ。コメントは書かない。
func (c *Config) Marshal() ([]byte, error) {
	if problems := c.Validate(); len(problems) > 0 {
		return nil, problems
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "version: %d\n", c.Version)
	fmt.Fprintf(&b, "id: %s\n", yamlString(c.ID))
	if c.DisplayName != "" {
		fmt.Fprintf(&b, "display_name: %s\n", yamlString(c.DisplayName))
	}
	fmt.Fprintf(&b, "sync:\n  interval: %s\n", formatInterval(c.Sync.Interval))
	fmt.Fprintf(&b, "github:\n  app_id: %d\n", c.GitHub.AppID)
	if c.Update.Version != "" {
		fmt.Fprintf(&b, "update:\n  version: %s\n", yamlString(c.Update.Version))
	}
	if c.Admission.Mode != "" {
		fmt.Fprintf(&b, "admission:\n  mode: %s\n  min_count: %d\n", yamlString(c.Admission.Mode), c.Admission.MinCount)
	}
	if len(c.Runners) == 0 {
		// キーごと省くことは許していない (空の列は「pochi が作ったランナーをすべて外す」の意味)
		b.WriteString("runners: []\n")
		return b.Bytes(), nil
	}
	b.WriteString("runners:\n")
	for _, r := range c.Runners {
		// group と count は既定値でも書く。既定値が変わっても、書き出した設定の意味が変わらない
		fmt.Fprintf(&b, "  - scope: %s\n", yamlString(string(r.Scope)))
		fmt.Fprintf(&b, "    group: %s\n", yamlString(r.Group))
		fmt.Fprintf(&b, "    count: %d\n", r.Count)
		if len(r.Labels) > 0 {
			labels := make([]string, len(r.Labels))
			for i, label := range r.Labels {
				labels[i] = yamlString(label)
			}
			fmt.Fprintf(&b, "    labels: [%s]\n", strings.Join(labels, ", "))
		}
	}
	return b.Bytes(), nil
}

// formatInterval は間隔を、割り切れるいちばん大きい単位で書く (60s は 1m、90s は 90s)。
// どの形も decodeInterval (time.ParseDuration) が同じ値に読む。
func formatInterval(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

// yamlString は文字列を YAML のスカラーとして書く。引用符なしで書いても同じ文字列として読める形だけをそのまま書き、
// それ以外は二重引用符で囲む。マップの値にも、フロー列の項目にも使える形にする。
func yamlString(s string) string {
	if plainSafe(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		// 読む側が対応するエスケープは \\ \" \n \t だけ (parseQuoted)。ほかの制御文字は Validate が先に弾く
		switch r {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// plainSafe は、s を引用符なしで書いてよいかを返す。迷う形は false にして引用符で囲ませる。
//
// 通すのは、文字・数字と一部の記号・途中の空白だけでできていて、YAML が文字列以外 (数値・真偽値・null・日付) として
// 読まず、指示子 (`- `・`: `・`#` など) にも当たらないもの。フロー列の区切り (`,` `[` `]`) も含まない。
func plainSafe(s string) bool {
	if s == "" || looksNonString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_./@:- ", r) {
			return false
		}
	}
	if strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		return false
	}
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") {
		return false
	}
	return checkPlainStart(s, 0) == nil
}

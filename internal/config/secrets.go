package config

import (
	"bytes"
	"regexp"
	"unicode/utf8"
)

// secretPatterns は、設定リポジトリに書かれていてはいけない秘密情報らしき文字列の形。
// 取りこぼしを無くすためのものではなく、うっかり貼り付けたトークンや秘密鍵をマージ前に止めるためのもの
// (docs/decisions/0005)。短い文字列 (ghp_ で始まるラベル名など) を巻き込まないよう、接頭辞のあとの長さも見る。
var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"GitHub のトークン (gh*_ で始まる文字列)", regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`)},
	{"GitHub の fine-grained トークン (github_pat_ で始まる文字列)", regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`)},
	{"PEM ブロック (秘密鍵や証明書)", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----`)},
}

// ScanSecrets は data から秘密情報らしき文字列を探し、見つけた場所を返す。file は Problem に載せる相対パス。
// 見つけた文字列そのものは返さない (CI のログに写さないため)。
func ScanSecrets(file string, data []byte) Problems {
	isText := utf8.Valid(data)
	var problems Problems
	for _, p := range secretPatterns {
		for _, loc := range p.re.FindAllIndex(data, -1) {
			line := 0
			if isText {
				line = 1 + bytes.Count(data[:loc[0]], []byte("\n"))
			}
			problems = append(problems, Problem{
				File:    file,
				Line:    line,
				Message: "秘密情報らしき文字列があります: " + p.name + "。設定リポジトリには書かず、漏れた可能性があるなら失効させてください",
			})
		}
	}
	return problems
}

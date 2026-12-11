package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/shinyaoguri/pochi/internal/config"
)

// runValidate は `pochi validate [<dir>]`。設定リポジトリのディレクトリを検査し、問題を 1 行に 1 件ずつ列挙する。
// 設定リポジトリの CI から呼ぶので、GitHub にもマシンの状態にも触れない (docs/design/config-repo.md)。
func runValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pochi validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	org := fs.String("org", "", "runners[].scope がこの organization を指しているかも調べる")
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			validateUsage(stdout)
			return exitOK
		}
		validateUsage(stderr)
		return exitUsage
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "pochi validate: ディレクトリは 1 つだけ指定してください")
		validateUsage(stderr)
		return exitUsage
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}

	cfg, err := config.LoadDir(dir)
	if err == nil && *org != "" {
		// スキーマの問題があるうちは、organization は調べない (scope の形の誤りと二重に指摘しない)
		if ps := cfg.CheckOrg(*org); len(ps) > 0 {
			err = ps
		}
	}
	var problems config.Problems
	switch {
	case err == nil:
		fmt.Fprintf(stdout, "%s: 問題は見つかりませんでした\n", filepath.Join(dir, config.FileName))
		return exitOK
	case errors.As(err, &problems):
		for _, p := range problems {
			// 手元でも CI のログでも辿れるよう、指定されたディレクトリからのパスにする
			p.File = filepath.Join(dir, filepath.FromSlash(p.File))
			fmt.Fprintln(stderr, p)
		}
		fmt.Fprintf(stderr, "pochi validate: %d 件の問題が見つかりました\n", len(problems))
		return exitError
	default:
		fmt.Fprintf(stderr, "pochi validate: %v\n", err)
		return exitError
	}
}

func validateUsage(w io.Writer) {
	fmt.Fprint(w, `pochi validate — 設定リポジトリを検査する

使い方:
  pochi validate [--org <org>] [<dir>]

<dir> は設定リポジトリのディレクトリ (省略するとカレントディレクトリ)。
pochi.yaml のスキーマと、pochi.yaml と display/ 配下の秘密情報らしき文字列を検査し、
問題があれば列挙して 0 以外で終わる。

  --org <org>  runners[].scope がどれも organization <org> を指しているかも調べる
               (マシンが登録できるのは pochi init で決めた organization だけ。
               設定リポジトリの CI は、リポジトリの owner を渡す)
`)
}

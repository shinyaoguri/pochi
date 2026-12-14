package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/displaypack"
)

// runValidate は `pochi validate [<dir>]`。設定リポジトリのディレクトリを検査し、問題を 1 行に 1 件ずつ列挙する。
// 設定リポジトリの CI から呼ぶので、GitHub にもマシンの状態にも触れない (docs/design/config-repo.md)。
//
// display/ のパックの書式を見るのはここだけで、エージェントの同期の検査 (config.Load) には入れない (docs/decisions/0030)。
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
	if err != nil && !errors.As(err, &problems) {
		fmt.Fprintf(stderr, "pochi validate: %v\n", err)
		return exitError
	}
	// pochi.yaml に問題があっても、display/ の問題まで一度に見せる
	display, err := displaypack.Check(os.DirFS(dir))
	if err != nil {
		fmt.Fprintf(stderr, "pochi validate: %v\n", err)
		return exitError
	}
	problems = append(problems, display.Problems...)

	// 手元でも CI のログでも辿れるよう、指定されたディレクトリからのパスにする
	located := func(p config.Problem) config.Problem {
		p.File = filepath.Join(dir, filepath.FromSlash(p.File))
		return p
	}
	for _, p := range display.Notes {
		fmt.Fprintf(stdout, "お知らせ: %s\n", located(p))
	}
	if len(problems) == 0 {
		fmt.Fprintf(stdout, "%s: 問題は見つかりませんでした\n", filepath.Join(dir, config.FileName))
		return exitOK
	}
	for _, p := range problems {
		fmt.Fprintln(stderr, located(p))
	}
	fmt.Fprintf(stderr, "pochi validate: %d 件の問題が見つかりました\n", len(problems))
	return exitError
}

func validateUsage(w io.Writer) {
	fmt.Fprint(w, `pochi validate — 設定リポジトリを検査する

使い方:
  pochi validate [--org <org>] [<dir>]

<dir> は設定リポジトリのディレクトリ (省略するとカレントディレクトリ)。
次のものを検査し、問題があれば列挙して 0 以外で終わる。

  - pochi.yaml のスキーマ
  - display/ の display.json・キャラクターパック・シーンパックの書式と、参照する画像などがあるか
    (標準 renderer の書式。ここが誤っていても、エージェントはランナーの構成を反映し続ける)
  - レイヤーの use が標準 renderer のプラグインなら、その with と、lottie が指す Lottie の JSON
  - pochi.yaml と display/ 配下の秘密情報らしき文字列

display.json が display/ に無いパックを指しているときは、お知らせだけを出す
(表示側が同梱の素材で描くので、誤りとは限らない)。

  --org <org>  runners[].scope がどれも organization <org> を指しているかも調べる
               (マシンが登録できるのは pochi init で決めた organization だけ。
               設定リポジトリの CI は、リポジトリの owner を渡す)
`)
}

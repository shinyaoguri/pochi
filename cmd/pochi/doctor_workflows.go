package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/shinyaoguri/pochi/internal/workflowcheck"
)

// maxWhere は、1 つの判定に並べる場所の数。ほかは数だけを出す。
const maxWhere = 5

// doctorWorkflows は `pochi doctor --workflows` の本体 (docs/decisions/0042)。root のリポジトリを読むだけで、何も実行しない。
func doctorWorkflows(root string, stdout, stderr io.Writer) int {
	rep, err := workflowcheck.Check(root)
	if err != nil {
		fmt.Fprintf(stderr, "pochi doctor --workflows: %v\n", err)
		if errors.Is(err, workflowcheck.ErrNoWorkflows) {
			fmt.Fprintln(stderr, "リポジトリの根 (.github のあるディレクトリ) で実行するか、そのパスを指定してください")
		}
		return exitError
	}
	printWorkflowReport(rep, stdout)
	return exitOK
}

func printWorkflowReport(rep *workflowcheck.Report, w io.Writer) {
	fmt.Fprint(w, `ワークフローを pochi のランナーへ移す前の静的な診断です。
ランナーの標準環境 (docs/design/runner-environment.md) に照らした見込みで、この Mac に何が入っているかは調べていません。
runs-on を pochi のラベルに替えるものとして、すべてのジョブを診断しました。ワークフローとスクリプトは実行していません。
`)
	for _, f := range rep.Files {
		fmt.Fprintf(w, "\n%s\n", f.Path)
		if f.Err != "" {
			fmt.Fprintf(w, "  [%s] このファイルは読めない\n", workflowcheck.NeedsReview.Label())
			if f.ErrLine > 0 {
				fmt.Fprintf(w, "      %s:%d: %s\n", f.Path, f.ErrLine, f.Err)
			} else {
				fmt.Fprintf(w, "      %s\n", f.Err)
			}
			fmt.Fprintln(w, "      → YAML として正しいかを確かめる。pochi が読めない書き方なら、その部分を書き換えると診断できる")
			continue
		}
		for _, j := range f.Jobs {
			runsOn := j.RunsOn
			if j.RunsOnNote != "" {
				if runsOn != "" {
					runsOn += " — " + j.RunsOnNote
				} else {
					runsOn = j.RunsOnNote
				}
			}
			fmt.Fprintf(w, "  ジョブ %s (%d 行目。runs-on: %s。%d ステップ)\n", j.ID, j.Line, runsOn, j.Steps)
			if len(j.Findings) == 0 {
				fmt.Fprintln(w, "    (道具の要るステップは見つからなかった)")
			}
			for _, fd := range j.Findings {
				printFinding(w, fd)
			}
		}
	}
	jobs, steps := rep.Totals()
	c := rep.Count()
	fmt.Fprintf(w, "\n%d ファイル・%d ジョブ・%d ステップを調べました。非対応 %d 件、用意が要る %d 件、要確認 %d 件、問題なし %d 件",
		len(rep.Files), jobs, steps, c[workflowcheck.Unsupported], c[workflowcheck.NeedsSetup], c[workflowcheck.NeedsReview], c[workflowcheck.OK])
	if n := c[workflowcheck.NotOnMac]; n > 0 {
		fmt.Fprintf(w, " (macOS では動かないもの %d 件)", n)
	}
	fmt.Fprint(w, `

静的な診断で分からないこと:
- 外部のアクションの中身 (中で使う道具は、そのアクションの README か action.yml で確かめる)
- 式 (${{ }}) と変数の値、ジョブの中で作るファイルや取ってくる道具
- この Mac に実際に入っているもの (「管理者が選択」の道具は Mac ごとに違う)
`)
}

// maxSubject は、判定の見出しに出す文字数。長い式やコマンドは切り詰める。
const maxSubject = 60

func printFinding(w io.Writer, fd workflowcheck.Finding) {
	head := fd.Subject
	if r := []rune(head); len(r) > maxSubject {
		head = string(r[:maxSubject]) + "…"
	}
	if fd.Item != "" {
		head += " [" + string(fd.Item) + "]"
	}
	fmt.Fprintf(w, "    [%s] %s\n", fd.Status.Label(), head)
	fmt.Fprintf(w, "        %s\n", fd.Detail)
	for i, l := range fd.Where {
		if i == maxWhere {
			fmt.Fprintf(w, "        ほか %d か所\n", len(fd.Where)-maxWhere)
			break
		}
		fmt.Fprintf(w, "        %s\n", l)
	}
	if fd.Hint != "" && fd.Status != workflowcheck.OK {
		fmt.Fprintf(w, "        → %s\n", fd.Hint)
	}
}

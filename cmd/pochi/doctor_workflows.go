package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/workflowcheck"
)

// maxWhere は、1 つの判定に並べる場所の数。ほかは数だけを出す。
const maxWhere = 5

// thisMac は、`--this-mac` で道具を探すこの Mac の値と口 (#170)。リポジトリでなくマシンに触るのはここだけで、テストで差し替える。
type thisMac struct {
	// Host はこの Mac の名前、Path はジョブの PATH (service.JobPath)、Now は調べた時刻。
	Host, Path string
	Now        time.Time
	// Stat はリンクをたどって調べる (os.Stat)。実行はしない。
	Stat func(string) (fs.FileInfo, error)
	// NoMachine は、pochi のマシン側の設定 (/var/pochi/machine.json) が無いこと (ランナーの Mac でないかもしれない)。
	NoMachine bool
	// MachineFile はその設定の場所 (表示用)。
	MachineFile string
}

func realThisMac() thisMac {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "(名前が分からない)"
	}
	file := service.DefaultLayout().MachineFile
	_, err = os.Stat(file)
	return thisMac{Host: host, Path: service.JobPath(), Now: time.Now(), Stat: os.Stat,
		NoMachine: errors.Is(err, fs.ErrNotExist), MachineFile: file}
}

// macCheck は、1 回の診断で項目ごとに 1 回だけ探した結果を覚える。
type macCheck struct {
	mac  *thisMac
	seen map[runnerenv.ID]runnerenv.Location
}

// locate は、項目 id がこの Mac で探す対象 (「標準で提供」「管理者が選択」で、実行ファイルを持つ) なら、その結果を返す。
func (c *macCheck) locate(id runnerenv.ID) (runnerenv.Item, runnerenv.Location, bool) {
	if c == nil || id == "" {
		return runnerenv.Item{}, runnerenv.Location{}, false
	}
	it, ok := runnerenv.Lookup(id)
	if !ok || (it.Class != runnerenv.Standard && it.Class != runnerenv.AdminChoice) || len(it.Commands) == 0 {
		return it, runnerenv.Location{}, false
	}
	loc, ok := c.seen[id]
	if !ok {
		loc = runnerenv.Locate(it, c.mac.Path, c.mac.Stat)
		c.seen[id] = loc
	}
	return it, loc, true
}

// line は「この Mac (実測)」の 1 行。
func (c *macCheck) line(it runnerenv.Item, loc runnerenv.Location) string {
	found := make([]string, len(loc.Found))
	for i, p := range loc.Found {
		found[i] = p
		if !slices.Contains(filepath.SplitList(c.mac.Path), filepath.Dir(p)) {
			found[i] += " (ジョブの PATH の外)"
		}
	}
	switch loc.Status {
	case runnerenv.Present:
		return "この Mac (実測): ある — " + strings.Join(found, "・")
	case runnerenv.Absent:
		b := "この Mac (実測): 無い — " + strings.Join(loc.Missing, "・") + " が見つからない"
		if len(found) > 0 {
			b += " (ある: " + strings.Join(found, "・") + ")"
		}
		if it.Class == runnerenv.Standard {
			b += "。標準で提供のものなので、管理者が sudo pochi setup で揃える"
		}
		return b
	}
	b := "この Mac (実測): 調べられない — " + strings.Join(loc.Missing, "・") + " を探しきれない"
	if len(loc.Errs) > 0 {
		b += ": " + loc.Errs[0].Error()
		if n := len(loc.Errs) - 1; n > 0 {
			b += fmt.Sprintf(" ほか %d 件", n)
		}
	}
	return b
}

// count は、探した項目を結果ごとに数える。
func (c *macCheck) count() map[runnerenv.Presence]int {
	n := map[runnerenv.Presence]int{}
	for _, loc := range c.seen {
		n[loc.Status]++
	}
	return n
}

// doctorWorkflows は `pochi doctor --workflows` の本体 (docs/decisions/0042)。root のリポジトリを読むだけで、何も実行しない。
// mac があれば (`--this-mac`)、道具の実行ファイルをこの Mac のジョブの PATH で探し、見込みと分けて出す (#170)。
func doctorWorkflows(root string, mac *thisMac, stdout, stderr io.Writer) int {
	rep, err := workflowcheck.Check(root)
	if err != nil {
		fmt.Fprintf(stderr, "pochi doctor --workflows: %v\n", err)
		if errors.Is(err, workflowcheck.ErrNoWorkflows) {
			fmt.Fprintln(stderr, "リポジトリの根 (.github のあるディレクトリ) で実行するか、そのパスを指定してください")
		}
		return exitError
	}
	printWorkflowReport(rep, mac, stdout)
	return exitOK
}

func printWorkflowReport(rep *workflowcheck.Report, mac *thisMac, w io.Writer) {
	var mc *macCheck
	if mac == nil {
		fmt.Fprint(w, `ワークフローを pochi のランナーへ移す前の静的な診断です。
ランナーの標準環境 (docs/design/runner-environment.md) に照らした見込みで、この Mac に何が入っているかは調べていません。
`)
	} else {
		mc = &macCheck{mac: mac, seen: map[runnerenv.ID]runnerenv.Location{}}
		fmt.Fprintf(w, `ワークフローを pochi のランナーへ移す前の静的な診断です。
[用意が要る] などの判定は、ランナーの標準環境 (docs/design/runner-environment.md) に照らした見込みです。
「標準で提供」「管理者が選択」の道具は、この Mac でも探し、見込みとは別に「この Mac (実測)」の行に出しました。
  この Mac: %s
  ジョブの PATH: %s
  調べた時刻: %s
  実行ファイルがあるかを stat で探しただけで、実行はしていません (版や、動くかは分かりません)。
  探したのは打った人の権限で、ジョブ (_pochirunner) の権限ではありません。ほかの Mac には当てはまりません。
`, mac.Host, mac.Path, mac.Now.Format("2006-01-02 15:04:05 MST"))
		if mac.NoMachine {
			fmt.Fprintf(w, "  この Mac には pochi のマシン側の設定 (%s) がありません。ランナーの Mac でなければ、結果はランナーに当てはまりません。\n", mac.MachineFile)
		}
	}
	fmt.Fprint(w, `runs-on を pochi のラベルに替えるものとして、すべてのジョブを診断しました。ワークフローとスクリプトは実行していません。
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
				printFinding(w, fd, mc)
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
	last := "- この Mac に実際に入っているもの (「管理者が選択」の道具は Mac ごとに違う。ランナーの Mac で --this-mac を付けると探す)"
	if mc != nil {
		n := mc.count()
		fmt.Fprintf(w, "\nこの Mac (実測) では、道具 %d 項目のうち、ある %d 項目・無い %d 項目・調べられない %d 項目でした",
			len(mc.seen), n[runnerenv.Present], n[runnerenv.Absent], n[runnerenv.PresenceUnknown])
		last = "- ほかの Mac に入っているもの (「管理者が選択」の道具は Mac ごとに違う) と、この Mac の道具の版や、動くかどうか (実行していない)"
	}
	fmt.Fprint(w, `

静的な診断で分からないこと:
- 外部のアクションの中身 (中で使う道具は、そのアクションの README か action.yml で確かめる)
- 式 (${{ }}) と変数の値、ジョブの中で作るファイルや取ってくる道具
`+last+"\n")
}

// maxSubject は、判定の見出しに出す文字数。長い式やコマンドは切り詰める。
const maxSubject = 60

func printFinding(w io.Writer, fd workflowcheck.Finding, mc *macCheck) {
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
	if it, loc, ok := mc.locate(fd.Item); ok {
		fmt.Fprintf(w, "        %s\n", mc.line(it, loc))
	}
	if fd.Hint != "" && fd.Status != workflowcheck.OK {
		fmt.Fprintf(w, "        → %s\n", fd.Hint)
	}
}

package runnerenv

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
)

// designDoc は表の正本。定義と表のどちらかだけを直すと、このテストが落ちる。
const designDoc = "../../docs/design/runner-environment.md"

var classes = []Class{Standard, AdminChoice, Workflow, Unsupported}

func TestItemsAreWellFormed(t *testing.T) {
	seen := map[ID]bool{}
	for _, it := range Items {
		if it.ID == "" || it.Name == "" {
			t.Errorf("ID か Name が空: %+v", it)
		}
		if seen[it.ID] {
			t.Errorf("ID %q が重なっている", it.ID)
		}
		seen[it.ID] = true
		if !slices.Contains(classes, it.Class) {
			t.Errorf("%s: 分類 %q を知らない", it.ID, it.Class)
		}
		// 標準は、揃えたあとジョブのユーザーで起動を確かめる (#132) ので、確かめる実行ファイルが要る
		if it.Class == Standard && len(it.Commands) == 0 {
			t.Errorf("%s: 標準で提供するのに Commands が無い", it.ID)
		}
		for _, c := range it.Commands {
			if c == "" || (strings.Contains(c, "/") && !strings.HasPrefix(c, "/")) {
				t.Errorf("%s: Commands %q は、PATH の上の名前か絶対パスで書く", it.ID, c)
			}
		}
		for _, a := range it.Actions {
			if owner, name, ok := strings.Cut(a, "/"); !ok || owner == "" || name == "" || strings.Contains(a, "@") {
				t.Errorf("%s: Actions %q は owner/name で書く (版は付けない)", it.ID, a)
			}
		}
	}
}

func TestClassLabel(t *testing.T) {
	for _, c := range classes {
		if c.Label() == "" {
			t.Errorf("%q の表示名が無い", c)
		}
	}
	if got := Class("other").Label(); got != "" {
		t.Errorf("知らない分類の表示名 = %q, 空を期待", got)
	}
}

// row は design doc の表の 1 行。
type row struct {
	id    ID
	class Class
}

// docRows は design doc の「分類」の節から、`### <分類の表示名>` の下の表の行 (先頭の列が `id`) を順に読む。
func docRows(t *testing.T) []row {
	t.Helper()
	f, err := os.Open(designDoc)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var rows []row
	var current Class
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if heading, ok := strings.CutPrefix(line, "### "); ok {
			current = ""
			for _, c := range classes {
				if strings.TrimSpace(heading) == c.Label() {
					current = c
				}
			}
			continue
		}
		if current == "" || !strings.HasPrefix(line, "| `") {
			continue
		}
		cell, _, _ := strings.Cut(strings.TrimPrefix(line, "| `"), "`")
		rows = append(rows, row{id: ID(cell), class: current})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestDesignDocMatchesItems(t *testing.T) {
	var want []row
	for _, it := range Items {
		want = append(want, row{id: it.ID, class: it.Class})
	}
	got := docRows(t)
	if !slices.Equal(got, want) {
		t.Errorf("%s の表と Items が一致しない (ID・分類・順)\n表:   %v\nItems: %v", designDoc, got, want)
	}
}

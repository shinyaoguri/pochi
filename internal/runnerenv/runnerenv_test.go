package runnerenv

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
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
		checkProvision(t, it)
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
		if strings.HasPrefix(line, "## ") {
			current = ""
			continue
		}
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

// brewPackageRE は Homebrew の formula・cask の名前に使える文字 (tap 付きの `owner/tap/name` は書かせない)。
var brewPackageRE = regexp.MustCompile(`^[a-z0-9][a-z0-9@._+-]*$`)

// checkProvision は、項目の揃え方が分類と合っているかを確かめる (docs/decisions/0044)。
func checkProvision(t *testing.T, it Item) {
	t.Helper()
	p := it.Provision
	switch it.Class {
	case Standard:
		// 標準は、どれも setup が揃える (手作業を残さない)
		if p.Kind == "" || p.Kind == ProvisionManual {
			t.Errorf("%s: 標準で提供するのに、setup が揃える手段 (Provision) が無い", it.ID)
		}
	case AdminChoice:
		// 選べるものは確かめる実行ファイルが要る。揃え方の無いもの (other-sdks) は選べない
		if p.Kind != "" && len(it.Commands) == 0 {
			t.Errorf("%s: 揃え方があるのに、確かめる実行ファイル (Commands) が無い", it.ID)
		}
	default:
		if p != (Provision{}) {
			t.Errorf("%s: %s の項目は setup が揃えない (Provision は空にする)", it.ID, it.Class.Label())
		}
	}
	switch p.Kind {
	case ProvisionBrew, ProvisionBrewCask:
		if !brewPackageRE.MatchString(p.Package) {
			t.Errorf("%s: Homebrew の名前 %q が正しくない", it.ID, p.Package)
		}
	case "", ProvisionCLT, ProvisionHomebrewPkg, ProvisionManual:
		if p.Package != "" {
			t.Errorf("%s: %q の揃え方に Package は要らない", it.ID, p.Kind)
		}
	default:
		t.Errorf("%s: 揃え方 %q を知らない", it.ID, p.Kind)
	}
}

func TestSelectable(t *testing.T) {
	var got []ID
	for _, it := range Items {
		if it.Selectable() {
			got = append(got, it.ID)
		}
	}
	want := []ID{"xcode", "ffmpeg", "google-chrome", "tex"}
	if !slices.Equal(got, want) {
		t.Errorf("選べる項目 = %v, want %v", got, want)
	}
	if it, ok := Lookup("gh"); !ok || it.ID != "gh" {
		t.Errorf("Lookup(gh) = %+v, %v", it, ok)
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("知らない ID が見つかった")
	}
}

// fakeInfo は Find に渡す stat の結果。
type fakeInfo struct{ mode fs.FileMode }

func (f fakeInfo) Name() string       { return "" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

func TestFind(t *testing.T) {
	files := map[string]fs.FileMode{
		"/opt/homebrew/bin/gh":                 0o755,
		"/usr/bin/gh":                          0o755,
		"/usr/bin/jq":                          0o755,
		"/usr/local/bin/noexec":                0o644,
		"/usr/local/bin/dir":                   fs.ModeDir | 0o755,
		"/Applications/A.app/Contents/MacOS/A": 0o755,
		"evil":                                 0o755, // 空の要素 (カレントディレクトリ) から見えるもの
		"relative/evil":                        0o755,
	}
	stat := func(p string) (fs.FileInfo, error) {
		if m, ok := files[p]; ok {
			return fakeInfo{m}, nil
		}
		return nil, fs.ErrNotExist
	}
	const path = "/opt/homebrew/bin::relative:/usr/local/bin:/usr/bin"
	for _, tc := range []struct {
		command, want string
		ok            bool
	}{
		{"gh", "/opt/homebrew/bin/gh", true}, // PATH の前の方が勝つ
		{"jq", "/usr/bin/jq", true},
		{"noexec", "", false}, // 実行の権限が無い
		{"dir", "", false},    // ディレクトリ
		{"missing", "", false},
		{"evil", "", false},   // 空の要素・相対パスは見ない
		{"bin/gh", "", false}, // 名前に / を含む相対パス
		{"", "", false},
		{"/Applications/A.app/Contents/MacOS/A", "/Applications/A.app/Contents/MacOS/A", true},
		{"/Applications/B.app/Contents/MacOS/B", "/Applications/B.app/Contents/MacOS/B", false},
	} {
		got, ok := Find(tc.command, path, stat)
		if got != tc.want && tc.ok || ok != tc.ok {
			t.Errorf("Find(%q) = %q, %v; want %q, %v", tc.command, got, ok, tc.want, tc.ok)
		}
	}
	// stat が誤りを返す (権限が無いなど) ときは、無いとみなす
	if _, ok := Find("gh", "/opt/homebrew/bin", func(string) (fs.FileInfo, error) { return nil, errors.New("denied") }); ok {
		t.Error("stat が失敗したのに見つかった")
	}
}

// Locate は、項目の Commands がこの Mac の PATH にあるかを、ある・無い・調べられないの 3 つで返す (#170)。
func TestLocate(t *testing.T) {
	item := func(id ID) Item {
		for _, it := range Items {
			if it.ID == id {
				return it
			}
		}
		t.Fatalf("項目 %s が無い", id)
		return Item{}
	}
	denied := &fs.PathError{Op: "stat", Path: "/opt/homebrew/bin/ffprobe", Err: fs.ErrPermission}
	const path = "/opt/homebrew/bin:/usr/bin"
	for _, tc := range []struct {
		name           string
		item           Item
		files          map[string]fs.FileMode
		errs           map[string]error
		want           Presence
		found, missing []string
	}{
		{"すべてある", item("ffmpeg"), map[string]fs.FileMode{"/opt/homebrew/bin/ffmpeg": 0o755, "/usr/bin/ffprobe": 0o755}, nil,
			Present, []string{"/opt/homebrew/bin/ffmpeg", "/usr/bin/ffprobe"}, nil},
		{"どれも無い", item("ffmpeg"), nil, nil, Absent, nil, []string{"ffmpeg", "ffprobe"}},
		{"一部だけある", item("ffmpeg"), map[string]fs.FileMode{"/opt/homebrew/bin/ffmpeg": 0o755}, nil,
			Absent, []string{"/opt/homebrew/bin/ffmpeg"}, []string{"ffprobe"}},
		{"実行できないファイルは無いとみなす", item("ffmpeg"), map[string]fs.FileMode{"/opt/homebrew/bin/ffmpeg": 0o644, "/opt/homebrew/bin/ffprobe": 0o755}, nil,
			Absent, []string{"/opt/homebrew/bin/ffprobe"}, []string{"ffmpeg"}},
		{"権限が無く調べられない", item("ffmpeg"), map[string]fs.FileMode{"/opt/homebrew/bin/ffmpeg": 0o755},
			map[string]error{"/opt/homebrew/bin/ffprobe": denied}, PresenceUnknown, []string{"/opt/homebrew/bin/ffmpeg"}, []string{"ffprobe"}},
		{"調べられない場所があっても、ほかで見つかればある", item("ffmpeg"), map[string]fs.FileMode{"/opt/homebrew/bin/ffmpeg": 0o755, "/usr/bin/ffprobe": 0o755},
			map[string]error{"/opt/homebrew/bin/ffprobe": denied}, Present, []string{"/opt/homebrew/bin/ffmpeg", "/usr/bin/ffprobe"}, nil},
		{"途中がディレクトリでないのは無いとみなす", item("jq"), nil, map[string]error{"/opt/homebrew/bin/jq": &fs.PathError{Op: "stat", Err: syscall.ENOTDIR}},
			Absent, nil, []string{"jq"}},
		// TeX は PATH の外にあり、絶対パスの場所だけを見る。PATH に同じ名前があっても、あるとはしない
		{"PATH の外 (TeX) にある", item("tex"), map[string]fs.FileMode{"/Library/TeX/texbin/latexmk": 0o755, "/Library/TeX/texbin/lualatex": 0o755}, nil,
			Present, []string{"/Library/TeX/texbin/latexmk", "/Library/TeX/texbin/lualatex"}, nil},
		{"PATH の外 (TeX) に無い", item("tex"), map[string]fs.FileMode{"/opt/homebrew/bin/latexmk": 0o755, "/opt/homebrew/bin/lualatex": 0o755}, nil,
			Absent, nil, []string{"/Library/TeX/texbin/latexmk", "/Library/TeX/texbin/lualatex"}},
		{"Commands が無い", item("other-sdks"), nil, nil, PresenceUnknown, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stat := func(p string) (fs.FileInfo, error) {
				if err, ok := tc.errs[p]; ok {
					return nil, err
				}
				if m, ok := tc.files[p]; ok {
					return fakeInfo{m}, nil
				}
				return nil, &fs.PathError{Op: "stat", Path: p, Err: syscall.ENOENT}
			}
			got := Locate(tc.item, path, stat)
			if got.Status != tc.want || !slices.Equal(got.Found, tc.found) || !slices.Equal(got.Missing, tc.missing) {
				t.Errorf("Locate = %+v; want %d, found %q, missing %q", got, tc.want, tc.found, tc.missing)
			}
			if (got.Status == PresenceUnknown && len(tc.item.Commands) > 0) != (len(got.Errs) > 0) {
				t.Errorf("Errs = %v (Status %d)", got.Errs, got.Status)
			}
		})
	}
}

// TestDesignDocMatchesProvision は、design doc の「セットアップが揃えるもの」の表と、Items の揃え方が一致することを確かめる。
func TestDesignDocMatchesProvision(t *testing.T) {
	f, err := os.Open(designDoc)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var got []string
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "## ") {
			in = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == "セットアップが揃えるもの"
			continue
		}
		if !in || !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 3 {
			t.Fatalf("表の行の形が違う: %q", line)
		}
		cell := func(i int) string {
			c := strings.TrimSpace(cells[i])
			if strings.HasPrefix(c, "`") {
				c, _, _ = strings.Cut(strings.TrimPrefix(c, "`"), "`")
			}
			return c
		}
		got = append(got, cell(0)+" "+cell(1)+" "+cell(2))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, it := range Items {
		if it.Provision.Kind != "" {
			want = append(want, strings.TrimSpace(string(it.ID)+" "+string(it.Provision.Kind)+" "+it.Provision.Package))
		}
	}
	for i := range got {
		got[i] = strings.TrimSpace(got[i])
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s の「セットアップが揃えるもの」と Items の揃え方が一致しない\n表:   %q\nItems: %q", designDoc, got, want)
	}
}

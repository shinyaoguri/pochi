package service

import (
	"context"
	"encoding/xml"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

// fakeDirectory は、dscl . -create と dseditgroup の操作を覚える偽のディレクトリ。
// 計画した操作を途中まで当てて、作る途中で止まった状態を作るのに使う。
type fakeDirectory struct {
	records map[string]map[string][]string // パス (/Users/_pochi など) → 属性
	members map[string][]string            // グループ → メンバー
}

func newFakeDirectory() *fakeDirectory {
	return &fakeDirectory{records: map[string]map[string][]string{}, members: map[string][]string{}}
}

// apply は、隠しユーザーを作る操作 (dscl . -create と dseditgroup) を覚える。ほかの操作 (ディレクトリ) は見ない。
func (d *fakeDirectory) apply(t *testing.T, steps []Step) {
	t.Helper()
	for _, s := range steps {
		a := s.Argv
		switch {
		case len(a) >= 4 && a[0] == dsclPath && a[1] == "." && a[2] == "-create":
			rec, ok := d.records[a[3]]
			if !ok {
				rec = map[string][]string{}
				d.records[a[3]] = rec
			}
			if len(a) > 4 {
				rec[a[4]] = slices.Clone(a[5:])
			}
		case len(a) > 0 && a[0] == dseditgroupPath:
			// dseditgroup -o edit -a <ユーザー> -t user <グループ>
			group, user := a[len(a)-1], a[4]
			if !slices.Contains(d.members[group], user) {
				d.members[group] = append(d.members[group], user)
			}
		case len(a) > 0 && a[0] == dsclPath:
			t.Fatalf("偽のディレクトリが知らない dscl の操作: %s", s)
		}
	}
}

// accountSteps は、計画のうち隠しユーザーを作る操作 (dscl と dseditgroup) だけを返す。
func accountSteps(steps []Step) []Step {
	var out []Step
	for _, s := range steps {
		if len(s.Argv) > 0 && (s.Argv[0] == dsclPath || s.Argv[0] == dseditgroupPath) {
			out = append(out, s)
		}
	}
	return out
}

// commander は、いまの状態を dscl の一覧と plist で答える fakeCommander を返す。
// 実物と同じく、番号の一覧には番号を持つレコードだけを出す。
func (d *fakeDirectory) commander() *fakeCommander {
	var users, groups, members strings.Builder
	records := map[string]string{}
	paths := slices.Sorted(maps.Keys(d.records))
	for _, path := range paths {
		rec := d.records[path]
		records[path] = plistOf(rec)
		if name, ok := strings.CutPrefix(path, "/Users/"); ok && len(rec["UniqueID"]) > 0 {
			fmt.Fprintf(&users, "%s %s\n", name, rec["UniqueID"][0])
		}
		if name, ok := strings.CutPrefix(path, "/Groups/"); ok && len(rec["PrimaryGroupID"]) > 0 {
			fmt.Fprintf(&groups, "%s %s\n", name, rec["PrimaryGroupID"][0])
		}
	}
	// ほかのアカウントも混ぜておく
	users.WriteString("root 0\n_www 70\n")
	groups.WriteString("wheel 0\n_www 70\n")
	for _, g := range slices.Sorted(maps.Keys(d.members)) {
		fmt.Fprintf(&members, "%s %s\n", g, strings.Join(d.members[g], " "))
	}
	return &fakeCommander{users: users.String(), groups: groups.String(), members: members.String(), records: records}
}

// nativeAttrs は、標準の属性ではないので、dscl -plist が `dsAttrTypeNative:` を付けて出す属性 (#222)。
// 実機 (macOS・M2 Mac mini) で `dscl -plist . -read /Users/_pochi IsHidden` が `dsAttrTypeNative:IsHidden` を出すのを確かめてある。
var nativeAttrs = []string{"IsHidden"}

// plistOf は、dscl -plist . -read と同じ形の plist を返す。属性の名前の前置きは、実機と同じく nativeAttrs だけ `dsAttrTypeNative:` にする。
func plistOf(attrs map[string][]string) string {
	var b strings.Builder
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	keys := slices.Collect(maps.Keys(attrs))
	sort.Strings(keys)
	for _, k := range keys {
		prefix := "dsAttrTypeStandard:"
		if slices.Contains(nativeAttrs, k) {
			prefix = "dsAttrTypeNative:"
		}
		fmt.Fprintf(&b, "\t<key>%s%s</key>\n\t<array>\n", prefix, k)
		for _, v := range attrs[k] {
			b.WriteString("\t\t<string>")
			_ = xml.EscapeText(&b, []byte(v))
			b.WriteString("</string>\n")
		}
		b.WriteString("\t</array>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// planAccounts は、d の状態から PlanSetup を呼び、隠しユーザーを作る操作だけを返す。
func planAccounts(t *testing.T, d *fakeDirectory) []Step {
	t.Helper()
	cmd := d.commander()
	steps, err := setupManager(t, cmd).PlanSetup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := cmd.mutations(); len(got) != 0 {
		t.Fatalf("計画の段階で状態を変えるコマンドを実行した: %q", got)
	}
	return accountSteps(steps)
}

// completeDirectory は、何も無い状態から計画した操作をすべて当てた (完成した) ディレクトリを返す。
func completeDirectory(t *testing.T) (*fakeDirectory, []Step) {
	t.Helper()
	d := newFakeDirectory()
	full := planAccounts(t, d)
	d.apply(t, full)
	return d, full
}

// #123: UID を決めた直後に止まった _pochi は、残りの属性を補う。
func TestPlanSetupResumesAfterUniqueID(t *testing.T) {
	d, _ := completeDirectory(t)
	d.records["/Users/_pochi"] = map[string][]string{"UniqueID": {"450"}}

	got := stepLines(planAccounts(t, d))
	want := []string{
		"/usr/bin/dscl . -create /Users/_pochi PrimaryGroupID 450",
		"/usr/bin/dscl . -create /Users/_pochi NFSHomeDirectory /var/pochi/home",
		"/usr/bin/dscl . -create /Users/_pochi UserShell /usr/bin/false",
		"/usr/bin/dscl . -create /Users/_pochi RealName 'pochi agent'",
		"/usr/bin/dscl . -create /Users/_pochi Password '*'",
		"/usr/bin/dscl . -create /Users/_pochi IsHidden 1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
	}
}

// 作る途中のどこで止まっても、再実行では残りの操作だけを (最初から作るときと同じ番号で) 出し、当てると完成した状態になる。
func TestPlanSetupResumesEveryStage(t *testing.T) {
	complete, full := completeDirectory(t)
	if len(full) != 11+11+1 {
		t.Fatalf("最初から作る操作の数 = %d: %q", len(full), stepLines(full))
	}
	for k := range full {
		t.Run(fmt.Sprintf("%d 番目の前で止まった (%s)", k, full[k]), func(t *testing.T) {
			d := newFakeDirectory()
			d.apply(t, full[:k])
			rest := planAccounts(t, d)
			if got, want := stepLines(rest), stepLines(full[k:]); !reflect.DeepEqual(got, want) {
				t.Errorf("残りの操作が違う:\n got %q\nwant %q", got, want)
			}
			d.apply(t, rest)
			if !reflect.DeepEqual(d, complete) {
				t.Errorf("補った結果が、最初から作ったものと違う:\n got %v\nwant %v", d, complete)
			}
		})
	}
	t.Run("完成していれば何もしない", func(t *testing.T) {
		if got := planAccounts(t, complete); len(got) != 0 {
			t.Errorf("完成したアカウントに操作を出した: %q", stepLines(got))
		}
	})
}

// #91 より前に作った _pochi は表示名が "pochi runner"。完成していれば、表示名が違っても何もしない。
func TestPlanSetupKeepsOldRealName(t *testing.T) {
	d, _ := completeDirectory(t)
	d.records["/Users/_pochi"]["RealName"] = []string{"pochi runner"}
	if got := planAccounts(t, d); len(got) != 0 {
		t.Errorf("完成したアカウントに操作を出した: %q", stepLines(got))
	}
}

// 既にある属性が pochi の作る値と食い違えば、どれも変えずに、レコード・属性・値を示して止まる。
func TestPlanSetupStopsOnConflict(t *testing.T) {
	tests := []struct {
		name   string
		change func(d *fakeDirectory)
		want   []string // 誤りに含まれる文字列
	}{
		{
			name:   "ログインシェルがある (同じ名前の別のアカウント)",
			change: func(d *fakeDirectory) { d.records["/Users/_pochi"]["UserShell"] = []string{"/bin/zsh"} },
			want:   []string{"/Users/_pochi の UserShell が /bin/zsh (pochi は /usr/bin/false にする)"},
		},
		{
			name: "パスワードを持つ作りかけ",
			change: func(d *fakeDirectory) {
				d.records["/Users/_pochirunner"] = map[string][]string{"UniqueID": {"451"}, "Password": {"********"}}
			},
			want: []string{"/Users/_pochirunner の Password が ********"},
		},
		{
			name:   "ユーザーのグループが、同じ名前のグループの GID と違う",
			change: func(d *fakeDirectory) { d.records["/Users/_pochi"]["PrimaryGroupID"] = []string{"20"} },
			want:   []string{"/Users/_pochi の PrimaryGroupID が 20 (pochi は 450 にする)"},
		},
		{
			name: "食い違いはまとめて示す",
			change: func(d *fakeDirectory) {
				d.records["/Groups/_pochi"]["Password"] = []string{"x"}
				d.records["/Users/_pochirunner"]["NFSHomeDirectory"] = []string{"/Users/someone"}
			},
			want: []string{"/Groups/_pochi の Password が x", "/Users/_pochirunner の NFSHomeDirectory が /Users/someone", "dscl . -read"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := completeDirectory(t)
			tt.change(d)
			cmd := d.commander()
			_, err := setupManager(t, cmd).PlanSetup(context.Background())
			if err == nil {
				t.Fatal("食い違うアカウントがあるのに計画ができた")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("誤りに %q が無い: %v", w, err)
				}
			}
			if got := cmd.mutations(); len(got) != 0 {
				t.Errorf("計画の段階で状態を変えるコマンドを実行した: %q", got)
			}
		})
	}
}

// 一覧を取ってからレコードを読むまでに消えたものは、無いものとして作る。読めないときは計画しない。
func TestPlanSetupRecordReads(t *testing.T) {
	ctx := context.Background()
	t.Run("一覧にあるのに読むと無い", func(t *testing.T) {
		// 番号の一覧にはあるが、records に無い (読むと eDSRecordNotFound)
		cmd := &fakeCommander{users: "_pochi 460\n"}
		steps, err := setupManager(t, cmd).PlanSetup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// 460 は使われている番号として避け、レコードから作る
		lines := stepLines(accountSteps(steps))
		if !slices.Contains(lines, "/usr/bin/dscl . -create /Users/_pochi") ||
			!slices.Contains(lines, "/usr/bin/dscl . -create /Users/_pochi UniqueID 450") {
			t.Errorf("消えたレコードを作り直していない: %q", lines)
		}
	})
	t.Run("読めない", func(t *testing.T) {
		cmd := &fakeCommander{users: "_pochi 450\n", fail: "/usr/bin/dscl -plist . -read /Users/_pochi"}
		if _, err := setupManager(t, cmd).PlanSetup(ctx); err == nil {
			t.Error("レコードを読めないのに計画ができた")
		}
	})
	t.Run("plist が壊れている", func(t *testing.T) {
		cmd := &fakeCommander{users: "_pochi 450\n", records: map[string]string{"/Users/_pochi": "<plist><dict><key>x"}}
		if _, err := setupManager(t, cmd).PlanSetup(ctx); err == nil {
			t.Error("壊れた plist から計画ができた")
		}
	})
	t.Run("番号が数でない", func(t *testing.T) {
		d, _ := completeDirectory(t)
		d.records["/Groups/_pochi"]["PrimaryGroupID"] = []string{"abc"}
		cmd := d.commander()
		cmd.groups = "_www 70\n" // 一覧は数だけを出すので、レコードの側だけを壊す
		if _, err := setupManager(t, cmd).PlanSetup(ctx); err == nil || !strings.Contains(err.Error(), "番号として読めない") {
			t.Errorf("err = %v, 番号を読めない誤りのはず", err)
		}
	})
}

// Attr は標準の属性を先に見て、無ければ dsAttrTypeNative の同じ名前を見る (#222)。
func TestRecordAttr(t *testing.T) {
	rec := Record{
		"UniqueID":                   {"450"},
		"dsAttrTypeNative:IsHidden":  {"1"},
		"Comment":                    {"standard"},
		"dsAttrTypeNative:Comment":   {"native"},
		"dsAttrTypeNative:EmptyAttr": {},
	}
	tests := []struct {
		name string
		want []string
	}{
		{"UniqueID", []string{"450"}},
		{"IsHidden", []string{"1"}},
		{"Comment", []string{"standard"}},
		{"EmptyAttr", []string{}},
		{"Missing", nil},
	}
	for _, tt := range tests {
		if got := rec.Attr(tt.name); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Attr(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// dscl -plist . -read の実際の出力 (この Mac の _www を読んだもの) を読める。
func TestParseRecord(t *testing.T) {
	const www = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>dsAttrTypeNative:accountPolicyData</key>
	<array>
		<string>&lt;?xml version="1.0"?&gt;</string>
	</array>
	<key>dsAttrTypeStandard:NFSHomeDirectory</key>
	<array>
		<string>/Library/WebServer</string>
	</array>
	<key>dsAttrTypeStandard:RealName</key>
	<array>
		<string>World Wide Web Server</string>
	</array>
	<key>dsAttrTypeStandard:RecordName</key>
	<array>
		<string>_www</string>
		<string>www</string>
	</array>
	<key>dsAttrTypeStandard:UniqueID</key>
	<array>
		<string>70</string>
	</array>
	<key>dsAttrTypeStandard:Empty</key>
	<array>
	</array>
</dict>
</plist>
`
	got, err := ParseRecord([]byte(www))
	if err != nil {
		t.Fatal(err)
	}
	want := Record{
		"dsAttrTypeNative:accountPolicyData": {`<?xml version="1.0"?>`},
		"NFSHomeDirectory":                   {"/Library/WebServer"},
		"RealName":                           {"World Wide Web Server"},
		"RecordName":                         {"_www", "www"},
		"UniqueID":                           {"70"},
		"Empty":                              {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseRecord =\n %q\nwant\n %q", got, want)
	}
	for _, bad := range []string{"", "No such key: IsHidden", "<plist><dict><key>x", "<plist><dict><array><string>v</string></array></dict></plist>"} {
		if _, err := ParseRecord([]byte(bad)); err == nil {
			t.Errorf("ParseRecord(%q) が誤りにならない", bad)
		}
	}
}

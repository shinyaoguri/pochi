package envsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// jobPath はテストで使うジョブの PATH (service.JobPath と同じ値)。
const jobPath = "/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

const cltDir = "/Library/Developer/CommandLineTools"

// signedOK は、公式の Homebrew の pkg を pkgutil --check-signature で見たときの出力 (指紋は省いた)。
const signedOK = `Package "Homebrew.pkg":
   Status: signed by a developer certificate issued by Apple for distribution
   Notarization: trusted by the Apple notary service
   Signed with a trusted timestamp on: 2026-12-11 12:54:40 +0000
   Certificate Chain:
    1. Developer ID Installer: Patrick Linnane (927JGANW46)
       Expires: 2029-07-02 15:50:33 +0000
    2. Developer ID Certification Authority
    3. Apple Root CA
`

type info struct{ mode fs.FileMode }

func (f info) Name() string       { return "" }
func (f info) Size() int64        { return 0 }
func (f info) Mode() fs.FileMode  { return f.mode }
func (f info) ModTime() time.Time { return time.Time{} }
func (f info) IsDir() bool        { return f.mode.IsDir() }
func (f info) Sys() any           { return nil }

// fakeMachine は、ファイル・所有者・コマンドの結果を持つ偽のマシン。
type fakeMachine struct {
	files  map[string]fs.FileMode
	owners map[string]string
	// clt は xcode-select -p が示す場所があるか。cltBroken なら xcode-select を起動できない。
	clt, cltBroken bool
	// installer は、pgrep が画面のアプリを見つけるか (呼ばれるたびに先頭を使い、尽きたら最後の値)。
	installer []bool
	// cltAfter は、`xcode-select --install` の後、何回目の確認で入ったことにするか (0 なら入らない)。
	cltAfter  int
	cltChecks int
	signature string
	// brewFails は、brew install が失敗する名前。
	brewFails string

	now      time.Time
	sleepErr error
	calls    []string
	created  map[string]string
	removed  []string
	dlErr    error
}

func newFake() *fakeMachine {
	return &fakeMachine{
		files:     map[string]fs.FileMode{"/usr/bin/git": 0o755, "/usr/bin/clang": 0o755, "/usr/bin/make": 0o755, "/usr/bin/jq": 0o755},
		owners:    map[string]string{"/dev/console": "alice"},
		signature: signedOK,
		now:       time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		created:   map[string]string{},
	}
}

// installed は、標準のものが全部入っている状態にする。
func (f *fakeMachine) installed() *fakeMachine {
	f.clt = true
	f.files[cltDir] = fs.ModeDir | 0o755
	for _, p := range []string{"/opt/homebrew/bin/brew", "/opt/homebrew/bin/gh", "/opt/homebrew/bin/git-lfs", "/opt/homebrew/bin/gtar"} {
		f.files[p] = 0o755
	}
	f.owners["/opt/homebrew/bin/brew"] = "alice"
	return f
}

func (f *fakeMachine) Run(_ context.Context, argv []string) (string, int, error) {
	cmd := strings.Join(argv, " ")
	switch {
	case strings.HasSuffix(cmd, "xcode-select -p"):
		if f.cltBroken {
			return "", 0, errors.New("exec: no such file")
		}
		if !f.clt && f.cltAfter > 0 {
			f.cltChecks++
			if f.cltChecks > f.cltAfter {
				f.clt = true
				f.files[cltDir] = fs.ModeDir | 0o755
			}
		}
		if !f.clt {
			return "xcode-select: error: Unable to get active developer directory. Use `sudo xcode-select --switch path/to/Xcode.app` to set the path.", 2, nil
		}
		return cltDir + "\n", 0, nil
	case strings.HasPrefix(cmd, "/usr/bin/pgrep"):
		running := false
		if len(f.installer) > 0 {
			running = f.installer[0]
			if len(f.installer) > 1 {
				f.installer = f.installer[1:]
			}
		}
		if running {
			return "123\n", 0, nil
		}
		return "", 1, nil
	}
	f.calls = append(f.calls, "run "+cmd)
	switch {
	case strings.HasPrefix(cmd, "/usr/sbin/pkgutil"):
		return f.signature, 0, nil
	case strings.HasPrefix(cmd, "/usr/sbin/installer"):
		f.files["/opt/homebrew/bin/brew"] = 0o755
		f.owners["/opt/homebrew/bin/brew"] = "alice"
		return "installer: The install was successful.\n", 0, nil
	}
	return "", 127, nil
}

func (f *fakeMachine) RunAs(_ context.Context, admin Admin, argv, env []string, out io.Writer) error {
	f.calls = append(f.calls, "as "+admin.Name+" "+strings.Join(argv, " "))
	if argv[0] == "/opt/homebrew/bin/brew" {
		// 既にある版を変えないための環境 (docs/decisions/0044)。brewEnv をそのまま比べると、消しても気付かない
		for _, want := range []string{"HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_INSTALL_UPGRADE=1", "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1", "NONINTERACTIVE=1", "HOME=/Users/alice"} {
			if !slices.Contains(env, want) {
				return errors.New("brew の環境に " + want + " が無い")
			}
		}
		pkg := argv[len(argv)-1]
		if pkg == f.brewFails {
			return errors.New("exit status 1")
		}
		bins := map[string][]string{"gh": {"gh"}, "git-lfs": {"git-lfs"}, "gnu-tar": {"gtar"}, "ffmpeg": {"ffmpeg", "ffprobe"}}
		for _, b := range bins[pkg] {
			f.files["/opt/homebrew/bin/"+b] = 0o755
		}
		if pkg == "google-chrome" {
			f.files["/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"] = 0o755
		}
	}
	if argv[0] == xcodeSelect {
		io.WriteString(out, "xcode-select: note: install requested for command line developer tools\n")
	}
	return nil
}

func (f *fakeMachine) Stat(path string) (fs.FileInfo, error) {
	if m, ok := f.files[path]; ok {
		return info{m}, nil
	}
	return nil, fs.ErrNotExist
}

func (f *fakeMachine) Owner(path string) (string, error) {
	if o, ok := f.owners[path]; ok {
		return o, nil
	}
	return "", fs.ErrNotExist
}

func (f *fakeMachine) Download(_ context.Context, url, path string) error {
	f.calls = append(f.calls, "download "+url+" "+path)
	return f.dlErr
}

func (f *fakeMachine) TempDir() (string, error) { return "/tmp/pochi-env", nil }

func (f *fakeMachine) RemoveAll(path string) error {
	f.removed = append(f.removed, path)
	delete(f.created, path)
	return nil
}

func (f *fakeMachine) CreateExclusive(path string, data []byte) error {
	if _, ok := f.created[path]; ok {
		return fs.ErrExist
	}
	f.created[path] = string(data)
	f.calls = append(f.calls, "create "+path)
	return nil
}

func (f *fakeMachine) Now() time.Time { return f.now }

func (f *fakeMachine) Sleep(ctx context.Context, d time.Duration) error {
	if f.sleepErr != nil {
		return f.sleepErr
	}
	f.now = f.now.Add(d)
	return ctx.Err()
}

var alice = Admin{Name: "alice", Home: "/Users/alice"}

func newSetup(f *fakeMachine, tools ...runnerenv.ID) (*Setup, *bytes.Buffer) {
	var out bytes.Buffer
	return &Setup{Machine: f, Path: jobPath, Tools: tools, CLTTimeout: 10 * time.Minute, Out: &out}, &out
}

func run(t *testing.T, s *Setup, admin Admin) error {
	t.Helper()
	inv, err := s.Inspect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s.Apply(context.Background(), inv, admin)
}

// 初回: Command Line Tools → Homebrew の pkg → brew install の順に揃え、jq は /usr/bin のものを使う。
func TestApplyFresh(t *testing.T) {
	f := newFake()
	f.installer = []bool{true, true, false}
	f.cltAfter = 2
	s, _ := newSetup(f)
	if err := run(t, s, alice); err != nil {
		t.Fatalf("Apply = %v", err)
	}
	want := []string{
		"as alice /usr/bin/xcode-select --install",
		"download " + HomebrewPkgURL + " /tmp/pochi-env/Homebrew.pkg",
		"run /usr/sbin/pkgutil --check-signature /tmp/pochi-env/Homebrew.pkg",
		"create " + HomebrewPkgUserPlist,
		"run /usr/sbin/installer -pkg /tmp/pochi-env/Homebrew.pkg -target /",
		"as alice /opt/homebrew/bin/brew install gh",
		"as alice /opt/homebrew/bin/brew install git-lfs",
		"as alice /opt/homebrew/bin/brew install gnu-tar",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("行ったこと:\n got %q\nwant %q", f.calls, want)
	}
	// 導入先の plist と一時ディレクトリを残さない
	if _, ok := f.created[HomebrewPkgUserPlist]; ok {
		t.Error("Homebrew の導入先の plist が残っている")
	}
	if !slices.Contains(f.removed, "/tmp/pochi-env") {
		t.Error("一時ディレクトリを消していない")
	}
}

// plist には管理者の名前を書く。
func TestPkgUserPlist(t *testing.T) {
	f := newFake()
	f.clt = true
	f.files[cltDir] = fs.ModeDir | 0o755
	var plist string
	m := &recordCreate{fakeMachine: f, got: &plist}
	s, _ := newSetup(f)
	s.Machine = m
	if err := run(t, s, alice); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plist, "<key>HOMEBREW_PKG_USER</key>") || !strings.Contains(plist, "<string>alice</string>") {
		t.Errorf("plist = %s", plist)
	}
}

type recordCreate struct {
	*fakeMachine
	got *string
}

func (r *recordCreate) CreateExclusive(path string, data []byte) error {
	*r.got = string(data)
	return r.fakeMachine.CreateExclusive(path, data)
}

// 再実行: 全部あれば何も入れない (brew も installer も呼ばない)。
func TestApplyNothingToDo(t *testing.T) {
	f := newFake().installed()
	s, _ := newSetup(f)
	inv, err := s.Inspect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !inv.Done() || len(Plan(inv, "alice")) != 0 {
		t.Errorf("全部入っているのに、行うことがある: %+v", Plan(inv, "alice"))
	}
	if err := s.Apply(context.Background(), inv, alice); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Errorf("何かを行った: %q", f.calls)
	}
}

// 選んだ道具だけを足す。brew と cask を使い分ける。
func TestApplySelectedTools(t *testing.T) {
	f := newFake().installed()
	s, _ := newSetup(f, "google-chrome", "ffmpeg")
	if err := run(t, s, alice); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"as alice /opt/homebrew/bin/brew install ffmpeg",
		"as alice /opt/homebrew/bin/brew install --cask google-chrome",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("got %q, want %q", f.calls, want)
	}
}

// 揃え終わらない場合: 何を行い、何を行わないか。
func TestApplyIncomplete(t *testing.T) {
	tests := []struct {
		name  string
		prep  func(f *fakeMachine)
		tools []runnerenv.ID
		admin Admin
		// reason は理由に含まれる文言、calls は行ったことのうち、行ってはいけないもの
		reason string
		never  string
	}{
		{"GUI に管理者がいない", func(f *fakeMachine) { f.owners["/dev/console"] = "bob" }, nil, alice,
			"GUI でログインしている必要があります (いま GUI にいるのは: bob)", "xcode-select --install"},
		{"だれもログインしていない", func(f *fakeMachine) { f.owners["/dev/console"] = "root" }, nil, alice,
			"だれもログインしていない", "xcode-select --install"},
		{"画面を閉じられた", func(f *fakeMachine) { f.installer = []bool{true, false} }, nil, alice,
			"閉じられました", "installer"},
		{"画面が現れない", func(f *fakeMachine) { f.installer = []bool{false} }, nil, alice,
			"閉じられました", "installer"},
		{"時間切れ", func(f *fakeMachine) { f.installer = []bool{true} }, nil, alice,
			"待ちましたが", "installer"},
		{"途中で止めた", func(f *fakeMachine) {
			f.installer = []bool{true}
			f.sleepErr = context.Canceled
		}, nil, alice, "途中で止めました", "installer"},
		{"xcode-select を動かせない", func(f *fakeMachine) { f.cltBroken = true }, nil, alice,
			"調べられません", "xcode-select --install"},
		{"SUDO_USER が無い", nil, nil, Admin{}, "sudo した管理者が要ります", "xcode-select --install"},
		{"署名のチームが違う", func(f *fakeMachine) {
			f.installed()
			delete(f.files, "/opt/homebrew/bin/brew")
			f.signature = strings.Replace(signedOK, "927JGANW46", "AAAAAAAAAA", 1)
		}, nil, alice, "署名が想定と違う", "installer"},
		{"公証されていない", func(f *fakeMachine) {
			f.installed()
			delete(f.files, "/opt/homebrew/bin/brew")
			f.signature = strings.Replace(signedOK, "Notarization: trusted by the Apple notary service\n", "", 1)
		}, nil, alice, "公証", "installer"},
		{"pkg を取れない", func(f *fakeMachine) {
			f.installed()
			delete(f.files, "/opt/homebrew/bin/brew")
			f.dlErr = errors.New("connection refused")
		}, nil, alice, "取れません", "pkgutil"},
		{"Homebrew の持ち主が別の人", func(f *fakeMachine) {
			f.installed()
			delete(f.files, "/opt/homebrew/bin/gh")
			f.owners["/opt/homebrew/bin/brew"] = "bob"
		}, nil, alice, "持ち主 (bob) が alice ではありません", "brew install"},
		{"brew install が失敗する", func(f *fakeMachine) {
			f.installed()
			delete(f.files, "/opt/homebrew/bin/gh")
			f.brewFails = "gh"
		}, nil, alice, "入れられませんでした (brew install gh", "brew install git-lfs"},
		{"選んだ TeX が無い", func(f *fakeMachine) { f.installed() }, []runnerenv.ID{"tex"}, alice,
			"TeX", "brew"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			if tt.prep != nil {
				tt.prep(f)
			}
			s, _ := newSetup(f, tt.tools...)
			err := run(t, s, tt.admin)
			inc, ok := IsIncomplete(err)
			if !ok {
				t.Fatalf("Apply = %v, *Incomplete を期待", err)
			}
			if !strings.Contains(inc.Reason, tt.reason) {
				t.Errorf("理由 = %q, %q を含むはず", inc.Reason, tt.reason)
			}
			if len(inc.Next) == 0 {
				t.Error("次にすることが無い")
			}
			for _, c := range f.calls {
				if strings.Contains(c, tt.never) {
					t.Errorf("行ってはいけないことを行った: %q", c)
				}
			}
		})
	}
}

// 導入先の plist が既にある (MDM などが置いた) ときは、書き換えも消しもしない。
func TestExistingPkgUserPlistIsKept(t *testing.T) {
	f := newFake()
	f.clt = true
	f.files[cltDir] = fs.ModeDir | 0o755
	f.created[HomebrewPkgUserPlist] = "mdm"
	s, out := newSetup(f)
	if err := run(t, s, alice); err != nil {
		t.Fatal(err)
	}
	if f.created[HomebrewPkgUserPlist] != "mdm" || slices.Contains(f.removed, HomebrewPkgUserPlist) {
		t.Error("既にあった plist を変えた")
	}
	if !strings.Contains(out.String(), "そのまま使います") {
		t.Errorf("表示 = %s", out.String())
	}
}

func TestPlanDescribesActions(t *testing.T) {
	f := newFake()
	s, _ := newSetup(f, "xcode")
	inv, err := s.Inspect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range Plan(inv, "alice") {
		got = append(got, string(a.Item.ID)+": "+a.Desc)
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"command-line-tools: Apple のインストール画面 (xcode-select --install) を alice の画面に出し",
		"homebrew: Homebrew の公式の pkg",
		"gh: brew install gh (alice として)",
		"xcode: pochi は入れない。管理者が入れる: App Store",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("計画に %q が無い:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "jq") {
		t.Errorf("/usr/bin/jq があるのに jq を入れる計画になっている:\n%s", joined)
	}
}

func TestParseTools(t *testing.T) {
	got, err := ParseTools(" ffmpeg, tex,ffmpeg,, ")
	if err != nil || !slices.Equal(got, []runnerenv.ID{"ffmpeg", "tex"}) {
		t.Errorf("ParseTools = %v, %v", got, err)
	}
	if got, err := ParseTools(""); err != nil || len(got) != 0 {
		t.Errorf("空 = %v, %v", got, err)
	}
	for _, bad := range []string{"nope", "gh", "nodejs", "other-sdks", "docker"} {
		if _, err := ParseTools(bad); err == nil {
			t.Errorf("ParseTools(%q) が通った", bad)
		}
	}
	items, err := runnerenv.Targets([]runnerenv.ID{"tex"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []runnerenv.ID
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	if want := []runnerenv.ID{"command-line-tools", "homebrew", "gh", "git-lfs", "gnu-tar", "jq", "tex"}; !slices.Equal(ids, want) {
		t.Errorf("Targets = %v, want %v", ids, want)
	}
}

func TestCheckHomebrewSignature(t *testing.T) {
	if err := checkHomebrewSignature(signedOK, 0); err != nil {
		t.Errorf("公式の pkg の出力を弾いた: %v", err)
	}
	for name, tc := range map[string]struct {
		out  string
		code int
	}{
		"終了コード":       {signedOK, 1},
		"署名なし":        {"Package \"Homebrew.pkg\":\n   Status: no signature\n", 1},
		"自己署名":        {strings.Replace(signedOK, "issued by Apple for distribution", "not trusted by system", 1), 0},
		"Application": {strings.Replace(signedOK, "Developer ID Installer", "Developer ID Application", 1), 0},
		"チームが後ろの証明書":  {strings.Replace(strings.Replace(signedOK, "(927JGANW46)", "(AAAAAAAAAA)", 1), "2. Developer ID Certification Authority", "2. Developer ID Installer: x (927JGANW46)", 1), 0},
	} {
		if err := checkHomebrewSignature(tc.out, tc.code); err == nil {
			t.Errorf("%s: 通った", name)
		}
	}
}

// 画面が閉じられたら、現れるのを待つ猶予を使い切らずに止まる。
func TestCLTCancelStopsPromptly(t *testing.T) {
	f := newFake()
	f.installer = []bool{true, false}
	start := f.now
	s, _ := newSetup(f)
	if _, ok := IsIncomplete(run(t, s, alice)); !ok {
		t.Fatal("閉じられたのに止まらない")
	}
	if waited := f.now.Sub(start); waited > cltPoll {
		t.Errorf("閉じられてから %s 待った (%s で止まるはず)", waited, cltPoll)
	}
}

// 止まったときの案内は、呼ぶ側が渡したやり直しのコマンド (Resume) を使う。初期設定の前は、そこに --org などの
// 元の引数が付いている (#179)。渡されなければ sudo pochi setup。
func TestIncompleteNextUsesResume(t *testing.T) {
	const resume = "sudo pochi setup --org=mylab --tools=ffmpeg"
	tests := []struct {
		name  string
		prep  func(f *fakeMachine)
		admin Admin
	}{
		{"GUI に管理者がいない", func(f *fakeMachine) { f.owners["/dev/console"] = "bob" }, alice},
		{"画面を閉じられた", func(f *fakeMachine) { f.installer = []bool{true, false} }, alice},
		{"時間切れ", func(f *fakeMachine) { f.installer = []bool{true} }, alice},
		{"途中で止めた", func(f *fakeMachine) {
			f.installer = []bool{true}
			f.sleepErr = context.Canceled
		}, alice},
		{"SUDO_USER が無い", nil, Admin{}},
		{"Homebrew の持ち主が別の人", func(f *fakeMachine) {
			f.installed()
			delete(f.files, "/opt/homebrew/bin/gh")
			f.owners["/opt/homebrew/bin/brew"] = "bob"
		}, alice},
	}
	for _, tt := range tests {
		for _, given := range []string{resume, ""} {
			t.Run(fmt.Sprintf("%s/%q", tt.name, given), func(t *testing.T) {
				f := newFake()
				if tt.prep != nil {
					tt.prep(f)
				}
				s, _ := newSetup(f)
				s.Resume = given
				inc, ok := IsIncomplete(run(t, s, tt.admin))
				if !ok {
					t.Fatal("*Incomplete を期待")
				}
				next := strings.Join(inc.Next, "\n")
				want := given
				if want == "" {
					want = "sudo pochi setup"
				}
				if !strings.Contains(next, want) {
					t.Errorf("次にすることに %q が無い:\n%s", want, next)
				}
				// 案内するコマンドは、どれも渡したもの (引数を落とした sudo pochi setup を混ぜない)
				if given != "" && strings.Count(next, "sudo pochi setup") != strings.Count(next, given) {
					t.Errorf("引数の無い sudo pochi setup を案内した:\n%s", next)
				}
			})
		}
	}
}

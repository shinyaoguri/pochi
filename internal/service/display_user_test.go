package service

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scriptCommander は、コマンドごとに決めた出力を返す偽の Commander。決めていないコマンドは、テストを落とす。
type scriptCommander struct {
	t       *testing.T
	replies map[string]scriptReply
	ran     []string
}

type scriptReply struct {
	out  string
	code int // 0 以外なら ExitError
}

func (c *scriptCommander) Run(_ context.Context, argv []string) ([]byte, error) {
	key := strings.Join(argv, " ")
	c.ran = append(c.ran, key)
	r, ok := c.replies[key]
	if !ok {
		c.t.Fatalf("偽の Commander が知らないコマンド: %s", key)
	}
	if r.code != 0 {
		return []byte(r.out), &ExitError{Argv: argv, Code: r.code, Output: r.out}
	}
	return []byte(r.out), nil
}

func displayLayout(t *testing.T) Layout {
	t.Helper()
	l := DefaultLayout()
	dir := t.TempDir()
	l.LaunchAgentsDir = filepath.Join(dir, "LaunchAgents")
	l.DisplayApp = filepath.Join(dir, "Application Support", "pochi", "pochi.app")
	if err := os.MkdirAll(l.LaunchAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return l
}

func placeApp(t *testing.T, l Layout) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(l.DisplayAppBinary()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.DisplayAppBinary(), nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

const displayRecord = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>dsAttrTypeStandard:UniqueID</key><array><string>502</string></array>
<key>dsAttrTypeStandard:Comment</key><array><string>` + DisplayUserMarker + `</string></array>
</dict></plist>`

func TestDisplayAgentPlist(t *testing.T) {
	l := DefaultLayout()
	got := string(l.DisplayAgentPlist())
	for _, want := range []string{
		"<string>io.github.shinyaoguri.pochi.display-user</string>",
		"<string>/Library/Application Support/pochi/pochi.app/Contents/MacOS/PochiDisplay</string>\n\t\t<string>--kiosk-user</string>\n\t\t<string>pochi-display</string>",
		"<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>",
		"<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>",
		"<key>ThrottleInterval</key>\n\t<integer>10</integer>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plist に %q が無い:\n%s", want, got)
		}
	}
	if !bytes.Equal(l.DisplayAgentPlist(), l.DisplayAgentPlist()) {
		t.Error("同じ Layout から違う plist ができた")
	}
}

func TestPlanDisplayUserOnCreatesAccountAndAgent(t *testing.T) {
	l := displayLayout(t)
	steps, err := PlanDisplayUserOn(l, DisplayUserState{App: DisplayAppReady}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 4 {
		t.Fatalf("操作が 4 つでない: %v", steps)
	}
	if steps[0].Kind != StepRunInteractive || !strings.Contains(steps[0].String(), "sysadminctl -addUser pochi-display -fullName 'pochi display' -password -") {
		t.Errorf("アカウントを sysadminctl で作り、パスワードを端末で聞く操作でない: %v", steps[0])
	}
	if strings.Contains(steps[0].String(), "-admin") {
		t.Errorf("管理者にしている: %v", steps[0])
	}
	// 印は、アカウントができたことを確かめてから付ける (dscl -create は無いレコードを作ってしまう)
	if got := strings.Join(steps[1].Argv, " "); got != "/usr/bin/id -u pochi-display" {
		t.Errorf("アカウントができたことを確かめる操作でない: %s", got)
	}
	if got := strings.Join(steps[2].Argv, " "); got != dsclPath+" . -create /Users/pochi-display Comment "+DisplayUserMarker {
		t.Errorf("印を付ける操作でない: %s", got)
	}
	if steps[3].Kind != StepWriteFile || steps[3].Path != l.DisplayAgentPath() || !bytes.Equal(steps[3].Data, l.DisplayAgentPlist()) {
		t.Errorf("LaunchAgent を置く操作でない: %v", steps[3])
	}
}

func TestPlanDisplayUserOnIsIdempotent(t *testing.T) {
	l := displayLayout(t)
	rec, err := ParseRecord([]byte(displayRecord))
	if err != nil {
		t.Fatal(err)
	}
	steps, err := PlanDisplayUserOn(l, DisplayUserState{Record: rec, Agent: l.DisplayAgentPlist(), App: DisplayAppReady}, "")
	if err != nil || len(steps) != 0 {
		t.Fatalf("済んでいるのに操作がある: %v %v", steps, err)
	}
	// plist が違えば、置き直すだけ (アカウントには触らない)
	steps, err = PlanDisplayUserOn(l, DisplayUserState{Record: rec, Agent: []byte("old"), App: DisplayAppReady}, "")
	if err != nil || len(steps) != 1 || steps[0].Kind != StepWriteFile {
		t.Fatalf("plist を置き直すだけでない: %v %v", steps, err)
	}
}

func TestPlanDisplayUserOnRefuses(t *testing.T) {
	l := displayLayout(t)
	ours, err := ParseRecord([]byte(displayRecord))
	if err != nil {
		t.Fatal(err)
	}
	someone := Record{"UniqueID": {"503"}, "Comment": {"Pochi の先生"}}
	for _, tc := range []struct {
		name  string
		state DisplayUserState
		want  string
	}{
		{"アプリが無い", DisplayUserState{App: DisplayAppMissing}, "がありません"},
		{"アプリが古い", DisplayUserState{App: DisplayAppTooOld}, "対応していない版"},
		{"印の無い同名のアカウント", DisplayUserState{Record: someone, App: DisplayAppReady}, "pochi が作っていない"},
		{"管理者", DisplayUserState{Record: ours, Admin: true, App: DisplayAppReady}, "管理者のグループ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps, err := PlanDisplayUserOn(l, tc.state, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("止まらない・理由が違う: %v", err)
			}
			if steps != nil {
				t.Errorf("止まるのに操作がある: %v", steps)
			}
		})
	}
	if _, err := PlanDisplayUserOn(l, DisplayUserState{Record: someone, App: DisplayAppReady}, ""); !errors.Is(err, ErrDisplayUserNotOurs) {
		t.Errorf("ErrDisplayUserNotOurs で見分けられない: %v", err)
	}
}

func TestPlanDisplayAgentRemoval(t *testing.T) {
	l := displayLayout(t)
	rec, err := ParseRecord([]byte(displayRecord))
	if err != nil {
		t.Fatal(err)
	}
	steps := PlanDisplayAgentRemoval(l, DisplayUserState{Record: rec, Agent: l.DisplayAgentPlist(), Loaded: true, AppDir: true})
	var got []string
	for _, s := range steps {
		got = append(got, s.String())
	}
	want := []string{launchctlPath + " bootout gui/502/" + DisplayUserLabel(), l.DisplayAgentPath() + " を削除する",
		Quote([]string{l.DisplayAppDir()}) + " を中身ごと削除する"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("外す操作:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, s := range steps {
		if strings.Contains(s.String(), "sysadminctl") || strings.Contains(s.String(), "-delete") {
			t.Errorf("アカウントに触っている: %v", s)
		}
	}
	if steps := PlanDisplayAgentRemoval(l, DisplayUserState{}); len(steps) != 0 {
		t.Errorf("何も無いのに操作がある: %v", steps)
	}
}

func TestReadDisplayUser(t *testing.T) {
	l := displayLayout(t)
	placeApp(t, l)
	if err := os.WriteFile(l.DisplayAgentPath(), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(l.DisplayApp, "Contents", "Info.plist")
	cmd := &scriptCommander{t: t, replies: map[string]scriptReply{
		dsclPath + " . -list /Users":                                         {out: "_pochi\npochi-display\nso\n"},
		dsclPath + " -plist . -read /Users/pochi-display":                    {out: displayRecord},
		dsmemberutilPath + " checkmembership -U pochi-display -G admin":      {out: "user is not a member of the group\n"},
		launchctlPath + " print gui/502/" + DisplayUserLabel():               {out: "Could not find service", code: 113},
		plutilPath + " -extract PochiKioskUser raw -o - " + info:             {out: "true\n"},
		plutilPath + " -extract CFBundleShortVersionString raw -o - " + info: {out: "0.3.0\n"},
	}}
	m := &Manager{Layout: l, Cmd: cmd}
	s, err := m.ReadDisplayUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Exists() || !s.Ours() || s.Admin || s.Loaded || s.App != DisplayAppReady || string(s.Agent) != "old" || s.AppVersion != "0.3.0" || !s.AppDir {
		t.Errorf("読んだ状態が違う: %+v", s)
	}
	if uid, ok := s.UID(); !ok || uid != 502 {
		t.Errorf("UID = %d, %v", uid, ok)
	}

	cmd.replies[dsmemberutilPath+" checkmembership -U pochi-display -G admin"] = scriptReply{out: "user is a member of the group\n"}
	cmd.replies[launchctlPath+" print gui/502/"+DisplayUserLabel()] = scriptReply{out: "state = running"}
	cmd.replies[plutilPath+" -extract PochiKioskUser raw -o - "+info] = scriptReply{out: "No value at that key path", code: 1}
	if s, err = m.ReadDisplayUser(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Admin || !s.Loaded || s.App != DisplayAppTooOld {
		t.Errorf("管理者・読み込み済み・古い版を読めない: %+v", s)
	}

	cmd.replies[dsmemberutilPath+" checkmembership -U pochi-display -G admin"] = scriptReply{out: "There was an unknown error."}
	if _, err := m.ReadDisplayUser(context.Background()); err == nil {
		t.Error("管理者かが分からないのに読めたことにした")
	}
}

func TestReadDisplayUserWithoutAccountOrApp(t *testing.T) {
	l := displayLayout(t)
	cmd := &scriptCommander{t: t, replies: map[string]scriptReply{
		dsclPath + " . -list /Users": {out: "_pochi\nso\n"},
	}}
	s, err := (&Manager{Layout: l, Cmd: cmd}).ReadDisplayUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Exists() || s.Agent != nil || s.App != DisplayAppMissing || s.AppDir || s.AppVersion != "" {
		t.Errorf("何も無い状態を読めない: %+v", s)
	}
}

func TestApplyInteractiveStep(t *testing.T) {
	step := Step{Kind: StepRunInteractive, Desc: "聞く", Argv: []string{"/usr/bin/true"}}
	var out bytes.Buffer
	if err := (&Manager{Layout: DefaultLayout(), Cmd: &scriptCommander{t: t}}).Apply(context.Background(), []Step{step}, &out); err == nil {
		t.Error("端末の無いところで、対話の要る操作を通した")
	}
	var ran []string
	m := &Manager{Layout: DefaultLayout(), Cmd: &scriptCommander{t: t}, Interactive: func(_ context.Context, argv []string) error {
		ran = append(ran, strings.Join(argv, " "))
		return nil
	}}
	if err := m.Apply(context.Background(), []Step{step}, &out); err != nil || len(ran) != 1 {
		t.Errorf("対話の要る操作を Interactive で実行していない: %v %v", ran, err)
	}
}

// 表示アプリ (app/) と取り決めた名前が食い違っていない: Info.plist の印と実行ファイルの名前、起動引数の名前。
func TestDisplayAgreesWithApp(t *testing.T) {
	info, err := os.ReadFile(filepath.Join("..", "..", "app", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<key>" + DisplayAppKioskKey + "</key>\n\t<true/>",
		"<key>CFBundleExecutable</key>\n\t<string>" + filepath.Base(DefaultLayout().DisplayAppBinary()) + "</string>",
	} {
		if !strings.Contains(string(info), want) {
			t.Errorf("app/Info.plist に %q が無い", want)
		}
	}
	policy, err := os.ReadFile(filepath.Join("..", "..", "app", "Sources", "PochiDisplayCore", "KioskPolicy.swift"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(policy), `public static let argument = "--kiosk-user"`) {
		t.Error("KioskPolicy.swift の起動引数が、LaunchAgent が渡す --kiosk-user と違う")
	}
	if !strings.Contains(string(DefaultLayout().DisplayAgentPlist()), "<string>--kiosk-user</string>") {
		t.Error("LaunchAgent が --kiosk-user を渡していない")
	}
}

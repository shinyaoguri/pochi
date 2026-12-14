package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisplayAppNeed(t *testing.T) {
	l := displayLayout(t)
	for _, tc := range []struct {
		name    string
		state   DisplayUserState
		release bool
		want    bool
		err     string
	}{
		{"リリース: 無い", DisplayUserState{App: DisplayAppMissing}, true, true, ""},
		{"リリース: キオスクを知らない", DisplayUserState{App: DisplayAppTooOld, AppVersion: "0.3.0"}, true, true, ""},
		{"リリース: 版が違う", DisplayUserState{App: DisplayAppReady, AppVersion: "0.2.9"}, true, true, ""},
		{"リリース: 同じ版", DisplayUserState{App: DisplayAppReady, AppVersion: "0.3.0"}, true, false, ""},
		{"手元のビルド: ある (版は比べない)", DisplayUserState{App: DisplayAppReady, AppVersion: "0.0.0"}, false, false, ""},
		{"手元のビルド: 無い", DisplayUserState{App: DisplayAppMissing}, false, false, "sudo ditto app/build/pochi.app"},
		{"手元のビルド: キオスクを知らない", DisplayUserState{App: DisplayAppTooOld}, false, false, "対応していない版"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DisplayAppNeed(l, tc.state, "0.3.0", tc.release)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("誤り = %v (期待は %q を含む)", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("= %v, %v (期待は %v)", got, err, tc.want)
			}
		})
	}
}

// 取得した表示アプリを置き、ログイン中の表示専用ユーザーのセッションでは起こし直す。
func TestPlanDisplayUserOnPlacesApp(t *testing.T) {
	l := displayLayout(t)
	rec, err := ParseRecord([]byte(displayRecord))
	if err != nil {
		t.Fatal(err)
	}
	const staged = "/stage/pochi.app"
	lines := func(steps []Step) string {
		var got []string
		for _, s := range steps {
			got = append(got, s.String())
		}
		return strings.Join(got, "\n")
	}
	place := Quote([]string{staged}) + " を " + Quote([]string{l.DisplayApp}) + " に置く (あれば入れ替える)"
	write := l.DisplayAgentPath() + " へ書き込む"
	for _, tc := range []struct {
		name   string
		state  DisplayUserState
		staged string
		want   []string
	}{
		{"ログインしていない: 置くだけ", DisplayUserState{Record: rec, Agent: l.DisplayAgentPlist(), App: DisplayAppTooOld}, staged,
			[]string{place}},
		{"ログイン中: 置いて起こし直す", DisplayUserState{Record: rec, Agent: l.DisplayAgentPlist(), App: DisplayAppReady, Loaded: true}, staged,
			[]string{place, launchctlPath + " kickstart -k gui/502/" + DisplayUserLabel()}},
		{"ログイン中に定義も変わる: 読み込み直す", DisplayUserState{Record: rec, Agent: []byte("old"), App: DisplayAppReady, Loaded: true}, staged,
			[]string{place, write, launchctlPath + " bootout gui/502/" + DisplayUserLabel(),
				launchctlPath + " bootstrap gui/502 " + Quote([]string{l.DisplayAgentPath()})}},
		{"ログイン中に定義だけ変わる", DisplayUserState{Record: rec, Agent: []byte("old"), App: DisplayAppReady, Loaded: true}, "",
			[]string{write, launchctlPath + " bootout gui/502/" + DisplayUserLabel(),
				launchctlPath + " bootstrap gui/502 " + Quote([]string{l.DisplayAgentPath()})}},
		{"ログイン中でも、何も変わらなければ起こし直さない", DisplayUserState{Record: rec, Agent: l.DisplayAgentPlist(), App: DisplayAppReady, Loaded: true}, "",
			nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps, err := PlanDisplayUserOn(l, tc.state, tc.staged)
			if err != nil {
				t.Fatal(err)
			}
			got := lines(steps)
			if len(steps) != len(tc.want) {
				t.Fatalf("操作:\n%s\nwant:\n%s", got, strings.Join(tc.want, "\n"))
			}
			for i, w := range tc.want {
				if !strings.HasPrefix(steps[i].String(), w) {
					t.Errorf("%d 番目 = %q (期待は %q で始まる)", i, steps[i].String(), w)
				}
			}
		})
	}
	// 初めての Mac: アカウントを作ってから置く。ログインしていないので起こさない
	steps, err := PlanDisplayUserOn(l, DisplayUserState{}, staged)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 5 || steps[3].Kind != StepReplaceDir || steps[4].Kind != StepWriteFile {
		t.Errorf("初めての Mac の操作:\n%s", lines(steps))
	}
}

func TestVerifyDisplayApp(t *testing.T) {
	const app = "/stage/pochi.app"
	info := app + "/Contents/Info.plist"
	replies := func() map[string]scriptReply {
		return map[string]scriptReply{
			codesignPath + " --verify --strict --deep " + app:                    {},
			plutilPath + " -extract CFBundleIdentifier raw -o - " + info:         {out: DisplayAppBundleID + "\n"},
			plutilPath + " -extract CFBundleShortVersionString raw -o - " + info: {out: "0.3.0\n"},
			plutilPath + " -extract PochiKioskUser raw -o - " + info:             {out: "true\n"},
		}
	}
	m := &Manager{Layout: DefaultLayout(), Cmd: &scriptCommander{t: t, replies: replies()}}
	if err := m.VerifyDisplayApp(context.Background(), app, "0.3.0"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		key  string
		r    scriptReply
		want string
	}{
		{"署名が合わない", codesignPath + " --verify --strict --deep " + app, scriptReply{out: "a sealed resource is missing or invalid", code: 1}, "署名"},
		{"バンドル ID が違う", plutilPath + " -extract CFBundleIdentifier raw -o - " + info, scriptReply{out: "com.example.other\n"}, "CFBundleIdentifier"},
		{"版が違う", plutilPath + " -extract CFBundleShortVersionString raw -o - " + info, scriptReply{out: "0.2.9\n"}, "CFBundleShortVersionString"},
		{"キオスクの印が無い", plutilPath + " -extract PochiKioskUser raw -o - " + info, scriptReply{out: "No value", code: 1}, "PochiKioskUser"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := replies()
			r[tc.key] = tc.r
			m := &Manager{Layout: DefaultLayout(), Cmd: &scriptCommander{t: t, replies: r}}
			if err := m.VerifyDisplayApp(context.Background(), app, "0.3.0"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("誤り = %v (期待は %q を含む)", err, tc.want)
			}
		})
	}
}

func TestStageDisplayApp(t *testing.T) {
	l := displayLayout(t)
	m := &Manager{Layout: l}
	first, err := m.StageDisplayApp()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(first) != l.DisplayAppDir() {
		t.Errorf("置き場と同じディレクトリに作っていない: %s", first)
	}
	if fi, err := os.Stat(first); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("一時ディレクトリがほかのユーザーから見える: %v %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(l.DisplayAppDir()); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("置き場の権限: %v %v", fi.Mode(), err)
	}
	// 前に止まって残ったものは、次に作るときに消す
	second, err := m.StageDisplayApp()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("残った一時ディレクトリを消していない: %v", err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Error(err)
	}
}

func TestApplyReplaceDir(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "pochi.app")
	mk := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "v"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(to, "v"))
		return string(b)
	}
	m := &Manager{Layout: DefaultLayout(), Cmd: &scriptCommander{t: t}}
	apply := func(from string) error {
		return m.Apply(context.Background(), []Step{{Kind: StepReplaceDir, Desc: "置く", From: from, Path: to}}, &bytes.Buffer{})
	}

	// 無いところへ置く
	mk(filepath.Join(dir, "a"), "1")
	if err := apply(filepath.Join(dir, "a")); err != nil || read() != "1" {
		t.Fatalf("置けない: %v %q", err, read())
	}
	// あるものと入れ替える。退けたものは残さない
	mk(filepath.Join(dir, "b"), "2")
	if err := apply(filepath.Join(dir, "b")); err != nil || read() != "2" {
		t.Fatalf("入れ替えられない: %v %q", err, read())
	}
	if _, err := os.Stat(filepath.Join(dir, ".pochi.app.old")); !os.IsNotExist(err) {
		t.Errorf("退けたものが残っている: %v", err)
	}
	// 置けなければ、退けたものを戻す
	if err := apply(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("無いものを置けたことにした")
	}
	if read() != "2" {
		t.Errorf("置けなかったのに、元のものを戻していない: %q", read())
	}
	// 中身ごと消す
	if err := m.Apply(context.Background(), []Step{{Kind: StepRemoveAll, Desc: "消す", Path: to}}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Errorf("消えていない: %v", err)
	}
}

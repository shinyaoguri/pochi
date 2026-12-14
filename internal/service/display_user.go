package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// 表示専用ユーザー (docs/decisions/0046)。そのユーザーのセッションでだけ、表示アプリが閉じられない全画面になる。
const (
	// DisplayUserName は、表示専用ユーザーの短い名前。表示アプリの LaunchAgent が `--kiosk-user` で渡す値と同じ。
	DisplayUserName = "pochi-display"
	// DisplayUserRealName は、ログイン画面に出る名前。
	DisplayUserRealName = "pochi display"
	// DisplayUserMarker は、pochi が作ったアカウントの印 (Comment 属性)。印の無い同名のアカウントには触らない。
	DisplayUserMarker = "managed by pochi (display user, docs/decisions/0046)"
	// DisplayAppKioskKey は、表示アプリの Info.plist にある、キオスクの動きを知る版の印。
	DisplayAppKioskKey = "PochiKioskUser"
	// displayUserName は、ラベルの LabelPrefix に続く部分。
	displayUserName = "display-user"
	// displayThrottle は、表示アプリが落ち続けたときに起こし直す間隔の下限 (秒)。
	displayThrottle = 10
)

const (
	sysadminctlPath  = "/usr/sbin/sysadminctl"
	dsmemberutilPath = "/usr/bin/dsmemberutil"
	plutilPath       = "/usr/bin/plutil"
	idPath           = "/usr/bin/id"
)

// DisplayUserLabel は、表示アプリを起こす LaunchAgent のラベル。
// 表示アプリのバンドル ID (io.github.shinyaoguri.pochi.display) とは分ける。ログイン項目 (SMAppService) と取り違えないため。
func DisplayUserLabel() string {
	return LabelPrefix + displayUserName
}

// DisplayAgentPath は、表示アプリを起こす LaunchAgent の plist の場所。
// どのユーザーのログインでも読み込まれる場所に置き、表示アプリがユーザーを見分ける。専用ユーザーのホームには置かない (本人が消せるため)。
func (l Layout) DisplayAgentPath() string {
	return filepath.Join(l.LaunchAgentsDir, DisplayUserLabel()+".plist")
}

// DisplayAppBinary は、表示アプリの実行ファイル。
func (l Layout) DisplayAppBinary() string {
	return filepath.Join(l.DisplayApp, "Contents", "MacOS", "PochiDisplay")
}

// DisplayAgentPlist は、表示アプリを起こす LaunchAgent の plist を返す。同じ Layout からは常に同じバイト列になる。
//
// 異常終了だけを起こし直す (KeepAlive の SuccessfulExit: false)。表示アプリは専用ユーザー以外のセッションでは
// 何もせずに 0 で終わるので、そこでは起こし直さない。ログイン画面と SSH のセッションでは読み込まない (Aqua)。
func (l Layout) DisplayAgentPlist() []byte {
	var b bytes.Buffer
	esc := func(s string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(s))
		return e.String()
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t<string>%s</string>\n", esc(DisplayUserLabel()))
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range []string{l.DisplayAppBinary(), "--kiosk-user", DisplayUserName} {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", esc(arg))
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	fmt.Fprintf(&b, "\t<key>ThrottleInterval</key>\n\t<integer>%d</integer>\n", displayThrottle)
	b.WriteString("\t<key>ProcessType</key>\n\t<string>Interactive</string>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// DisplayApp は、表示アプリが置かれているか。
type DisplayApp int

const (
	// DisplayAppMissing は、表示アプリが置かれていない。
	DisplayAppMissing DisplayApp = iota
	// DisplayAppTooOld は、置かれているが、キオスクの動きを知らない版 (Info.plist に DisplayAppKioskKey が無い)。
	DisplayAppTooOld
	// DisplayAppReady は、キオスクの動きを知る版が置かれている。
	DisplayAppReady
)

// DisplayUserState は、表示専用ユーザーを計画するのに使う、いまの状態。読むのは Manager.ReadDisplayUser。
type DisplayUserState struct {
	// Record は、表示専用ユーザーのレコードの属性。アカウントが無ければ nil。
	Record Record
	// Admin は、表示専用ユーザーが管理者のグループに入っているか。
	Admin bool
	// Agent は、置いてある LaunchAgent の plist。無ければ nil。
	Agent []byte
	// Loaded は、表示専用ユーザーがログインしていて、その LaunchAgent が読み込まれているか。
	Loaded bool
	// App は、表示アプリが置かれているか。
	App DisplayApp
}

// Exists は、表示専用ユーザーのアカウントがあるか。
func (s DisplayUserState) Exists() bool { return s.Record != nil }

// Ours は、アカウントに pochi の印があるか。
func (s DisplayUserState) Ours() bool {
	return slices.Contains(s.Record.Attr("Comment"), DisplayUserMarker)
}

// UID は、アカウントの UID。読めなければ ok が false。
func (s DisplayUserState) UID() (uid int, ok bool) {
	v := s.Record.Attr("UniqueID")
	if len(v) != 1 {
		return 0, false
	}
	n, err := strconv.Atoi(v[0])
	return n, err == nil
}

// ErrDisplayUserNotOurs は、印の無い同名のアカウントがあるとき。
var ErrDisplayUserNotOurs = errors.New("service: 表示専用ユーザーと同じ名前の、pochi が作っていないアカウントがある")

// PlanDisplayUserOn は、表示専用ユーザーのアカウントと、表示アプリを起こす LaunchAgent を用意する操作を返す。
// 済んでいれば空。アカウントは作るだけで、あるものの属性は変えない。
func PlanDisplayUserOn(l Layout, s DisplayUserState) ([]Step, error) {
	switch s.App {
	case DisplayAppMissing:
		return nil, fmt.Errorf("service: 表示アプリ %s がありません。先に置いてください (docs/guide/display-app.md の「入れる」)", l.DisplayApp)
	case DisplayAppTooOld:
		return nil, fmt.Errorf("service: 表示アプリ %s は、表示専用ユーザーに対応していない版です。新しい版に置き換えてください (docs/guide/display-app.md の「入れる」)", l.DisplayApp)
	}
	var steps []Step
	switch {
	case !s.Exists():
		steps = append(steps,
			Step{Kind: StepRunInteractive, Desc: "表示専用ユーザー " + DisplayUserName + " を作る (管理者にしない。パスワードを聞かれます。pochi は受け取りません)",
				Argv: []string{sysadminctlPath, "-addUser", DisplayUserName, "-fullName", DisplayUserRealName, "-password", "-"}},
			// dscl -create は、レコードが無ければ作ってしまう。sysadminctl が失敗しても 0 で終わることがあるので、
			// アカウントができたことを確かめてから印を付ける (印だけのレコードを残さない)
			run("アカウントができたことを確かめる", idPath, "-u", DisplayUserName),
			run("pochi が作ったアカウントの印を付ける", dsclPath, ".", "-create", "/Users/"+DisplayUserName, "Comment", DisplayUserMarker),
		)
	case !s.Ours():
		return nil, fmt.Errorf("%w (%s)。何も変えていません。pochi が作ったものなら、sudo %s . -create /Users/%s Comment %q で印を付けてから、やり直してください",
			ErrDisplayUserNotOurs, DisplayUserName, dsclPath, DisplayUserName, DisplayUserMarker)
	case s.Admin:
		return nil, fmt.Errorf("service: 表示専用ユーザー %s が管理者のグループに入っています。何も変えていません。システム設定の「ユーザとグループ」で管理者を外してから、やり直してください", DisplayUserName)
	}
	if want := l.DisplayAgentPlist(); !bytes.Equal(s.Agent, want) {
		steps = append(steps, Step{Kind: StepWriteFile, Desc: "ログインのたびに表示アプリを起こす LaunchAgent を置く", Path: l.DisplayAgentPath(), Data: want})
	}
	return steps, nil
}

// PlanDisplayAgentRemoval は、表示アプリを起こす LaunchAgent を外す操作を返す。アカウントには触らない
// (ホームごと消すことになり、取り返せないため。docs/decisions/0046)。
func PlanDisplayAgentRemoval(l Layout, s DisplayUserState) []Step {
	var steps []Step
	if uid, ok := s.UID(); ok && s.Loaded {
		steps = append(steps, run("ログイン中の表示専用ユーザーのセッションで、表示アプリを止める",
			launchctlPath, "bootout", "gui/"+strconv.Itoa(uid)+"/"+DisplayUserLabel()))
	}
	if s.Agent != nil {
		steps = append(steps, Step{Kind: StepRemoveFile, Desc: "表示アプリを起こす LaunchAgent を消す", Path: l.DisplayAgentPath()})
	}
	return steps
}

// ReadDisplayUser は、表示専用ユーザーまわりのいまの状態を読む。読むだけで、root でなくても動く。
func (m *Manager) ReadDisplayUser(ctx context.Context) (DisplayUserState, error) {
	var s DisplayUserState
	l := m.Layout
	names, err := m.listNames(ctx, "/Users")
	if err != nil {
		return s, err
	}
	if names[DisplayUserName] {
		if s.Record, err = m.readRecord(ctx, "/Users/"+DisplayUserName); err != nil {
			return s, err
		}
	}
	if s.Exists() {
		out, err := m.Cmd.Run(ctx, []string{dsmemberutilPath, "checkmembership", "-U", DisplayUserName, "-G", "admin"})
		if err != nil {
			return s, fmt.Errorf("service: %s が管理者かを確かめられない: %w", DisplayUserName, err)
		}
		if s.Admin, err = parseMembership(out); err != nil {
			return s, err
		}
		if uid, ok := s.UID(); ok {
			_, err := m.Cmd.Run(ctx, []string{launchctlPath, "print", "gui/" + strconv.Itoa(uid) + "/" + DisplayUserLabel()})
			var exitErr *ExitError
			switch {
			case err == nil:
				s.Loaded = true
			case !errors.As(err, &exitErr):
				return s, fmt.Errorf("service: launchctl を実行できない: %w", err)
			}
		}
	}
	switch data, err := os.ReadFile(l.DisplayAgentPath()); {
	case err == nil:
		s.Agent = data
	case !errors.Is(err, os.ErrNotExist):
		return s, fmt.Errorf("service: %s を読めない: %w", l.DisplayAgentPath(), err)
	}
	if s.App, err = m.displayApp(ctx); err != nil {
		return s, err
	}
	return s, nil
}

func (m *Manager) displayApp(ctx context.Context) (DisplayApp, error) {
	l := m.Layout
	if _, err := os.Stat(l.DisplayAppBinary()); errors.Is(err, os.ErrNotExist) {
		return DisplayAppMissing, nil
	} else if err != nil {
		return DisplayAppMissing, fmt.Errorf("service: %s を確かめられない: %w", l.DisplayAppBinary(), err)
	}
	info := filepath.Join(l.DisplayApp, "Contents", "Info.plist")
	out, err := m.Cmd.Run(ctx, []string{plutilPath, "-extract", DisplayAppKioskKey, "raw", "-o", "-", info})
	var exitErr *ExitError
	switch {
	case errors.As(err, &exitErr):
		// 印が無い (古い版)
		return DisplayAppTooOld, nil
	case err != nil:
		return DisplayAppMissing, fmt.Errorf("service: plutil を実行できない: %w", err)
	case strings.TrimSpace(string(out)) == "true":
		return DisplayAppReady, nil
	default:
		return DisplayAppTooOld, nil
	}
}

// parseMembership は `dsmemberutil checkmembership` の出力を読む。
func parseMembership(out []byte) (bool, error) {
	switch s := strings.TrimSpace(string(out)); s {
	case "user is a member of the group":
		return true, nil
	case "user is not a member of the group":
		return false, nil
	default:
		return false, fmt.Errorf("service: dsmemberutil の出力を読めない: %q", s)
	}
}

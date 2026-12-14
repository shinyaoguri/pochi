package service

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Job は LaunchDaemon 1 つの定義。Plist で launchd.plist(5) の XML にする。
//
// RunAtLoad と KeepAlive は常に true で出す。pochi が作るサービスはどれも「起動時に動き出し、
// 落ちたら起こされる」ものなので、選べるようにしない。
type Job struct {
	// Label は launchd がサービスを見分ける名前。plist のファイル名にもなる。
	Label string
	// ProgramArguments は実行するコマンド。先頭は絶対パス。
	ProgramArguments []string
	// UserName は実行するユーザー。root は受け付けない (docs/decisions/0005)。
	// ただ 1 つの例外は、pochi 本体の更新ジョブ (UpdateLabel。docs/decisions/0045)。
	UserName string
	// GroupName は実行するグループ。空なら出さない。
	GroupName string
	// InitGroups は、UserName の補助グループを与えるか (initgroups(3))。launchd の既定も true だが、
	// グループの権限に頼る (docs/decisions/0036) ので、明示して出す。false なら出さない。
	InitGroups bool
	// WorkingDirectory は作業ディレクトリ。空なら出さない。
	WorkingDirectory string
	// Environment は環境変数。キーの順に出す。
	Environment map[string]string
	// LogPath は標準出力と標準エラーの出力先 (同じファイル)。
	LogPath string
	// ThrottleInterval は起こし直す間隔の下限 (秒)。0 なら出さない (launchd の既定は 10 秒)。
	ThrottleInterval int
	// ProcessType は launchd の資源の絞り方。空なら出さない。
	ProcessType string
	// Umask はプロセスの umask。0 なら出さない。
	Umask fs.FileMode
	// OnDemand なら RunAtLoad・KeepAlive を出さない (読み込んでも起動せず、kickstart されたときだけ 1 回動く)。
	OnDemand bool
}

// labelRE はラベルに使える文字。ファイル名と launchctl の引数に入るので絞る。
var labelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Validate は、launchd に渡してよい定義かを確かめる。
func (j Job) Validate() error {
	var errs []error
	if !labelRE.MatchString(j.Label) {
		errs = append(errs, fmt.Errorf("ラベル %q が使えない", j.Label))
	}
	if len(j.ProgramArguments) == 0 {
		errs = append(errs, errors.New("ProgramArguments が空"))
	} else if !filepath.IsAbs(j.ProgramArguments[0]) {
		errs = append(errs, fmt.Errorf("実行するコマンド %q が絶対パスでない", j.ProgramArguments[0]))
	}
	switch j.UserName {
	case "":
		errs = append(errs, errors.New("UserName が空"))
	case "root":
		// 更新ジョブだけは root で動かす。中身は固定で、kickstart されたときだけ動く (docs/decisions/0045)
		if j.Label != UpdateLabel() || !j.OnDemand {
			errs = append(errs, errors.New("root では動かさない"))
		}
	}
	if !filepath.IsAbs(j.LogPath) {
		errs = append(errs, fmt.Errorf("ログの出力先 %q が絶対パスでない", j.LogPath))
	}
	if j.WorkingDirectory != "" && !filepath.IsAbs(j.WorkingDirectory) {
		errs = append(errs, fmt.Errorf("作業ディレクトリ %q が絶対パスでない", j.WorkingDirectory))
	}
	if j.ThrottleInterval < 0 {
		errs = append(errs, fmt.Errorf("ThrottleInterval %d が負", j.ThrottleInterval))
	}
	if j.Umask > 0o777 {
		errs = append(errs, fmt.Errorf("Umask %o が範囲外", j.Umask))
	}
	// XML 1.0 は制御文字を表せない。黙って落とすと別の値になるので弾く
	for _, s := range j.strings() {
		if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			errs = append(errs, fmt.Errorf("%q に制御文字がある", s))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("service: LaunchDaemon の定義が不正: %w", errors.Join(errs...))
	}
	return nil
}

// strings は plist に文字列として出す値をすべて返す。
func (j Job) strings() []string {
	out := []string{j.Label, j.UserName, j.GroupName, j.WorkingDirectory, j.LogPath, j.ProcessType}
	out = append(out, j.ProgramArguments...)
	for k, v := range j.Environment {
		out = append(out, k, v)
	}
	return out
}

// Plist は launchd.plist(5) の XML を返す。同じ定義からは常に同じバイト列になる
// (置いてある plist と比べて、変わったときだけ入れ直すため)。
func (j Job) Plist() ([]byte, error) {
	if err := j.Validate(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")

	w := plistWriter{&b}
	w.str(1, "Label", j.Label)
	w.key(1, "ProgramArguments")
	w.line(1, "<array>")
	for _, arg := range j.ProgramArguments {
		w.value(2, "string", arg)
	}
	w.line(1, "</array>")
	w.str(1, "UserName", j.UserName)
	if j.GroupName != "" {
		w.str(1, "GroupName", j.GroupName)
	}
	if j.InitGroups {
		w.key(1, "InitGroups")
		w.line(1, "<true/>")
	}
	if j.WorkingDirectory != "" {
		w.str(1, "WorkingDirectory", j.WorkingDirectory)
	}
	if len(j.Environment) > 0 {
		keys := make([]string, 0, len(j.Environment))
		for k := range j.Environment {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		w.key(1, "EnvironmentVariables")
		w.line(1, "<dict>")
		for _, k := range keys {
			w.str(2, k, j.Environment[k])
		}
		w.line(1, "</dict>")
	}
	if !j.OnDemand {
		w.key(1, "RunAtLoad")
		w.line(1, "<true/>")
		w.key(1, "KeepAlive")
		w.line(1, "<true/>")
	}
	if j.ThrottleInterval > 0 {
		w.key(1, "ThrottleInterval")
		w.value(1, "integer", strconv.Itoa(j.ThrottleInterval))
	}
	if j.ProcessType != "" {
		w.str(1, "ProcessType", j.ProcessType)
	}
	if j.Umask != 0 {
		// plist の整数は 8 進で書けない。launchd.plist(5) は 10 進の整数を umask(2) にそのまま渡す
		w.key(1, "Umask")
		w.value(1, "integer", strconv.Itoa(int(j.Umask)))
	}
	w.str(1, "StandardOutPath", j.LogPath)
	w.str(1, "StandardErrorPath", j.LogPath)

	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

// plistWriter は plist の 1 行ずつを、字下げとエスケープをそろえて書く。
type plistWriter struct {
	b *bytes.Buffer
}

func (w plistWriter) line(depth int, s string) {
	w.b.WriteString(strings.Repeat("\t", depth))
	w.b.WriteString(s)
	w.b.WriteByte('\n')
}

func (w plistWriter) value(depth int, tag, text string) {
	var esc bytes.Buffer
	// bytes.Buffer への書き込みは失敗しない
	_ = xml.EscapeText(&esc, []byte(text))
	w.line(depth, "<"+tag+">"+esc.String()+"</"+tag+">")
}

func (w plistWriter) key(depth int, name string) {
	w.value(depth, "key", name)
}

func (w plistWriter) str(depth int, name, text string) {
	w.key(depth, name)
	w.value(depth, "string", text)
}

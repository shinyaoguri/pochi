package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

// 旧版の表示専用ユーザーを確認し、管理者が指定したときだけ起動項目を外す (ADR-0382)。
const (
	DisplayUserName = "pochi-display"
	// DisplayUserMarker は、pochi が作ったアカウントの印 (Comment 属性)。印の無い同名のアカウントには触らない。
	DisplayUserMarker = "managed by pochi (display user, docs/decisions/0046)"
	// displayUserName は、ラベルの LabelPrefix に続く部分。
	displayUserName = "display-user"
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

// DisplayAppDir は、表示アプリを置くディレクトリ (root の所有。docs/decisions/0047)。取得の一時ディレクトリもこの下に作る (rename で置くため)。
func (l Layout) DisplayAppDir() string {
	return filepath.Dir(l.DisplayApp)
}

// DisplayUserState は旧版の管理対象の状態。
type DisplayUserState struct {
	// Record は、表示専用ユーザーのレコードの属性。アカウントが無ければ nil。
	Record Record
	// Agent は、置いてある LaunchAgent の plist。無ければ nil。
	Agent []byte
	// Loaded は、表示専用ユーザーがログインしていて、その LaunchAgent が読み込まれているか。
	Loaded bool
	// AppDir は、表示アプリを置くディレクトリ (Layout.DisplayAppDir) があるか。
	AppDir bool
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

// PlanDisplayAgentRemoval は、表示アプリを起こす LaunchAgent と、pochi が置いた表示アプリを外す操作を返す。アカウントには触らない
// (ホームごと消すことになり、取り返せないため。docs/decisions/0046)。
func PlanDisplayAgentRemoval(l Layout, s DisplayUserState) []Step {
	var steps []Step
	if uid, ok := s.UID(); ok && s.Ours() && s.Loaded {
		steps = append(steps, run("ログイン中の表示専用ユーザーのセッションで、表示アプリを止める",
			launchctlPath, "bootout", "gui/"+strconv.Itoa(uid)+"/"+DisplayUserLabel()))
	}
	if s.Agent != nil {
		steps = append(steps, Step{Kind: StepRemoveFile, Desc: "表示アプリを起こす LaunchAgent を消す", Path: l.DisplayAgentPath()})
	}
	if s.AppDir {
		steps = append(steps, Step{Kind: StepRemoveAll, Desc: "pochi が置いた表示アプリを消す", Path: l.DisplayAppDir()})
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
	if s.Ours() {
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
	switch fi, err := os.Lstat(l.DisplayAppDir()); {
	case err == nil:
		s.AppDir = fi.IsDir()
	case !errors.Is(err, os.ErrNotExist):
		return s, fmt.Errorf("service: %s を確かめられない: %w", l.DisplayAppDir(), err)
	}
	return s, nil
}

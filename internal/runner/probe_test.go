package runner

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/envprobe"
	"github.com/shinyaoguri/pochi/internal/runnerenv"
	"github.com/shinyaoguri/pochi/internal/service"
)

// 登録の前に、LaunchDaemon と同じ環境で確かめる。選んだ道具も確かめる項目に入る。
func TestAddLocalProbesBeforeRegistering(t *testing.T) {
	m, _, cmd := newTestManager(t)
	const name = "mac-mini-1-1"
	var gotEnv envprobe.Env
	var gotItems []runnerenv.ID
	m.Probe = func(_ context.Context, env envprobe.Env, items []runnerenv.Item) envprobe.Result {
		if len(cmd.calls) != 0 {
			t.Error("config.sh の後に確かめている")
		}
		gotEnv = env
		for _, it := range items {
			gotItems = append(gotItems, it.ID)
		}
		return okProbe(nil, env, items)
	}
	if _, err := m.AddLocal(context.Background(), testSpec(), testRegToken, []string{"ffmpeg"}); err != nil {
		t.Fatal(err)
	}
	area := m.Layout.JobArea(name)
	dir := m.Layout.RunnerDir(name)
	for _, want := range []string{"HOME=" + area.Home, "TMPDIR=" + area.Tmp, "PATH=" + service.JobPath(), "USER=" + m.Layout.RunnerUser} {
		if !slices.Contains(gotEnv.Environ, want) {
			t.Errorf("確かめる環境に %s が無い: %v", want, gotEnv.Environ)
		}
	}
	if gotEnv.Work != filepath.Join(dir, WorkDirName) {
		t.Errorf("作業ディレクトリ = %s", gotEnv.Work)
	}
	if !slices.Contains(gotItems, "gh") || !slices.Contains(gotItems, "ffmpeg") || slices.Contains(gotItems, "tex") {
		t.Errorf("確かめる項目 = %v", gotItems)
	}
	if len(cmd.calls) != 1 {
		t.Errorf("config.sh の呼び出し = %d 回", len(cmd.calls))
	}
}

// 確かめられなければ、登録 (config.sh) をせず、作りかけを残さない。
func TestAddLocalRefusesWhenProbeFails(t *testing.T) {
	for name, res := range map[string]envprobe.Result{
		"失敗":    {{Name: "Git で一時リポジトリを作って差分を取れる", State: envprobe.Failed, Detail: "git --version を起動できない"}},
		"未確認":   {{Name: "Git", State: envprobe.Unknown, Detail: "待ちきれなかった"}},
		"項目が無い": nil,
	} {
		t.Run(name, func(t *testing.T) {
			m, _, cmd := newTestManager(t)
			m.Probe = func(context.Context, envprobe.Env, []runnerenv.Item) envprobe.Result { return res }
			_, err := m.AddLocal(context.Background(), testSpec(), testRegToken, nil)
			mustContain(t, err, "ジョブを受け取る前の確認に通らない", "sudo pochi setup")
			if len(cmd.calls) != 0 {
				t.Errorf("確かめられないのに登録した: %v", cmd.calls)
			}
			mustNotExist(t, m.Layout.RunnerDir("mac-mini-1-1"))
			mustNotExist(t, m.Layout.JobArea("mac-mini-1-1").Root)
			if name == "失敗" && !strings.Contains(err.Error(), "× Git で一時リポジトリ") {
				t.Errorf("何が通らなかったかを示していない: %v", err)
			}
		})
	}
}

// 確かめる手段が無い・選べない道具のときは、何も取らずに断る。
func TestAddLocalRefusesWithoutProbe(t *testing.T) {
	m, gh, cmd := newTestManager(t)
	m.Probe = nil
	_, err := m.AddLocal(context.Background(), testSpec(), testRegToken, nil)
	mustContain(t, err, "確かめる手段が無い")
	m.Probe = okProbe
	_, err = m.AddLocal(context.Background(), testSpec(), testRegToken, []string{"gh"})
	mustContain(t, err, "選んだ道具", `"gh" は選べない`)
	if len(cmd.calls) != 0 || gh.hit("/release")+gh.hit("/download") != 0 {
		t.Errorf("断る前に取得か登録をした: %v, 取得 %d 回", cmd.calls, gh.hit("/download"))
	}
}

package doctor

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/host"
)

const (
	cmdPower     = "/usr/bin/pmset -g custom"
	cmdActive    = "/usr/bin/pmset -g"
	cmdProcesses = "/bin/ps -Aww -o uid=,comm="
)

func TestRunEnvironment(t *testing.T) {
	f := newFixture(t)
	got := f.RunEnvironment(t.Context())
	if len(got) != 10 || f.runners.asked || len(f.github.names) != 0 {
		t.Fatalf("環境以外を調べた: %+v", got)
	}
	all := f.Run(t.Context())
	if !slices.Equal(got, all[len(all)-len(got):]) {
		t.Errorf("通常の検査と違う: %+v", got)
	}
	for _, r := range got {
		if r.Status != OK {
			t.Errorf("正常な環境: %+v", r)
		}
	}
}

func TestEnvironmentPower(t *testing.T) {
	for _, tt := range []struct {
		name, custom, active string
		sleep, restart       Status
	}{
		{"AC だけ", "Battery Power:\n sleep 0\n autorestart 1\nAC Power:\n displaysleep 0\n sleep 15\n autorestart 0\nUPS Power:\n sleep 0\n", "", Warning, Warning},
		{"画面だけ", "AC Power:\n displaysleep 5\n sleep 0\n autorestart 1\nBattery Power:\n sleep 3\n", "", OK, OK},
		{"キー欠落", "AC Power:\n displaysleep 0\n disksleep 5\n autorestartatconnect 1\n", "", Unknown, Unknown},
		{"AC なし", "Battery Power:\n sleep 0\n autorestart 0\n", "", Unknown, Unknown},
		{"値が不明", "AC Power:\n sleep -1\n autorestart 2\n", "", Unknown, Unknown},
		{"重複", "AC Power:\n sleep 0\n sleep 5\n autorestart 1\n autorestart 0\n", "", Unknown, Unknown},
		{"上書き", "AC Power:\n sleep 10\n autorestart 1\n", "System-wide power settings:\n SleepDisabled 1\nCurrently in use:\n sleep 10", Unknown, OK},
		{"上書き不明", "AC Power:\n sleep 10\n autorestart 0\n", "秘密の出力", Unknown, Warning},
		{"不明な書式", "AC Power:\n sleep 15 minutes\n autorestart yes\n", "", Unknown, Unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.cmd[cmdPower] = reply{out: tt.custom}
			if tt.active != "" {
				f.cmd[cmdActive] = reply{out: tt.active}
			}
			results := f.RunEnvironment(t.Context())
			for i, want := range []Status{tt.sleep, tt.restart} {
				r := results[i]
				if r.Status != want || r.Detail == "" || (want != OK && r.Hint == "") || strings.Contains(r.Detail, "秘密") {
					t.Errorf("want %d, got %+v", want, r)
				}
			}
		})
	}
}

func TestEnvironmentWorkSpace(t *testing.T) {
	for _, tt := range []struct {
		avail uint64
		err   error
		want  Status
	}{
		{10 << 30, nil, OK}, {(10 << 30) - 1, nil, Warning}, {0, nil, Warning}, {0, fs.ErrPermission, Unknown},
	} {
		f := newFixture(t)
		f.readWork = func(paths []string) (host.WorkSpace, error) {
			if !slices.Equal(paths, []string{f.Layout.JobsDir, f.Layout.RunnersDir}) {
				t.Errorf("作業先 = %q", paths)
			}
			return host.WorkSpace{AvailBytes: tt.avail, Separate: true}, tt.err
		}
		r := f.result(t, WorkSpace)
		if r.Status != tt.want || (tt.want != OK && r.Hint == "") {
			t.Errorf("空き %d: %+v", tt.avail, r)
		}
	}
}

func TestOtherRunners(t *testing.T) {
	const own = "501 /var/pochi/runners/mac-1-1/bin/Runner.Listener\n501 /private/var/pochi/runners/mac-1-2/bin.2.340.0/Runner.Listener\n"
	const other = "502 /Users/secret name/actions-runner/bin/Runner.Listener\n"
	for _, tt := range []struct {
		name, ps string
		want     Status
	}{
		{"複数枠と自己更新", own, OK},
		{"名前の部分一致", "501 /tmp/bin/Runner.Listener.old\n501 /tmp/bin/Runner.Worker", OK},
		{"管理外が混在", own + other, Warning},
		{"似たディレクトリ", "501 /var/pochi/runners-old/x/bin/Runner.Listener", Warning},
		{"ユーザーが違う", "502 /var/pochi/runners/mac-1-1/bin/Runner.Listener", Unknown},
		{"印が無い", "501 /var/pochi/runners/other/bin/Runner.Listener", Unknown},
		{"パスの代わりに名前だけ", "502 (Runner.Listener)", Unknown},
		{"パスが見えない", "502 Runner.Listener", Unknown},
		{"不明な配置", "502 /Users/secret/Runner.Listener", Unknown},
		{"読めた問題は残す", other + "503 Runner.Listener", Warning},
		{"空", "", Unknown}, {"壊れた行", "secret", Unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.Layout.RunnersDir = "/var/pochi/runners"
			f.lookupUID = func(string) (int, error) { return 501, nil }
			f.cmd[cmdProcesses] = reply{out: tt.ps}
			r := f.RunEnvironment(t.Context())[3]
			if r.Status != tt.want || strings.Contains(fmt.Sprint(r), "secret") || (tt.want == Warning && !strings.Contains(r.Detail, "1 件")) {
				t.Errorf("want %d, got %+v", tt.want, r)
			}
		})
	}
}

func TestEnvironmentUnreadable(t *testing.T) {
	f := newFixture(t)
	f.cmd[cmdPower] = reply{out: "AC Power:\n sleep 0\n autorestart 1\nsecret", code: 1}
	f.cmd[cmdProcesses] = reply{err: errors.New("secret")}
	for _, r := range f.RunEnvironment(t.Context()) {
		if (r.ID == ACSleep || r.ID == PowerRestart || r.ID == OtherRunners) && (r.Status != Unknown || r.Hint == "" || strings.Contains(fmt.Sprint(r), "secret")) {
			t.Errorf("読めない項目: %+v", r)
		}
	}
}

// コマンド失敗や権限不足で印が確認できないとき、台数から管理の有無を推測しない。
func TestRunnerOwnershipUnknown(t *testing.T) {
	f := newFixture(t)
	f.lookupUID = func(string) (int, error) { return 501, nil }
	f.cmd[cmdProcesses] = reply{out: "501 " + f.Layout.RunnerDir("mac-1-1") + "/bin/Runner.Listener"}
	f.runners.listErr = fs.ErrPermission
	if r := f.RunEnvironment(t.Context())[3]; r.Status != Unknown {
		t.Fatalf("印が読めない: %+v", r)
	}
	f.runners.listErr = nil
	f.lookupUID = func(string) (int, error) { return 0, fs.ErrPermission }
	if r := f.RunEnvironment(t.Context())[3]; r.Status != Unknown {
		t.Fatalf("ユーザーが不明: %+v", r)
	}
}

func TestEnvironmentRefreshesPowerSettings(t *testing.T) {
	f := newFixture(t)
	f.RunEnvironment(t.Context())
	f.cmd[cmdPower] = reply{out: "AC Power:\n sleep 15\n autorestart 0"}
	got := f.RunEnvironment(t.Context())
	if got[0].Status != Warning || got[1].Status != Warning || !strings.Contains(got[0].Detail, "15 分") {
		t.Fatalf("変更を検出できない: %+v", got)
	}
}

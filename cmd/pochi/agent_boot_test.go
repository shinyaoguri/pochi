package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/state"
)

// writeInbox は、エージェントを起こす前の受け口に hook の行を置く (再起動の前に hook が書いた分)。
func (f *wiredFixture) writeInbox(runner, line string) {
	f.t.Helper()
	dir := filepath.Join(f.layout.DataDir, "hooks", "inbox")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, runner+".jsonl"), []byte(line), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// forgottenAndRemoved は、手元だけ片付けたランナーと、登録を解除したランナーを返す。
func (f *wiredFixture) forgottenAndRemoved() (forgotten, removed []string) {
	f.runners.mu.Lock()
	defer f.runners.mu.Unlock()
	return slices.Clone(f.runners.forgotten), slices.Clone(f.runners.removed)
}

// ジョブの途中で電源が落ちると、終了の hook は残らず、受け口には開始の hook だけが残る。長く止まっていた間に GitHub が登録を
// 消していても、起動より前に始まったジョブは終わったものとして片付け、消えたランナーを作り直す (#146・docs/decisions/0035)。
func TestAgentWiredRecreatesRunnerAfterPowerLoss(t *testing.T) {
	f := newWiredFixture(t)
	boot := f.clock.Now().Add(-time.Hour)
	f.stateOptions = state.Options{BootTime: boot}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	// 起動の 15 日前に始まったジョブの開始だけが残っている
	f.writeInbox("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, boot.Add(-15*24*time.Hour)))
	a := f.start()
	s := a.events()
	first := s.until("同期して構成が揃う", synced(commitSHA("a"), 1))
	if first.Runners[0].Status != protocol.RunnerIdle || len(first.Recent) != 1 || !first.Recent[0].FinishedAt.Equal(boot.UTC().Truncate(time.Second)) {
		t.Errorf("起動より前に始まったジョブは、起動時刻に終わったことにするはず: runners %+v、recent %+v", first.Runners, first.Recent)
	}

	f.gh.set(func() { f.gh.runners = nil })
	s.until("作り直して一覧に戻る", func(snap protocol.Snapshot) bool {
		return synced(commitSHA("a"), 1)(snap) && len(f.runners.addedSpecs()) == 2 && snap.Runners[0].Status == protocol.RunnerIdle
	})
	if forgotten, removed := f.forgottenAndRemoved(); !slices.Equal(forgotten, []string{"mac-mini-1-1"}) || len(removed) != 0 {
		t.Errorf("手元だけ片付けたランナー = %q、登録を解除したランナー = %q", forgotten, removed)
	}
	check(t, "stderr", a.stderr.String(), "ランナー mac-mini-1-1 を削除しました (missing)")
	a.stopped()
}

// 対照: 起動より後に始まったジョブ (エージェントだけを起こし直した・通信が切れていた) は続いているので、
// 登録が消えていても、ジョブが終わるまで作り直さない。
func TestAgentWiredKeepsRunningJobAfterAgentRestart(t *testing.T) {
	f := newWiredFixture(t)
	boot := f.clock.Now().Add(-time.Hour)
	f.stateOptions = state.Options{BootTime: boot}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	f.writeInbox("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, f.clock.Now()))
	a := f.start()
	s := a.events()
	s.until("同期して構成が揃う", synced(commitSHA("a"), 1))

	cleared := f.clock.Now()
	f.gh.set(func() { f.gh.runners = nil })
	// 登録が消えたとみなす猶予を過ぎ、リコンサイルが待っている (syncing) ところまで進める
	snap := s.until("猶予を過ぎても待つ", func(snap protocol.Snapshot) bool {
		return f.clock.Now().Sub(cleared) > reconcile.DefaultMissingAfter+5*time.Minute && snap.Sync.Status == protocol.SyncSyncing
	})
	if len(snap.Runners) != 1 || snap.Runners[0].Status != protocol.RunnerBusy || snap.Runners[0].Job == nil || len(snap.Recent) != 0 {
		t.Errorf("続いているジョブを終わらせた: runners %+v、recent %+v", snap.Runners, snap.Recent)
	}
	if forgotten, removed := f.forgottenAndRemoved(); len(forgotten) != 0 || len(removed) != 0 || len(f.runners.addedSpecs()) != 1 {
		t.Errorf("ジョブの途中で作り直した: 手元だけ片付けたランナー = %q、登録を解除したランナー = %q、登録した回数 = %d",
			forgotten, removed, len(f.runners.addedSpecs()))
	}
	a.stopped()
}

func TestAgentBootTime(t *testing.T) {
	boot := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		read    func() (time.Time, error)
		want    time.Time
		wantLog string
	}{
		{name: "読めた", read: func() (time.Time, error) { return boot, nil }, want: boot},
		{name: "読まない", read: nil},
		{name: "取れないビルド", read: func() (time.Time, error) { return time.Time{}, host.ErrUnsupported }},
		{
			name:    "読めない",
			read:    func() (time.Time, error) { return time.Time{}, errors.New("sysctl が失敗した") },
			wantLog: "OS の起動時刻を取れません: sysctl が失敗した。",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			got := agentBootTime(tc.read, log.New(&buf, "", 0))
			if !got.Equal(tc.want) {
				t.Errorf("agentBootTime = %v, want %v", got, tc.want)
			}
			if tc.wantLog == "" && buf.Len() != 0 || !strings.Contains(buf.String(), tc.wantLog) {
				t.Errorf("ログ = %q, want %q", buf.String(), tc.wantLog)
			}
		})
	}
}

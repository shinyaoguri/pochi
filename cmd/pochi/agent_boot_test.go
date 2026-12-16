package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	// 受け口の hook で、リコンサイルが読む前からランナーは 1 つ見えている。sync.status は、リコンサイルが設定 a で周期を
	// 回し終えるまで ok にならないので、ここではもう登録してある。登録より先に一覧を空にすると、登録が一覧に載せ直し、
	// 消えたことにならないまま待ち続けていた (#213)
	if got := len(f.runners.addedSpecs()); got != 1 {
		t.Fatalf("同期して構成が揃ったのに、登録した回数 = %d", got)
	}
	// 偽の GitHub の一覧には載っていないので、接続は確かめていない (unknown)。実行中には数えない
	if first.Runners[0].Status != protocol.RunnerUnknown || len(first.Recent) != 1 || !first.Recent[0].FinishedAt.Equal(boot.UTC().Truncate(time.Second)) {
		t.Errorf("起動より前に始まったジョブは、起動時刻に終わったことにするはず: runners %+v、recent %+v", first.Runners, first.Recent)
	}

	cleared := f.clock.Now()
	f.gh.set(func() { f.gh.runners = nil })
	stop := f.fastForward(a)
	recreated := s.until("作り直して一覧に戻る", func(snap protocol.Snapshot) bool {
		return synced(commitSHA("a"), 1)(snap) && len(f.runners.addedSpecs()) == 2 && snap.Runners[0].Status == protocol.RunnerIdle
	})
	stop()
	checkWaitedMissingAfter(t, recreated, cleared)
	if forgotten, removed := f.forgottenAndRemoved(); !slices.Equal(forgotten, []string{"mac-mini-1-1"}) || len(removed) != 0 {
		t.Errorf("手元だけ片付けたランナー = %q、登録を解除したランナー = %q", forgotten, removed)
	}
	check(t, "stderr", a.stderr.String(), "ランナー mac-mini-1-1 を削除しました (missing)")
	a.stopped()
}

// listedSince は、snapshot に写ったランナーの一覧が、偽の時計で target かそれより後に確かめたものかを返す。
// 時計を飛ばすゴルーチンからも呼ぶので、読めないときは落とさずに false を返す。
func (a *testAgent) listedSince(target time.Time) bool {
	resp, err := http.Get(a.url + "/v1/state")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var snap protocol.Snapshot
	if json.NewDecoder(resp.Body).Decode(&snap) != nil {
		return false
	}
	return snap.RunnerList != nil && snap.RunnerList.CheckedAt != nil && !snap.RunnerList.CheckedAt.Before(target)
}

// checkWaitedMissingAfter は、snap に写った GitHub の一覧が、一覧からランナーを消した時刻 cleared から
// 登録が消えたとみなす猶予 (reconcile.DefaultMissingAfter) を過ぎたあとに確かめたものかを確かめる。
// 時計を飛ばしても猶予を縮めていないこと (猶予の前に作り直したり offline にしたりしていないこと) を見る。
func checkWaitedMissingAfter(t *testing.T, snap protocol.Snapshot, cleared time.Time) {
	t.Helper()
	if list := snap.RunnerList; list == nil || list.CheckedAt == nil || list.CheckedAt.Sub(cleared) < reconcile.DefaultMissingAfter {
		t.Errorf("一覧から消えて %s 経つ前に、消えたものとして扱った: 消した時刻 %v、runnerList %+v", reconcile.DefaultMissingAfter, cleared, list)
	}
}

// stepGive は、advanceListing が 1 分飛ばしたあと、一覧が snapshot に写るのを待つ実時間の上限。
// 届かなかったら飛ばし直すだけなので、短くてよい (普段は数ミリ秒で写る)。
const stepGive = 100 * time.Millisecond

// advanceListing は、偽の時計を 1 分 (ランナーの一覧を確かめる間隔で、リコンサイルの周期) 飛ばし、GitHub の一覧を確かめ直して
// snapshot に写すまで (runnerList.checkedAt が飛ばした先に届くまで) 待つ。写れば true。stepGive のうちに写らないか、
// abort が閉じたら false。部品が処理している間は次を飛ばさないので、一覧は 1 分おきに確かめたものとして並ぶ
// (実物と同じく、一覧が古くなる前に次が来る)。処理にかかった実時間も、偽の時計ではほとんど進まない。
func (f *wiredFixture) advanceListing(a *testAgent, abort <-chan struct{}) bool {
	f.clock.Advance(time.Minute)
	target := f.clock.Now()
	for give := time.Now().Add(stepGive); time.Now().Before(give); {
		if a.listedSince(target) {
			return true
		}
		select {
		case <-abort:
			return false
		case <-time.After(time.Millisecond):
		}
	}
	return false
}

// waitRunnerListings は、偽の時計を進めながら、GitHub のランナーの一覧を n 回確かめ直して snapshot に写すまで待つ。
func (f *wiredFixture) waitRunnerListings(a *testAgent, n int) {
	f.t.Helper()
	deadline := time.Now().Add(untilTimeout)
	for listed := 0; listed < n; {
		if time.Now().After(deadline) {
			f.t.Fatalf("%s 待っても、ランナーの一覧を確かめ直したのが %d 回のまま (%d 回を待っていた)", untilTimeout, listed, n)
		}
		if f.advanceListing(a, nil) {
			listed++
		}
	}
}

// fastForward は、advanceListing で偽の時計を 1 分ずつ飛ばし続け、止める関数を返す。登録が消えたとみなす猶予
// (reconcile.DefaultMissingAfter の 10 分。clockScale 倍の時計だけでは実時間で 3 秒) を、実時間で待たずに過ぎるために使う (#270)。
// 猶予の長さも判定も変えず、その間に一覧を 1 分おきに確かめることも変えない。一覧が写るのが遅れたら、stepGive のあとで飛ばし直す。
// 時計は clockScale 倍でも進み続けるので、飛ばし方が部品と噛み合わなくても、遅くなるだけで止まらない。
func (f *wiredFixture) fastForward(a *testAgent) (stop func()) {
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		for {
			f.advanceListing(a, done)
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			close(done)
			<-finished
		})
	}
	// 途中で落ちたテストでも、止めたエージェントの時計を飛ばし続けない
	f.t.Cleanup(stop)
	return stop
}

// 対照: 起動より後に始まったジョブ (エージェントだけを起こし直した・通信が切れていた) は続いているので、
// 登録が消えていても、ジョブが終わるまで作り直さない。
func TestAgentWiredKeepsRunningJobAfterAgentRestart(t *testing.T) {
	f := newWiredFixture(t)
	boot := f.clock.Now().Add(-time.Hour)
	f.stateOptions = state.Options{BootTime: boot}
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	f.writeInbox("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, f.clock.Now()))
	// ジョブを実行しているランナーは、GitHub の一覧でも busy。idle で載せると、状態モデルは hook の猶予 (60 秒) を過ぎた一覧を信じて、
	// 終了の hook を取りこぼしたものとしてジョブを片付けてしまう (#168。登録すると、この項目をそのまま使う)
	f.gh.set(func() {
		f.gh.runners = []map[string]any{{"id": 100, "name": "mac-mini-1-1", "os": "macOS", "status": "online", "busy": true}}
	})
	a := f.start()
	s := a.events()
	s.until("同期して構成が揃う", synced(commitSHA("a"), 1))
	// 登録したあとの一覧を、少なくとも 1 回読ませてから消す。CI が遅いとこの順になり、偽の一覧が実物と食い違っていると
	// ジョブが片付いて止まっていた (#168)。毎回この順を通す
	f.waitRunnerListings(a, 2)

	cleared := f.clock.Now()
	f.gh.set(func() { f.gh.runners = nil })
	// 登録が消えたとみなす猶予を過ぎ、リコンサイルが待っている (syncing) ところまで進める。猶予を過ぎたかは、読んだときの
	// 時計ではなく、snapshot が写した一覧の時刻で決める (時計を飛ばしている間に溜まった古い snapshot で通らないように)
	stop := f.fastForward(a)
	snap := s.until("猶予を過ぎても待つ", func(snap protocol.Snapshot) bool {
		list := snap.RunnerList
		return list != nil && list.CheckedAt != nil && list.CheckedAt.Sub(cleared) > reconcile.DefaultMissingAfter+5*time.Minute &&
			snap.Sync.Status == protocol.SyncSyncing
	})
	stop()
	if len(snap.Runners) != 1 || snap.Runners[0].Status != protocol.RunnerBusy || snap.Runners[0].Job == nil || len(snap.Recent) != 0 {
		t.Errorf("続いているジョブを終わらせた: runners %+v、recent %+v", snap.Runners, snap.Recent)
	}
	if forgotten, removed := f.forgottenAndRemoved(); len(forgotten) != 0 || len(removed) != 0 || len(f.runners.addedSpecs()) != 1 {
		t.Errorf("ジョブの途中で作り直した: 手元だけ片付けたランナー = %q、登録を解除したランナー = %q、登録した回数 = %d",
			forgotten, removed, len(f.runners.addedSpecs()))
	}

	// ジョブが終わると (終了の hook)、待っていた作り直しを進める。待っていたのが、続いているジョブのためだったことを確かめる
	a.appendHook("mac-mini-1-1", hookLine("completed", "mac-mini-1-1", 1, f.clock.Now()))
	stop = f.fastForward(a)
	s.until("ジョブが終わってから作り直す", func(snap protocol.Snapshot) bool {
		return synced(commitSHA("a"), 1)(snap) && len(f.runners.addedSpecs()) == 2
	})
	stop()
	if forgotten, removed := f.forgottenAndRemoved(); !slices.Equal(forgotten, []string{"mac-mini-1-1"}) || len(removed) != 0 {
		t.Errorf("手元だけ片付けたランナー = %q、登録を解除したランナー = %q", forgotten, removed)
	}
	check(t, "stderr", a.stderr.String(), "ランナー mac-mini-1-1 を削除しました (missing)")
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

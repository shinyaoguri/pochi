package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// doctorResults は 3 つの結果を混ぜた検査の結果。説明には、状態にもログにも出てはいけない文字を入れておく。
func doctorResults(warnings ...doctor.ID) []doctor.Result {
	results := []doctor.Result{
		{ID: doctor.RemoteLogin, Status: doctor.OK, Detail: "秘密の説明"},
		{ID: doctor.ForkPRApproval, Status: doctor.Unknown, Detail: "秘密の説明", Hint: "秘密の直し方"},
	}
	for _, id := range warnings {
		results = append(results, doctor.Result{ID: id, Title: "秘密の表示名", Status: doctor.Warning, Detail: "秘密の説明", Hint: "秘密の直し方"})
	}
	return results
}

// receive は ch から 1 つ受け取る。届かなければ失敗にする。
func receive[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("%s が届かない", what)
		panic("ここには来ない")
	}
}

// doctorWatch は、検査の結果と時計を手で送る watchDoctor。
type doctorWatch struct {
	model   *state.Model
	changed <-chan struct{}
	// started には検査が始まるたびに、waits には待ちに入るたびに (待つ長さが) 届く。
	started chan struct{}
	waits   chan time.Duration
	results chan []doctor.Result
	fire    chan time.Time
	done    chan struct{}
	log     *lockedBuffer
	stop    context.CancelFunc
}

func startDoctorWatch(t *testing.T) *doctorWatch {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	w := &doctorWatch{
		model: state.New(state.Options{}), log: &lockedBuffer{}, stop: stop,
		started: make(chan struct{}, 1), waits: make(chan time.Duration, 1),
		results: make(chan []doctor.Result), fire: make(chan time.Time), done: make(chan struct{}),
	}
	w.changed, _ = w.model.Subscribe()
	check := func(ctx context.Context) []doctor.Result {
		w.started <- struct{}{}
		select {
		case r := <-w.results:
			return r
		case <-ctx.Done():
			return doctorResults() // 打ち切られると、どの項目も「調べられない」になる
		}
	}
	clock := agentClock{After: func(d time.Duration) <-chan time.Time {
		w.waits <- d
		return w.fire
	}}
	go func() {
		defer close(w.done)
		watchDoctor(ctx, check, clock, w.model, log.New(w.log, "", 0))
	}()
	return w
}

// round は、いま走っている検査を results で終わらせ、次の待ちに入るまで待って、待つ長さを返す。
func (w *doctorWatch) round(t *testing.T, results []doctor.Result) time.Duration {
	t.Helper()
	receive(t, "検査の始まり", w.started)
	w.results <- results
	return receive(t, "次の検査までの待ち", w.waits)
}

// 起動時にすぐ調べ、1 日ごとに調べ直す。警告の id だけを写し、ログには変わったときだけ書く。
func TestWatchDoctor(t *testing.T) {
	w := startDoctorWatch(t)
	receive(t, "検査の始まり", w.started)
	w.started <- struct{}{}
	if got := w.model.Snapshot().Doctor; got != nil {
		t.Errorf("調べ終わる前は null のはず: %+v", got)
	}

	warnings := func(want ...string) {
		t.Helper()
		got := w.model.Snapshot().Doctor
		if got == nil || !slices.Equal(got.Warnings, want) {
			t.Errorf("doctor = %+v, want %q", got, want)
		}
	}
	if got := w.round(t, doctorResults(doctor.FileVault, doctor.Firewall)); got != 24*time.Hour {
		t.Errorf("次の検査まで %s", got)
	}
	warnings("filevault", "firewall")

	// 次の日。調べている間は前の結果のまま
	w.fire <- time.Time{}
	receive(t, "検査の始まり", w.started)
	w.started <- struct{}{}
	warnings("filevault", "firewall")
	w.round(t, doctorResults(doctor.FileVault, doctor.Firewall))
	if got := strings.Count(w.log.String(), "\n"); got != 1 {
		t.Errorf("同じ結果をログに %d 回書いた: %s", got, w.log)
	}
	w.fire <- time.Time{}
	w.round(t, doctorResults())
	warnings()

	check(t, "ログ", w.log.String(), "警告 2 件 (filevault, firewall)。詳しくは sudo pochi doctor で分かります")
	check(t, "ログ", w.log.String(), "警告はなくなりました")
	if strings.Contains(w.log.String(), "秘密") {
		t.Errorf("ログに説明が出ている: %s", w.log)
	}
	w.stop()
	receive(t, "待っている間の終わり", w.done)
}

// 検査の途中で止めたら、すぐ戻る。打ち切られた結果で、前の警告を消さない。
func TestWatchDoctorStopsDuringCheck(t *testing.T) {
	w := startDoctorWatch(t)
	w.round(t, doctorResults(doctor.Sudoers))
	w.fire <- time.Time{}
	receive(t, "検査の始まり", w.started)
	w.stop()
	receive(t, "検査の途中の終わり", w.done)
	if got := w.model.Snapshot().Doctor; got == nil || !slices.Equal(got.Warnings, []string{"sudoers"}) {
		t.Errorf("doctor = %+v", got)
	}
}

// pochi init が済んだマシンでは、検査の結果が snapshot に載る。検査が終わるまでも、ほかの状態は配り続ける。
func TestAgentServesDoctorWarnings(t *testing.T) {
	f := newWiredFixture(t)
	f.gh.push(t, commitSHA("a"), wiredConfig(mylabRunners(1)))
	started, release := make(chan struct{}), make(chan struct{})
	f.doctor = func(ctx context.Context) []doctor.Result {
		close(started)
		select {
		case <-release:
			return doctorResults(doctor.FileVault, doctor.ACSleep, doctor.PowerRestart, doctor.WorkSpace, doctor.OtherRunners,
				doctor.TimeMachine, doctor.Spotlight, doctor.VMLoad, doctor.MacOSAutoInstall)
		case <-ctx.Done():
			return nil
		}
	}
	a := f.start()
	receive(t, "検査の始まり", started)
	s := a.events()
	ready := synced(commitSHA("a"), 1)
	snap := s.until("検査の途中でも同期が進み、負荷が載る", func(snap protocol.Snapshot) bool { return ready(snap) && snap.Host != nil })
	if snap.Doctor != nil {
		t.Errorf("調べ終わる前の doctor = %+v", snap.Doctor)
	}
	close(release)
	snap = s.until("doctor が載る", func(snap protocol.Snapshot) bool { return snap.Doctor != nil })
	if !slices.Equal(snap.Doctor.Warnings, []string{"filevault", "ac-sleep", "power-restart", "work-space", "other-runners",
		"time-machine", "spotlight", "vm-load", "macos-auto-install"}) || snap.State != protocol.Idle {
		t.Errorf("doctor = %+v, state = %q", snap.Doctor, snap.State)
	}
	if _, body := a.getState(s); strings.Contains(body, "秘密") {
		t.Errorf("説明が状態に載っている: %s", body)
	}
	a.stopped()
}

// 検査が終わらなくても、エージェントは止まれる (ctx で打ち切る)。
func TestAgentStopsWhileDoctorRuns(t *testing.T) {
	f := newWiredFixture(t)
	started := make(chan struct{})
	f.doctor = func(ctx context.Context) []doctor.Result {
		close(started)
		<-ctx.Done()
		return nil
	}
	a := f.start()
	receive(t, "検査の始まり", started)
	a.stopped()
}

// 検査を回すのは、pochi init が済んだマシンとして動くときだけ。
func TestAgentRunsDoctorOnlyOnInitializedMachine(t *testing.T) {
	configDir := t.TempDir()
	local := "version: 1\nid: dev-mac\ngithub:\n  app_id: 1\nrunners: []\n"
	if err := os.WriteFile(filepath.Join(configDir, config.FileName), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		setup func(f *wiredFixture) error
		args  []string
		want  bool
	}{
		{"マシン側の設定がある", nil, nil, true},
		// 動かし方は pochi init が済んだ Mac のもの。設定が壊れているときこそ、置き場の権限などを見たい
		{"マシン側の設定が壊れている", func(f *wiredFixture) error {
			return os.WriteFile(f.layout.MachineFile, []byte(`{"version":99}`), 0o644)
		}, nil, true},
		{"マシン側の設定が無い", func(f *wiredFixture) error { return os.Remove(f.layout.MachineFile) }, nil, false},
		{"--config-dir を渡した", nil, []string{"--config-dir", configDir}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newWiredFixture(t)
			if tt.setup != nil {
				if err := tt.setup(f); err != nil {
					t.Fatal(err)
				}
			}
			started := make(chan struct{}, 1)
			f.doctor = func(context.Context) []doctor.Result {
				started <- struct{}{}
				return doctorResults(doctor.FileVault)
			}
			a := f.start(tt.args...)
			s := a.events()
			if tt.want {
				receive(t, "検査の始まり", started)
				s.until("doctor が載る", func(snap protocol.Snapshot) bool { return snap.Doctor != nil })
			} else {
				// 負荷は 2 回目の計測から載る。そのころには、起動時の検査 (すぐ終わる) があれば済んでいる
				snap := s.until("負荷が載る", func(snap protocol.Snapshot) bool { return snap.Host != nil })
				if snap.Doctor != nil {
					t.Errorf("doctor = %+v", snap.Doctor)
				}
			}
			a.stopped()
			if !tt.want && len(started) > 0 {
				t.Error("検査を回した")
			}
		})
	}
}

// macOS でなければ検査を持たない。
func TestAgentDoctorOnlyOnDarwin(t *testing.T) {
	if agentDoctor("linux", service.DefaultLayout()) != nil {
		t.Error("linux でも検査を回す")
	}
	if agentDoctor("darwin", service.DefaultLayout()) == nil {
		t.Error("darwin で検査を回さない")
	}
}

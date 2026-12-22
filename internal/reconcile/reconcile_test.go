package reconcile

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/runner"
)

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("呼び出し:\n got  %q\n want %q", got, want)
	}
}

func wantState(t *testing.T, f *fixture, want State) Status {
	t.Helper()
	st := f.r.Status()
	if st.State != want {
		t.Fatalf("State = %q, want %q (pending %q, failures %+v)", st.State, want, describeAll(st.Pending), st.Failures)
	}
	if st.Applying {
		t.Fatal("周期が終わったのに Applying のまま")
	}
	return st
}

func wantNames(t *testing.T, f *fixture, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := f.m.names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("ランナー = %q, want %q", got, want)
	}
}

func TestNewRequiresBoundaries(t *testing.T) {
	f := newFixture(t, cfgOf())
	full := f.r.opts
	for name, strip := range map[string]func(*Options){
		"Config":   func(o *Options) { o.Config = nil },
		"Runners":  func(o *Options) { o.Runners = nil },
		"Services": func(o *Options) { o.Services = nil },
	} {
		opts := full
		strip(&opts)
		if _, err := New(opts); err == nil {
			t.Errorf("%s が無いのに New が通った", name)
		}
	}
}

// 登録は「ランナー登録 → LaunchDaemon 登録」の順で、1 つずつ終わらせる。
func TestAddRegistersThenInstalls(t *testing.T) {
	f := newFixture(t, cfgOf(lab(2, "gpu")))
	wantCalls(t, f.pass(),
		"register mac-1 org:lab/Default[gpu]", "install mac-1",
		"register mac-2 org:lab/Default[gpu]", "install mac-2")
	st := wantState(t, f, StateOK)
	if len(st.Pending) != 0 || len(st.Failures) != 0 {
		t.Errorf("揃ったのに残りがある: %+v", st)
	}
	if len(st.Runners) != 2 || st.Runners[0].Name != "mac-1" || st.Runners[1].Service != ServiceLoaded {
		t.Errorf("Runners = %+v", st.Runners)
	}
	if !st.ObservedAt.Equal(t0) {
		t.Errorf("ObservedAt = %v, want %v", st.ObservedAt, t0)
	}
	// 揃ったあとの周期は、何も変えない
	wantCalls(t, f.pass())
	wantState(t, f, StateOK)
}

// 削除は「LaunchDaemon 解除 → ランナー削除」の順。
func TestRemoveUninstallsThenUnregisters(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)), rn("mac-1"), rn("mac-2"), rn("mac-3", noService))
	// LaunchDaemon の無い mac-3 は、解除を呼ばずに消す
	wantCalls(t, f.pass(), "uninstall mac-2", "unregister mac-2", "unregister mac-3")
	wantNames(t, f, "mac-1")
	wantState(t, f, StateOK)
}

// 作り直しは、消してから同じ枠に登録する。
func TestReplace(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1"))
	wantCalls(t, f.pass(),
		"uninstall mac-1", "unregister mac-1", "register mac-1 org:lab/Default[gpu]", "install mac-1")
	wantState(t, f, StateOK)
}

// 設定が無い間は、マシンを読みもしない。
func TestNoConfigTouchesNothing(t *testing.T) {
	f := newFixture(t, nil, rn("mac-1"))
	wantCalls(t, f.pass())
	if n := f.m.listCount(); n != 0 {
		t.Errorf("設定が無いのに List を %d 回呼んだ", n)
	}
	st := wantState(t, f, StateOK)
	if !st.ObservedAt.IsZero() || st.Runners != nil {
		t.Errorf("読んでいないのに Runners がある: %+v", st)
	}
	wantNames(t, f, "mac-1")
}

// ジョブを実行中のランナーは止めず、終わってから反映する。
func TestBusyRunnerWaits(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1", busy))
	wantCalls(t, f.pass())
	st := wantState(t, f, StateSyncing)
	if got := describeAll(st.Pending); !reflect.DeepEqual(got, []string{"wait mac-1 unlisted busy -> org:lab/Default[gpu]"}) {
		t.Errorf("Pending = %q", got)
	}
	wantCalls(t, f.pass())
	wantState(t, f, StateSyncing)

	f.m.set(func() { f.m.activity["mac-1"] = ActivityIdle })
	wantCalls(t, f.pass(),
		"uninstall mac-1", "unregister mac-1", "register mac-1 org:lab/Default[gpu]", "install mac-1")
	wantState(t, f, StateOK)
}

// Activity を渡さなければ、LaunchDaemon が登録されたランナーを 1 つも消さない。
func TestNilActivityRemovesNothingRunning(t *testing.T) {
	f := newFixture(t, cfgOf(), rn("mac-1"), rn("mac-2", noService))
	opts := f.r.opts
	opts.Activity = nil
	r, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, f.m.took(), "unregister mac-2")
	if st := r.Status(); st.State != StateSyncing || describe(st.Pending[0]) != "wait mac-1 unlisted unknown" {
		t.Errorf("Status = %+v", st)
	}
}

// 操作を決めてから消すまでの間にジョブを受け取っていたら、消さない。作り直しの登録もしない。
func TestRemoveRechecksActivity(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1"))
	f.m.onActivity = func(name string, nth int) (Activity, bool) {
		// 1 回目は周期の頭の読み取り。2 回目が、消す直前の読み直し
		return ActivityBusy, nth >= 2
	}
	wantCalls(t, f.pass())
	wantNames(t, f, "mac-1")
	st := wantState(t, f, StateSyncing)
	if len(st.Failures) != 0 {
		t.Errorf("待っただけなのに失敗になっている: %+v", st.Failures)
	}
	if got := describeAll(st.Pending); len(got) != 1 || !strings.HasPrefix(got[0], "wait mac-1") {
		t.Errorf("Pending = %q", got)
	}
}

// Uninstall が成功を返しても、LaunchDaemon が残っていればランナーを消さない。
func TestRemoveRefusesWhileServiceRemains(t *testing.T) {
	f := newFixture(t, cfgOf(), rn("mac-1"))
	f.m.stuck["mac-1"] = true
	wantCalls(t, f.pass(), "uninstall mac-1") // fakeRunners.Remove は、登録が残ったまま呼ばれると panic する
	wantNames(t, f, "mac-1")
	st := wantState(t, f, StateSyncing)
	if len(st.Failures) != 1 || st.Failures[0].Step != StepServiceUninstall || st.Failures[0].Name != "mac-1" {
		t.Errorf("Failures = %+v", st.Failures)
	}
}

// 1 つの失敗で、ほかのランナーの操作は止めない。
func TestFailureDoesNotStopOtherRunners(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1"), rn("mac-2"), rn("mac-3"))
	f.m.uninstallErr["mac-2"] = errBoom
	f.m.removeErr["mac-3"] = errBoom
	err := f.r.Reconcile(context.Background())
	if err == nil || !strings.Contains(err.Error(), "mac-2") || !strings.Contains(err.Error(), "mac-3") {
		t.Errorf("Reconcile の error に失敗が載っていない: %v", err)
	}
	// mac-2・mac-3 は消せなかったが、mac-1 の作り直しは最後まで進む
	wantCalls(t, f.m.took(),
		"uninstall-failed mac-2",
		"uninstall mac-3", "unregister-failed mac-3",
		"uninstall mac-1", "unregister mac-1", "register mac-1 org:lab/Default[gpu]", "install mac-1")
	st := wantState(t, f, StateSyncing)
	want := []Failure{
		{Step: StepServiceUninstall, Name: "mac-2", Message: "boom"},
		{Step: StepUnregister, Name: "mac-3", Message: "boom"},
	}
	if !reflect.DeepEqual(st.Failures, want) {
		t.Errorf("Failures = %+v, want %+v", st.Failures, want)
	}

	// 原因が直れば、次の周期が続きから収束させる (mac-3 の LaunchDaemon はもう無いので、解除は呼ばない)
	f.m.set(func() { clear(f.m.uninstallErr); clear(f.m.removeErr) })
	wantCalls(t, f.pass(), "uninstall mac-2", "unregister mac-2", "unregister mac-3")
	wantNames(t, f, "mac-1")
	wantState(t, f, StateOK)
}

// 作り直しで消せなかったら、代わりを作らない (数を増やさない)。
func TestReplaceDoesNotAddWhenRemoveFails(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1"))
	f.m.removeErr["mac-1"] = errBoom
	wantCalls(t, f.pass(), "uninstall mac-1", "unregister-failed mac-1")
	wantNames(t, f, "mac-1")
	wantState(t, f, StateSyncing)
}

// 登録に失敗した organization には、その周期ではもう登録しない。ほかの organization は試す。
func TestRegistrationFailureSkipsSameScope(t *testing.T) {
	f := newFixture(t, cfgOf(lab(3), entry("org:other", "Default", 1)), rn("mac-9", labels("old")))
	f.m.addErr = func(spec runner.Spec) error {
		if spec.Scope == "org:lab" {
			return errBoom
		}
		return nil
	}
	// org:lab への最初の登録が失敗するので、残りの登録は試さず、mac-9 の作り直しも消す前に飛ばす
	wantCalls(t, f.pass(),
		"register-failed org:lab", "register mac-1 org:other/Default[]", "install mac-1")
	wantNames(t, f, "mac-1", "mac-9")
	st := wantState(t, f, StateSyncing)
	if len(st.Failures) != 1 || st.Failures[0].Step != StepRegister {
		t.Errorf("Failures = %+v", st.Failures)
	}
	if got := describeAll(st.Pending); len(got) != 3 {
		t.Errorf("Pending = %q, want 登録 3 つ", got)
	}
}

// 登録に失敗した organization への作り直しは、消す前に飛ばす (動いているランナーを減らさない)。
func TestRegistrationFailureSkipsReplaceBeforeRemoving(t *testing.T) {
	f := newFixture(t, cfgOf(lab(2, "gpu")), rn("mac-1"), rn("mac-2"))
	f.m.addErr = func(runner.Spec) error { return errBoom }
	wantCalls(t, f.pass(), "uninstall mac-1", "unregister mac-1", "register-failed org:lab")
	wantNames(t, f, "mac-2")
	// 次の周期は、空いた枠への登録を先に試して失敗するので、mac-2 までは消さない (周期のたびに 1 つずつ減らない)
	wantCalls(t, f.pass(), "register-failed org:lab")
	wantNames(t, f, "mac-2")
}

// LaunchDaemon を登録できない (管理者権限が要る) とき: ランナーの登録は済ませて残し、error にして、人の操作を待つ。
func TestInstallNeedsAdmin(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	f.m.installErr["*"] = needsAdmin("install")

	err := f.r.Reconcile(context.Background())
	if !errors.Is(err, ErrNeedsAdmin) {
		t.Errorf("Reconcile の error から ErrNeedsAdmin を見分けられない: %v", err)
	}
	wantCalls(t, f.m.took(), "register mac-1 org:lab/Default[]", "install-failed mac-1")
	wantNames(t, f, "mac-1")
	st := wantState(t, f, StateError) // 1 回目から error (待っても直らない)
	want := []Failure{{Step: StepServiceInstall, Name: "mac-1", Message: "install: " + ErrNeedsAdmin.Error(), NeedsAdmin: true}}
	if !reflect.DeepEqual(st.Failures, want) {
		t.Errorf("Failures = %+v, want %+v", st.Failures, want)
	}
	if got := describeAll(st.Pending); !reflect.DeepEqual(got, []string{"start mac-1"}) {
		t.Errorf("Pending = %q", got)
	}

	// 次の周期は登録をやり直さず、LaunchDaemon の登録だけをもう一度試す。間隔は延ばさない
	wantCalls(t, f.pass(), "install-failed mac-1")
	wantState(t, f, StateError)
	if d := f.r.delay(); d != DefaultInterval {
		t.Errorf("delay = %v, want %v (人の操作にすぐ気付けるよう、延ばさない)", d, DefaultInterval)
	}

	// 人が `sudo pochi service install runner/mac-1` を実行したあとの周期で ok に戻る
	f.m.set(func() { f.m.service["mac-1"] = ServiceLoaded })
	wantCalls(t, f.pass())
	wantState(t, f, StateOK)
}

// LaunchDaemon を外せないとき: ランナーには触れず、error にして待つ。人が外したら、続きを進める。
func TestUninstallNeedsAdmin(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1"))
	f.m.uninstallErr["*"] = needsAdmin("uninstall")
	f.m.installErr["*"] = needsAdmin("install")

	wantCalls(t, f.pass(), "uninstall-failed mac-1")
	wantNames(t, f, "mac-1")
	st := wantState(t, f, StateError)
	if len(st.Failures) != 1 || st.Failures[0].Step != StepServiceUninstall || !st.Failures[0].NeedsAdmin {
		t.Errorf("Failures = %+v", st.Failures)
	}

	// 人が `sudo pochi service uninstall runner/mac-1` を実行した
	f.m.set(func() { delete(f.m.service, "mac-1") })
	wantCalls(t, f.pass(), "unregister mac-1", "register mac-1 org:lab/Default[gpu]", "install-failed mac-1")
	wantState(t, f, StateError)

	// 人が `sudo pochi service install runner/mac-1` を実行した
	f.m.set(func() { f.m.service["mac-1"] = ServiceLoaded })
	wantCalls(t, f.pass())
	wantState(t, f, StateOK)
}

// 失敗が続いたら error にし、間隔を延ばす。直れば ok に戻り、間隔も戻る。
func TestRepeatedFailureBecomesErrorAndBacksOff(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	f.m.addErr = func(runner.Spec) error { return errBoom }

	wantDelay := func(want time.Duration) {
		t.Helper()
		if got := f.r.delay(); got != want {
			t.Fatalf("delay = %v, want %v", got, want)
		}
	}
	wantDelay(60 * time.Second)
	f.pass()
	wantState(t, f, StateSyncing)
	wantDelay(2 * time.Minute)
	f.pass()
	wantState(t, f, StateSyncing)
	wantDelay(4 * time.Minute)
	f.pass()
	wantState(t, f, StateError) // 3 回目
	wantDelay(8 * time.Minute)
	f.pass()
	wantDelay(15 * time.Minute) // 上限
	f.pass()
	wantDelay(15 * time.Minute)
	if len(f.logs) != 1 {
		t.Errorf("同じ失敗を %d 回記録した (最初の 1 回だけにする): %q", len(f.logs), f.logs)
	}

	f.m.set(func() { f.m.addErr = nil })
	wantCalls(t, f.pass(), "register mac-1 org:lab/Default[]", "install mac-1")
	wantState(t, f, StateOK)
	wantDelay(60 * time.Second)
}

// ランナーの置き場を読めなければ、何も操作しない。
func TestObserveFailure(t *testing.T) {
	f := newFixture(t, cfgOf(), rn("mac-1"))
	f.m.listErr = errBoom
	wantCalls(t, f.pass())
	st := wantState(t, f, StateSyncing)
	if len(st.Failures) != 1 || st.Failures[0].Step != StepObserve || !st.ObservedAt.IsZero() {
		t.Errorf("Status = %+v", st)
	}

	// LaunchDaemon の状態を読めないときも同じ
	f.m.set(func() { f.m.listErr, f.m.stateErr = nil, errBoom })
	wantCalls(t, f.pass())
	wantNames(t, f, "mac-1")
	if st := f.r.Status(); len(st.Failures) != 1 || st.Failures[0].Step != StepObserve {
		t.Errorf("Failures = %+v", st.Failures)
	}
}

// 止められた周期は失敗に数えず、何も操作しない。
func TestCancelledContext(t *testing.T) {
	f := newFixture(t, cfgOf(lab(2)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.r.Reconcile(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	wantCalls(t, f.m.took())
	if st := f.r.Status(); st.Applying || len(st.Failures) != 0 || f.r.delay() != DefaultInterval {
		t.Errorf("止められた周期が状況に残っている: %+v", st)
	}
}

// 周期の途中で止められたら、残りの操作を始めない。
func TestCancelStopsRemainingActions(t *testing.T) {
	f := newFixture(t, cfgOf(lab(3)))
	ctx, cancel := context.WithCancel(context.Background())
	f.m.addErr = func(runner.Spec) error {
		cancel() // 1 つ目の登録の最中に止められた
		return nil
	}
	if err := f.r.Reconcile(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	f.m.set(func() {
		if f.m.adds != 1 {
			t.Errorf("止められたあとも登録を始めた (Add を %d 回呼んだ)", f.m.adds)
		}
	})
}

// 実行している間は syncing。error だった構成をやり直している間は error のまま。
func TestStatusWhileApplying(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	var during []Status
	f.m.addErr = func(runner.Spec) error {
		during = append(during, f.r.Status())
		return nil
	}
	f.m.installErr["*"] = needsAdmin("install")
	f.pass()
	if len(during) != 1 || during[0].State != StateSyncing || !during[0].Applying {
		t.Fatalf("実行中の Status = %+v", during)
	}
	wantState(t, f, StateError)

	// error から、もう 1 つ登録が要る設定に替わる。実行中も error のまま見える
	f.setConfig(cfgOf(lab(2)))
	f.pass()
	if len(during) != 2 || during[1].State != StateError || !during[1].Applying {
		t.Fatalf("error のあとの実行中の Status = %+v", during[1])
	}
}

// 有効な設定で 1 度も周期を回していない間は、ok にしない (#213)。ok は「構成が設定どおり」なので、
// まだ反映していない設定 (起動時の last-known-good・取り込んだばかりの設定) で ok を出すと、登録する前から反映済みに見える。
func TestStatusBeforePassingConfig(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	if st := f.r.Status(); st.State != StateSyncing || st.Applying {
		t.Fatalf("最初の周期の前の Status = %+v, want syncing", st)
	}
	wantCalls(t, f.pass(), "register mac-1 org:lab/Default[]", "install mac-1")
	wantState(t, f, StateOK)

	// 設定が替わったら、その設定で周期を回し終えるまで syncing
	f.setConfig(cfgOf(lab(2)))
	if st := f.r.Status(); st.State != StateSyncing {
		t.Fatalf("替わった設定を回す前の State = %q, want syncing", st.State)
	}
	wantCalls(t, f.pass(), "register mac-2 org:lab/Default[]", "install mac-2")
	wantState(t, f, StateOK)

	// 設定が無い間は、揃えるものが無いので ok のまま (設定の同期の側が syncing を出している)
	if st := newFixture(t, nil).r.Status(); st.State != StateOK {
		t.Errorf("設定が無いときの State = %q, want ok", st.State)
	}
}

// error の間に設定が替わっても、回す前から syncing にはしない (人の操作を待っている間、コミットのたびに行き来させない)。
func TestStatusKeepsErrorBeforePassingConfig(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	f.m.installErr["*"] = needsAdmin("install")
	f.pass()
	wantState(t, f, StateError)
	f.setConfig(cfgOf(lab(2)))
	if st := f.r.Status(); st.State != StateError {
		t.Fatalf("error の間に替わった設定を回す前の State = %q, want error", st.State)
	}
}

// 設定が替わっただけでは、Subscribe には届かない (読み手は設定の同期の合図で読み直し、syncing を見る)。
// 回し終えたら、操作が何も無かった (構成が同じ設定に替わった) ときも届く。届かないと、読み手は syncing を写したまま残る。
func TestSubscribeAfterPassingChangedConfig(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	f.pass()
	changed, cancel := f.r.Subscribe()
	defer cancel()
	f.setConfig(cfgOf(lab(1)))
	select {
	case <-changed:
		t.Fatal("周期を回していないのに届いた")
	default:
	}
	f.pass()
	select {
	case <-changed:
	default:
		t.Fatal("替わった設定を回し終えたのに届かない")
	}
	wantState(t, f, StateOK)
}

func TestSubscribe(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	changed, cancel := f.r.Subscribe()
	notified := func() bool {
		select {
		case <-changed:
			return true
		default:
			return false
		}
	}
	if notified() {
		t.Fatal("何も起きていないのに届いた")
	}
	f.pass()
	if !notified() {
		t.Fatal("反映したのに届かない")
	}
	if notified() {
		t.Fatal("通知が 1 つにまとまっていない")
	}
	// 何も変わらない周期では届かない (確かめた時刻が進むだけ)
	f.clock.advance(time.Minute)
	f.pass()
	if notified() {
		t.Fatal("何も変わっていないのに届いた")
	}
	// 待ちができた
	f.m.set(func() { f.m.activity["mac-1"] = ActivityBusy })
	f.setConfig(cfgOf())
	f.pass()
	if !notified() {
		t.Fatal("待ちができたのに届かない")
	}
	cancel()
	f.m.set(func() { f.m.activity["mac-1"] = ActivityIdle })
	f.pass()
	if notified() {
		t.Fatal("cancel したのに届いた")
	}
}

// Run は最初の 1 回をすぐに行い、以後は間隔ごとと、意味のあるきっかけで周期を回す。
func TestRun(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)), rn("mac-1", busy))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.r.Run(ctx) }()

	passes := func(want int) {
		t.Helper()
		if got := f.m.listCount(); got != want {
			t.Fatalf("周期の数 (List の回数) = %d, want %d", got, want)
		}
	}

	// 1 回目はすぐ。次は 60 秒後
	timer := f.nextTimer()
	passes(1)
	if want := t0.Add(DefaultInterval); !timer.at.Equal(want) {
		t.Fatalf("タイマー = %v, want %v", timer.at, want)
	}

	// 関係の無い知らせでは回さず、同じ時刻まで待ち直す
	f.clock.advance(10 * time.Second)
	f.r.Trigger()
	again := f.nextTimer()
	passes(1)
	if !again.at.Equal(timer.at) {
		t.Fatalf("待ち直したタイマー = %v, want %v", again.at, timer.at)
	}

	// 設定が替わったら、間隔を待たずに回す (mac-1 は実行中なので待ちになる)
	f.setConfig(cfgOf(lab(1, "gpu")))
	f.r.Trigger()
	timer = f.nextTimer()
	passes(2)
	if want := t0.Add(10*time.Second + DefaultInterval); !timer.at.Equal(want) {
		t.Fatalf("タイマー = %v, want %v", timer.at, want)
	}
	if st := f.r.Status(); st.State != StateSyncing {
		t.Fatalf("State = %q, want syncing", st.State)
	}
	wantCalls(t, f.m.took())

	// 待っていたランナーが空いたら、間隔を待たずに回す。
	// 作り直しは実行のあとに読み直すので、List は 2 回増える
	f.m.set(func() { f.m.activity["mac-1"] = ActivityIdle })
	f.r.Trigger()
	f.nextTimer()
	passes(4)
	wantCalls(t, f.m.took(),
		"uninstall mac-1", "unregister mac-1", "register mac-1 org:lab/Default[gpu]", "install mac-1")

	// 揃ったあとは、知らせが来ても回さない
	f.r.Trigger()
	timer = f.nextTimer()
	passes(4)

	// 時刻が来たら回す
	f.clock.advance(DefaultInterval)
	timer.fire <- f.clock.Now()
	f.nextTimer()
	passes(5)

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run が終わらない")
	}
}

// 設定がまだ無いまま始まっても、設定が届いたら間隔を待たずに回す。
func TestRunStartsWhenConfigArrives(t *testing.T) {
	f := newFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.r.Run(ctx)

	f.nextTimer()
	if n := f.m.listCount(); n != 0 {
		t.Fatalf("設定が無いのに List を %d 回呼んだ", n)
	}
	f.setConfig(cfgOf(lab(1)))
	f.r.Trigger()
	f.nextTimer()
	wantCalls(t, f.m.took(), "register mac-1 org:lab/Default[]", "install mac-1")
}

// GitHub の一覧から消えたランナー (docs/decisions/0035) は、続けて MissingAfter 見えなかったら、
// 登録を解除せずに手元を片付け、同じ枠に作り直す。作り直した直後の古い一覧では、また消えたとは数えない。
func TestMissingRunnerIsRecreatedAfterGrace(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)), rn("mac-1"))
	f.setListing("mac-1")
	wantCalls(t, f.pass())

	// 見えなくなってから MissingAfter の 1 秒前までは、登録済みとして扱う
	f.clock.advance(time.Minute)
	f.setListing()
	wantCalls(t, f.pass())
	f.clock.advance(DefaultMissingAfter - time.Second)
	f.setListing()
	wantCalls(t, f.pass())
	if st := wantState(t, f, StateOK); st.Runners[0].Missing {
		t.Fatal("猶予の内なのに Missing")
	}

	// ちょうど MissingAfter で、消えたとみなす
	f.clock.advance(time.Second)
	f.setListing()
	wantCalls(t, f.pass(), "uninstall mac-1", "forget mac-1", "register mac-1 org:lab/Default[]", "install mac-1")
	wantState(t, f, StateOK)
	if !slices.ContainsFunc(f.logs, func(l string) bool { return strings.Contains(l, "mac-1 を削除しました (missing)") }) {
		t.Errorf("記録 = %q", f.logs)
	}

	// 一覧はまだ作り直す前のもの。同じ名前のランナーを、また消えたとは数えない
	wantCalls(t, f.pass())
	f.clock.advance(time.Minute)
	f.setListing("mac-1")
	wantCalls(t, f.pass())
	wantState(t, f, StateOK)
}

// 登録直後の再観測で、登録前に読んだ空の一覧を不在の起点にしない (#380)。
func TestMissingGraceStartsWithFirstListingAfterRegistration(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)))
	f.setListing()
	f.clock.advance(30 * time.Second)
	wantCalls(t, f.pass(), "register mac-1 org:lab/Default[]", "install mac-1")
	f.m.activity["mac-1"] = ActivityIdle

	// 登録の30秒後に初めて一覧を読み直す。登録前の一覧から10分でも、登録からはまだ9分30秒。
	f.clock.advance(30 * time.Second)
	f.setListing()
	wantCalls(t, f.pass())
	f.clock.advance(9 * time.Minute)
	f.setListing()
	wantCalls(t, f.pass())
	wantState(t, f, StateOK)

	// 登録後の最初の一覧から10分ちょうどで作り直す。
	f.clock.advance(time.Minute - time.Second)
	f.setListing()
	wantCalls(t, f.pass())
	f.clock.advance(time.Second)
	f.setListing()
	wantCalls(t, f.pass(), "uninstall mac-1", "forget mac-1", "register mac-1 org:lab/Default[]", "install mac-1")

	// 作り直しの根拠にした一覧は、同じ時刻に再登録したランナーの不在を示さない。
	f.clock.advance(DefaultMissingAfter)
	f.setListing()
	wantCalls(t, f.pass())
	wantState(t, f, StateOK)
}

// 一覧が無い・古い (読めない間) なら、どれだけ見えなくても作り直さない。
func TestMissingNeedsFreshListing(t *testing.T) {
	t.Run("一覧を渡さない", func(t *testing.T) {
		f := newFixture(t, cfgOf(lab(1)), rn("mac-1"))
		f.r.opts.Listing = nil
		for range 3 {
			f.clock.advance(DefaultMissingAfter)
			wantCalls(t, f.pass())
		}
	})
	t.Run("一度も読めていない", func(t *testing.T) {
		f := newFixture(t, cfgOf(lab(1)), rn("mac-1"))
		f.listing = &Listing{Org: "lab", MachineID: machine}
		for range 3 {
			f.clock.advance(DefaultMissingAfter)
			wantCalls(t, f.pass())
		}
	})
	for _, tt := range []struct {
		name  string
		age   time.Duration
		recre bool
	}{
		{"ちょうど ListingFreshFor 前の一覧は使う", DefaultListingFreshFor, true},
		{"ListingFreshFor を 1 秒過ぎた一覧は使わない", DefaultListingFreshFor + time.Second, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, cfgOf(lab(1)), rn("mac-1"))
			f.setListing()
			wantCalls(t, f.pass())
			f.clock.advance(DefaultMissingAfter)
			f.setListing()
			f.clock.advance(tt.age)
			if got := f.pass(); tt.recre != (len(got) > 0) {
				t.Errorf("呼び出し = %q", got)
			}
		})
	}
}

// 途中で一覧に現れたら、見えなかった時間を数え直す。
func TestMissingCountRestartsWhenListed(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)), rn("mac-1"))
	f.setListing()
	wantCalls(t, f.pass())
	f.clock.advance(5 * time.Minute)
	f.setListing("mac-1")
	wantCalls(t, f.pass())
	f.clock.advance(time.Minute)
	f.setListing()
	wantCalls(t, f.pass()) // ここから数え直す
	f.clock.advance(DefaultMissingAfter - time.Second)
	f.setListing()
	wantCalls(t, f.pass())
	f.clock.advance(time.Second)
	f.setListing()
	wantCalls(t, f.pass(), "uninstall mac-1", "forget mac-1", "register mac-1 org:lab/Default[]", "install mac-1")
}

// 一覧と比べるのは、一覧を読んだ organization (大文字小文字は問わない) とマシン ID のランナーだけ。
// ジョブを実行中なら、消えたとみなしても待つ。
func TestMissingJudgesOnlyListedOrgAndMachine(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1), entry("org:other", "Default", 1), lab(1, "gpu")),
		rn("mac-1", scope("org:LAB")),
		rn("mac-2", scope("org:other")),
		rn("mac-3", labels("gpu"), busy),
		rn("old-1", otherMachine, busy))
	f.setListing()
	wantCalls(t, f.pass())
	f.clock.advance(DefaultMissingAfter)
	f.setListing()
	wantCalls(t, f.pass(), "uninstall mac-1", "forget mac-1", "register mac-1 org:lab/Default[]", "install mac-1")
	st := wantState(t, f, StateSyncing)
	if got := describeAll(st.Pending); !reflect.DeepEqual(got, []string{
		// 待つ枠の指定は、連番の小さい順に割り当てる (Plan の規則)
		"wait old-1 unlisted busy -> org:lab/Default[gpu]",
		"wait mac-3 missing busy",
	}) {
		t.Errorf("Pending = %q", got)
	}
	for _, r := range st.Runners {
		if want := r.Name == "mac-3"; r.Missing != want {
			t.Errorf("%s の Missing = %v", r.Name, r.Missing)
		}
	}
}

// 手元の片付けに失敗したら、次の周期でやり直す (見えなかった時間は数え直さない)。
func TestMissingForgetFailureIsRetried(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)), rn("mac-1"))
	f.setListing()
	f.pass()
	f.clock.advance(DefaultMissingAfter)
	f.setListing()
	f.m.set(func() { f.m.removeErr["mac-1"] = errBoom })
	wantCalls(t, f.pass(), "uninstall mac-1", "forget-failed mac-1")
	st := wantState(t, f, StateSyncing)
	if len(st.Failures) != 1 || st.Failures[0].Step != StepUnregister {
		t.Fatalf("Failures = %+v", st.Failures)
	}
	f.m.set(func() { delete(f.m.removeErr, "mac-1") })
	f.clock.advance(time.Minute)
	f.setListing()
	wantCalls(t, f.pass(), "forget mac-1", "register mac-1 org:lab/Default[]", "install mac-1")
	wantState(t, f, StateOK)
}

// notStartedFixture は、ランナーを 1 つ登録したところで LaunchDaemon の bootstrap だけが失敗し、plist が残ったマシン (#145)。
func notStartedFixture(t *testing.T, cfg *config.Config) *fixture {
	t.Helper()
	f := newFixture(t, cfg)
	f.m.leavePlist = true
	f.m.installErr["*"] = errBoom
	wantCalls(t, f.pass(), "register mac-1 org:lab/Default[]", "install-failed mac-1")
	wantState(t, f, StateSyncing)
	return f
}

// #145: bootstrap だけが失敗して残った plist を、止めたものと取り違えない。エージェントを起こし直したあとも、
// GitHub に登録し直さずに LaunchDaemon だけを起こし直し、ok に戻る。
func TestNotStartedRunnerIsStartedAfterRestart(t *testing.T) {
	cfg := cfgOf(lab(1))
	f := notStartedFixture(t, cfg)

	// bootstrap が通るようになってから、エージェントを起こし直す
	f.m.set(func() { delete(f.m.installErr, "*") })
	f = newFixtureOn(t, f.m, cfg)
	for i := range 5 {
		if i == 0 {
			wantCalls(t, f.pass(), "install mac-1")
		} else {
			wantCalls(t, f.pass())
		}
		wantState(t, f, StateOK)
	}
	wantNames(t, f, "mac-1")
}

// #145: 起動し直せない間は、周期をまたいでも、エージェントを起こし直しても ok にしない。続けば error にする。
func TestNotStartedRunnerIsNotOKWhileFailing(t *testing.T) {
	cfg := cfgOf(lab(1))
	f := notStartedFixture(t, cfg)
	for n := 2; n <= 5; n++ {
		wantCalls(t, f.pass(), "install-failed mac-1")
		want := StateSyncing
		if n >= DefaultErrorAfter {
			want = StateError
		}
		st := wantState(t, f, want)
		if got := describeAll(st.Pending); !reflect.DeepEqual(got, []string{"start mac-1"}) {
			t.Fatalf("%d 周期目の Pending = %q", n, got)
		}
	}

	f = newFixtureOn(t, f.m, cfg)
	wantCalls(t, f.pass(), "install-failed mac-1")
	wantState(t, f, StateSyncing)
}

// #145: 起動していないランナーはジョブを走らせていないので、様子が分からなくても待たずに外す (plist を外してから消す)。
func TestNotStartedRunnerIsRemovedWithoutWaiting(t *testing.T) {
	f := notStartedFixture(t, cfgOf(lab(1)))
	f.setConfig(cfgOf())
	wantCalls(t, f.pass(), "uninstall mac-1", "unregister mac-1")
	wantState(t, f, StateOK)
	wantNames(t, f)
}

// #145: 止めた (launchd の無効の印がある) ランナーには、周期を重ねても、エージェントを起こし直しても何もせず、ok のまま。
func TestStoppedRunnerIsLeftAlone(t *testing.T) {
	cfg := cfgOf(lab(1))
	f := newFixture(t, cfg, rn("mac-1", stopped, unknown))
	for range 5 {
		wantCalls(t, f.pass())
		wantState(t, f, StateOK)
	}
	f = newFixtureOn(t, f.m, cfg)
	for range 5 {
		wantCalls(t, f.pass())
		wantState(t, f, StateOK)
	}
}

// #149: HoldRemovals が保留を求める設定では、台数を減らす操作をせず (片付けと登録は進める)、error のまま待つ。
// 保留は同じ内容につき 1 回だけ記録する。保留が解ければ、次の周期で反映する。
func TestHoldRemovalsKeepsRunners(t *testing.T) {
	cfg := cfgOf(lab(2, "gpu"))
	f := newFixture(t, cfg, rn("mac-1"), rn("mac-3", incomplete))
	f.setHold(true)
	// 作りかけの mac-3 は片付けて、空いた枠に作る。設定に合わない mac-1 は残す
	wantCalls(t, f.pass(), "unregister mac-3", "register mac-2 org:lab/Default[gpu]", "install mac-2")
	wantNames(t, f, "mac-1", "mac-2")
	st := wantState(t, f, StateError)
	if got := describeAll(st.Pending); !slices.Equal(got, []string{"hold mac-1 unlisted -> org:lab/Default[gpu]"}) {
		t.Errorf("Pending = %q", got)
	}
	for _, held := range f.held {
		if held != cfg {
			t.Errorf("HoldRemovals に別の設定を渡した: %p, want %p", held, cfg)
		}
	}
	holds := func() int {
		n := 0
		for _, line := range f.logs {
			if strings.Contains(line, "mac-1") && strings.Contains(line, "保留") {
				n++
			}
		}
		return n
	}
	if n := holds(); n != 1 {
		t.Errorf("保留の記録 = %d 回 (%q)", n, f.logs)
	}
	// 保留している間は、周期を重ねても何もしない。記録も増やさない
	for range 3 {
		wantCalls(t, f.pass())
		wantState(t, f, StateError)
	}
	if n := holds(); n != 1 {
		t.Errorf("保留の記録 = %d 回 (%q)", n, f.logs)
	}

	f.setHold(false)
	wantCalls(t, f.pass(), "uninstall mac-1", "unregister mac-1", "register mac-1 org:lab/Default[gpu]", "install mac-1")
	wantState(t, f, StateOK)
}

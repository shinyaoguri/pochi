package reconcile

import (
	"testing"

	"github.com/shinyaoguri/pochi/internal/runner"
)

// 休止している間は読むだけで、登録・作り直し・起動のどれもしない。再開した次の周期で進める。
func TestPausedOnlyObserves(t *testing.T) {
	f := newFixture(t, cfgOf(lab(3, "gpu")), rn("mac-1"), rn("mac-2", noService))
	paused := true
	f.r.opts.Paused = func() bool { return paused }
	wantCalls(t, f.pass())
	st := wantState(t, f, StateSyncing)
	if len(st.Runners) != 2 || len(st.Pending) == 0 {
		t.Errorf("Runners = %+v, Pending = %q", st.Runners, describeAll(st.Pending))
	}
	paused = false
	if got := f.pass(); len(got) == 0 {
		t.Error("再開しても何もしない")
	}
	wantState(t, f, StateOK)
}

// 登録の途中で休止が始まったら、登録が済んでも起動せず、残りにも手を付けない。
func TestPauseStartsDuringPass(t *testing.T) {
	f := newFixture(t, cfgOf(lab(2)))
	paused := false
	f.r.opts.Paused = func() bool { return paused }
	f.m.addErr = func(runner.Spec) error { paused = true; return nil }
	wantCalls(t, f.pass(), "register mac-1 org:lab/Default[]")
	wantState(t, f, StateSyncing)
	// 再開したら、登録し直さずに起動する
	paused, f.m.addErr = false, nil
	wantCalls(t, f.pass(), "install mac-1", "register mac-2 org:lab/Default[]", "install mac-2")
}

// 作り直しで消している間に休止が始まったら、代わりは作らない。
func TestPauseStartsWhileReplacing(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1, "gpu")), rn("mac-1"))
	paused := false
	f.r.opts.Paused = func() bool { return paused }
	f.m.onActivity = func(_ string, nth int) (Activity, bool) {
		paused = paused || nth >= 2 // 2 回目は、消す直前の読み直し
		return ActivityIdle, true
	}
	wantCalls(t, f.pass(), "uninstall mac-1", "unregister mac-1")
}

// 減らしている途中で休止が始まったら、手を付けた 1 台を終えて、残りは減らさない。
func TestPauseStartsWhileRemoving(t *testing.T) {
	f := newFixture(t, cfgOf(lab(1)), rn("mac-1"), rn("mac-2"), rn("mac-3"))
	paused := false
	f.r.opts.Paused = func() bool { return paused }
	f.m.onActivity = func(_ string, nth int) (Activity, bool) {
		paused = paused || nth >= 2 // 2 回目は、消す直前の読み直し
		return ActivityIdle, true
	}
	if got := f.pass(); len(got) != 2 {
		t.Errorf("実行したもの = %q。want 1 台分 (uninstall と unregister)", got)
	}
	wantState(t, f, StateSyncing)
}

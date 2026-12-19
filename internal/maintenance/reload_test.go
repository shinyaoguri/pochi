package maintenance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/runner"
)

// 対象を絞った休止は、対象のランナーだけを移し、戻す。ほかのランナーがジョブ中でも待たない。
func TestDrainOnlyNamed(t *testing.T) {
	f := newFixture(t)
	f.s.Names = []string{"MAC-1"} // GitHub は名前の大文字と小文字を区別しない
	f.gh.runner("mac-2").busy = true
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if got := f.gh.runner("mac-1").group; got != f.record(t).GroupID {
		t.Errorf("mac-1 の group = %d", got)
	}
	if got := f.gh.runner("mac-2").group; got != labID {
		t.Errorf("対象でない mac-2 を移した: %d", got)
	}
	if rec := f.record(t); len(rec.Runners) != 1 || rec.Runners[0].Name != "mac-1" {
		t.Errorf("記録 = %+v", rec.Runners)
	}
	if err := f.s.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a, b := f.gh.runner("mac-1").group, f.gh.runner("mac-2").group; a != defaultID || b != labID {
		t.Errorf("戻したあとの group = %d・%d", a, b)
	}
}

// 別の organization のランナーは、対象のときだけ断る。
func TestDrainOnlyNamedOtherOrg(t *testing.T) {
	f := newFixture(t)
	f.local[1].Scope = "org:elsewhere"
	f.s.Names = []string{"mac-1"}
	if err := f.s.Prepare(context.Background()); err != nil {
		t.Errorf("対象でないランナーの organization で断った: %v", err)
	}
	f.s.Names = []string{"mac-1", "mac-2"}
	if err := f.s.Prepare(context.Background()); !errors.Is(err, ErrOtherOrg) {
		t.Errorf("err = %v", err)
	}
}

// Prepare は group を用意するだけで、記録も移動もしない。空でない group は使わない。
func TestPrepareMovesNothing(t *testing.T) {
	f := newFixture(t)
	if err := f.s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	if active, _ := Active(f.s.Path); active {
		t.Error("記録を書いた")
	}
	if f.gh.runner("mac-1").group != defaultID || f.gh.runner("mac-2").group != labID {
		t.Error("ランナーを移した")
	}
	i := slices.IndexFunc(f.gh.groups, func(g runner.Group) bool { return g.Name == GroupName })
	if i < 0 {
		t.Fatal("group を作っていない")
	}
	f.gh.repos[f.gh.groups[i].ID] = 1
	if err := f.s.Prepare(context.Background()); !errors.Is(err, ErrGroupInUse) {
		t.Errorf("err = %v", err)
	}
}

// 入れ直したランナーの接続は、起こし直す前の接続が残って見えるのを避けるため、間を置いて続けて 2 回確かめる。
func TestWaitOnline(t *testing.T) {
	f := newFixture(t)
	f.s.Names = []string{"mac-1"}
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	// 古い接続が 1 回だけ online に見え、切れてから、つながり直す
	f.slept = 0
	f.step = func(n int) { f.gh.runner("mac-1").offline = n == 2 || n == 3 }
	if err := f.s.WaitOnline(context.Background(), time.Minute*2); err != nil {
		t.Fatal(err)
	}
	if f.slept != 5 {
		t.Errorf("確かめた回数 = %d、want 5 (切れたあと、続けて 2 回 online になるまで)", f.slept)
	}

	// 期限までにつながらなければ、名前を添えて誤り
	f.step = func(int) { f.gh.runner("mac-1").offline = true }
	err := f.s.WaitOnline(context.Background(), time.Minute)
	if !errors.Is(err, ErrNotOnline) || !strings.Contains(err.Error(), "mac-1") {
		t.Errorf("err = %v", err)
	}

	// 一覧を読めない間は、つながったと数えない
	f.gh.runner("mac-1").offline = false
	f.step = func(int) { f.gh.failRunners = errors.New("502") }
	if err := f.s.WaitOnline(context.Background(), time.Minute); !errors.Is(err, ErrNotOnline) {
		t.Errorf("err = %v", err)
	}
}

// GitHub の登録が消えているランナーは、つながるのを待たない (待ってもつながらない)。
func TestWaitOnlineSkipsUnregisteredOnGitHub(t *testing.T) {
	f := newFixture(t)
	f.gh.runners = slices.DeleteFunc(f.gh.runners, func(r *fakeRunner) bool { return r.name == "mac-1" })
	f.s.Names = []string{"mac-1"}
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if err := f.s.WaitOnline(context.Background(), time.Minute); err != nil {
		t.Errorf("err = %v", err)
	}
}

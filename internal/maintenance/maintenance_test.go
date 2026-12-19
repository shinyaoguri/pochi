package maintenance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/runner"
)

const (
	defaultID = 1
	labID     = 3
	parkID    = 9
)

// fakeRunner は、GitHub に登録されているランナー 1 つ。
type fakeRunner struct {
	id    int64
	name  string
	group int64
	busy  bool
	// offline なら GitHub に接続していない。
	offline bool
}

// fakeGitHub は、runner group とランナーを持つ organization の代わり。
type fakeGitHub struct {
	groups  []runner.Group
	repos   map[int64]int
	runners []*fakeRunner
	// created は作った group の数。moves は移した記録 (<名前>→<group>)。
	created int
	moves   []string
	// failRead と failMove は、nil でなければその誤りを返す。
	failRead func() error
	failMove func(name string) error
	// failRunners は、nil でなければ group のランナーの一覧の誤り。
	failRunners error
}

func (g *fakeGitHub) Groups(context.Context, string) ([]runner.Group, error) {
	if g.failRead != nil {
		if err := g.failRead(); err != nil {
			return nil, err
		}
	}
	return slices.Clone(g.groups), nil
}

func (g *fakeGitHub) GroupRepositoryCount(_ context.Context, _ string, id int64) (int, error) {
	return g.repos[id], nil
}

func (g *fakeGitHub) GroupRunners(_ context.Context, _ string, id int64) ([]runner.Registration, error) {
	if g.failRunners != nil {
		return nil, g.failRunners
	}
	var list []runner.Registration
	for _, r := range g.runners {
		if r.group == id {
			status := "online"
			if r.offline {
				status = "offline"
			}
			list = append(list, runner.Registration{ID: r.id, Name: r.name, Status: status, Busy: r.busy})
		}
	}
	return list, nil
}

func (g *fakeGitHub) CreateEmptyGroup(_ context.Context, _ string, name string) (runner.Group, error) {
	g.created++
	group := runner.Group{ID: parkID, Name: name, Visibility: runner.VisibilitySelected, Repositories: -1}
	g.groups = append(g.groups, group)
	return group, nil
}

func (g *fakeGitHub) MoveToGroup(_ context.Context, _ string, groupID, runnerID int64) error {
	for _, r := range g.runners {
		if r.id != runnerID {
			continue
		}
		if g.failMove != nil {
			if err := g.failMove(r.name); err != nil {
				return err
			}
		}
		r.group = groupID
		g.moves = append(g.moves, fmt.Sprintf("%s→%d", r.name, groupID))
		return nil
	}
	return errors.New("ランナーが無い")
}

func (g *fakeGitHub) runner(name string) *fakeRunner {
	for _, r := range g.runners {
		if r.name == name {
			return r
		}
	}
	return nil
}

// fixture は、ランナーが 2 台 (mac-1 は Default、mac-2 は lab) ある Mac。ほかの Mac の other-1 も Default にいる。
type fixture struct {
	gh      *fakeGitHub
	local   []runner.Instance
	stopped map[string]bool
	working bool
	now     time.Time
	// step は、確認と確認の間 (Sleep) に n 回目として呼ばれる。
	step  func(n int)
	slept int
	lines []string
	s     *Session
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		gh: &fakeGitHub{
			groups: []runner.Group{
				{ID: defaultID, Name: "Default", Default: true, Visibility: runner.VisibilityAll, Repositories: -1},
				{ID: labID, Name: "lab", Visibility: runner.VisibilitySelected, Repositories: -1},
			},
			repos: map[int64]int{labID: 2},
			runners: []*fakeRunner{
				{id: 11, name: "mac-1", group: defaultID},
				{id: 12, name: "mac-2", group: labID},
				{id: 99, name: "other-1", group: defaultID, busy: true},
			},
		},
		local: []runner.Instance{
			{Name: "mac-1", Scope: "org:MyLab", Group: "Default", Registered: true},
			{Name: "mac-2", Scope: "org:mylab", Group: "lab", Registered: true},
		},
		stopped: map[string]bool{},
		now:     time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC),
	}
	f.s = &Session{
		Path: filepath.Join(t.TempDir(), "maintenance.json"), Org: "mylab", GitHub: f.gh,
		Local:   func() ([]runner.Instance, error) { return f.local, nil },
		Stopped: func(_ context.Context, name string) (bool, error) { return f.stopped[name], nil },
		Working: func(context.Context) (bool, error) { return f.working, nil },
		Now:     func() time.Time { return f.now },
		Sleep: func(ctx context.Context, d time.Duration) error {
			f.slept++
			f.now = f.now.Add(d)
			if f.step != nil {
				f.step(f.slept)
			}
			return ctx.Err()
		},
		Printf: func(format string, args ...any) { f.lines = append(f.lines, fmt.Sprintf(format, args...)) },
	}
	return f
}

func (f *fixture) drain(t *testing.T) error {
	t.Helper()
	return f.s.Drain(context.Background(), time.Hour)
}

func (f *fixture) record(t *testing.T) Record {
	t.Helper()
	rec, err := Load(f.s.Path)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestDrainParksAndRestores(t *testing.T) {
	f := newFixture(t)
	start := f.now
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mac-1→9", "mac-2→9"}; !slices.Equal(f.gh.moves, want) {
		t.Errorf("移したものが %v。want %v", f.gh.moves, want)
	}
	if f.now.Sub(start) <= Quiet {
		t.Errorf("%s で空いたとみなした。%s を超えて確かめる", f.now.Sub(start), Quiet)
	}
	want := Record{StartedAt: start, GroupID: parkID, Runners: []Runner{
		{Name: "mac-1", GroupID: defaultID, GroupName: "Default"},
		{Name: "mac-2", GroupID: labID, GroupName: "lab"},
	}}
	if got := f.record(t); !reflect.DeepEqual(got, want) {
		t.Errorf("記録が %+v\nwant %+v", got, want)
	}

	f.gh.moves = nil
	if err := f.s.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mac-1→1", "mac-2→3"}; !slices.Equal(f.gh.moves, want) {
		t.Errorf("戻したものが %v。want %v", f.gh.moves, want)
	}
	if _, err := Load(f.s.Path); !errors.Is(err, ErrNotPaused) {
		t.Errorf("記録が残っている: %v", err)
	}
	if f.gh.runner("other-1").group != defaultID {
		t.Error("ほかの Mac のランナーを動かした")
	}
}

// 空きは、続けて確かめた長さで決める。60 秒の手前でジョブが見えたら、はじめから数え直す。
func TestDrainWaitsForJobs(t *testing.T) {
	f := newFixture(t)
	f.gh.runner("mac-1").busy = true
	var idleAt time.Time
	f.step = func(n int) {
		switch n {
		case 30: // 5 分で 1 つ目のジョブが終わる
			f.gh.runner("mac-1").busy = false
		case 35: // 空いて 50 秒後に、割り当て済みだったジョブが見える
			f.gh.runner("mac-2").busy = true
		case 40:
			f.gh.runner("mac-2").busy = false
			idleAt = f.now
		}
	}
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if idleAt.IsZero() || f.now.Sub(idleAt) <= Quiet {
		t.Errorf("最後のジョブが終わってから %s で空いたとみなした", f.now.Sub(idleAt))
	}
}

// GitHub が busy でないと言っても、ジョブのプロセスが残っていれば待つ。
func TestDrainWaitsForWorkerProcess(t *testing.T) {
	f := newFixture(t)
	f.working = true
	if err := f.drain(t); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v。want ErrTimeout", err)
	}
	// 期限切れでも、受付は止めたままにする
	if f.gh.runner("mac-1").group != parkID || len(f.record(t).Runners) != 2 {
		t.Error("期限切れで受付を戻した")
	}
}

// 確かめられない間を、空いていた時間に数えない。
func TestDrainRestartsCountAfterReadFailure(t *testing.T) {
	f := newFixture(t)
	failing := false
	f.gh.failRead = func() error {
		if failing {
			return errors.New("つながらない")
		}
		return nil
	}
	var backAt time.Time
	f.step = func(n int) {
		switch n {
		case 5:
			failing = true
		case 12:
			failing = false
			backAt = f.now
		}
	}
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if backAt.IsZero() || f.now.Sub(backAt) <= Quiet {
		t.Errorf("読めるようになってから %s で空いたとみなした", f.now.Sub(backAt))
	}
}

// 最初の確認の失敗 (権限の不足など) では、期限まで待たせない。
func TestDrainFailsFastOnFirstMove(t *testing.T) {
	f := newFixture(t)
	f.gh.failMove = func(name string) error {
		if name == "mac-2" {
			return runner.ErrGroupsForbidden
		}
		return nil
	}
	if err := f.drain(t); !errors.Is(err, runner.ErrGroupsForbidden) {
		t.Fatalf("err = %v", err)
	}
	if f.slept != 0 {
		t.Errorf("%d 回待った", f.slept)
	}
	// 移せなかったものも記録にあり、やり直しても、戻す先は変わらない
	before := f.record(t)
	if len(before.Runners) != 2 {
		t.Fatalf("記録が %+v", before)
	}
	f.gh.failMove = nil
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if got := f.record(t); !reflect.DeepEqual(got, before) {
		t.Errorf("やり直したら記録が変わった: %+v\nwant %+v", got, before)
	}
	if f.gh.created != 1 {
		t.Errorf("group を %d 回作った", f.gh.created)
	}
}

func TestDrainRefusesUsableGroup(t *testing.T) {
	for _, tt := range []struct {
		name  string
		group runner.Group
		repos int
	}{
		{"リポジトリが選ばれている", runner.Group{Visibility: runner.VisibilitySelected}, 1},
		{"すべてのリポジトリ", runner.Group{Visibility: runner.VisibilityAll}, 0},
		{"知らない範囲", runner.Group{Visibility: "internal"}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			tt.group.ID, tt.group.Name, tt.group.Repositories = parkID, "Pochi-Maintenance", -1
			f.gh.groups = append(f.gh.groups, tt.group)
			f.gh.repos[parkID] = tt.repos
			if err := f.drain(t); !errors.Is(err, ErrGroupInUse) {
				t.Fatalf("err = %v。want ErrGroupInUse", err)
			}
			if len(f.gh.moves) != 0 || f.gh.created != 0 {
				t.Error("使える group へ移したか、同じ名前の group を作った")
			}
			if active, _ := Active(f.s.Path); active {
				t.Error("何も移していないのに、休止の記録を残した")
			}
		})
	}
}

// 待っている間に、人が休止用の group にリポジトリを足したら、空いたとは言わない。
func TestDrainStopsWhenGroupOpens(t *testing.T) {
	f := newFixture(t)
	f.step = func(n int) {
		if n == 3 {
			f.gh.repos[parkID] = 1
		}
	}
	if err := f.drain(t); !errors.Is(err, ErrGroupInUse) {
		t.Fatalf("err = %v。want ErrGroupInUse", err)
	}
}

// 動いている途中だったリコンサイルが足したランナーも、記録して移し、数え直す。
func TestDrainParksLateRunner(t *testing.T) {
	f := newFixture(t)
	var addedAt time.Time
	f.step = func(n int) {
		if n == 5 {
			f.local = append(f.local, runner.Instance{Name: "mac-3", Scope: "org:mylab", Group: "Default", Registered: true})
			f.gh.runners = append(f.gh.runners, &fakeRunner{id: 13, name: "mac-3", group: defaultID})
			addedAt = f.now
		}
	}
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if f.gh.runner("mac-3").group != parkID || len(f.record(t).Runners) != 3 {
		t.Error("あとから現れたランナーを移していない")
	}
	if f.now.Sub(addedAt) <= Quiet {
		t.Errorf("移してから %s で空いたとみなした", f.now.Sub(addedAt))
	}
}

// 登録の消えたランナーと、登録の途中で止まった作りかけは、ジョブを受け取らないので待たない。
func TestDrainIgnoresUnregistered(t *testing.T) {
	f := newFixture(t)
	f.gh.runners = slices.DeleteFunc(f.gh.runners, func(r *fakeRunner) bool { return r.name == "mac-2" })
	f.local = append(f.local, runner.Instance{Name: "mac-3", Group: "Default"})
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	// 作りかけ (mac-3) は止めもしないので、記録しない
	if got := f.record(t).Runners; len(got) != 2 || got[0].Name != "mac-1" || got[1].Name != "mac-2" {
		t.Errorf("記録が %+v", got)
	}
}

func TestDrainRemembersStoppedServices(t *testing.T) {
	f := newFixture(t)
	f.stopped["mac-2"] = true
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	// 休止で止めたあとにやり直しても、「前から止まっていた」には変わらない
	f.stopped["mac-1"] = true
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	got := f.record(t).Runners
	if got[0].WasStopped || !got[1].WasStopped {
		t.Errorf("記録が %+v", got)
	}
}

func TestDrainCancelKeepsPaused(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.step = func(n int) {
		if n == 2 {
			cancel()
		}
	}
	if err := f.s.Drain(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if active, err := Active(f.s.Path); !active || err != nil {
		t.Errorf("Active = %v, %v", active, err)
	}
}

func TestRestoreKeepsWhatItCouldNotMove(t *testing.T) {
	f := newFixture(t)
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	// mac-2 の元の group が、休止の間に消された
	f.gh.groups = slices.DeleteFunc(f.gh.groups, func(g runner.Group) bool { return g.ID == labID })
	err := f.s.Restore(context.Background())
	if err == nil || !strings.Contains(err.Error(), "lab") {
		t.Fatalf("err = %v", err)
	}
	if got := f.record(t).Runners; len(got) != 1 || got[0].Name != "mac-2" {
		t.Errorf("記録が %+v。戻せなかった mac-2 だけを残す", got)
	}
	// 人が画面で別の group へ移したら、動かさずに終わる
	f.gh.runner("mac-2").group = defaultID
	f.gh.moves = nil
	if err := f.s.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.gh.moves) != 0 {
		t.Errorf("人が移したランナーを動かした: %v", f.gh.moves)
	}
	if active, _ := Active(f.s.Path); active {
		t.Error("記録が残っている")
	}
}

// 記録を失っても、登録したときの group へ戻せる。
func TestRestoreWithoutRecord(t *testing.T) {
	f := newFixture(t)
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.s.Path); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.gh.runner("mac-1").group != defaultID || f.gh.runner("mac-2").group != labID {
		t.Errorf("戻っていない: %v", f.gh.moves)
	}
	if active, _ := Active(f.s.Path); active {
		t.Error("無かった記録を作った")
	}
}

func TestRestoreWhenNothingIsPaused(t *testing.T) {
	f := newFixture(t)
	if err := f.s.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.gh.moves) != 0 {
		t.Errorf("動かした: %v", f.gh.moves)
	}
}

// 読めない記録は、休止していないことにしない。
func TestActiveTreatsUnreadableAsPaused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "maintenance.json")
	if active, err := Active(path); active || err != nil {
		t.Fatalf("記録が無いとき: %v, %v", active, err)
	}
	ok := `{"version":1,"started_at":"2026-12-17T03:00:00Z","group_id":9,"runners":[]}`
	for _, tt := range []struct {
		name, body string
		wantErr    bool
	}{
		{"正しい", ok, false},
		{"空", "", true},
		{"知らないキー", strings.Replace(ok, `"runners"`, `"x":1,"runners"`, 1), true},
		{"知らない版", strings.Replace(ok, `"version":1`, `"version":2`, 1), true},
		{"group が無い", strings.Replace(ok, `"group_id":9`, `"group_id":0`, 1), true},
		{"余分な内容", ok + "{}", true},
		{"戻す先の無いランナー", strings.Replace(ok, `[]`, `[{"name":"mac-1","group_name":""}]`, 1), true},
	} {
		if err := os.WriteFile(path, []byte(tt.body), 0o644); err != nil {
			t.Fatal(err)
		}
		active, err := Active(path)
		if !active || (err != nil) != tt.wantErr {
			t.Errorf("%s: Active = %v, %v", tt.name, active, err)
		}
	}
}

func TestRecordIsReadableByEveryone(t *testing.T) {
	f := newFixture(t)
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(f.s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("権限が %v", info.Mode())
	}
}

// GitHub の側で登録が消えているランナーも、休止では一緒に止める。再開で起こせるように記録し、あとで group が分かれば書き直す。
func TestDrainRecordsRunnerMissingOnGitHub(t *testing.T) {
	f := newFixture(t)
	f.gh.runner("mac-2").group = 0
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if got, want := f.record(t).Runners[1], (Runner{Name: "mac-2", GroupName: "lab"}); got != want {
		t.Errorf("記録が %+v。want %+v", got, want)
	}
	// 2 回目の on では、休止が止めたものを「前から止まっていた」と書かない
	f.stopped = map[string]bool{"mac-1": true, "mac-2": true}
	f.gh.runner("mac-2").group = labID
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	if got, want := f.record(t).Runners[1], (Runner{Name: "mac-2", GroupID: labID, GroupName: "lab"}); got != want {
		t.Errorf("書き直した記録が %+v。want %+v", got, want)
	}
}

// 別の organization のランナーは、受付を止められず busy も見えない。何も変えずに断る。待っている間に増えたときも、空とは言わない。
func TestDrainRefusesOtherOrg(t *testing.T) {
	other := runner.Instance{Name: "mac-3", Scope: "org:other", Group: "Default", Registered: true}
	f := newFixture(t)
	f.local = append(f.local, other)
	if err := f.drain(t); !errors.Is(err, ErrOtherOrg) || !strings.Contains(err.Error(), "mac-3") {
		t.Errorf("誤り = %v", err)
	}
	if active, _ := Active(f.s.Path); active || f.gh.created != 0 || len(f.gh.moves) != 0 {
		t.Errorf("active = %v created = %d moves = %v", active, f.gh.created, f.gh.moves)
	}

	f = newFixture(t)
	f.step = func(n int) {
		if n == 2 {
			f.local = append(f.local, other)
		}
	}
	if err := f.drain(t); !errors.Is(err, ErrOtherOrg) {
		t.Errorf("途中で増えたとき: %v", err)
	}
}

// 休止用の group が消えて、GitHub が Default に移していても、記録した group へ戻す。
func TestRestoreWhenParkGroupIsGone(t *testing.T) {
	f := newFixture(t)
	if err := f.drain(t); err != nil {
		t.Fatal(err)
	}
	f.gh.groups = slices.DeleteFunc(f.gh.groups, func(g runner.Group) bool { return g.ID == parkID })
	f.gh.runner("mac-1").group, f.gh.runner("mac-2").group = defaultID, defaultID
	if err := f.s.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.gh.runner("mac-1").group != defaultID || f.gh.runner("mac-2").group != labID || f.gh.runner("other-1").group != defaultID {
		t.Errorf("移したもの = %v", f.gh.moves)
	}
}

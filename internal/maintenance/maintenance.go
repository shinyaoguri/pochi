package maintenance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/runner"
)

const (
	// GroupName は、休止のあいだランナーを入れておく runner group。どのリポジトリからも使えない。
	// organization に 1 つで、複数の Mac で共用する。再開しても消さない (ほかの Mac が使っているかもしれない)。
	GroupName = "pochi-maintenance"
	// Quiet は、空いたとみなすまでに、空きを続けて確かめる長さ。
	// 割り当て済みのジョブは、ランナーを移したあとでも届く。試験での遅れは 2 秒以内だったが、GitHub の文書では、
	// 割り当てたジョブをランナーが受け取るまで 60 秒待つので、それを超えるまで確かめる (docs/decisions/0060)。
	Quiet = 60 * time.Second
	// PollInterval は、空いたかを確かめる間隔。
	PollInterval = 10 * time.Second
)

var (
	// ErrTimeout は、期限までに空いたと確かめられなかったとき。受付は止めたまま。
	ErrTimeout = errors.New("maintenance: 期限までに、ランナーが空いたと確かめられなかった")
	// ErrGroupInUse は、休止に使う runner group が空でない (どれかのリポジトリから使える) とき。
	ErrGroupInUse = errors.New("maintenance: 休止に使う runner group が、どのリポジトリからも使えない設定になっていない")
	// ErrOtherOrg は、別の organization に登録したランナーがあるとき。この Mac の App では、その受付を止められない。
	ErrOtherOrg = errors.New("maintenance: 別の organization に登録したランナーがあり、受付を止められない")
	// ErrNotOnline は、起こし直したランナーが、期限までに GitHub につながらなかったとき (WaitOnline)。
	ErrNotOnline = errors.New("maintenance: 期限までに、ランナーが GitHub につながらなかった")
)

// GitHub は runner group の境界。*runner.Manager がそのまま当てはまる。
type GitHub interface {
	Groups(ctx context.Context, org string) ([]runner.Group, error)
	GroupRepositoryCount(ctx context.Context, org string, id int64) (int, error)
	GroupRunners(ctx context.Context, org string, id int64) ([]runner.Registration, error)
	CreateEmptyGroup(ctx context.Context, org, name string) (runner.Group, error)
	MoveToGroup(ctx context.Context, org string, groupID, runnerID int64) error
}

// Session は、1 台の Mac の休止と再開。保守のための休止 (docs/decisions/0060) のほか、`pochi setup` がランナーを
// 少しずつ入れ直すとき (docs/decisions/0314) も、対象 (Names) と記録の置き場 (Path) を変えて使う。
type Session struct {
	// Path は記録の置き場 (service.Layout.MaintenanceFile か ReloadFile)。
	Path string
	// Names は、対象のランナーの名前。空なら、この Mac のランナー全部。
	Names []string
	// Org はランナーを登録した organization。
	Org string
	// GitHub は runner group の境界。
	GitHub GitHub
	// Local は、この Mac に置いたランナーを返す (runner.Manager.List)。
	Local func() ([]runner.Instance, error)
	// Stopped は、name の LaunchDaemon が止めてあるか (`pochi service stop`) を返す。
	Stopped func(ctx context.Context, name string) (bool, error)
	// Working は、対象のランナーのジョブのプロセス (Runner.Worker) が動いているかを返す。
	// GitHub の busy だけに頼らないため (接続が切れている間は、古い値のことがある)。
	Working func(ctx context.Context) (bool, error)
	// Now と Sleep は時計。Sleep は ctx が終わったら、その誤りを返す。
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
	// Printf は、人に見せる経過 1 行を出す。
	Printf func(format string, args ...any)
}

// Prepare は、対象のランナーの受付を止められるかを確かめ、休止に使う runner group が無ければ作る。ランナーは移さず、記録も書かない。
func (s *Session) Prepare(ctx context.Context) error {
	if _, err := s.local(); err != nil {
		return err
	}
	_, err := s.ensureGroup(ctx)
	return err
}

// Drain は、対象のランナーの受付を止め、実行中のジョブが終わって空になるまで待つ。
// nil を返したときだけ、どのランナーもジョブを持っておらず、これからも受け取らない。
//
// 既に休止していれば続きから確かめ直す。誤り (ErrTimeout・ctx の終わりを含む) で戻ったときも、止めた受付は戻さない。
// 戻すのは Restore。
func (s *Session) Drain(ctx context.Context, timeout time.Duration) error {
	// group を作ったりランナーを移したりする前に見る
	if _, err := s.local(); err != nil {
		return err
	}
	group, err := s.ensureGroup(ctx)
	if err != nil {
		return err
	}
	rec, err := Load(s.Path)
	switch {
	case errors.Is(err, ErrNotPaused):
		rec = Record{StartedAt: s.Now(), GroupID: group.ID}
	case err != nil:
		return err
	}
	// 休止用の group が作り直されていれば、新しいほうへ移す
	rec.GroupID = group.ID
	// ランナーを数える前に書く。これより後に始まるリコンサイルは、ランナーを足さない
	if err := save(s.Path, rec); err != nil {
		return err
	}

	deadline := s.Now().Add(timeout)
	var since time.Time // 空きを続けて確かめ始めた時刻。ゼロ値は、いま空いていると言えない
	shown := ""
	for first := true; ; first = false {
		began := s.Now()
		waiting, err := s.check(ctx, &rec)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrGroupInUse), errors.Is(err, ErrOtherOrg):
			return err
		case err != nil && first:
			// 権限の不足など、待っても直らない誤りで期限まで待たせない
			return err
		case err != nil:
			waiting = fmt.Sprintf("確かめられないので、やり直しています: %v", err)
			since = time.Time{}
		case waiting != "":
			since = time.Time{}
		case since.IsZero():
			since = s.Now()
			waiting = fmt.Sprintf("ジョブはありません。%s のあいだ空いたままかを確かめています", Quiet)
		case began.Sub(since) > Quiet:
			return nil
		default:
			waiting = shown
		}
		if waiting != shown {
			s.Printf("%s", waiting)
			shown = waiting
		}
		if !s.Now().Before(deadline) {
			return ErrTimeout
		}
		if err := s.Sleep(ctx, PollInterval); err != nil {
			return err
		}
	}
}

// ensureGroup は、休止に使う runner group を返す。無ければ作る。空でなければ ErrGroupInUse。
func (s *Session) ensureGroup(ctx context.Context) (runner.Group, error) {
	groups, err := s.GitHub.Groups(ctx, s.Org)
	if err != nil {
		return runner.Group{}, err
	}
	g, ok := byName(groups, GroupName)
	if !ok {
		s.Printf("%s に、どのリポジトリからも使えない runner group %s を作ります", s.Org, GroupName)
		if _, err := s.GitHub.CreateEmptyGroup(ctx, s.Org, GroupName); err != nil {
			return runner.Group{}, fmt.Errorf("%w (追加の runner group を作れるのは、GitHub の文書では Team 以上のプラン)", err)
		}
		// 作った応答を信じず、一覧から引き直して確かめる
		if groups, err = s.GitHub.Groups(ctx, s.Org); err != nil {
			return runner.Group{}, err
		}
		if g, ok = byName(groups, GroupName); !ok {
			return runner.Group{}, fmt.Errorf("maintenance: 作った runner group %s が一覧に無い。しばらくしてからやり直す", GroupName)
		}
	}
	return g, s.checkEmpty(ctx, g)
}

// wanted は、name が対象のランナーかを返す。
func (s *Session) wanted(name string) bool {
	return len(s.Names) == 0 || slices.ContainsFunc(s.Names, func(n string) bool { return strings.EqualFold(n, name) })
}

// local は、この Mac の登録済みのランナーのうち、対象のものを返す。登録の途中で止まった作りかけは、ジョブが来ないので含めない。
// s.Org 以外に登録したものがあれば ErrOtherOrg。「登録が消えた」と取り違えて、受付が止まっていないのに空とみなさないため。
func (s *Session) local() ([]runner.Instance, error) {
	all, err := s.Local()
	if err != nil {
		return nil, err
	}
	var list []runner.Instance
	for _, inst := range all {
		if !inst.Registered || !s.wanted(inst.Name) {
			continue
		}
		if org, ok := inst.Scope.Org(); !ok || !strings.EqualFold(org, s.Org) {
			return nil, fmt.Errorf("%w (%s は %s)。pochi runner remove で外してから、やり直す",
				ErrOtherOrg, inst.Name, inst.Scope)
		}
		list = append(list, inst)
	}
	return list, nil
}

// checkEmpty は、g がどのリポジトリからも使えないことを確かめる。
func (s *Session) checkEmpty(ctx context.Context, g runner.Group) error {
	if g.Visibility == runner.VisibilitySelected {
		n, err := s.GitHub.GroupRepositoryCount(ctx, s.Org, g.ID)
		if err != nil {
			return err
		}
		g.Repositories = n
	}
	if g.Access() != runner.AccessNone {
		return fmt.Errorf("%w (%s)。%s で Repository access を Selected repositories の 0 件にする",
			ErrGroupInUse, g.Summary(), runner.GroupSettingsURL("", s.Org, g.ID))
	}
	return nil
}

// check は 1 回分の確認。休止用の group に入っていないランナーがあれば、記録してから移す。
// どのランナーにもジョブが無ければ waiting は空。あれば (か、いま移したなら) 何を待っているかを返す。
func (s *Session) check(ctx context.Context, rec *Record) (waiting string, err error) {
	groups, err := s.GitHub.Groups(ctx, s.Org)
	if err != nil {
		return "", err
	}
	// 待っている間に、人が group にリポジトリを足すことがある。足されていたら、受付は止まっていない
	i := byID(groups, rec.GroupID)
	if i < 0 {
		return "", fmt.Errorf("%w (id %d の runner group が無くなっている)", ErrGroupInUse, rec.GroupID)
	}
	if err := s.checkEmpty(ctx, groups[i]); err != nil {
		return "", err
	}
	local, err := s.local()
	if err != nil {
		return "", err
	}
	parked, err := s.GitHub.GroupRunners(ctx, s.Org, rec.GroupID)
	if err != nil {
		return "", err
	}
	inParked := byRunnerName(parked)

	var outside []runner.Instance
	var busy []string
	for _, inst := range local {
		reg, ok := inParked[strings.ToLower(inst.Name)]
		if !ok {
			outside = append(outside, inst)
			continue
		}
		if rec.find(inst.Name) < 0 {
			// 前の記録を失っている。元の group は分からないので、登録したときの名前を残す
			rec.Runners = append(rec.Runners, Runner{Name: inst.Name, GroupName: inst.Group})
			if err := save(s.Path, *rec); err != nil {
				return "", err
			}
		}
		if reg.Busy {
			busy = append(busy, inst.Name)
		}
	}
	if len(outside) > 0 {
		moved, err := s.park(ctx, rec, groups, outside)
		if err != nil {
			return "", err
		}
		if len(moved) > 0 {
			return fmt.Sprintf("新しいジョブの受付を止めました (%s)", strings.Join(moved, ", ")), nil
		}
	}
	if len(busy) > 0 {
		return fmt.Sprintf("実行中のジョブが終わるのを待っています (%s)", strings.Join(busy, ", ")), nil
	}
	working, err := s.Working(ctx)
	if err != nil {
		return "", err
	}
	if working {
		return "ジョブのプロセス (Runner.Worker) が終わるのを待っています", nil
	}
	return "", nil
}

// park は、休止用の group の外にいる list のランナーを、元の group を記録してから移す。移した名前を返す。
// どの group にもいないランナー (GitHub の側で登録が消えたもの) はジョブを受け取らないので移さないが、
// 休止では一緒に止めるので、再開で起こせるように記録はする。
func (s *Session) park(ctx context.Context, rec *Record, groups []runner.Group, list []runner.Instance) (moved []string, err error) {
	left := map[string]string{} // 小文字の名前 → 名前
	for _, inst := range list {
		left[strings.ToLower(inst.Name)] = inst.Name
	}
	for _, g := range groups {
		if len(left) == 0 {
			break
		}
		if g.ID == rec.GroupID {
			continue
		}
		regs, err := s.GitHub.GroupRunners(ctx, s.Org, g.ID)
		if err != nil {
			return moved, err
		}
		for _, reg := range regs {
			name, ok := left[strings.ToLower(reg.Name)]
			if !ok {
				continue
			}
			delete(left, strings.ToLower(reg.Name))
			// 移す前に書く。移した直後に止まっても、戻す先を失わない
			if err := s.record(ctx, rec, name, g.ID, g.Name); err != nil {
				return moved, err
			}
			if err := s.GitHub.MoveToGroup(ctx, s.Org, rec.GroupID, reg.ID); err != nil {
				return moved, fmt.Errorf("ランナー %s: %w", name, err)
			}
			moved = append(moved, name)
		}
	}
	for _, inst := range list {
		if _, ok := left[strings.ToLower(inst.Name)]; ok {
			if err := s.record(ctx, rec, inst.Name, 0, inst.Group); err != nil {
				return moved, err
			}
		}
	}
	return moved, nil
}

// record は、name の元の group と、前から止まっていたかを書く。書いてあれば変えない
// (2 回目の on で、休止が止めたものを「前から止まっていた」と取り違えないため)。
// groupID が 0 なら、いまの group が分からない。あとで分かったら、group だけを書き直す。
func (s *Session) record(ctx context.Context, rec *Record, name string, groupID int64, groupName string) error {
	i := rec.find(name)
	switch {
	case i < 0:
		stopped, err := s.Stopped(ctx, name)
		if err != nil {
			return err
		}
		rec.Runners = append(rec.Runners, Runner{Name: name, GroupID: groupID, GroupName: groupName, WasStopped: stopped})
	case rec.Runners[i].GroupID == 0 && groupID != 0:
		rec.Runners[i].GroupID, rec.Runners[i].GroupName = groupID, groupName
	default:
		return nil
	}
	return save(s.Path, *rec)
}

// Restore は、休止用の group にいるこの Mac のランナーを元の group へ戻し、すべて済んだら記録を消す。
// 戻せないランナーがあれば、その分だけ記録に残して誤りを返す (もう一度呼べば、残りから続ける)。
//
// 休止用の group にいないランナーは動かさない (人が別の group へ移したか、GitHub の側で登録が消えている)。
// ただし、休止用の group そのものが消えていれば、ランナーは GitHub が移した先にいるので、記録した group へ戻す。
// 記録が無くても、休止用の group にこの Mac のランナーがいれば、登録したときの group へ戻す。
func (s *Session) Restore(ctx context.Context) error {
	rec, err := Load(s.Path)
	recorded := err == nil
	if err != nil && !errors.Is(err, ErrNotPaused) {
		return err
	}
	groups, err := s.GitHub.Groups(ctx, s.Org)
	if err != nil {
		return err
	}
	if !recorded {
		if g, ok := byName(groups, GroupName); ok {
			rec.GroupID = g.ID
		}
	}
	parked := map[string]runner.Registration{}
	if byID(groups, rec.GroupID) >= 0 {
		regs, err := s.GitHub.GroupRunners(ctx, s.Org, rec.GroupID)
		if err != nil {
			return err
		}
		parked = byRunnerName(regs)
	} else if recorded {
		for _, g := range groups {
			regs, err := s.GitHub.GroupRunners(ctx, s.Org, g.ID)
			if err != nil {
				return err
			}
			for name, reg := range byRunnerName(regs) {
				if rec.find(name) >= 0 {
					parked[name] = reg
				}
			}
		}
	}
	local, err := s.Local()
	if err != nil {
		return err
	}
	for _, inst := range local {
		if _, ok := parked[strings.ToLower(inst.Name)]; ok && s.wanted(inst.Name) && rec.find(inst.Name) < 0 {
			rec.Runners = append(rec.Runners, Runner{Name: inst.Name, GroupName: inst.Group})
		}
	}

	var remaining []Runner
	var problems []error
	for _, r := range rec.Runners {
		reg, ok := parked[strings.ToLower(r.Name)]
		if !ok {
			s.Printf("%s は休止用の group にいないので、動かしません (別の group に移されたか、GitHub の登録が消えている)", r.Name)
			continue
		}
		i := byID(groups, r.GroupID)
		if r.GroupID == 0 {
			i = -1
			for j, g := range groups {
				if strings.EqualFold(g.Name, r.GroupName) {
					i = j
				}
			}
		}
		if i < 0 {
			remaining = append(remaining, r)
			problems = append(problems, fmt.Errorf("%s の元の runner group %s が無い。%s で使う group へ移してから、やり直す",
				r.Name, r.GroupName, runner.GroupSettingsURL("", s.Org, 0)))
			continue
		}
		if err := s.GitHub.MoveToGroup(ctx, s.Org, groups[i].ID, reg.ID); err != nil {
			remaining = append(remaining, r)
			problems = append(problems, fmt.Errorf("%s: %w", r.Name, err))
			continue
		}
		s.Printf("%s を runner group %s に戻しました", r.Name, groups[i].Name)
	}
	if len(problems) > 0 {
		if recorded {
			rec.Runners = remaining
			problems = append(problems, save(s.Path, rec))
		}
		return errors.Join(problems...)
	}
	if recorded {
		if err := os.Remove(s.Path); err != nil {
			return fmt.Errorf("maintenance: 休止の記録を消せない: %w", err)
		}
	}
	return nil
}

// WaitOnline は、起こし直したランナー (記録にあるもの) が、受付を止めたまま GitHub につながるのを待つ。
// 起こし直す前の接続が、少しの間 online のまま見えることがあるので、間を置いてから、続けて 2 回つながっていることを確かめる。
// GitHub の登録が消えていたランナー (Drain が元の group を見つけられなかったもの) は、待ってもつながらないので見ない。
func (s *Session) WaitOnline(ctx context.Context, timeout time.Duration) error {
	rec, err := Load(s.Path)
	if err != nil {
		return err
	}
	var names []string
	for _, r := range rec.Runners {
		if r.GroupID == 0 {
			s.Printf("%s は GitHub の登録が見つからないので、つながるのを待ちません", r.Name)
			continue
		}
		names = append(names, r.Name)
	}
	if len(names) == 0 {
		return nil
	}
	s.Printf("GitHub につながるのを待っています (%s)", strings.Join(names, ", "))
	deadline := s.Now().Add(timeout)
	for seen := 0; ; {
		if err := s.Sleep(ctx, PollInterval); err != nil {
			return err
		}
		regs, err := s.GitHub.GroupRunners(ctx, s.Org, rec.GroupID)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		parked := byRunnerName(regs)
		offline := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return parked[strings.ToLower(n)].Online() })
		if err == nil && len(offline) == 0 {
			if seen++; seen == 2 {
				return nil
			}
		} else {
			seen = 0
		}
		if !s.Now().Before(deadline) {
			if err != nil {
				return fmt.Errorf("%w (%s): %w", ErrNotOnline, strings.Join(names, ", "), err)
			}
			return fmt.Errorf("%w (%s)", ErrNotOnline, strings.Join(offline, ", "))
		}
	}
}

func byID(groups []runner.Group, id int64) int {
	for i, g := range groups {
		if g.ID == id {
			return i
		}
	}
	return -1
}

func byName(groups []runner.Group, name string) (runner.Group, bool) {
	for _, g := range groups {
		if strings.EqualFold(g.Name, name) { // GitHub は group の名前の大文字と小文字を区別しない
			return g, true
		}
	}
	return runner.Group{}, false
}

// byRunnerName は、ランナーを小文字の名前で引けるようにする。
func byRunnerName(regs []runner.Registration) map[string]runner.Registration {
	m := make(map[string]runner.Registration, len(regs))
	for _, r := range regs {
		m[strings.ToLower(r.Name)] = r
	}
	return m
}

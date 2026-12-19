package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configsync"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/jobinfo"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/maintenance"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// activityFreshFor は、API で見たランナーの一覧を「ジョブを実行していない」根拠と、hook の猶予の間の busy の根拠 (#151) に使ってよい長さ。
// 一覧は 60 秒ごと (busy を追う間は 15 秒ごと) に確かめ直される (docs/decisions/0022) ので、長いほうの 2 回ぶん。これより古ければ、様子は分からないものとする
// (状態モデルが表示に使う 10 分より短い。こちらはランナーを止める根拠なので、厳しくする)。
const activityFreshFor = 2 * time.Minute

// machineRetryInterval は、起動時にマシン側の設定を読めなかった・配線を作れなかったときに、読み直す間隔。
// トークンの取得元を作り直す間隔 (authRetryInterval) に合わせる (docs/decisions/0026)。
const machineRetryInterval = authRetryInterval

// agentClock は、配線する部品に渡す時計。ゼロ値の項目は、それぞれの部品の既定 (実時間) になる。
// テストで実時間を待たないために差し替える。
type agentClock struct {
	Now      func() time.Time
	After    func(d time.Duration) <-chan time.Time
	NewTimer func(at time.Time) (fired <-chan time.Time, stop func())
}

func (c agentClock) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c agentClock) after(d time.Duration) <-chan time.Time {
	if c.After != nil {
		return c.After(d)
	}
	return time.After(d)
}

// loadWiring は、マシン側の設定を読み、配線を作る。誤りは、どちらで止まったかと、その間どう動くかを添えた 1 文にする
// (そのままログに出す)。machine.json が無ければ、誤りは machine.ErrNotInitialized を包む。
// m は、読めたマシン側の設定 (配線を作れなかったときも入る)。
func loadWiring(deps agentDeps, model *state.Model, logger *log.Logger) (w *wiring, m machine.Machine, err error) {
	m, err = machine.Load(deps.layout.MachineFile)
	if err != nil {
		return nil, machine.Machine{}, fmt.Errorf("マシン側の設定を読めません。job hook と負荷だけを配り、%d 秒ごとに読み直します: %w", int(machineRetryInterval/time.Second), err)
	}
	if w, err = newWiring(deps, m, model, logger); err != nil {
		return nil, m, fmt.Errorf("設定の同期を始められません。job hook と負荷だけを配り、%d 秒ごとに読み直します: %w", int(machineRetryInterval/time.Second), err)
	}
	return w, m, nil
}

// retryWiring は、配線を作れるまで machineRetryInterval ごとに try を呼び直し、作れた配線を返す
// (起動時にマシン側の設定を読めなかった・配線を作れなかったときに使う。#148)。
// 同じ失敗が続く間は problems に 1 度だけ記録し、直ったらそのことも記録する。ctx が終わると ok が false で戻る。
func retryWiring(ctx context.Context, clock agentClock, try func() (*wiring, machine.Machine, error), problems *repeated) (w *wiring, m machine.Machine, ok bool) {
	for {
		select {
		case <-ctx.Done():
			return nil, machine.Machine{}, false
		case <-clock.after(machineRetryInterval):
		}
		w, m, err := try()
		problems.report(err)
		if err == nil {
			return w, m, true
		}
	}
}

// wiring は、設定の同期 (configsync)・API の補完 (jobinfo)・リコンサイル (reconcile) を、状態モデルへつなぐ
// (docs/decisions/0026)。
//
// 部品はどれも「変わったかもしれない」という 1 種類の合図しか出さないので、合図を受けたら refresh が全部を読み直して写す。
// 何が変わったかを合図から読み取らないので、合図がまとまっても、順序が入れ替わっても、写した結果は同じになる。
type wiring struct {
	machine machine.Machine
	model   *state.Model
	clock   agentClock
	logger  *log.Logger

	auth    *machineAuth
	syncer  *configsync.Syncer
	tracker *jobinfo.Tracker
	rec     *reconcile.Reconciler
	// upd は pochi 本体の更新。agentDeps.selfUpdate が無ければ nil
	upd *selfUpdater

	// 合図。Run を始める前に購読しておく (始めてから購読するまでの間の合図を取りこぼさない)
	syncChanged, jobsChanged, recChanged, modelChanged <-chan struct{}
	cancels                                            []func()

	syncProblems   *repeated
	configProblems *repeated

	// mu は下を守り、refresh を直列にする (読んでから写すまでの間に、別の refresh が新しい値を写して、古い値で上書きされないように)
	mu         sync.Mutex
	sync       *protocol.Sync
	runners    []state.RunnerConfig
	runnersSet bool
	// missing は、リコンサイルが GitHub の一覧から消えたと判断したランナー (表示では offline にする)
	missing     []string
	jobs        map[state.JobID]state.JobInfo
	apiRunners  []state.RunnerStatus
	apiRunnerAt time.Time

	// adoptMu は adopted だけを守る。リコンサイルとサーバーからも読まれるので mu とは分け、持ったまま呼ぶのは
	// configsync の Current だけにする (mu → adoptMu の順でしか取らない)
	adoptMu sync.Mutex
	adopted adoptedConfig
}

// adoptedConfig は、設定の同期が取り込んだ 1 つのリビジョンを、このマシンで使えるかどうか確かめた結果。
type adoptedConfig struct {
	// source は確かめた元の設定。同じリビジョンを確かめ直さないための目印 (リビジョンが替わるとポインタが変わる)。
	source *config.Config
	// cfg は、リコンサイルと表示に使う設定。このマシンのものでなければ nil。
	// 別の organization を指す runners[] の項目は除いてある。リコンサイルは設定が替わったことをポインタで見分けるので、
	// リビジョンにつき 1 度だけ作る。
	cfg *config.Config
	// sha と dir は、cfg のリビジョンと、展開済みのディレクトリ。
	sha, dir string
	// problem は、設定をそのままは使えない理由。nil でなければ sync.status を error にする。
	problem error
	// holdRemovals は、反映できない項目を除いたので、リコンサイルにランナーを減らす操作を保留させるか (#149)。
	// 除いた項目の分のランナーは、cfg からは「設定に無い」ものに見えるため。
	holdRemovals bool
}

// newWiring は部品を作ってつなぐ。GitHub にもマシンにも、まだ触れない (触れるのは start から)。
func newWiring(deps agentDeps, m machine.Machine, model *state.Model, logger *log.Logger) (*wiring, error) {
	layout := deps.layout
	w := &wiring{
		machine:        m,
		model:          model,
		clock:          deps.clock,
		logger:         logger,
		syncProblems:   newRepeated(logger, "設定を同期できません: ", "設定を同期できるようになりました"),
		configProblems: newRepeated(logger, "取り込んだ設定を使えません: ", "取り込んだ設定を使えるようになりました"),
		jobs:           map[state.JobID]state.JobInfo{},
	}

	keyPath := filepath.Join(layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
	authProblems := newRepeated(logger, "GitHub のトークンを取れません: ", "GitHub のトークンを取れるようになりました")
	w.auth = newMachineAuth(
		func(ctx context.Context) (ghauth.TokenSource, error) {
			tokens, _, err := machineTokens(ctx, m, keyPath, deps.apiBaseURL)
			return tokens, err
		},
		func() error {
			_, err := ghauth.LoadPrivateKey(keyPath)
			return err
		},
		w.clock.now, authProblems.report,
	)

	var err error
	w.syncer, err = configsync.New(configsync.Options{
		Owner: m.ConfigRepo.Owner, Repo: m.ConfigRepo.Name, Branch: m.ConfigRepo.Branch,
		Tokens: w.auth, Dir: layout.ConfigDir, BaseURL: deps.apiBaseURL,
		Now: deps.clock.Now, After: deps.clock.After,
		// 別のマシンの設定は取り込まない。取り込むと last-known-good に戻れなくなる (#55)
		Accept: m.CheckConfig,
	})
	if err != nil {
		return nil, err
	}
	w.tracker, err = jobinfo.New(jobinfo.Options{
		Org: m.Org, MachineID: m.ID, Tokens: w.auth, BaseURL: deps.apiBaseURL,
		Now: deps.clock.Now, After: deps.clock.After,
	})
	if err != nil {
		return nil, err
	}

	// sudoers の規則に書いたパス (pochi init・pochi service install agent が os.Executable で決めたもの) と、同じ決め方にする。
	// パスが空のままだと、sudo を使う操作 (ランナーの導入と削除・LaunchDaemon) を断り、リコンサイルの失敗として状態に出る
	var bin string
	if deps.runners == nil || deps.services == nil || deps.selfUpdate != nil {
		executable := deps.executable
		if executable == nil {
			executable = os.Executable
		}
		if bin, err = executable(); err != nil {
			logger.Printf("自分の場所が分からないので、ランナーと LaunchDaemon を操作できません: %v", err)
		}
	}
	var runners reconcile.Runners
	if deps.runners != nil {
		runners = deps.runners(w.auth)
	} else {
		// ランナーのディレクトリを触る操作は、ランナーのユーザーとして sudo で行う (docs/decisions/0036)
		// 選んだ道具は、新しいランナーを登録する前の確認で起動を確かめる (docs/decisions/0044)
		runners = &runner.Manager{
			Layout: layout, Tokens: w.auth, APIBaseURL: deps.apiBaseURL,
			AsRunner: &reconcile.SudoRunnerUser{RunnerUser: layout.RunnerUser, Pochi: bin},
			Tools:    m.Tools,
		}
	}
	services := deps.services
	if services == nil {
		services = &reconcile.SudoServices{
			Manager: &service.Manager{Layout: layout, Cmd: service.ExecCommander{}},
			Pochi:   bin,
		}
	}
	w.rec, err = reconcile.New(reconcile.Options{
		Config:       w.reconcileConfig,
		Runners:      runners,
		Services:     services,
		Activity:     w.activity,
		Listing:      w.listing,
		HoldRemovals: w.holdRemovals,
		Paused: anyOf(
			pausedBy(layout.MaintenanceFile, newRepeated(logger, "", "休止の記録を読めるようになりました")),
			// setup がランナーを入れ直している間 (docs/decisions/0314)。受付を止めた枠を起こし直したり外したりしない
			pausedBy(layout.ReloadFile, newRepeated(logger, "", "入れ直しの記録を読めるようになりました"))),
		ListingFreshFor: activityFreshFor,
		Now:             deps.clock.Now,
		NewTimer:        deps.clock.NewTimer,
		Logf:            logger.Printf,
	})
	if err != nil {
		return nil, err
	}

	if deps.selfUpdate != nil {
		// 更新の要求も、sudoers の規則に書いたパスで行う
		w.upd = newSelfUpdater(deps.selfUpdate, bin, func() *config.Config { return w.adopt().cfg }, model, deps.clock, logger)
	}

	subscribe := func(sub func() (<-chan struct{}, func())) <-chan struct{} {
		ch, cancel := sub()
		w.cancels = append(w.cancels, cancel)
		return ch
	}
	w.syncChanged = subscribe(w.syncer.Subscribe)
	w.jobsChanged = subscribe(w.tracker.Subscribe)
	w.recChanged = subscribe(w.rec.Subscribe)
	w.modelChanged = subscribe(model.Subscribe)

	// 保存済みの last-known-good があれば、GitHub に届く前からそれを配る
	w.refresh()
	return w, nil
}

// start は、部品の定期実行と、合図を受けて写すゴルーチンを run で起こす。どれも ctx が終わると戻る。
func (w *wiring) start(ctx context.Context, run func(func())) {
	// ここからは API でランナーの一覧を見るので、まだ確かめていないランナーを idle (確かめた空き) に見せない
	w.model.WatchRunners()
	run(func() { _ = w.syncer.Run(ctx) })
	run(func() { _ = w.tracker.Run(ctx) })
	run(func() { _ = w.rec.Run(ctx) })
	if w.upd != nil {
		run(func() { w.upd.run(ctx) })
	}
	run(func() {
		defer func() {
			for _, cancel := range w.cancels {
				cancel()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.syncChanged:
				w.refresh()
				w.rec.Trigger()
			case <-w.jobsChanged:
				w.refresh()
				w.rec.Trigger()
			case <-w.recChanged:
				w.refresh()
			case <-w.auth.changed:
				w.refresh()
			case <-w.modelChanged:
				// 状態モデルからは写すものが無い。待っていたランナーが空いたかもしれないことだけを伝える
				w.rec.Trigger()
			}
		}
	})
}

// observe は hook のイベントを API の補完へ渡す。状態モデルへ反映したあとで呼ぶ
// (補完の結果は、状態モデルが覚えているジョブにだけ付けられる)。
func (w *wiring) observe(events []jobhook.Event) {
	if len(events) > 0 {
		w.tracker.Observe(events...)
	}
}

// displayDir は、いま配る display/ のディレクトリを返す。使える設定が無ければ空。
func (w *wiring) displayDir() string {
	a := w.adopt()
	if a.cfg == nil {
		return ""
	}
	return filepath.Join(a.dir, config.DisplayDir)
}

// reconcileConfig は reconcile.Options.Config に渡す。使える設定が無い間は ok が false で、リコンサイルは何もしない。
func (w *wiring) reconcileConfig() (*config.Config, bool) {
	a := w.adopt()
	return a.cfg, a.cfg != nil
}

// activity は reconcile.Options.Activity に渡す (docs/decisions/0024 の「ジョブを実行中かどうか」)。
//
// snapshot で busy なら Busy。activityFreshFor 以内に確かめた API の一覧で busy なら、これも Busy。
// どちらでもなければ、API の一覧を確かめられている間だけ Idle、確かめられていなければ Unknown。
// snapshot の idle をそのまま渡さないのは、状態モデルが「API でまだ見ていないランナー」も idle と出すため
// (表示にはそれでよいが、実行中のジョブを止めてよい根拠にはならない)。
//
// API の一覧を snapshot と別に見るのは、状態モデルが最後の hook から猶予 (60 秒) の間に確かめた API の busy を、
// 表示のために隠すため (docs/decisions/0023)。終了の hook の直後に次のジョブを受け取ったランナーは、表示では idle のままになる。
// 前のジョブの busy が遅れて残っているだけなら、次に一覧を確かめて idle になるまで (最長で 1 周期) 消すのを待つだけで済む (#151)。
func (w *wiring) activity(name string) reconcile.Activity {
	for _, r := range w.model.Snapshot().Runners {
		if r.Name == name && r.Status == protocol.RunnerBusy {
			return reconcile.ActivityBusy
		}
	}
	runners, checkedAt := w.tracker.Runners()
	if checkedAt.IsZero() || w.clock.now().Sub(checkedAt) > activityFreshFor {
		return reconcile.ActivityUnknown
	}
	// 一覧に無い (登録が消えた) ランナーはジョブを受け取らないので、ここでは Busy にしない
	for _, r := range runners {
		if r.Name == name && r.State == jobinfo.RunnerBusy {
			return reconcile.ActivityBusy
		}
	}
	return reconcile.ActivityIdle
}

// holdRemovals は reconcile.Options.HoldRemovals に渡す。cfg (reconcileConfig が返したもの) から
// 別の organization を指す項目を除いてあれば true (docs/decisions/0026・#149)。
//
// 決めるのは、いま有効なリビジョン (last-known-good) から毎回なので、エージェントを起こし直しても同じになり、
// 誤記を直したリビジョンを取り込めば次の周期で外れる。cfg が、いま有効なリビジョンのものでない (読む間に替わった) ときは、
// 保留する側に倒す。設定が替わったので、リコンサイルはすぐ次の周期を回して決め直す。
func (w *wiring) holdRemovals(cfg *config.Config) bool {
	a := w.adopt()
	return a.cfg != cfg || a.holdRemovals
}

// pausedBy は reconcile.Options.Paused に渡す関数を返す。休止の記録 path があるかで決める (docs/decisions/0060)。
// 読めないときも休止中として扱い、理由を problems に残す。
func pausedBy(path string, problems *repeated) func() bool {
	return func() bool {
		active, err := maintenance.Active(path)
		if err != nil {
			err = fmt.Errorf("%w。休止中として扱い、ランナーを変えません", err)
		}
		problems.report(err)
		return active
	}
}

// anyOf は、checks のどれかが true なら true を返す関数を返す。読めない記録を残せるよう、どれも必ず呼ぶ。
func anyOf(checks ...func() bool) func() bool {
	return func() bool {
		found := false
		for _, check := range checks {
			found = check() || found
		}
		return found
	}
}

// listing は reconcile.Options.Listing に渡す。GitHub の一覧のうち、最後まで読めたものだけを渡す
// (一覧に無いことを、登録が消えた根拠にするため。docs/decisions/0035)。
func (w *wiring) listing() reconcile.Listing {
	names, checkedAt := w.tracker.Listed()
	return reconcile.Listing{Org: w.machine.Org, MachineID: w.machine.ID, Names: names, CheckedAt: checkedAt}
}

// adopt は、設定の同期がいま有効にしているリビジョンを、このマシンで使える形にして返す。
// 同じリビジョンは 1 度しか確かめない。別のマシンの設定は、configsync が取り込む前に弾いている (Options.Accept)。
func (w *wiring) adopt() adoptedConfig {
	w.adoptMu.Lock()
	defer w.adoptMu.Unlock()
	rev, ok := w.syncer.Current()
	if !ok {
		w.adopted = adoptedConfig{}
		return w.adopted
	}
	if w.adopted.source == rev.Config {
		return w.adopted
	}
	a := adoptedConfig{source: rev.Config, cfg: rev.Config, sha: rev.SHA, dir: rev.Dir}
	if own, foreign := ownRunners(rev.Config, w.machine.Org); len(foreign) > 0 {
		a.cfg, a.holdRemovals = own, true
		a.problem = fmt.Errorf("%s の %s が organization %s を指していない (このマシンが登録できるのは %s だけ。その項目は反映せず、直るまでランナーを減らす操作を保留する)",
			config.FileName, strings.Join(foreign, "・"), w.machine.Org, w.machine.Org)
	}
	w.adopted = a
	return a
}

// ownRunners は、cfg の runners[] から、organization org を指す項目だけを残した設定を返す。
// foreign には、除いた項目 (runners[1].scope のような項目のパス) が入る。除くものが無ければ cfg をそのまま返す。
//
// ランナーの登録に使うトークンは organization 1 つ分 (machine.json の org) なので、ほかの organization へは登録できない
// (docs/decisions/0026)。GitHub は organization の名前の大文字と小文字を区別しない。
func ownRunners(cfg *config.Config, org string) (own *config.Config, foreign []string) {
	var keep []config.Runner
	for i, r := range cfg.Runners {
		if got, ok := r.Scope.Org(); ok && strings.EqualFold(got, org) {
			keep = append(keep, r)
			continue
		}
		foreign = append(foreign, fmt.Sprintf("runners[%d].scope (%s)", i, r.Scope))
	}
	if len(foreign) == 0 {
		return cfg, nil
	}
	c := *cfg
	c.Runners = keep
	return &c, foreign
}

// refresh は、部品のいまの値を読み直して状態モデルへ写す。合図を受けたときと、周期ごとに呼ぶ。
// 前に写した値と同じものは写さない (状態モデルに、変わっていないのに合図を出させない)。
//
// リコンサイルの状況は 1 回だけ読み、sync.status とランナーの一覧の両方をそこから写す。別々に読むと、その間に
// 1 周が終わったとき、終わる前の sync.status (ok や syncing) と、終わったあとの一覧 (消えたランナーの offline) が
// 1 つの snapshot に混ざる。
func (w *wiring) refresh() {
	w.mu.Lock()
	defer w.mu.Unlock()
	rec := w.rec.Status()
	w.refreshSync(rec)
	w.refreshRunners(rec)
	w.refreshJobs()
}

// refreshSync は、マシンの名前と sync を写す。rec はリコンサイルの状況。mu を持って呼ぶ。
func (w *wiring) refreshSync(rec reconcile.Status) {
	st := w.syncer.Status()
	a := w.adopt()
	w.configProblems.report(a.problem)
	switch {
	case st.Failure != nil:
		w.syncProblems.report(st.Failure)
	case st.Temporary != nil:
		w.syncProblems.report(st.Temporary)
	default:
		w.syncProblems.report(nil)
	}

	if a.cfg != nil {
		w.model.SetMachine(a.cfg.ID, a.cfg.DisplayName)
	} else {
		// 設定をまだ使えない間も、マシン ID はマシン側の設定から分かる
		w.model.SetMachine(w.machine.ID, "")
	}

	// sync.status の決め方 (docs/decisions/0026): 人が直すまで進まないものを先に見て、どれでもなければリコンサイルの状況
	next := protocol.Sync{Status: protocol.SyncStatus(rec.State)}
	switch {
	case w.auth.Blocked(), st.State == configsync.StateError, a.problem != nil:
		next.Status = protocol.SyncError
	case st.State == configsync.StateSyncing:
		next.Status = protocol.SyncSyncing
	}
	if a.cfg != nil {
		next.Revision = &a.sha
	}
	if !st.CheckedAt.IsZero() {
		at := st.CheckedAt.UTC().Truncate(time.Second)
		next.CheckedAt = &at
	}
	if w.sync != nil && sameSync(*w.sync, next) {
		return
	}
	w.sync = &next
	w.model.SetSync(next)
}

func sameSync(a, b protocol.Sync) bool {
	if a.Status != b.Status || (a.Revision == nil) != (b.Revision == nil) || (a.CheckedAt == nil) != (b.CheckedAt == nil) {
		return false
	}
	if a.Revision != nil && *a.Revision != *b.Revision {
		return false
	}
	return a.CheckedAt == nil || a.CheckedAt.Equal(*b.CheckedAt)
}

// refreshRunners は、リコンサイルが読んだ実際のランナー (st) を、snapshot に並べるランナーとして写す。mu を持って呼ぶ。
func (w *wiring) refreshRunners(st reconcile.Status) {
	if st.ObservedAt.IsZero() {
		// まだ 1 度も読めていない。空の一覧を写すと、hook で見えているランナーまで消してしまう
		return
	}
	runners := make([]state.RunnerConfig, 0, len(st.Runners))
	var missing []string
	for _, r := range st.Runners {
		runners = append(runners, state.RunnerConfig{Name: r.Name, Scope: string(r.Scope)})
		if r.Missing {
			missing = append(missing, r.Name)
		}
	}
	w.missing = missing
	if w.runnersSet && slices.Equal(runners, w.runners) {
		return
	}
	w.runners, w.runnersSet = runners, true
	w.model.SetRunners(runners)
}

// refreshJobs は、API で補ったジョブの情報と、API で見たランナーの状態を写す。mu を持って呼ぶ。
func (w *wiring) refreshJobs() {
	jobs := w.tracker.Jobs()
	applied := make(map[state.JobID]state.JobInfo, len(jobs))
	for _, j := range jobs {
		if j.HookStartedAt.IsZero() || (j.Name == "" && j.URL == "" && j.Conclusion == "") {
			// 開始を見ていないジョブは状態モデルも覚えていない。何も分かっていないジョブには写すものが無い
			continue
		}
		info := state.JobInfo{
			ID:         state.JobID{Runner: j.Runner, RunID: j.RunID, RunAttempt: j.RunAttempt, StartedAt: j.HookStartedAt},
			Name:       j.Name,
			URL:        j.URL,
			Conclusion: protocol.Conclusion(j.Conclusion),
		}
		applied[info.ID] = info
		if w.jobs[info.ID] != info {
			w.model.ApplyJobInfo(info)
		}
	}
	// 補完の側が忘れたジョブは、こちらでも忘れる
	w.jobs = applied

	// 一覧の中身が同じでも、確かめた時刻が進んだら写し直す (状態モデルは、古くなった一覧を使わなくなるため)
	checkedAt, statuses := w.apiStatuses()
	if checkedAt.IsZero() || (checkedAt.Equal(w.apiRunnerAt) && slices.Equal(statuses, w.apiRunners)) {
		return
	}
	w.apiRunners, w.apiRunnerAt = statuses, checkedAt
	w.model.ApplyRunners(checkedAt, statuses)
}

// apiStatuses は、API で見たランナーの状態を、状態モデルに渡す形にする。mu を持って呼ぶ (w.missing を読む)。
//
// リコンサイルが「GitHub の一覧から消えた」と判断したランナー (reconcile.Runner.Missing) を offline として足す。
// 一覧に無いのでジョブを受けられず、idle (ジョブ待ち) には見せない (docs/decisions/0035)。作り直すまでの間と、
// 作り直せないとき (ジョブの終わりを待つ・管理者の操作を待つ・登録に失敗し続ける) に効く。
// 一覧に無いだけでは足さない: 登録した直後は、次に一覧を確かめるまで載っていないので、足すたびに offline がちらつく。
func (w *wiring) apiStatuses() (checkedAt time.Time, statuses []state.RunnerStatus) {
	runners, checkedAt := w.tracker.Runners()
	statuses = make([]state.RunnerStatus, 0, len(runners)+len(w.missing))
	for _, r := range runners {
		statuses = append(statuses, state.RunnerStatus{Name: r.Name, Status: protocol.RunnerStatus(r.State)})
	}
	for _, name := range w.missing {
		statuses = append(statuses, state.RunnerStatus{Name: name, Status: protocol.RunnerOffline})
	}
	return checkedAt, statuses
}

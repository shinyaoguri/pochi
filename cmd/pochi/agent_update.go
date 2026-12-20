package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/reconcile"
	"github.com/shinyaoguri/pochi/internal/selfupdate"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// 設定リポジトリから pochi 本体を更新する仕組みのエージェントの側 (docs/decisions/0045)。
// 判断は selfupdate.Decide (純粋な関数) が行い、ここは値を集めて渡し、要求を sudo の 1 コマンドで root へ渡すだけ。

const (
	// updateTick は、要求するかを決め直す間隔。
	updateTick = time.Minute
	// updateLatestEvery は、latest の定期照会の間隔。更新を要求する周期にも照会する。
	// updateLatestRetry は、調べられなかったときに調べ直すまでの長さ。
	updateLatestEvery = 6 * time.Hour
	updateLatestRetry = 30 * time.Minute
	// updateRequestRetry は、要求 (sudo) に失敗したあと、要求し直すまでの長さ。
	updateRequestRetry = 30 * time.Minute
)

// selfUpdateDeps は、エージェントが pochi 本体の更新でマシンと GitHub に触るところ。
type selfUpdateDeps struct {
	// current は、動いている pochi の版 (先頭の v は付けない)。
	current string
	// latest は GitHub Releases の最新の版 (先頭の v は付けない) を調べる。
	latest func(ctx context.Context) (string, error)
	// request は、bin (sudoers の規則に書いたパス) の `update start v<version>` を root として起こす。
	request func(ctx context.Context, bin, version string) error
	// result と pending は、更新ジョブの最後の結果と、最後の要求を読む。無ければ nil で誤りも nil。
	result  func() (*selfupdate.Result, error)
	pending func() (*selfupdate.Request, error)
}

// agentSelfUpdate は、実物の selfUpdateDeps を返す。macOS でなければ nil (更新を扱わない。snapshot の agent.update は null)。
func agentSelfUpdate(goos, current string, layout service.Layout) *selfUpdateDeps {
	if goos != "darwin" {
		return nil
	}
	client := &dist.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
	return &selfUpdateDeps{
		current: current,
		latest: func(ctx context.Context) (string, error) {
			rel, err := client.Latest(ctx)
			return rel.Version, err
		},
		request: func(ctx context.Context, bin, version string) error {
			return sudoUpdateStart(ctx, service.ExecCommander{}, reconcile.DefaultSudoPath, bin, version)
		},
		result: func() (*selfupdate.Result, error) {
			res, ok, err := selfupdate.ReadResult(layout.UpdateResultPath())
			if !ok || err != nil {
				return nil, err
			}
			return &res, nil
		},
		pending: func() (*selfupdate.Request, error) {
			req, err := selfupdate.ReadRequest(layout.UpdateRequestPath())
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			return &req, nil
		},
	}
}

// sudoUpdateStart は、sudoers がエージェントのユーザーに許した規則で `pochi update start v<版>` を root として実行する。
// reconcile.SudoServices と同じく、許されているかを `sudo -n -l` で先に確かめ、断られたのか失敗したのかを見分ける。
func sudoUpdateStart(ctx context.Context, cmd service.Commander, sudo, bin, version string) error {
	if !filepath.IsAbs(bin) || filepath.Clean(bin) != bin {
		return fmt.Errorf("pochi のパス %q が正規化済みの絶対パスでない", bin)
	}
	if !dist.IsRelease(version) {
		return fmt.Errorf("版 %q は要求できない", version)
	}
	command := []string{bin, "update", "start", "v" + version}
	if _, err := cmd.Run(ctx, append([]string{sudo, "-n", "-l"}, command...)); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("sudo が `%s` を許していない (この Mac で sudo pochi setup をやり直してください): %w", service.Quote(command), err)
	}
	if _, err := cmd.Run(ctx, append([]string{sudo, "-n"}, command...)); err != nil {
		return fmt.Errorf("`%s` に失敗: %w", service.Quote(command), err)
	}
	return nil
}

// selfUpdater は、updateTick ごとに要求するかを決め、結果を snapshot の agent.update へ写す。
type selfUpdater struct {
	deps    *selfUpdateDeps
	bin     string
	current string
	config  func() *config.Config
	// busy は、ジョブを実行中のランナーがあるか (状態モデルの snapshot で見る)
	busy   func() bool
	model  *state.Model
	clock  agentClock
	logger *log.Logger

	latestProblems, requestProblems, fileProblems *repeated

	latest       string
	latestNext   time.Time
	requestRetry time.Time
	lastWhy      string
}

func newSelfUpdater(deps *selfUpdateDeps, bin string, cfg func() *config.Config, model *state.Model, clock agentClock, logger *log.Logger) *selfUpdater {
	return &selfUpdater{
		deps: deps, bin: bin, current: deps.current, config: cfg, model: model, clock: clock, logger: logger,
		busy:            func() bool { return len(busyRunnerNames(ptrTo(model.Snapshot()))) > 0 },
		latestProblems:  newRepeated(logger, "pochi の最新の版を調べられません: ", "pochi の最新の版を調べられるようになりました"),
		requestProblems: newRepeated(logger, "pochi の更新を要求できません: ", "pochi の更新を要求できるようになりました"),
		fileProblems:    newRepeated(logger, "pochi の更新の結果を読めません: ", "pochi の更新の結果を読めるようになりました"),
	}
}

// run は、ctx が終わるまで updateTick ごとに tick を呼ぶ。
func (u *selfUpdater) run(ctx context.Context) {
	for {
		u.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-u.clock.after(updateTick):
		}
	}
}

// tick は 1 回分の判断と要求を行う。
func (u *selfUpdater) tick(ctx context.Context) {
	now := u.clock.now()
	var want config.Update
	if cfg := u.config(); cfg != nil {
		// 設定の同期が error でも、last-known-good の設定で決める (壊れた設定の PR が更新を止めない)
		want = cfg.Update
	}
	in := selfupdate.Input{Now: now, Current: u.current, Mode: selfupdate.ModeManual}
	if v, ok := want.Pinned(); ok {
		in.Mode, in.Pinned = selfupdate.ModePinned, v
	} else if want.Latest() {
		in.Mode, in.Latest = selfupdate.ModeLatest, u.latest
	}
	in.Busy = u.busy()

	res, resErr := u.deps.result()
	req, reqErr := u.deps.pending()
	u.fileProblems.report(errors.Join(resErr, reqErr))
	in.Result, in.Request = res, req
	if now.Before(u.requestRetry) {
		// 失敗した要求のファイルだけで「更新中」に戻さない。遅れて届いた結果は使う。
		in.Request = nil
	}

	d := selfupdate.Decide(in)
	filesOK := resErr == nil && reqErr == nil
	// 待っている間に latest から外れた版を要求しない。定期照会と再要求が重なっても照会は 1 回。
	ready := d.Request && filesOK && !now.Before(u.requestRetry)
	if in.Mode == selfupdate.ModeLatest && (ready || !now.Before(u.latestNext)) {
		v, err := u.deps.latest(ctx)
		if ctx.Err() != nil {
			return
		}
		u.latestProblems.report(err)
		if err == nil {
			u.latest, u.latestNext = v, now.Add(updateLatestEvery)
		} else {
			// 古い候補を捨て、照会が回復するまでは要求も再照会の前倒しもしない。
			u.latest, u.latestNext = "", now.Add(updateLatestRetry)
		}
		in.Latest = u.latest
		d = selfupdate.Decide(in)
	}
	if !filesOK && in.Mode != selfupdate.ModeManual {
		// 前の結果が分からないまま要求すると、やり直さない失敗を繰り返しかねない
		d = selfupdate.Decision{Target: d.Target, Status: selfupdate.StatusUnknown, Why: "更新の結果を読めない"}
	}
	if d.Request {
		if now.Before(u.requestRetry) {
			d.Status, d.Request, d.Why = selfupdate.StatusWaiting, false, "要求に失敗したので、待ち時間が過ぎるのを待っている"
		} else {
			err := u.deps.request(ctx, u.bin, d.Target)
			if ctx.Err() != nil {
				return
			}
			u.requestProblems.report(err)
			if err != nil {
				u.requestRetry = now.Add(updateRequestRetry)
				d.Status, d.Why = selfupdate.StatusWaiting, "要求に失敗した"
			} else {
				u.logger.Printf("pochi を v%s へ更新するよう要求しました (いまは %s)", d.Target, displayVersion(u.current))
			}
		}
	}
	// 様子が変わったときだけ記録する (待っている間、毎分は書かない)
	if why := d.Target + "\x00" + d.Why; why != u.lastWhy {
		u.lastWhy = why
		if d.Target != "" && !d.Request && d.Status != selfupdate.StatusIdle {
			u.logger.Printf("pochi の更新 (v%s): %s", d.Target, d.Why)
		}
	}
	u.model.SetUpdate(updateSnapshot(in.Mode, d, res))
}

// updateSnapshot は、判断と最後の結果を snapshot の agent.update の形にする。detail は載せない。
func updateSnapshot(mode selfupdate.Mode, d selfupdate.Decision, res *selfupdate.Result) *protocol.Update {
	u := &protocol.Update{Mode: protocol.UpdateMode(mode), Status: protocol.UpdateStatus(d.Status)}
	if d.Target != "" {
		u.Target = &d.Target
	}
	if res != nil {
		last := &protocol.UpdateResult{Target: res.Target, Outcome: string(res.Outcome), At: res.FinishedAt}
		if last.At.IsZero() {
			last.At = res.StartedAt
		}
		if res.Reason != "" {
			reason := string(res.Reason)
			last.Reason = &reason
		}
		u.Last = last
	}
	return u
}

func ptrTo[T any](v T) *T { return &v }

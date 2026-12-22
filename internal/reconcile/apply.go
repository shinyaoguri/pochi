package reconcile

import (
	"context"
	"errors"
	"strings"

	"github.com/shinyaoguri/pochi/internal/runner"
)

// apply は actions を順に実行し、失敗を返す。actual は actions を決めたときのランナー。
//
// 1 つの失敗でほかのランナーの操作は止めない (ランナーは 1 つずつ別のディレクトリ・別の登録で、互いに依存しない)。
// 例外は 3 つ。
//
//   - 作り直しで、消せなかったランナーの代わりは作らない (数を増やさない)
//   - 途中で休止が始まったら (Options.Paused)、残りは実行しない
//   - ある organization への登録が失敗したら、その周期では同じ organization への登録をもう試さない。
//     権限の不足や runner group の間違いは、残りも同じ理由で失敗する。1 回ごとに配布物の展開と
//     GitHub API の呼び出しが要るので、count の数だけ繰り返さない。作り直しも、消す前に飛ばす
//     (代わりを作れないと分かっているのに、動いているランナーを減らさない)
//
// 途中で止まっても、何も覚えておく必要は無い。済んだ操作は次の周期の Plan に現れず、済まなかった操作はもう一度現れる。
func (r *Reconciler) apply(ctx context.Context, actions []Action, actual []Runner) []Failure {
	dirs := map[string]string{}
	for _, a := range actual {
		dirs[a.Name] = a.Dir
	}
	var failures []Failure
	fail := func(f *Failure) bool {
		if f != nil {
			failures = append(failures, *f)
		}
		return f != nil
	}
	// refused は、この周期で登録に失敗した organization (scope を小文字にしたもの)
	refused := map[string]bool{}
	add := func(spec runner.Spec) {
		if r.opts.Paused() {
			return // 作り直しで消している間に、休止が始まった
		}
		if f := r.add(ctx, spec); fail(f) && f.Step == StepRegister {
			refused[strings.ToLower(string(spec.Scope))] = true
		}
	}

	for _, a := range actions {
		if ctx.Err() != nil || r.opts.Paused() {
			break
		}
		switch a.Kind {
		case KindStart:
			fail(r.install(ctx, a.Name, dirs[a.Name]))
		case KindRemove:
			_, f := r.remove(ctx, a.Name, a.Reason)
			fail(f)
		case KindReplace:
			if refused[strings.ToLower(string(a.Spec.Scope))] {
				continue
			}
			if removed, f := r.remove(ctx, a.Name, a.Reason); !fail(f) && removed {
				add(*a.Spec)
			}
		case KindAdd:
			if refused[strings.ToLower(string(a.Spec.Scope))] {
				continue
			}
			add(*a.Spec)
		case KindWait, KindHold:
			// ジョブが終わるまで (KindHold は設定が直るまで) 触らない
		}
	}
	return failures
}

// add は、ランナーを登録してから LaunchDaemon を登録する。
//
// LaunchDaemon を登録できなくても、済んだ登録は取り消さない。ランナーは GitHub に offline で並び、
// 次の周期の Plan が KindStart を返すので、LaunchDaemon を登録できるようになれば (人が実行すれば) そのまま動き出す。
func (r *Reconciler) add(ctx context.Context, spec runner.Spec) *Failure {
	inst, err := r.opts.Runners.Add(ctx, spec)
	if err != nil {
		return &Failure{Step: StepRegister, Message: err.Error()}
	}
	r.history[inst.Name] = listingHistory{registeredAt: r.opts.Now()}
	r.opts.Logf("ランナー %s を登録しました (%s・group %s)", inst.Name, inst.Scope, inst.Group)
	if r.opts.Paused() {
		// 登録している間に休止が始まった。起動しなければジョブは来ない。再開したあとの周期が KindStart で起こす
		r.opts.Logf("保守のための休止中なので、ランナー %s は起動しません", inst.Name)
		return nil
	}
	return r.install(ctx, inst.Name, inst.Dir)
}

// install は、name のランナーを LaunchDaemon として登録する。
func (r *Reconciler) install(ctx context.Context, name, dir string) *Failure {
	if err := r.opts.Services.Install(ctx, name, dir); err != nil {
		return serviceFailure(StepServiceInstall, name, err)
	}
	r.opts.Logf("ランナー %s の LaunchDaemon を登録しました", name)
	return nil
}

// remove は、name のランナーの LaunchDaemon を外してから、登録を解除して消す。消したら removed が true。
//
// 消す直前に、LaunchDaemon とジョブの様子を読み直す。操作を決めてからここまでに、別のランナーの登録で
// 数分たっていることがあり、その間に受け取ったジョブを止めないため。ジョブを実行中になっていたら何もせずに戻る
// (失敗ではない。次の周期の Plan が KindWait にする)。それでも、読み直してから launchd が止めるまでの間に
// ジョブを受け取ることはありうる (docs/decisions/0024 の「影響」)。起動していない (ServiceNotStarted) ランナーは
// ジョブを走らせていないので、Activity を待たずに外す (plist は残さない)。
//
// LaunchDaemon が登録されたままのランナーは消さない。動いたまま消すと、launchd が無くなったディレクトリの
// run.sh を起こし続ける (docs/decisions/0020)。Uninstall が成功を返しても、登録が残っていれば消さない。
func (r *Reconciler) remove(ctx context.Context, name string, reason Reason) (removed bool, failure *Failure) {
	service, err := r.opts.Services.State(ctx, name)
	if err != nil {
		return false, &Failure{Step: StepObserve, Name: name, Message: err.Error()}
	}
	if service.installed() {
		if service != ServiceNotStarted {
			if activity := r.opts.Activity(name); activity != ActivityIdle {
				r.opts.Logf("ランナー %s は消さずに待ちます (%s)", name, activity)
				return false, nil
			}
		}
		if err := r.opts.Services.Uninstall(ctx, name); err != nil {
			return false, serviceFailure(StepServiceUninstall, name, err)
		}
		if service, err = r.opts.Services.State(ctx, name); err != nil {
			return false, &Failure{Step: StepObserve, Name: name, Message: err.Error()}
		}
		if service.installed() {
			return false, &Failure{Step: StepServiceUninstall, Name: name,
				Message: "LaunchDaemon を外したはずなのに、まだ登録されている"}
		}
		r.opts.Logf("ランナー %s の LaunchDaemon を外しました", name)
	}
	if reason == ReasonMissing {
		// GitHub の側に登録が無いので、解除せずに手元だけ片付ける (config.sh remove は消す相手が無くて失敗しうる)
		err = r.opts.Runners.Forget(name)
	} else {
		err = r.opts.Runners.Remove(ctx, name)
	}
	if err != nil {
		return false, &Failure{Step: StepUnregister, Name: name, Message: err.Error()}
	}
	// 同じ名前で作り直したランナーを、作り直す前の一覧で「また消えた」と数えない
	delete(r.history, name)
	r.opts.Logf("ランナー %s を削除しました (%s)", name, reason)
	return true, nil
}

func serviceFailure(step Step, name string, err error) *Failure {
	return &Failure{Step: step, Name: name, Message: err.Error(), NeedsAdmin: errors.Is(err, ErrNeedsAdmin)}
}

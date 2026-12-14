package reconcile

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/runner"
)

// Activity は、ランナーがジョブを実行しているかどうか。呼ぶ側 (pochi agent) が決めて渡す。
// ゼロ値は「分からない」で、分からないランナーは止めない。
type Activity int

const (
	// ActivityUnknown は、実行中かどうかをまだ確かめられていない。止めずに待つ。
	ActivityUnknown Activity = iota
	// ActivityIdle は、ジョブを実行していないと確かめられた (GitHub に接続していない場合も含む)。
	ActivityIdle
	// ActivityBusy は、ジョブを実行している。
	ActivityBusy
)

// String は記録に出す名前を返す。
func (a Activity) String() string {
	switch a {
	case ActivityIdle:
		return "idle"
	case ActivityBusy:
		return "busy"
	default:
		return "unknown"
	}
}

// Runner は、いまこのマシンにある pochi のランナー 1 つ (印のあるディレクトリ 1 つ) と、その様子。
type Runner struct {
	// Instance は印に書いてある、登録したときの値。
	runner.Instance
	// Service は LaunchDaemon の様子。`pochi service stop` で止めてあるもの (ServiceStopped) は、
	// 止めた人の意図を残すので起こし直さない。起動していないもの (ServiceNotStarted) は起こし直す。
	Service ServiceState
	// Activity はジョブを実行しているかどうか。
	Activity Activity
	// Missing は、印では登録済みなのに、GitHub の organization のランナーの一覧から消えたと確かめられた
	// (14 日つながらなかったランナーの登録を GitHub が消した、など。docs/decisions/0035)。
	// 決めるのは Reconciler (一覧を続けて見えなかった時間で決める)。Plan はこの値を受けるだけ。
	Missing bool
}

// removable は、いま止めて消してよいかを返す。
// LaunchDaemon が登録されていないもの・起動していないものはプロセスが動いていないので、Activity を見ずに消してよい。
// 止めてあるもの (ServiceStopped) は、これまでどおり idle と確かめてから消す。
func (r Runner) removable() bool {
	switch r.Service {
	case ServiceNotInstalled, ServiceNotStarted:
		return true
	}
	return r.Activity == ActivityIdle
}

// needsStart は、LaunchDaemon を登録して起動する (KindStart) 必要があるかを返す。
func (r Runner) needsStart() bool {
	return r.Service == ServiceNotInstalled || r.Service == ServiceNotStarted
}

// Kind は操作の種類。
type Kind string

const (
	// KindStart は、ランナーはあるのに LaunchDaemon が登録されていない (か、起動していない) ので、登録して起動する。
	// GitHub への登録はし直さない (Services.Install だけを呼ぶ)。
	KindStart Kind = "start"
	// KindRemove は、LaunchDaemon を外してから、ランナーの登録を解除して消す。
	KindRemove Kind = "remove"
	// KindReplace は作り直し。Name のランナーを KindRemove と同じ手順で消してから、空いた枠に Spec のランナーを作る。
	// 消せなかったときは作らない (このマシンで動くランナーの数を、設定の合計より増やさない)。
	KindReplace Kind = "replace"
	// KindAdd は、Spec のランナーを登録してから、LaunchDaemon を登録して起動する。
	KindAdd Kind = "add"
	// KindWait は、Name のランナーを消したいが、ジョブを実行中 (か、様子が分からない) なので待つ。この周期では何もしない。
	KindWait Kind = "wait"
	// KindHold は、Name のランナーを消したい (設定に合わない・count を超えた) が、設定に反映できない項目があるので、
	// 設定が直るまで消さずに残す (Options.HoldRemovals。#149)。この周期では何もしない。
	// 作り直し (KindReplace) を置き換えたものは、Spec に埋めるはずだった枠の指定を残す。代わりは作らない。
	KindHold Kind = "hold"
)

// Reason は、ランナーを消す理由。
type Reason string

const (
	// ReasonUnlisted は、設定のどの項目とも合わない (項目が消された、scope・group・labels・マシン ID が変わった)。
	ReasonUnlisted Reason = "unlisted"
	// ReasonSurplus は、合う項目はあるが count より多い。
	ReasonSurplus Reason = "surplus"
	// ReasonIncomplete は、登録の途中で止まった作りかけ (印の registered が false)。
	ReasonIncomplete Reason = "incomplete"
	// ReasonMissing は、GitHub の側で登録が消えた (Runner.Missing)。ジョブを受けられないので、消して同じ枠に作り直す。
	// GitHub には解除する登録が無いので、実行する側は登録の解除を飛ばして手元だけを片付ける (Runners.Forget)。
	ReasonMissing Reason = "missing"
)

// Action は、設定どおりに揃えるための操作 1 つ。
type Action struct {
	Kind Kind
	// Name は対象のランナー。KindAdd では空 (名前は登録するときに、空いている最小の連番で決まる)。
	Name string
	// Spec は作るランナーの指定 (KindAdd・KindReplace)。KindWait・KindHold では、このランナーが空くのを待っている枠があれば、その指定。
	Spec *runner.Spec
	// Reason は Name のランナーを消す理由 (KindRemove・KindReplace・KindWait・KindHold)。
	Reason Reason
	// Activity は待っている理由 (KindWait)。ActivityBusy か ActivityUnknown。
	Activity Activity
}

// Plan は、設定 cfg と実際のランナー actual を比べ、揃えるための操作を返す。揃っていれば空。
// マシンにも GitHub にも触れず、同じ入力には同じ結果を返す。actual は書き換えない。
//
// actual に渡すのは pochi が作ったランナー (印のあるもの) だけ。ここに無いランナーには何も起きない。
//
// # 対応付け
//
// 設定の項目とランナーは「形」(マシン ID・scope・group・labels) で対応付ける。labels は順序と大文字・小文字を
// 区別せず、scope も大文字・小文字を区別しない (GitHub がどちらも区別しないため。書き方を変えただけで作り直さない)。
// 同じ形の項目が複数あれば、count を足した 1 つの項目として扱う。ランナーは名前に項目の番号を持たないので、
// 同じ形の項目同士を区別する手段も、区別する意味も無い。
//
// 形が合い、count に収まるランナーはそのまま残す。それ以外 (形がどの項目とも合わない・count を超えた・作りかけ・
// GitHub の側で登録が消えた) は消す。scope・group・labels の変更は「前の形のランナーを消して、新しい形の枠を埋める」
// ことになるので、作り直しになる。登録が消えたランナー (Runner.Missing) は枠に数えないので、空いた枠を同じ形で
// 作り直す (名前は空いている最小の連番なので、多くは同じ名前に戻る)。消してよいかは、ほかの消す理由と同じく
// Activity で決める (ジョブを実行中か、様子が分からなければ待つ)。
//
// # 数を増やさない
//
// 操作のあとにあるランナーの数が、設定の count の合計を超えないようにする。足りない枠は、空きがあれば KindAdd で、
// 消すランナーがあれば KindReplace (消してから作る) で埋める。消したいランナーがジョブを実行中なら KindWait にし、
// その枠は終わるまで埋めない (count: 2 のマシンで、作り直しの間だけ 4 つ動くことが無い)。
//
// # count を減らすときに消すもの
//
// 同じ形のランナーが count より多いときは、次の順で消すものを選ぶ。
//
//  1. LaunchDaemon が登録されていないもの・起動していないもの (動いていないので、失うものが無い)
//  2. ジョブを実行していないもの
//  3. 連番の大きいもの
//
// 連番の大きいほうから消すのは、残る名前が小さい番号に詰まり (登録が空いている最小の番号を使うのと対称)、
// 何度計算しても同じランナーが選ばれるようにするため。ジョブを実行中のものしか残っていなければ、
// 連番の大きいものを KindWait にする。次の周期で先に別のランナーが空けば、そちらを消す。
//
// # 返す順序
//
// KindStart → KindRemove → KindAdd → KindReplace → KindWait。時間のかかる登録 (配布物の取得) の前に、すぐ済むものを済ませる。
// KindAdd を KindReplace より先にするのは、登録できない状態 (権限の不足・runner group の間違い) を、動いているランナーを
// 消す前に見つけるため (実行する側は、登録に失敗した organization への KindReplace を飛ばす)。
// 足りない枠は、設定の項目の順に KindReplace・KindAdd・KindWait の順で割り当てる。
//
// Plan は KindHold を返さない。設定に反映できない項目がある間は、Reconciler が holdRemovals で置き換える。
func Plan(cfg *config.Config, actual []Runner) []Action {
	if cfg == nil {
		return nil
	}
	slots, byKey := slotsOf(cfg)

	sorted := slices.Clone(actual)
	sort.SliceStable(sorted, func(i, j int) bool { return nameLess(sorted[i].Name, sorted[j].Name) })

	type leaving struct {
		Runner
		reason Reason
	}
	var stale []leaving
	for _, r := range sorted {
		if !r.Registered {
			stale = append(stale, leaving{r, ReasonIncomplete})
			continue
		}
		if r.Missing {
			stale = append(stale, leaving{r, ReasonMissing})
			continue
		}
		s := byKey[shapeKey(r.MachineID, r.Scope, r.Group, r.Labels)]
		if s == nil {
			stale = append(stale, leaving{r, ReasonUnlisted})
			continue
		}
		s.have = append(s.have, r)
	}

	var starts []Action
	var deficits []runner.Spec
	for _, s := range slots {
		if len(s.have) > s.want {
			// 残したい順に並べ、後ろを消す
			sort.SliceStable(s.have, func(i, j int) bool {
				if a, b := keepRank(s.have[i]), keepRank(s.have[j]); a != b {
					return a < b
				}
				return nameLess(s.have[i].Name, s.have[j].Name)
			})
			for _, r := range s.have[s.want:] {
				stale = append(stale, leaving{r, ReasonSurplus})
			}
			s.have = s.have[:s.want]
		}
		for _, r := range s.have {
			if r.needsStart() {
				starts = append(starts, Action{Kind: KindStart, Name: r.Name})
			}
		}
		for i := len(s.have); i < s.want; i++ {
			deficits = append(deficits, s.spec)
		}
	}
	sort.SliceStable(starts, func(i, j int) bool { return nameLess(starts[i].Name, starts[j].Name) })
	sort.SliceStable(stale, func(i, j int) bool { return nameLess(stale[i].Name, stale[j].Name) })

	var removable, waiting []leaving
	for _, r := range stale {
		if r.removable() {
			removable = append(removable, r)
		} else {
			waiting = append(waiting, r)
		}
	}

	// 足りない枠の割り当て: 消せるランナーの分は作り直し、もともと空いている分は登録、残りは待ち
	next := func() *runner.Spec {
		if len(deficits) == 0 {
			return nil
		}
		spec := deficits[0]
		deficits = deficits[1:]
		spec.Labels = slices.Clone(spec.Labels)
		return &spec
	}
	replaces := min(len(removable), len(deficits))
	adds := max(0, len(deficits)-len(stale))

	actions := starts
	for _, r := range removable[replaces:] {
		actions = append(actions, Action{Kind: KindRemove, Name: r.Name, Reason: r.reason})
	}
	var replacing []Action
	for _, r := range removable[:replaces] {
		replacing = append(replacing, Action{Kind: KindReplace, Name: r.Name, Spec: next(), Reason: r.reason})
	}
	for range adds {
		actions = append(actions, Action{Kind: KindAdd, Spec: next()})
	}
	actions = append(actions, replacing...)
	for _, r := range waiting {
		activity := r.Activity
		if activity == ActivityIdle {
			activity = ActivityUnknown // removable でないので起きないが、待つ理由に idle は出さない
		}
		actions = append(actions, Action{Kind: KindWait, Name: r.Name, Spec: next(), Reason: r.reason, Activity: activity})
	}
	return actions
}

// slot は、同じ形の項目をまとめたもの。
type slot struct {
	spec runner.Spec
	want int
	have []Runner
}

// slotsOf は設定の項目を形ごとにまとめ、最初に現れた順に返す。
func slotsOf(cfg *config.Config) ([]*slot, map[string]*slot) {
	var slots []*slot
	byKey := map[string]*slot{}
	for _, entry := range cfg.Runners {
		spec := runner.Spec{MachineID: cfg.ID, Scope: entry.Scope, Group: groupOf(entry.Group), Labels: entry.Labels}
		key := shapeKey(spec.MachineID, spec.Scope, spec.Group, spec.Labels)
		s := byKey[key]
		if s == nil {
			s = &slot{spec: spec}
			slots = append(slots, s)
			byKey[key] = s
		}
		s.want += entry.Count
	}
	return slots, byKey
}

func groupOf(group string) string {
	if group == "" {
		return config.DefaultRunnerGroup
	}
	return group
}

// SameShape は、a と b が同じ形のランナー (マシン ID・scope・runner group・ラベル) かを返す。
// scope とラベルは大文字小文字を区別せず、ラベルの並び順と重複も問わない (GitHub が区別しないため)。
// ランナーの形を比べる側 (pochi init など) は、この規則を自分で書かずにこれを使う。
func SameShape(a, b runner.Spec) bool {
	return shapeKey(a.MachineID, a.Scope, a.Group, a.Labels) == shapeKey(b.MachineID, b.Scope, b.Group, b.Labels)
}

// shapeKey は、ランナーの形を比べるための鍵を返す。
func shapeKey(machineID string, scope config.Scope, group string, labels []string) string {
	lower := make([]string, len(labels))
	for i, label := range labels {
		lower[i] = strings.ToLower(label)
	}
	sort.Strings(lower)
	lower = slices.Compact(lower)
	// どの値にも NUL は入らない (設定の検査が制御文字を弾く)
	return strings.Join([]string{machineID, strings.ToLower(string(scope)), groupOf(group), strings.Join(lower, ",")}, "\x00")
}

// keepRank は、同じ形のランナーが多すぎるときに残す優先度 (小さいほど残す)。
func keepRank(r Runner) int {
	switch {
	case !r.removable():
		return 0 // いま消せない (ジョブを実行中か、様子が分からない)
	case r.Service == ServiceLoaded || r.Service == ServiceStopped:
		return 1
	default:
		return 2 // 動いていない
	}
}

// nameLess は、ランナー名を連番の小さい順に並べる。連番を読めない名前は後ろに、名前の順で並べる。
func nameLess(a, b string) bool {
	if x, y := indexOf(a), indexOf(b); x != y {
		return x < y
	}
	return a < b
}

// indexOf は `<マシン ID>-<連番>` の連番を返す。読めなければ、どの連番よりも大きい値。
func indexOf(name string) int {
	const unknown = int(^uint(0) >> 1)
	i := strings.LastIndexByte(name, '-')
	if i < 0 {
		return unknown
	}
	n, err := strconv.Atoi(name[i+1:])
	if err != nil || n < 0 {
		return unknown
	}
	return n
}

// order は、actual を snapshot に並べる順にして返す: 設定の項目の順、同じ項目の中は連番の順。
// 設定のどの項目とも合わないランナー (これから消すもの) は最後に置く。
func order(cfg *config.Config, actual []Runner) []Runner {
	rank := map[string]int{}
	if cfg != nil {
		slots, _ := slotsOf(cfg)
		for i, s := range slots {
			rank[shapeKey(s.spec.MachineID, s.spec.Scope, s.spec.Group, s.spec.Labels)] = i
		}
	}
	rankOf := func(r Runner) int {
		if i, ok := rank[shapeKey(r.MachineID, r.Scope, r.Group, r.Labels)]; ok && r.Registered {
			return i
		}
		return len(rank)
	}
	sorted := slices.Clone(actual)
	sort.SliceStable(sorted, func(i, j int) bool {
		if a, b := rankOf(sorted[i]), rankOf(sorted[j]); a != b {
			return a < b
		}
		return nameLess(sorted[i].Name, sorted[j].Name)
	})
	return sorted
}

// holdRemovals は、actions のうち、ランナーの台数を減らす操作 (理由が unlisted・surplus の KindRemove と KindReplace) を
// KindHold に置き換えて返す。ほかの操作 (start・add・片付けの remove と replace・wait) は、そのまま同じ順で残す。
// actions は書き換えない。
//
// 設定に反映できない項目 (別の organization を指す scope など) がある間に使う (Options.HoldRemovals。#149)。
// その項目の分のランナーは、Plan からは「設定に無い」ものに見える。誤記 1 つで動いているランナーを消さないため、
// 設定が直るまで減らさない。add の数は Plan の計算 (空いている枠だけ) のままなので、台数は設定の合計を超えない。
func holdRemovals(actions []Action) []Action {
	held := slices.Clone(actions)
	for i, a := range held {
		if (a.Kind == KindRemove || a.Kind == KindReplace) && (a.Reason == ReasonUnlisted || a.Reason == ReasonSurplus) {
			held[i].Kind = KindHold
		}
	}
	return held
}

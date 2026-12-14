package reconcile

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/runner"
)

const machine = "mac"

// entry は設定の runners[] の 1 項目を作る。
func entry(scope, group string, count int, labels ...string) config.Runner {
	return config.Runner{Scope: config.Scope(scope), Group: group, Count: count, Labels: labels}
}

// lab は、テストでいちばんよく使う形 (org:lab・Default・ラベルなし) の項目。
func lab(count int, labels ...string) config.Runner {
	return entry("org:lab", "Default", count, labels...)
}

func cfgOf(entries ...config.Runner) *config.Config {
	return &config.Config{
		Version: config.Version,
		ID:      machine,
		Sync:    config.Sync{Interval: config.DefaultSyncInterval},
		GitHub:  config.GitHub{AppID: 1},
		Runners: entries,
	}
}

// rn は、登録済み・LaunchDaemon あり・idle の、org:lab のランナーを作る。opts で変える。
func rn(name string, opts ...func(*Runner)) Runner {
	r := Runner{
		Instance: runner.Instance{
			Name: name, MachineID: machine, Scope: "org:lab", Group: "Default",
			Registered: true, Dir: "/runners/" + name,
		},
		Service:  ServiceLoaded,
		Activity: ActivityIdle,
	}
	for _, opt := range opts {
		opt(&r)
	}
	return r
}

func busy(r *Runner)         { r.Activity = ActivityBusy }
func unknown(r *Runner)      { r.Activity = ActivityUnknown }
func noService(r *Runner)    { r.Service = ServiceNotInstalled }
func stopped(r *Runner)      { r.Service = ServiceStopped }
func notStarted(r *Runner)   { r.Service = ServiceNotStarted }
func incomplete(r *Runner)   { r.Registered = false; r.Service = ServiceNotInstalled }
func otherMachine(r *Runner) { r.MachineID = "old" }
func missing(r *Runner)      { r.Missing = true }

func labels(ls ...string) func(*Runner) { return func(r *Runner) { r.Labels = ls } }
func scope(s string) func(*Runner)      { return func(r *Runner) { r.Scope = config.Scope(s) } }
func group(g string) func(*Runner)      { return func(r *Runner) { r.Group = g } }

func specString(s *runner.Spec) string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf("%s/%s[%s]", s.Scope, s.Group, strings.Join(s.Labels, ","))
}

// describe は操作を 1 行にする (テストの期待値を読みやすくするため)。
func describe(a Action) string {
	parts := []string{string(a.Kind)}
	if a.Name != "" {
		parts = append(parts, a.Name)
	}
	if a.Reason != "" {
		parts = append(parts, string(a.Reason))
	}
	if a.Kind == KindWait {
		parts = append(parts, a.Activity.String())
	}
	if a.Spec != nil {
		parts = append(parts, "->", specString(a.Spec))
	}
	return strings.Join(parts, " ")
}

func describeAll(actions []Action) []string {
	out := []string{}
	for _, a := range actions {
		out = append(out, describe(a))
	}
	return out
}

func TestPlan(t *testing.T) {
	tests := []struct {
		name   string
		cfg    *config.Config
		actual []Runner
		want   []string
	}{
		{
			name:   "設定が無ければ何もしない (ランナーがあっても消さない)",
			cfg:    nil,
			actual: []Runner{rn("mac-1")},
		},
		{
			name:   "揃っていれば何もしない",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1"), rn("mac-2", busy)},
		},
		{
			name: "何も無いところに count の数だけ登録する",
			cfg:  cfgOf(lab(2, "gpu")),
			want: []string{"add -> org:lab/Default[gpu]", "add -> org:lab/Default[gpu]"},
		},
		{
			name:   "count を増やすと、足りない分だけ登録する",
			cfg:    cfgOf(lab(3)),
			actual: []Runner{rn("mac-1")},
			want:   []string{"add -> org:lab/Default[]", "add -> org:lab/Default[]"},
		},
		{
			name:   "count を減らすと、連番の大きいほうから消す",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-3"), rn("mac-1"), rn("mac-2")},
			want:   []string{"remove mac-2 surplus", "remove mac-3 surplus"},
		},
		{
			name:   "連番は数として比べる (mac-10 は mac-9 より大きい)",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-10"), rn("mac-2"), rn("mac-9")},
			want:   []string{"remove mac-10 surplus"},
		},
		{
			name:   "count を減らすとき、ジョブを実行中のものは残して idle のものを消す",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1"), rn("mac-2"), rn("mac-3", busy)},
			want:   []string{"remove mac-2 surplus"},
		},
		{
			name:   "count を減らすとき、LaunchDaemon の無いものを先に消す",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1", noService), rn("mac-2"), rn("mac-3")},
			want:   []string{"remove mac-1 surplus"},
		},
		{
			name:   "count を減らしても、全部がジョブを実行中なら待つ (連番の大きいものを待つ)",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", busy), rn("mac-2", busy)},
			want:   []string{"wait mac-2 surplus busy"},
		},
		{
			name:   "様子の分からないランナーは、実行中と同じく消さない",
			cfg:    cfgOf(),
			actual: []Runner{rn("mac-1", unknown)},
			want:   []string{"wait mac-1 unlisted unknown"},
		},
		{
			name:   "LaunchDaemon の無いランナーは、様子が分からなくても消す (動いていない)",
			cfg:    cfgOf(),
			actual: []Runner{rn("mac-1", unknown, noService), rn("mac-2", busy, noService)},
			want:   []string{"remove mac-1 unlisted", "remove mac-2 unlisted"},
		},
		{
			// #145: plist はあるが起動していないもの (bootstrap だけが失敗した) は、登録し直さずに起動だけをし直す
			name:   "起動していないランナーは起こし直し、止めてあるランナーには触れない",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1", notStarted, unknown), rn("mac-2", stopped, unknown)},
			want:   []string{"start mac-1"},
		},
		{
			name:   "起動していないランナーは、様子が分からなくても消す (動いていない)",
			cfg:    cfgOf(),
			actual: []Runner{rn("mac-1", notStarted, unknown), rn("mac-2", stopped, unknown)},
			want:   []string{"remove mac-1 unlisted", "wait mac-2 unlisted unknown"},
		},
		{
			name:   "count を減らすとき、起動していないものを先に消す",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1"), rn("mac-2", notStarted), rn("mac-3", stopped)},
			want:   []string{"remove mac-2 surplus"},
		},
		{
			name:   "runners: [] は pochi のランナーをすべて外す",
			cfg:    cfgOf(),
			actual: []Runner{rn("mac-1"), rn("mac-2", busy)},
			want:   []string{"remove mac-1 unlisted", "wait mac-2 unlisted busy"},
		},
		{
			name:   "labels を変えると作り直す",
			cfg:    cfgOf(lab(2, "gpu")),
			actual: []Runner{rn("mac-1"), rn("mac-2")},
			want: []string{
				"replace mac-1 unlisted -> org:lab/Default[gpu]",
				"replace mac-2 unlisted -> org:lab/Default[gpu]",
			},
		},
		{
			name:   "labels を変えても、ジョブを実行中のものは待ち、その枠は埋めない",
			cfg:    cfgOf(lab(2, "gpu")),
			actual: []Runner{rn("mac-1", busy), rn("mac-2")},
			want: []string{
				"replace mac-2 unlisted -> org:lab/Default[gpu]",
				"wait mac-1 unlisted busy -> org:lab/Default[gpu]",
			},
		},
		{
			name:   "作り直しと count の増加が重なっても、合計は count を超えない",
			cfg:    cfgOf(lab(3, "gpu")),
			actual: []Runner{rn("mac-1", busy), rn("mac-2", busy)},
			want: []string{
				"add -> org:lab/Default[gpu]",
				"wait mac-1 unlisted busy -> org:lab/Default[gpu]",
				"wait mac-2 unlisted busy -> org:lab/Default[gpu]",
			},
		},
		{
			name:   "scope を変えると作り直す",
			cfg:    cfgOf(entry("org:other", "Default", 1)),
			actual: []Runner{rn("mac-1")},
			want:   []string{"replace mac-1 unlisted -> org:other/Default[]"},
		},
		{
			name:   "group を変えると作り直す",
			cfg:    cfgOf(entry("org:lab", "gpu-pool", 1)),
			actual: []Runner{rn("mac-1")},
			want:   []string{"replace mac-1 unlisted -> org:lab/gpu-pool[]"},
		},
		{
			name:   "group を省いた項目は Default と同じ",
			cfg:    cfgOf(entry("org:lab", "", 1)),
			actual: []Runner{rn("mac-1")},
		},
		{
			name:   "マシン ID を変えると作り直す (名前に入るため)",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("old-1", otherMachine)},
			want:   []string{"replace old-1 unlisted -> org:lab/Default[]"},
		},
		{
			name:   "labels の順序と大文字・小文字、scope の大文字・小文字の違いでは作り直さない",
			cfg:    cfgOf(entry("org:Lab", "Default", 1, "GPU", "macos")),
			actual: []Runner{rn("mac-1", labels("macOS", "gpu"))},
		},
		{
			name:   "group は大文字・小文字を区別する",
			cfg:    cfgOf(entry("org:lab", "default", 1)),
			actual: []Runner{rn("mac-1")},
			want:   []string{"replace mac-1 unlisted -> org:lab/default[]"},
		},
		{
			name:   "作りかけは数に入れず、片付けて作り直す",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", incomplete)},
			want:   []string{"replace mac-1 incomplete -> org:lab/Default[]"},
		},
		{
			name:   "作りかけは、揃っていれば消すだけ",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1"), rn("mac-2", incomplete)},
			want:   []string{"remove mac-2 incomplete"},
		},
		{
			name:   "ランナーはあるのに LaunchDaemon が無ければ、登録する",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1"), rn("mac-2", noService)},
			want:   []string{"start mac-2"},
		},
		{
			name: "形の違う項目は別々に数える (多いほうを消して、足りないほうへ回す)",
			cfg:  cfgOf(lab(1), lab(2, "gpu")),
			actual: []Runner{
				rn("mac-1"), rn("mac-2"), rn("mac-3", labels("gpu")),
			},
			want: []string{"replace mac-2 surplus -> org:lab/Default[gpu]"},
		},
		{
			name: "同じ形の項目は count を足して 1 つとして扱う",
			cfg:  cfgOf(lab(1, "gpu"), lab(2, "GPU")),
			actual: []Runner{
				rn("mac-1", labels("gpu")), rn("mac-2", labels("gpu")), rn("mac-3", labels("gpu")),
			},
		},
		{
			name:   "同じ形の項目の合計に足りなければ、その分を登録する",
			cfg:    cfgOf(lab(1, "gpu"), lab(2, "gpu")),
			actual: []Runner{rn("mac-1", labels("gpu"))},
			want:   []string{"add -> org:lab/Default[gpu]", "add -> org:lab/Default[gpu]"},
		},
		{
			name: "足りない枠は設定の項目の順に、作り直し・登録・待ちの順で割り当てる (実行は登録が先)",
			cfg:  cfgOf(lab(1, "a"), lab(1, "b"), lab(1, "c")),
			actual: []Runner{
				rn("mac-1"), rn("mac-2", busy),
			},
			want: []string{
				"add -> org:lab/Default[b]",
				"replace mac-1 unlisted -> org:lab/Default[a]",
				"wait mac-2 unlisted busy -> org:lab/Default[c]",
			},
		},
		{
			name: "消すものが足りない枠より多ければ、余りは消すだけ",
			cfg:  cfgOf(lab(1, "gpu")),
			actual: []Runner{
				rn("mac-1"), rn("mac-2"), rn("mac-3", busy),
			},
			want: []string{
				"remove mac-2 unlisted",
				"replace mac-1 unlisted -> org:lab/Default[gpu]",
				"wait mac-3 unlisted busy",
			},
		},
		// GitHub の側で登録が消えたランナー (docs/decisions/0035)
		{
			name:   "登録が消えたランナーは枠に数えず、消して同じ形で作り直す",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1"), rn("mac-2", missing)},
			want:   []string{"replace mac-2 missing -> org:lab/Default[]"},
		},
		{
			name:   "登録が消えていても、ジョブを実行中なら待つ",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", missing, busy)},
			want:   []string{"wait mac-1 missing busy -> org:lab/Default[]"},
		},
		{
			name:   "登録が消えていても、様子が分からなければ待つ",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", missing, unknown)},
			want:   []string{"wait mac-1 missing unknown -> org:lab/Default[]"},
		},
		{
			name:   "LaunchDaemon の無い、登録が消えたランナーは、様子を見ずに作り直す",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", missing, unknown, noService)},
			want:   []string{"replace mac-1 missing -> org:lab/Default[]"},
		},
		{
			name:   "ほかのランナーで枠が埋まっていれば、登録が消えたランナーは消すだけ",
			cfg:    cfgOf(lab(2)),
			actual: []Runner{rn("mac-1", missing), rn("mac-2"), rn("mac-3")},
			want:   []string{"remove mac-1 missing"},
		},
		{
			name:   "形が合わなくても、登録が消えたことを理由に出す",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", missing, labels("gpu"))},
			want:   []string{"replace mac-1 missing -> org:lab/Default[]"},
		},
		{
			name:   "作りかけは、登録が消えたことより作りかけとして扱う",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", incomplete, missing)},
			want:   []string{"replace mac-1 incomplete -> org:lab/Default[]"},
		},
		{
			name:   "連番を読めない名前のランナーも、形で対応付ける",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("handmade"), rn("mac-1")},
			want:   []string{"remove handmade surplus"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := slices.Clone(tt.actual)
			got := describeAll(Plan(tt.cfg, tt.actual))
			want := tt.want
			if want == nil {
				want = []string{}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Plan:\n got  %q\n want %q", got, want)
			}
			if !reflect.DeepEqual(tt.actual, before) {
				t.Errorf("Plan が actual を書き換えた: %v", tt.actual)
			}
		})
	}
}

// 設定に反映できない項目がある間 (#149) は、台数を減らす操作 (unlisted・surplus の remove と replace) を hold に置き換える。
// 片付け (incomplete・missing)・start・add と、待ち (wait) はそのまま残す。
func TestHoldRemovals(t *testing.T) {
	tests := []struct {
		name   string
		cfg    *config.Config
		actual []Runner
		want   []string
	}{
		{
			name:   "項目がすべて除かれても、設定に無いランナーを消さない",
			cfg:    cfgOf(),
			actual: []Runner{rn("mac-1"), rn("mac-2", busy)},
			want:   []string{"hold mac-1 unlisted", "wait mac-2 unlisted busy"},
		},
		{
			name:   "count を超えたランナーも消さない",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1"), rn("mac-2")},
			want:   []string{"hold mac-2 surplus"},
		},
		{
			name:   "作り直しも保留し、代わりを足さない (数は設定の合計を超えない)",
			cfg:    cfgOf(lab(1, "gpu")),
			actual: []Runner{rn("mac-1")},
			want:   []string{"hold mac-1 unlisted -> org:lab/Default[gpu]"},
		},
		{
			name:   "正しい項目の空いた枠は足す",
			cfg:    cfgOf(lab(2, "gpu")),
			actual: []Runner{rn("mac-1")},
			want:   []string{"add -> org:lab/Default[gpu]", "hold mac-1 unlisted -> org:lab/Default[gpu]"},
		},
		{
			name:   "作りかけと、GitHub の側で登録が消えたものは片付ける",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", missing), rn("mac-2", incomplete)},
			want:   []string{"remove mac-2 incomplete", "replace mac-1 missing -> org:lab/Default[]"},
		},
		{
			name:   "起動していないランナーは起こす",
			cfg:    cfgOf(lab(1)),
			actual: []Runner{rn("mac-1", noService), rn("mac-2", otherMachine)},
			want:   []string{"start mac-1", "hold mac-2 unlisted"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := describeAll(holdRemovals(Plan(tt.cfg, tt.actual))); !slices.Equal(got, tt.want) {
				t.Errorf("操作:\n got  %q\n want %q", got, tt.want)
			}
		})
	}
}

// Plan が返す Spec は設定の値の写しで、設定の slice とつながっていない。
func TestPlanSpecDoesNotAliasConfig(t *testing.T) {
	cfg := cfgOf(lab(2, "gpu"))
	actions := Plan(cfg, nil)
	want := runner.Spec{MachineID: machine, Scope: "org:lab", Group: "Default", Labels: []string{"gpu"}}
	for _, a := range actions {
		if !reflect.DeepEqual(*a.Spec, want) {
			t.Fatalf("Spec = %+v, want %+v", *a.Spec, want)
		}
	}
	actions[0].Spec.Labels[0] = "changed"
	if cfg.Runners[0].Labels[0] != "gpu" || actions[1].Spec.Labels[0] != "gpu" {
		t.Error("Spec の Labels が設定かほかの操作とつながっている")
	}
}

// world は、Plan の操作をそのまま当てはめるだけの模型。収束と上限を確かめるのに使う。
type world struct {
	runners []Runner
}

func (w *world) remove(name string) {
	w.runners = slices.DeleteFunc(w.runners, func(r Runner) bool { return r.Name == name })
}

func (w *world) add(spec runner.Spec) {
	for n := 1; ; n++ {
		name := fmt.Sprintf("%s-%d", spec.MachineID, n)
		if !slices.ContainsFunc(w.runners, func(r Runner) bool { return r.Name == name }) {
			w.runners = append(w.runners, Runner{
				Instance: runner.Instance{
					Name: name, MachineID: spec.MachineID, Scope: spec.Scope, Group: spec.Group,
					Labels: spec.Labels, Registered: true,
				},
				Service:  ServiceLoaded,
				Activity: ActivityIdle,
			})
			return
		}
	}
}

func (w *world) apply(actions []Action) {
	for _, a := range actions {
		switch a.Kind {
		case KindStart:
			for i := range w.runners {
				if w.runners[i].Name == a.Name {
					w.runners[i].Service = ServiceLoaded
				}
			}
		case KindRemove:
			w.remove(a.Name)
		case KindReplace:
			w.remove(a.Name)
			w.add(*a.Spec)
		case KindAdd:
			w.add(*a.Spec)
		}
	}
}

// shapes は、ランナーを形ごとに数える。
func shapes(runners []Runner) map[string]int {
	counts := map[string]int{}
	for _, r := range runners {
		counts[shapeKey(r.MachineID, r.Scope, r.Group, r.Labels)]++
	}
	return counts
}

func total(cfg *config.Config) int {
	n := 0
	for _, e := range cfg.Runners {
		n += e.Count
	}
	return n
}

// どんな始まり方でも、操作を当てはめ続ければ設定どおりになり、その途中でランナーの数が
// 「始めの数」と「設定の合計」の大きいほうを超えない。ジョブを実行中のランナーは、終わるまで消されない。
func TestPlanConverges(t *testing.T) {
	configs := map[string]*config.Config{
		"空":         cfgOf(),
		"1 つ":       cfgOf(lab(1)),
		"3 つ":       cfgOf(lab(3)),
		"ラベル付き 2 つ": cfgOf(lab(2, "gpu")),
		"2 項目":      cfgOf(lab(1), lab(2, "gpu")),
		"別の org":    cfgOf(entry("org:other", "pool", 2, "x")),
		"同じ形の 2 項目": cfgOf(lab(1), lab(1)),
	}
	starts := map[string][]Runner{
		"何も無い":     nil,
		"idle 2 つ": {rn("mac-1"), rn("mac-2")},
		"busy 2 つ": {rn("mac-1", busy), rn("mac-2", busy)},
		"混ざったもの": {
			rn("mac-1", busy), rn("mac-2", labels("gpu")), rn("mac-3", incomplete),
			rn("mac-4", noService), rn("mac-5", unknown, labels("gpu")), rn("old-1", otherMachine, busy),
		},
		"多すぎる":        {rn("mac-1"), rn("mac-2", busy), rn("mac-3"), rn("mac-4", busy), rn("mac-7")},
		"登録が消えたもの":    {rn("mac-1", missing), rn("mac-2", missing, busy), rn("mac-3"), rn("mac-4", missing, noService)},
		"止めた・起動していない": {rn("mac-1", stopped), rn("mac-2", notStarted, unknown), rn("mac-3", notStarted, labels("gpu"))},
	}
	for cfgName, cfg := range configs {
		for startName, start := range starts {
			t.Run(cfgName+"/"+startName, func(t *testing.T) {
				w := &world{runners: slices.Clone(start)}
				limit := max(len(start), total(cfg))
				running := map[string]bool{}
				for _, r := range start {
					if !r.removable() {
						running[r.Name] = true
					}
				}
				for round := 0; ; round++ {
					if round > 10 {
						t.Fatalf("収束しない: %q", describeAll(Plan(cfg, w.runners)))
					}
					actions := Plan(cfg, w.runners)
					for _, a := range actions {
						if (a.Kind == KindRemove || a.Kind == KindReplace) && running[a.Name] {
							t.Fatalf("ジョブを実行中の %s を消そうとした: %q", a.Name, describeAll(actions))
						}
					}
					w.apply(actions)
					if len(w.runners) > limit {
						t.Fatalf("ランナーが %d 個になった (上限 %d): %q", len(w.runners), limit, describeAll(actions))
					}
					if len(actions) == 0 {
						break
					}
					// 1 周期ごとに、ジョブが 1 つずつ終わる (番号の小さいものから)
					for i := range w.runners {
						if running[w.runners[i].Name] {
							w.runners[i].Activity = ActivityIdle
							delete(running, w.runners[i].Name)
							break
						}
					}
				}
				slots, _ := slotsOf(cfg)
				want := map[string]int{}
				for _, s := range slots {
					want[shapeKey(s.spec.MachineID, s.spec.Scope, s.spec.Group, s.spec.Labels)] = s.want
				}
				if got := shapes(w.runners); !reflect.DeepEqual(got, want) {
					t.Errorf("収束した先が設定と違う:\n got  %v\n want %v", got, want)
				}
				for _, r := range w.runners {
					if !r.Registered || (r.Service != ServiceLoaded && r.Service != ServiceStopped) {
						t.Errorf("%s が登録済み・LaunchDaemon ありになっていない", r.Name)
					}
				}
			})
		}
	}
}

func TestOrder(t *testing.T) {
	cfg := cfgOf(lab(2, "gpu"), lab(1))
	actual := []Runner{
		rn("mac-10", labels("gpu")), rn("mac-1"), rn("mac-2", labels("gpu")),
		rn("mac-3", labels("old")), rn("mac-4", labels("gpu"), incomplete),
	}
	var got []string
	for _, r := range order(cfg, actual) {
		got = append(got, r.Name)
	}
	// 設定の項目の順 (gpu → ラベルなし)、その中は連番の順。どの項目とも合わないもの・作りかけは最後
	want := []string{"mac-2", "mac-10", "mac-1", "mac-3", "mac-4"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
	if actual[0].Name != "mac-10" {
		t.Error("order が actual を書き換えた")
	}
}

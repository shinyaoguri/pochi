// Package workflowcheck は、既存の GitHub Actions のワークフローを pochi のランナーへ移す前に、
// 足りない道具と動かない処理を静的に診断する (docs/decisions/0042・#133)。
//
// 照らす相手はランナーの標準環境 (internal/runnerenv。docs/decisions/0041) で、この Mac の状態は調べない。
// ファイルを読むだけで、ワークフローもスクリプトも実行せず、何も書かず、ネットワークにも出ない。
// 結果に出すのはパス・行番号・ジョブの id・ステップの番号と name・uses の参照・コマンドの名前だけで、
// run の行や with の値 (判定に使う既知の入力の真偽を除く) は出さない。
package workflowcheck

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// Status は 1 つの判定。ゼロ値は NeedsReview (入れ忘れても「問題なし」にならない)。
type Status int

const (
	// NeedsReview は、静的には決めきれない (要確認)。
	NeedsReview Status = iota
	// OK は、標準環境で動く見込み (問題なし)。
	OK
	// NeedsSetup は、管理者が入れるか、ワークフローで用意するものが足りない (用意が要る)。
	NeedsSetup
	// Unsupported は、pochi のランナーでは動かない (非対応)。
	Unsupported
	// NotOnMac は、if: の条件で macOS では動かないステップやジョブ (数えない)。
	NotOnMac
)

// Label は判定の表示名。
func (s Status) Label() string {
	switch s {
	case OK:
		return "問題なし"
	case NeedsSetup:
		return "用意が要る"
	case Unsupported:
		return "非対応"
	case NotOnMac:
		return "macOS では動かない"
	}
	return "要確認"
}

// order は表示の順 (重いものから)。
func (s Status) order() int {
	return map[Status]int{Unsupported: 0, NeedsSetup: 1, NeedsReview: 2, NotOnMac: 3, OK: 4}[s]
}

// Location は判定の根拠の場所。
type Location struct {
	// File はリポジトリの根からの相対パス。
	File string
	Line int
	// Step は「ステップ 3「Build」」のようなステップの表示。ファイルの中の行 (スクリプト) なら空。
	Step string
	// Via は、スクリプトや複合アクションをどのステップから辿ったか。
	Via string
}

func (l Location) String() string {
	s := fmt.Sprintf("%s:%d", l.File, l.Line)
	if l.Step != "" {
		s += " " + l.Step
	}
	if l.Via != "" {
		s += " (" + l.Via + " から)"
	}
	return s
}

// Finding はジョブの中の 1 つの判定。同じ判定は 1 つにまとめ、場所を Where に並べる。
type Finding struct {
	Status Status
	// Subject は何についての判定か (コマンド名・uses の参照・`container:` など)。
	Subject string
	// Item は標準環境の項目。当てはまるものが無ければ空。
	Item runnerenv.ID
	// Detail は判断の根拠。
	Detail string
	// Hint は対処。無ければ空。
	Hint  string
	Where []Location
}

// Job は 1 つのジョブの結果。
type Job struct {
	ID   string
	Line int
	// RunsOn は runs-on に書かれたラベル (式はそのまま)。
	RunsOn string
	// RunsOnNote は runs-on の読み方 (いまは GitHub ホスト・セルフホスト・式で決まる など)。
	RunsOnNote string
	// Steps は調べたステップの数 (複合アクションの中は数えない)。
	Steps    int
	Findings []Finding
}

// File は 1 つのワークフローの結果。
type File struct {
	Path string
	// Err は読めなかった理由。空でなければ Jobs は無い。
	Err     string
	ErrLine int
	Jobs    []Job
}

// Report は診断の結果。
type Report struct {
	Files []File
}

// Count は、判定ごとの件数 (まとめたあとの数) を返す。読めなかったファイルは NeedsReview に数える。
func (r *Report) Count() map[Status]int {
	m := map[Status]int{}
	for _, f := range r.Files {
		if f.Err != "" {
			m[NeedsReview]++
		}
		for _, j := range f.Jobs {
			for _, fd := range j.Findings {
				m[fd.Status]++
			}
		}
	}
	return m
}

// Totals は、調べたジョブとステップの数を返す。
func (r *Report) Totals() (jobs, steps int) {
	for _, f := range r.Files {
		for _, j := range f.Jobs {
			jobs++
			steps += j.Steps
		}
	}
	return jobs, steps
}

// WorkflowsDir はワークフローの置き場 (リポジトリの根からの相対)。
const WorkflowsDir = ".github/workflows"

// ErrNoWorkflows は、ワークフローの置き場が無いか、中に .yml・.yaml が無いこと。
var ErrNoWorkflows = errors.New("ワークフローがありません")

const (
	maxFileSize    = 1 << 20 // 読むファイルの大きさの上限
	maxNestedDepth = 5       // 複合アクションとスクリプトを辿る深さ
)

// Check は root のリポジトリの .github/workflows を診断する。置き場が読めないときだけ誤りを返し、
// 個々のファイルが読めないことは File.Err に入れて続ける。
func Check(root string) (*Report, error) {
	dir := filepath.Join(root, filepath.FromSlash(WorkflowsDir))
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s が見つかりません", ErrNoWorkflows, WorkflowsDir)
	}
	if err != nil {
		return nil, fmt.Errorf("%s を読めません: %w", WorkflowsDir, err)
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() && (strings.HasSuffix(n, ".yml") || strings.HasSuffix(n, ".yaml")) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: %s に .yml・.yaml がありません", ErrNoWorkflows, WorkflowsDir)
	}
	sort.Strings(names)
	c := &checker{root: root}
	rep := &Report{}
	for _, n := range names {
		rep.Files = append(rep.Files, c.file(path.Join(WorkflowsDir, n)))
	}
	return rep, nil
}

type checker struct {
	root string
}

// read は、リポジトリの根からの相対パス rel を読む。大きすぎるものは読まない。
func (c *checker) read(rel string) ([]byte, error) {
	f, err := os.Open(filepath.Join(c.root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("ディレクトリです")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("大きすぎます (%d バイトまで)", maxFileSize)
	}
	return data, nil
}

// exists は rel がファイルとしてあるかを返す。
func (c *checker) exists(rel string) bool {
	st, err := os.Stat(filepath.Join(c.root, filepath.FromSlash(rel)))
	return err == nil && !st.IsDir()
}

// cleanRel は、base からの相対パス p をリポジトリの根からの相対に直す。根の外を指せば ok は false。
func cleanRel(base, p string) (string, bool) {
	if strings.HasPrefix(p, "/") {
		return "", false
	}
	r := path.Clean(path.Join(base, p))
	if r == ".." || strings.HasPrefix(r, "../") {
		return "", false
	}
	return r, true
}

func (c *checker) file(rel string) File {
	f := File{Path: rel}
	data, err := c.read(rel)
	if err != nil {
		f.Err = err.Error()
		return f
	}
	n, err := parseYAML(data)
	if err != nil {
		var se *syntaxError
		if errors.As(err, &se) {
			f.Err, f.ErrLine = se.msg, se.line
		} else {
			f.Err = err.Error()
		}
		return f
	}
	if n.kind != mapNode {
		f.Err, f.ErrLine = "ワークフローの形 (キーと値のマップ) ではありません", n.line
		return f
	}
	jobs := n.get("jobs")
	if jobs == nil || jobs.kind != mapNode {
		f.Err, f.ErrLine = "jobs: がありません", n.line
		return f
	}
	wfDefaults := n.get("defaults").get("run")
	for _, e := range jobs.entries {
		f.Jobs = append(f.Jobs, c.job(rel, e, wfDefaults))
	}
	return f
}

// jobCtx は 1 つのジョブを診断している間の状態。
type jobCtx struct {
	c    *checker
	job  *Job
	file string
	// provided は、前のステップが用意したコマンドと、用意したステップの表示。
	provided map[string]string
}

// stepCtx は 1 つのステップを診断するときの文脈。
type stepCtx struct {
	file  string
	label string
	via   string
	// actionDir は、複合アクションの中なら、そのアクションの置き場 (根からの相対)。
	actionDir string
	shell     string
	// scriptDir は、スクリプトの中なら、そのスクリプトの置き場 (根からの相対)。
	scriptDir string
	// wd は run の作業ディレクトリ (根からの相対)。式で決まるなら wdDynamic。
	wd        string
	wdDynamic bool
	depth     int
}

func (jc *jobCtx) add(f Finding, loc Location) {
	for i := range jc.job.Findings {
		e := &jc.job.Findings[i]
		if e.Status == f.Status && e.Subject == f.Subject && e.Item == f.Item && e.Detail == f.Detail {
			if !slices.Contains(e.Where, loc) {
				e.Where = append(e.Where, loc)
			}
			return
		}
	}
	f.Where = []Location{loc}
	jc.job.Findings = append(jc.job.Findings, f)
}

func scalarOf(n *node) string {
	s, _ := n.scalar()
	return s
}

func (c *checker) job(file string, e entry, wfDefaults *node) Job {
	j := Job{ID: e.key, Line: e.line}
	jc := &jobCtx{c: c, job: &j, file: file, provided: map[string]string{}}
	loc := Location{File: file, Line: e.line}
	jn := e.value
	defer func() {
		sort.SliceStable(j.Findings, func(a, b int) bool { return j.Findings[a].Status.order() < j.Findings[b].Status.order() })
	}()
	if jn.kind != mapNode {
		jc.add(Finding{Subject: "jobs." + e.key, Detail: "ジョブの形 (キーと値のマップ) ではありません"}, loc)
		return j
	}
	if cond := jn.get("if"); cond != nil {
		if jc.condition(cond, "ジョブ", Location{File: file, Line: cond.line}) {
			return j
		}
	}
	if u := jn.get("uses"); u != nil {
		jc.reusable(u, Location{File: file, Line: u.line})
		return j
	}
	jc.runsOn(jn.get("runs-on"), jn.get("strategy"), loc)
	if cn := jn.get("container"); cn != nil && cn.kind != nullNode {
		l := Location{File: file, Line: cn.line}
		if strings.Contains(scalarOf(cn), "${{") {
			jc.add(Finding{Subject: "container:", Item: "containers",
				Detail: "container: が式で決まる。空でなければ Linux のランナーだけの機能で、pochi では動かない"}, l)
		} else {
			jc.add(Finding{Status: Unsupported, Subject: "container:", Item: "containers",
				Detail: "container: は Linux のランナーだけの機能", Hint: hints["containers"]}, l)
		}
	}
	if sv := jn.get("services"); sv != nil && sv.kind != nullNode {
		jc.add(Finding{Status: Unsupported, Subject: "services:", Item: "containers",
			Detail: "services: は Linux のランナーだけの機能", Hint: hints["containers"]}, Location{File: file, Line: sv.line})
	}

	jobDefaults := jn.get("defaults").get("run")
	sc := stepCtx{file: file}
	for _, d := range []*node{jobDefaults, wfDefaults} {
		if s := scalarOf(d.get("shell")); s != "" && sc.shell == "" {
			sc.shell = s
		}
		if w := d.get("working-directory"); w != nil && sc.wd == "" && !sc.wdDynamic {
			sc.wd, sc.wdDynamic = workDir(scalarOf(w))
		}
	}
	if sc.wd == "" {
		sc.wd = "."
	}
	steps := jn.get("steps")
	if steps == nil || steps.kind != seqNode {
		jc.add(Finding{Subject: "steps:", Detail: "steps: が無いか、列ではありません"}, loc)
		return j
	}
	for i, st := range steps.items {
		j.Steps++
		s := sc
		s.label = stepLabel(i+1, st)
		jc.step(st, s)
	}
	return j
}

// workDir は working-directory を根からの相対に直す。式や変数で決まるなら dynamic。
func workDir(s string) (string, bool) {
	if s == "" {
		return ".", false
	}
	if strings.Contains(s, "$") {
		return "", true
	}
	r, ok := cleanRel(".", s)
	if !ok {
		return "", true
	}
	return r, false
}

func stepLabel(i int, st *node) string {
	if name := scalarOf(st.get("name")); name != "" {
		return fmt.Sprintf("ステップ %d「%s」", i, name)
	}
	return fmt.Sprintf("ステップ %d", i)
}

// condition は if: を評価して判定を足す。macOS では動かない (偽) なら true を返す。
func (jc *jobCtx) condition(cond *node, what string, loc Location) bool {
	s, ok := cond.scalar()
	if !ok {
		return false
	}
	r, err := evalCondition(s)
	switch {
	case err != nil:
		jc.add(Finding{Subject: "if:", Detail: "if: の式が読めない (" + err.Error() + ")。動くものとして診断した"}, loc)
	case r.value == triFalse:
		jc.add(Finding{Status: NotOnMac, Subject: what,
			Detail: "if: の条件 (runner.os・runner.arch) が、pochi のランナー (macOS・ARM64) では偽になる"}, loc)
		return true
	case r.value == triUnknown && r.osRelated:
		jc.add(Finding{Subject: "OS で分かれる" + what,
			Detail: "if: が runner・matrix の値で決まり、静的には決めきれない。macOS で動くものとして診断した"}, loc)
	}
	return false
}

func (jc *jobCtx) reusable(u *node, loc Location) {
	ref := scalarOf(u)
	jc.job.RunsOnNote = "再利用ワークフローを呼ぶ"
	if p, ok := strings.CutPrefix(ref, "./"); ok && !strings.Contains(ref, "${{") {
		p, _, _ = strings.Cut(p, "@")
		if jc.c.exists(p) {
			jc.add(Finding{Status: OK, Subject: ref, Detail: "ローカルの再利用ワークフロー。呼ぶ先のジョブは、そのファイルとして診断した"}, loc)
			return
		}
		jc.add(Finding{Subject: ref, Detail: "呼ぶ先のワークフローが見つからない"}, loc)
		return
	}
	jc.add(Finding{Subject: ref, Detail: "外部の再利用ワークフロー。中のジョブは呼ぶ先のリポジトリで診断する"}, loc)
}

// runsOn は runs-on を読み、表示とその読み方を決める。
func (jc *jobCtx) runsOn(n, strategy *node, loc Location) {
	j := jc.job
	if n == nil || n.kind == nullNode {
		j.RunsOn = "(書かれていない)"
		jc.add(Finding{Subject: "runs-on:", Detail: "runs-on: がありません"}, loc)
		return
	}
	var labels []string
	group := ""
	switch n.kind {
	case scalarNode:
		labels = []string{n.text}
	case seqNode:
		for _, it := range n.items {
			labels = append(labels, scalarOf(it))
		}
	case mapNode:
		group = scalarOf(n.get("group"))
		if l := n.get("labels"); l != nil {
			if l.kind == seqNode {
				for _, it := range l.items {
					labels = append(labels, scalarOf(it))
				}
			} else {
				labels = append(labels, scalarOf(l))
			}
		}
	}
	j.RunsOn = strings.Join(labels, ", ")
	if n.kind == seqNode {
		j.RunsOn = "[" + j.RunsOn + "]"
	}
	if group != "" {
		j.RunsOn = strings.TrimSpace("group: " + group + " " + j.RunsOn)
	}
	expr, selfHosted, hosted := false, false, false
	var foreign []string
	for _, l := range labels {
		low := strings.ToLower(l)
		switch {
		case strings.Contains(l, "${{"):
			expr = true
		case low == "self-hosted":
			selfHosted = true
		case strings.HasPrefix(low, "ubuntu-") || strings.HasPrefix(low, "windows-") || strings.HasPrefix(low, "macos-"):
			hosted = true
		case low == "linux" || low == "windows" || low == "x64" || low == "x86" || low == "arm":
			foreign = append(foreign, l)
		}
	}
	switch {
	case expr:
		j.RunsOnNote = "式で決まる" + matrixValues(labels, strategy)
	case group != "":
		j.RunsOnNote = "runner group"
	case selfHosted:
		j.RunsOnNote = "セルフホスト"
	case hosted:
		j.RunsOnNote = "いまは GitHub ホスト"
	default:
		j.RunsOnNote = "セルフホストのラベル"
	}
	if len(foreign) > 0 {
		jc.add(Finding{Subject: "runs-on: " + strings.Join(foreign, ", "),
			Detail: "pochi のランナー (macOS・ARM64) には来ないラベル。移すときは pochi のラベルに替える"}, loc)
	}
}

// matrixValues は、runs-on が matrix.<名前> を使っていて、その値が列で書かれていれば、値を並べた注記を返す。
func matrixValues(labels []string, strategy *node) string {
	matrix := strategy.get("matrix")
	for _, l := range labels {
		i := strings.Index(l, "matrix.")
		if i < 0 {
			continue
		}
		key := l[i+len("matrix."):]
		end := strings.IndexFunc(key, func(r rune) bool {
			return !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		})
		if end >= 0 {
			key = key[:end]
		}
		v := matrix.get(key)
		if v == nil || v.kind != seqNode {
			continue
		}
		var vals []string
		for _, it := range v.items {
			if s, ok := it.scalar(); ok {
				vals = append(vals, s)
			}
		}
		return fmt.Sprintf(" (matrix.%s: %s)", key, strings.Join(vals, ", "))
	}
	return ""
}

// step は 1 つのステップを診断する。
func (jc *jobCtx) step(st *node, sc stepCtx) {
	loc := Location{File: sc.file, Line: st.line, Step: sc.label, Via: sc.via}
	if st.kind != mapNode {
		jc.add(Finding{Subject: sc.label, Detail: "ステップの形 (キーと値のマップ) ではありません"}, loc)
		return
	}
	if cond := st.get("if"); cond != nil {
		if jc.condition(cond, "ステップ", loc) {
			return
		}
	}
	if u := st.get("uses"); u != nil {
		jc.uses(u, st.get("with"), loc, sc)
	}
	if r := st.get("run"); r != nil {
		script, ok := r.scalar()
		if !ok {
			jc.add(Finding{Subject: "run:", Detail: "run: が文字列ではありません"}, loc)
			return
		}
		if s := scalarOf(st.get("shell")); s != "" {
			sc.shell = s
		}
		if w := st.get("working-directory"); w != nil {
			sc.wd, sc.wdDynamic = workDir(scalarOf(w))
		}
		first := r.line
		if r.block {
			first++
		}
		jc.run(script, first, loc, sc)
	}
}

// uses はアクションを使うステップを診断する。
func (jc *jobCtx) uses(u, with *node, loc Location, sc stepCtx) {
	ref, ok := u.scalar()
	if !ok || ref == "" {
		jc.add(Finding{Subject: "uses:", Detail: "uses: が文字列ではありません"}, loc)
		return
	}
	switch {
	case strings.Contains(ref, "${{"):
		jc.add(Finding{Subject: ref, Detail: "uses: が式で決まり、どのアクションかが静的には分からない"}, loc)
		return
	case strings.HasPrefix(ref, "docker://"):
		jc.add(Finding{Status: Unsupported, Subject: ref, Item: "containers",
			Detail: "コンテナのイメージを動かすステップ。pochi のランナーにはコンテナが無い", Hint: hints["containers"]}, loc)
		return
	case strings.HasPrefix(ref, "./"):
		jc.localAction(ref, loc, sc)
		return
	}
	name, _, _ := strings.Cut(ref, "@")
	name = strings.ToLower(name)
	owner, _, _ := strings.Cut(name, "/")

	if p, ok := providers[name]; ok {
		if p.item == "setup-python" {
			jc.add(Finding{Status: Unsupported, Subject: ref, Item: "setup-python",
				Detail: "macOS では Python を sudo の installer で入れるので、sudo できないジョブでは動かない", Hint: hints["setup-python"]}, loc)
		} else {
			it, _ := itemByID(p.item)
			jc.add(Finding{Status: OK, Subject: ref, Item: p.item,
				Detail: it.Name + " を用意する (" + it.Class.Label() + ")"}, loc)
		}
		who := loc.Step + " の " + name
		for _, c := range p.cmds {
			jc.provided[c] = who
		}
		for key, cmds := range p.withCmds {
			if v := with.get(key); v != nil && v.kind != nullNode {
				for _, c := range cmds {
					jc.provided[c] = who
				}
			}
		}
		return
	}
	if id, ok := actionNeeds[name]; ok {
		it, _ := itemByID(id)
		jc.add(Finding{Status: OK, Subject: ref, Item: id, Detail: standardDetail(it)}, loc)
		if name == "actions/checkout" {
			jc.checkoutLFS(ref, with.get("lfs"), loc)
		}
		return
	}
	if actionNeedsNode[name] {
		if who, ok := jc.provided["node"]; ok {
			jc.add(Finding{Status: OK, Subject: ref, Item: "nodejs", Detail: "ジョブの PATH の Node.js を使う。前の" + who + " が用意する"}, loc)
		} else {
			jc.add(Finding{Status: NeedsSetup, Subject: ref, Item: "nodejs",
				Detail: "このアクションはジョブの PATH の Node.js を使うが、前に用意するステップが無い", Hint: hints["nodejs"]}, loc)
		}
		return
	}
	if id, ok := unsupportedActionOwners[owner]; ok {
		jc.add(Finding{Status: Unsupported, Subject: ref, Item: id, Detail: "Docker を使うアクション。pochi のランナーにはコンテナが無い", Hint: hints[id]}, loc)
		return
	}
	if benignActions[name] {
		jc.add(Finding{Status: OK, Subject: ref, Detail: "道具の要らないアクション (ランナーが同梱する Node.js で動く)"}, loc)
		return
	}
	jc.add(Finding{Subject: ref, Detail: "外部のアクション。中で使う道具とコンテナの要否は、静的には分からない (そのアクションの README か action.yml で確かめる)"}, loc)
}

func standardDetail(it runnerenv.Item) string {
	return it.Name + " を使う (" + it.Class.Label() + "。いまは管理者が入れておく)"
}

// checkoutLFS は actions/checkout の lfs を見る。
func (jc *jobCtx) checkoutLFS(ref string, lfs *node, loc Location) {
	s, ok := lfs.scalar()
	if !ok {
		return
	}
	if strings.Contains(s, "${{") {
		jc.add(Finding{Subject: ref + " の lfs", Item: "git-lfs", Detail: "lfs: が式で決まる。true なら git-lfs を使う (標準で提供)"}, loc)
		return
	}
	if strings.EqualFold(s, "true") {
		it, _ := itemByID("git-lfs")
		jc.add(Finding{Status: OK, Subject: ref + " (lfs: true)", Item: "git-lfs", Detail: standardDetail(it)}, loc)
	}
}

// localAction は `./path` のアクションを読み、複合アクションなら中のステップも診断する。
func (jc *jobCtx) localAction(ref string, loc Location, sc stepCtx) {
	if sc.depth >= maxNestedDepth {
		jc.add(Finding{Subject: ref, Detail: "複合アクションの入れ子が深すぎて、これより先は辿っていない"}, loc)
		return
	}
	dir, ok := cleanRel(".", strings.TrimPrefix(ref, "./"))
	if !ok {
		jc.add(Finding{Subject: ref, Detail: "リポジトリの外を指している"}, loc)
		return
	}
	var file string
	for _, n := range []string{"action.yml", "action.yaml"} {
		if p := path.Join(dir, n); jc.c.exists(p) {
			file = p
			break
		}
	}
	if file == "" {
		jc.add(Finding{Subject: ref, Detail: "action.yml が見つからない (ジョブの中で作るものなら、静的には追えない)"}, loc)
		return
	}
	data, err := jc.c.read(file)
	if err != nil {
		jc.add(Finding{Subject: ref, Detail: file + " を読めない (" + err.Error() + ")"}, loc)
		return
	}
	n, err := parseYAML(data)
	if err != nil {
		jc.add(Finding{Subject: ref, Detail: file + " を読めない (" + err.Error() + ")"}, loc)
		return
	}
	runs := n.get("runs")
	using := strings.ToLower(scalarOf(runs.get("using")))
	switch {
	case using == "composite":
		jc.add(Finding{Status: OK, Subject: ref, Detail: "複合アクション。中のステップも診断した"}, loc)
		steps := runs.get("steps")
		if steps == nil || steps.kind != seqNode {
			return
		}
		via := loc.Step
		if loc.Via != "" {
			via = loc.Via
		}
		for i, st := range steps.items {
			jc.step(st, stepCtx{file: file, label: stepLabel(i+1, st), via: via, actionDir: dir, wd: ".", depth: sc.depth + 1})
		}
	case strings.HasPrefix(using, "node"):
		jc.add(Finding{Status: OK, Subject: ref, Detail: "JavaScript のアクション (ランナーが同梱する Node.js で動く)"}, loc)
	case using == "docker":
		jc.add(Finding{Status: Unsupported, Subject: ref, Item: "containers", Detail: "Docker のアクション。pochi のランナーにはコンテナが無い", Hint: hints["containers"]}, loc)
	default:
		jc.add(Finding{Subject: ref, Detail: "runs.using が分からないアクション"}, loc)
	}
}

// run は run: の文面を、シェルに合わせて診断する。first は文面の 1 行目の、ファイルの中の行。
func (jc *jobCtx) run(script string, first int, loc Location, sc stepCtx) {
	shell := strings.Fields(sc.shell)
	sh := "bash"
	if len(shell) > 0 {
		sh = shell[0]
	}
	switch path.Base(sh) {
	case "bash", "sh", "zsh":
	case "pwsh":
		jc.add(Finding{Status: NeedsSetup, Subject: "shell: pwsh", Item: "other-sdks",
			Detail: "PowerShell は標準環境に無い (管理者が選択)", Hint: hints["other-sdks"]}, loc)
		return
	case "powershell", "cmd":
		jc.add(Finding{Status: Unsupported, Subject: "shell: " + sh, Detail: "Windows のランナーだけのシェル",
			Hint: "Windows でだけ動かすなら if: runner.os == 'Windows' を付ける"}, loc)
		return
	case "python":
		jc.command(shellCmd{words: []shellWord{{text: "python"}}}, nil, loc, sc)
		return
	default:
		if strings.Contains(sh, "$") {
			jc.add(Finding{Subject: "shell: " + sh, Detail: "shell: が式や変数で決まる"}, loc)
			return
		}
		jc.command(shellCmd{words: []shellWord{{text: sh}}}, nil, loc, sc)
		return
	}
	scan := scanShell(script)
	if scan.incomplete {
		l := loc
		l.Line = first + scan.badLine - 1
		jc.add(Finding{Subject: "run:", Detail: "引用符・括弧・ヒアドキュメントが閉じておらず、ここから先が読めない"}, l)
	}
	for _, c := range scan.cmds {
		l := loc
		l.Line = first + c.line - 1
		jc.command(c, scan.funcs, l, sc)
	}
}

// resolveRef は、パスの先頭の `${{ github.action_path }}`・`$GITHUB_WORKSPACE` などを根からの相対に置き換える。
// 置き換えたあとも式や変数が残れば ok は false。
func resolveRef(w shellWord, sc stepCtx) (string, bool) {
	s := w.text
	if !w.dynamic {
		return s, true
	}
	type prefix struct {
		forms []string
		to    string
	}
	prefixes := []prefix{
		{[]string{"${{ github.workspace }}", "${{github.workspace}}", "$GITHUB_WORKSPACE", "${GITHUB_WORKSPACE}"}, "."},
	}
	if sc.actionDir != "" {
		prefixes = append(prefixes, prefix{[]string{"${{ github.action_path }}", "${{github.action_path}}", "$GITHUB_ACTION_PATH", "${GITHUB_ACTION_PATH}"}, sc.actionDir})
	}
	if sc.scriptDir != "" {
		prefixes = append(prefixes, prefix{[]string{
			`$(dirname "${BASH_SOURCE[0]}")`, `$(dirname "$BASH_SOURCE")`, `$(dirname "$0")`, `$(dirname -- "$0")`,
			`$(dirname -- "${BASH_SOURCE[0]}")`, `${BASH_SOURCE%/*}`, `${0%/*}`,
		}, sc.scriptDir})
	}
	for _, p := range prefixes {
		for _, f := range p.forms {
			if rest, ok := strings.CutPrefix(s, f); ok && !strings.Contains(rest, "$") {
				return "/" + path.Join(p.to, rest), true // 先頭の / は「根からの相対に直した」印
			}
		}
	}
	return s, false
}

// scriptShells はスクリプトを読み進めるシェル。
var scriptShells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "source": true, ".": true}

// command は 1 つのコマンドを診断する。
func (jc *jobCtx) command(c shellCmd, funcs map[string]bool, loc Location, sc stepCtx) {
	if c.sudo {
		jc.add(Finding{Status: Unsupported, Subject: "sudo", Item: "sudo", Detail: "ジョブ (_pochirunner) は sudo できない", Hint: hints["sudo"]}, loc)
		if c.name() == "sudo" && len(c.words) == 1 {
			return
		}
	}
	w0 := c.words[0]
	name, resolved := resolveRef(w0, sc)
	if !resolved {
		jc.add(Finding{Subject: w0.text, Detail: "変数や式で決まるコマンド。何を呼ぶかは静的には分からない"}, loc)
		return
	}
	if funcs[name] {
		return
	}
	base := path.Base(name)
	// スクリプトを辿る: `./x.sh`・`scripts/x.sh`・`bash x.sh`・`source x`
	if strings.HasPrefix(name, "/") && w0.dynamic {
		jc.script(strings.TrimPrefix(name, "/"), true, loc, sc)
		return
	}
	if strings.Contains(name, "/") && !strings.HasPrefix(name, "/") {
		if base == "gradlew" || base == "mvnw" {
			jc.check("java", nil, loc, name)
			return
		}
		jc.script(name, false, loc, sc)
		return
	}
	if scriptShells[base] {
		if base != "source" && base != "." {
			jc.check(base, nil, loc, "")
		}
		for _, a := range c.words[1:] {
			if strings.HasPrefix(a.text, "-") && !a.dynamic {
				continue
			}
			p, ok := resolveRef(a, sc)
			if !ok {
				jc.add(Finding{Subject: a.text, Detail: "スクリプトのパスが変数や式で決まり、静的には追えない"}, loc)
				return
			}
			defined := jc.script(strings.TrimPrefix(p, "/"), strings.HasPrefix(p, "/") && a.dynamic, loc, sc)
			if (base == "source" || base == ".") && funcs != nil {
				for f := range defined {
					funcs[f] = true // 読み込んだスクリプトの関数は、呼んだ側でも使える
				}
			}
			return
		}
		return
	}
	jc.check(name, c.args(), loc, "")
}

// script はローカルのスクリプトを読み、シェルなら中のコマンドも診断して、中で定義した関数を返す。
// fromRoot なら p は根からの相対、そうでなければ作業ディレクトリからの相対。
func (jc *jobCtx) script(p string, fromRoot bool, loc Location, sc stepCtx) map[string]bool {
	if !fromRoot && sc.wdDynamic {
		jc.add(Finding{Subject: p, Detail: "作業ディレクトリが式で決まり、スクリプトの場所が静的には分からない"}, loc)
		return nil
	}
	base := sc.wd
	if fromRoot {
		base = "."
	}
	rel, ok := cleanRel(base, p)
	if !ok {
		jc.add(Finding{Subject: p, Detail: "リポジトリの外のスクリプト"}, loc)
		return nil
	}
	if sc.depth >= maxNestedDepth {
		jc.add(Finding{Subject: rel, Detail: "スクリプトの入れ子が深すぎて、これより先は辿っていない"}, loc)
		return nil
	}
	data, err := jc.c.read(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			jc.add(Finding{Subject: rel, Detail: "スクリプトが見つからない (ジョブの中で作るものなら、静的には追えない)"}, loc)
		} else {
			jc.add(Finding{Subject: rel, Detail: "スクリプトを読めない (" + err.Error() + ")"}, loc)
		}
		return nil
	}
	text := string(data)
	if strings.IndexByte(text, 0) >= 0 {
		return nil // リポジトリに置いたプログラム。中は見ない
	}
	if interp := shebang(text); interp != "" && !scriptShells[interp] {
		jc.check(interp, nil, loc, "")
		return nil
	}
	jc.add(Finding{Status: OK, Subject: rel, Detail: "スクリプトを読み、中のコマンドも診断した"}, loc)
	via := loc.Step
	if loc.Via != "" {
		via = loc.Via
	}
	scan := scanShell(text)
	inner := sc
	inner.depth++
	inner.scriptDir = path.Dir(rel)
	if scan.incomplete {
		jc.add(Finding{Subject: rel, Detail: "引用符・括弧・ヒアドキュメントが閉じておらず、ここから先が読めない"}, Location{File: rel, Line: scan.badLine, Via: via})
	}
	for _, c := range scan.cmds {
		jc.command(c, scan.funcs, Location{File: rel, Line: c.line, Via: via}, inner)
	}
	return scan.funcs
}

// shebang は #! の行が指すインタープリタの名前を返す。無ければ空。
func shebang(text string) string {
	if !strings.HasPrefix(text, "#!") {
		return ""
	}
	line, _, _ := strings.Cut(text[2:], "\n")
	f := strings.Fields(line)
	if len(f) == 0 {
		return ""
	}
	name := path.Base(f[0])
	if name == "env" {
		for _, a := range f[1:] {
			if !strings.HasPrefix(a, "-") {
				return path.Base(a)
			}
		}
		return ""
	}
	return name
}

// check はコマンドの名前 (と引数) を標準環境に照らす。display が空でなければ、Subject にはそれを出す。
func (jc *jobCtx) check(name string, args []string, loc Location, display string) {
	lookup := name
	if strings.HasPrefix(name, "/") {
		if _, ok := commandItem(name); !ok {
			lookup = path.Base(name)
		}
	}
	subject := lookup
	if display != "" {
		subject = display
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	item, known := commandItem(lookup)
	defer jc.provides(lookup, args, loc)

	if who, ok := jc.provided[lookup]; ok {
		jc.add(Finding{Status: OK, Subject: subject, Item: item.ID, Detail: "前の" + who + " が用意する"}, loc)
		return
	}
	switch lookup {
	case "brew":
		if brewMutating[arg(0)] {
			jc.add(Finding{Status: Unsupported, Subject: "brew " + arg(0), Item: "brew-install-in-job",
				Detail: "Homebrew は管理者の持ち物で、ジョブからは書けない", Hint: hints["brew-install-in-job"]}, loc)
			return
		}
	case "git":
		if arg(0) == "lfs" {
			it, _ := itemByID("git-lfs")
			jc.add(Finding{Status: OK, Subject: "git lfs", Item: "git-lfs", Detail: standardDetail(it)}, loc)
		}
	case "xcode-select":
		for _, a := range args {
			if a == "-s" || a == "--switch" || a == "-r" || a == "--reset" || a == "--install" {
				jc.add(Finding{Status: Unsupported, Subject: "xcode-select " + a, Item: "sudo",
					Detail: "管理者権限が要る", Hint: "Xcode の版はワークフローで DEVELOPER_DIR を指して選ぶ"}, loc)
				return
			}
		}
		return
	case "installer":
		jc.add(Finding{Status: Unsupported, Subject: "installer", Item: "sudo", Detail: "パッケージを入れるには管理者権限が要る", Hint: hints["sudo"]}, loc)
		return
	case "python3", "pip3":
		jc.add(Finding{Subject: subject, Item: "python",
			Detail: "Command Line Tools の " + lookup + " (Python 3.9) が動く。版を当てにするなら、ワークフローで用意する", Hint: hints["python"]}, loc)
		return
	case "yarn", "pnpm":
		if who, ok := jc.provided["node"]; ok {
			jc.add(Finding{Subject: subject, Item: "nodejs",
				Detail: "前の" + who + " だけでは入らないことがある", Hint: "前に corepack enable か pnpm/action-setup を置く"}, loc)
			return
		}
	case "mapfile", "readarray":
		jc.add(Finding{Subject: subject, Detail: "macOS の bash は 3.2 で、" + lookup + " が無い",
			Hint: "管理者が Homebrew の bash を入れ、shell: /opt/homebrew/bin/bash {0} で使う"}, loc)
		return
	}
	if (lookup == "npx" || lookup == "pnpm" || lookup == "yarn") && slices.Contains(args, "playwright") && slices.Contains(args, "--with-deps") {
		jc.add(Finding{Subject: "playwright install --with-deps", Item: "playwright-browsers",
			Detail: "--with-deps は Linux の依存を sudo で入れるためのもの", Hint: hints["playwright-browsers"]}, loc)
	}
	if linuxOnly[lookup] {
		jc.add(Finding{Status: Unsupported, Subject: subject, Detail: "Linux にしか無いコマンド", Hint: hints["linux-only"]}, loc)
		return
	}
	if known {
		jc.classify(subject, item, loc)
		return
	}
	if baseCommands[lookup] {
		return
	}
	jc.add(Finding{Subject: subject, Detail: "標準環境の表に無いコマンド。この Mac に入っているか、ジョブの中で入れているかを確かめる"}, loc)
}

// classify は、標準環境の項目の分類で判定する。
func (jc *jobCtx) classify(subject string, it runnerenv.Item, loc Location) {
	switch it.Class {
	case runnerenv.Standard:
		jc.add(Finding{Status: OK, Subject: subject, Item: it.ID, Detail: standardDetail(it)}, loc)
	case runnerenv.AdminChoice:
		jc.add(Finding{Status: NeedsSetup, Subject: subject, Item: it.ID,
			Detail: it.Name + " (管理者が選択)。この Mac に入っているかを管理者に確かめる", Hint: hints[it.ID]}, loc)
	case runnerenv.Workflow:
		jc.add(Finding{Status: NeedsSetup, Subject: subject, Item: it.ID,
			Detail: it.Name + " (ワークフローで準備)。前に用意するステップが無い", Hint: providerHint(it.ID)}, loc)
	case runnerenv.Unsupported:
		detail := map[runnerenv.ID]string{
			"containers": "pochi のランナーにはコンテナが無い",
			"sudo":       "ジョブ (_pochirunner) は sudo できない",
			"apt":        "apt は Linux のもの",
		}[it.ID]
		if detail == "" {
			detail = it.Name + " は pochi のランナーでは動かない"
		}
		jc.add(Finding{Status: Unsupported, Subject: subject, Item: it.ID, Detail: detail, Hint: hints[it.ID]}, loc)
	}
}

// provides は、後ろのステップで使えるようになるコマンドを覚える (`corepack enable`・`npm install -g`・`go install`)。
func (jc *jobCtx) provides(name string, args []string, loc Location) {
	who := loc.Step
	if who == "" {
		who = loc.String()
	}
	switch name {
	case "corepack":
		if len(args) > 0 && args[0] == "enable" {
			jc.provided["yarn"] = who + " の corepack enable"
			jc.provided["pnpm"] = who + " の corepack enable"
		}
	case "npm":
		if len(args) == 0 || !(args[0] == "install" || args[0] == "i" || args[0] == "add") ||
			!(slices.Contains(args, "-g") || slices.Contains(args, "--global")) {
			return
		}
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			pkg := a
			if strings.HasPrefix(pkg, "@") {
				if _, after, ok := strings.Cut(pkg, "/"); ok {
					pkg = after
				}
			}
			pkg, _, _ = strings.Cut(pkg, "@")
			jc.provided[pkg] = who + " の npm install -g"
		}
	case "go":
		if len(args) > 1 && args[0] == "install" {
			for _, a := range args[1:] {
				if strings.HasPrefix(a, "-") {
					continue
				}
				pkg, _, _ := strings.Cut(a, "@")
				jc.provided[path.Base(pkg)] = who + " の go install"
			}
		}
	}
}

// Package runner は、公式のランナー (actions/runner) をこのマシンに導入し、organization に登録・登録解除する
// (docs/decisions/0020)。
//
// 1 インスタンスは `<ランナーの置き場>/<名前>/` の 1 ディレクトリで、名前は `<マシン ID>-<連番>`。
// pochi が作ったディレクトリには印 (MarkerName) を置き、印の無いものには触れない。
//
// このパッケージの操作は、ランナーを動かすユーザー (`_pochi`) として呼ぶ。管理者権限は使わない。
// LaunchDaemon への登録は internal/service が受け持つ。
// GitHub へは Manager の Tokens と HTTPClient、マシンへは Commander を通るので、テストでは差し替える。
package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/service"
)

// MaxIndex はランナー名の連番の上限。
const MaxIndex = 999

var (
	// ErrNotManaged は、印の無い (pochi が作っていない) ディレクトリを操作しようとしたときに返す。
	ErrNotManaged = errors.New("runner: pochi が作ったランナーではない")
	// ErrInvalidSpec は、Spec の値が設定のスキーマ (docs/design/config-repo.md) に合わないときに返す。
	ErrInvalidSpec = errors.New("runner: ランナーの指定が使えない")
)

// Manager はランナーのインスタンスを作り、消し、一覧する。
// List と Get はマシンのディレクトリを読むだけで、Tokens・Cmd が無くても使える。
type Manager struct {
	// Layout はランナーの置き場と、ランナーを動かすユーザー。
	Layout service.Layout
	// Tokens は GitHub API に渡すトークンの取得元 (登録先の organization のインストールトークン)。
	Tokens ghauth.TokenSource
	// Cmd は config.sh を実行する境界。
	Cmd Commander
	// HTTPClient は GitHub API と配布物の取得に使う。nil なら http.DefaultClient
	// (配布物の取得は長いので全体の打ち切りは置かず、ctx で止める)。
	HTTPClient *http.Client
	// APIBaseURL は GitHub API のベース URL。空なら ghauth.DefaultBaseURL。
	APIBaseURL string
	// WebURL は GitHub の Web のベース URL。空なら DefaultWebURL。
	WebURL string
	// ReleaseURL は actions/runner の最新リリースの情報の取得元。空なら DefaultReleaseURL。
	ReleaseURL string
	// Platform は配布物のプラットフォーム (osx-arm64・osx-x64)。空なら DefaultPlatform。
	Platform string
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return http.DefaultClient
}

// Spec は、作るランナー 1 インスタンスの指定。設定の runners[] の 1 項目から count を除いたもの。
type Spec struct {
	// MachineID はマシン ID (pochi.yaml の id)。ランナー名の前半になる。
	MachineID string
	// Scope は登録先 (org:<org>)。
	Scope config.Scope
	// Group は runner group。空なら config.DefaultRunnerGroup。
	Group string
	// Labels は追加のラベル。
	Labels []string
}

// Instance は pochi が作ったランナー 1 インスタンス。印 (MarkerName) に書いてある、登録したときの値を持つ。
type Instance struct {
	// Name はランナー名 (`<マシン ID>-<連番>`)。GitHub での名前で、ディレクトリと LaunchDaemon の名前でもある。
	Name string
	// MachineID・Scope・Group・Labels は登録したときの指定。
	MachineID string
	Scope     config.Scope
	Group     string
	Labels    []string
	// RunnerVersion は導入したときの actions/runner の版。ランナーは自分で更新するので、動いている版とは限らない。
	RunnerVersion string
	// Registered は config.sh による登録が済んだか。false なら登録の途中で止まった作りかけで、Remove で片付ける。
	Registered bool
	// Dir はインスタンスのディレクトリ。
	Dir string
}

// withDefaults は、省かれた Group に既定値を入れた Spec を返す。
func (s Spec) withDefaults() Spec {
	if s.Group == "" {
		s.Group = config.DefaultRunnerGroup
	}
	return s
}

// Validate は s を設定のスキーマ (pochi.yaml の id と runners[] の項目) と同じ規則で確かめる。
// 合わなければ ErrInvalidSpec を返す。
func (s Spec) Validate() error {
	s = s.withDefaults()
	// 規則の正本は internal/config にある。1 項目だけの設定を組み立てて、同じ検査に通す
	cfg := config.Config{
		Version: config.Version,
		ID:      s.MachineID,
		Sync:    config.Sync{Interval: config.DefaultSyncInterval},
		GitHub:  config.GitHub{AppID: 1},
		Runners: []config.Runner{{Scope: s.Scope, Group: s.Group, Count: 1, Labels: s.Labels}},
	}
	if problems := cfg.Validate(); len(problems) > 0 {
		msgs := make([]string, len(problems))
		for i, p := range problems {
			msgs[i] = strings.TrimPrefix(p.Field, "runners[0].") + ": " + p.Message
		}
		return fmt.Errorf("%w: %s", ErrInvalidSpec, strings.Join(msgs, "; "))
	}
	return nil
}

// Add はランナーを 1 インスタンス足す: 最新の actions/runner を取得して確かめ、空いている最小の連番の
// ディレクトリに展開し、organization に登録する。LaunchDaemon への登録 (起動) は行わない。
//
// 途中で失敗したら、作ったディレクトリを消して誤りを返す。GitHub の側に登録だけが残った場合は、
// 次の Add が同じ名前を `--replace` で登録し直すので、やり直せば収束する。
func (m *Manager) Add(ctx context.Context, spec Spec) (Instance, error) {
	spec = spec.withDefaults()
	if err := spec.Validate(); err != nil {
		return Instance{}, err
	}
	org, _ := spec.Scope.Org() // Validate が確かめてある
	if m.Cmd == nil {
		return Instance{}, errors.New("runner: コマンドの実行先が無い")
	}
	if info, err := os.Stat(m.Layout.RunnersDir); err != nil || !info.IsDir() {
		return Instance{}, fmt.Errorf("runner: ランナーの置き場 %s が無い (先に %s ユーザーと置き場を用意する)",
			m.Layout.RunnersDir, m.Layout.User)
	}

	// 権限の不足は、100 MB を超える取得の前に分かるようにする。登録トークンは 1 時間使える
	token, err := m.runnerToken(ctx, org, registrationToken)
	if err != nil {
		return Instance{}, err
	}
	rel, err := m.LatestRelease(ctx)
	if err != nil {
		return Instance{}, err
	}
	archive, err := m.fetch(ctx, rel)
	if err != nil {
		return Instance{}, err
	}

	inst := Instance{
		MachineID:     spec.MachineID,
		Scope:         spec.Scope,
		Group:         spec.Group,
		Labels:        spec.Labels,
		RunnerVersion: rel.Version,
	}
	if inst.Name, inst.Dir, err = m.claimDir(spec.MachineID); err != nil {
		return Instance{}, err
	}
	if err := m.install(ctx, archive, inst, token); err != nil {
		// 作りかけを残さない。消せなかったときは、印があれば Remove で片付けられる
		if rerr := os.RemoveAll(inst.Dir); rerr != nil {
			err = fmt.Errorf("%w (作りかけの %s も消せなかった: %v)", err, inst.Dir, rerr)
		}
		return Instance{}, err
	}
	inst.Registered = true
	if err := writeMarker(inst); err != nil {
		return Instance{}, fmt.Errorf("%w (登録は済んでいる。%s を Remove してからやり直す)", err, inst.Name)
	}
	return inst, nil
}

// install は、確保したディレクトリに展開し、pochi のファイルを置いて、登録する。
func (m *Manager) install(ctx context.Context, archive string, inst Instance, token string) error {
	if err := extract(archive, inst.Dir); err != nil {
		return err
	}
	if err := m.provision(inst); err != nil {
		return err
	}
	cmd, err := m.RegisterCommand(inst, token)
	if err != nil {
		return err
	}
	if out, err := m.Cmd.Run(ctx, cmd); err != nil {
		return fmt.Errorf("runner: %s を登録できない: %w", inst.Name, commandError(err, out, token))
	}
	return nil
}

// claimDir は、`<マシン ID>-<連番>` のうち空いている最小の連番のディレクトリを作り、名前と場所を返す。
// 印の有無にかかわらず、既にある名前は使わない (手で置かれたものに重ねない)。
// 作るのと確かめるのを Mkdir 1 回で済ませるので、並行して呼ばれても同じ名前を 2 度渡さない。
func (m *Manager) claimDir(machineID string) (name, dir string, err error) {
	for n := 1; n <= MaxIndex; n++ {
		name = fmt.Sprintf("%s-%d", machineID, n)
		dir = m.Layout.RunnerDir(name)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return name, dir, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", "", fmt.Errorf("runner: ランナーのディレクトリを作れない: %w", err)
		}
	}
	return "", "", fmt.Errorf("runner: %s-1 から %s-%d まで、すべて使われている", machineID, machineID, MaxIndex)
}

// RegisterCommand は inst を登録する config.sh の呼び出しを返す。
// 実行する前に見せるときは、token に伏せ字を渡す。
//
// `--replace` を付けるのは、GitHub の側に同じ名前の登録だけが残っていても (前回の失敗や、ディレクトリを
// 手で消した跡) 登録し直せるようにするため。名前にはマシン ID が入り、マシン ID は organization の中で
// 重ならない約束 (docs/decisions/0011) なので、同じ名前の登録はこのマシンのものとみなす。
func (m *Manager) RegisterCommand(inst Instance, token string) (Command, error) {
	org, ok := inst.Scope.Org()
	if !ok {
		return Command{}, fmt.Errorf("%w: scope %q", ErrInvalidSpec, inst.Scope)
	}
	web := m.WebURL
	if web == "" {
		web = DefaultWebURL
	}
	argv := []string{
		filepath.Join(inst.Dir, "config.sh"),
		"--unattended",
		"--url", strings.TrimRight(web, "/") + "/" + org,
		"--token", token,
		"--name", inst.Name,
		"--runnergroup", inst.Group,
		"--replace",
	}
	if len(inst.Labels) > 0 {
		argv = append(argv, "--labels", strings.Join(inst.Labels, ","))
	}
	return m.command(inst, argv)
}

// command は、inst のディレクトリで argv を実行する Command を組み立てる。
//
// 環境変数は LaunchDaemon に渡すもの (internal/service の RunnerJob) にそろえる。config.sh は実行時の PATH を
// ランナーのディレクトリの `.path` に写し取り、ジョブの PATH に使うので、管理者のシェルの環境で実行すると
// LaunchDaemon として動くときと食い違う。
func (m *Manager) command(inst Instance, argv []string) (Command, error) {
	job, err := m.Layout.RunnerJob(inst.Name, inst.Dir)
	if err != nil {
		return Command{}, err
	}
	var env []string
	for key, value := range job.Environment {
		// run.sh のための変数。config.sh には要らない
		if key != "RUNNER_MANUALLY_TRAP_SIG" {
			env = append(env, key+"="+value)
		}
	}
	sort.Strings(env)
	return Command{Argv: argv, Dir: inst.Dir, Env: env}, nil
}

// Get は name のインスタンスを返す。印が無ければ ErrNotManaged。
func (m *Manager) Get(name string) (Instance, error) {
	// 名前はパスに入る。使える文字の規則は LaunchDaemon のラベルと同じ
	if _, err := service.RunnerLabel(name); err != nil {
		return Instance{}, err
	}
	return readMarker(m.Layout.RunnerDir(name))
}

// List は pochi が作ったインスタンスを名前順に返す。印の無いディレクトリは数えない。
// 印が壊れているものがあれば誤りにする (pochi のランナーを黙って見落とさない)。
func (m *Manager) List() ([]Instance, error) {
	entries, err := os.ReadDir(m.Layout.RunnersDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("runner: ランナーの置き場を読めない: %w", err)
	}
	var list []Instance
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		inst, err := readMarker(filepath.Join(m.Layout.RunnersDir, entry.Name()))
		if errors.Is(err, ErrNotManaged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		list = append(list, inst)
	}
	return list, nil
}

// Remove は name のインスタンスを消す: GitHub の登録を解除し (`config.sh remove`)、ディレクトリを消す。
// 印の無いディレクトリには触れず、ErrNotManaged を返す。
//
// 呼ぶ前に、LaunchDaemon を外してランナーを止めておく (動いたまま消すと、launchd が無いディレクトリの
// run.sh を起こし続ける)。登録の解除に失敗したらディレクトリは残すので、原因を直してやり直せる。
func (m *Manager) Remove(ctx context.Context, name string) error {
	return m.remove(ctx, name, true)
}

// Forget は name のインスタンスを、GitHub の登録を解除せずに消す: ディレクトリと job hook の受け口だけを片付ける。
// GitHub の側で登録が既に消えたランナー (14 日つながらなかったものなど) に使う (docs/decisions/0035)。
// そのとき `config.sh remove` は、消す相手が無くて失敗し、手元のファイルを残すことがある。
//
// 登録が実は残っていても、GitHub に孤児は残らない。次の Add が同じ名前を `--replace` で登録し直し、古い登録を置き換える。
// 印の無いディレクトリには触れず、ErrNotManaged を返す。呼ぶ前に LaunchDaemon を外しておくのは Remove と同じ。
func (m *Manager) Forget(name string) error {
	return m.remove(context.Background(), name, false)
}

func (m *Manager) remove(ctx context.Context, name string, unregister bool) error {
	inst, err := m.Get(name)
	if err != nil {
		return err
	}
	// 登録が済んでいない作りかけは、解除するものが無い。GitHub の側に登録だけが残っていても、
	// 次の Add が同じ名前を登録し直す
	if unregister && inst.Registered {
		if err := m.unregister(ctx, inst); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(inst.Dir); err != nil {
		return fmt.Errorf("runner: %s を消せない: %w", inst.Dir, err)
	}
	// 受け口に残ったイベントを片付ける。消さないと、もういないランナーのファイルが残り続け、
	// エージェントが起動のたびに読み直す (docs/decisions/0018)。ランナーは止まっているので、書き足す hook はいない
	if err := m.removeInbox(name); err != nil {
		return fmt.Errorf("runner: %s は消したが、job hook の受け口のファイルを消せない (手で消す): %w", name, err)
	}
	return nil
}

func (m *Manager) unregister(ctx context.Context, inst Instance) error {
	org, ok := inst.Scope.Org()
	if !ok {
		return fmt.Errorf("runner: %s の印の scope %q を読めない", inst.Name, inst.Scope)
	}
	if m.Cmd == nil {
		return errors.New("runner: コマンドの実行先が無い")
	}
	token, err := m.runnerToken(ctx, org, removeToken)
	if err != nil {
		return err
	}
	cmd, err := m.command(inst, []string{filepath.Join(inst.Dir, "config.sh"), "remove", "--token", token})
	if err != nil {
		return err
	}
	if out, err := m.Cmd.Run(ctx, cmd); err != nil {
		return fmt.Errorf("runner: %s の登録を解除できない: %w", inst.Name, commandError(err, out, token))
	}
	return nil
}

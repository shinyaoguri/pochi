package service

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeCommander は実行されたコマンドを記録し、マシンには触らない。
// launchctl print には loaded にあるラベルだけ成功を返し、bootout はそのラベルを loaded から外す。
type fakeCommander struct {
	calls   []string
	loaded  map[string]string // ラベル → launchctl print の出力
	users   string            // dscl . -list /Users UniqueID の出力
	groups  string            // dscl . -list /Groups PrimaryGroupID の出力
	members string            // dscl . -list /Groups GroupMembership の出力
	// records は、dscl -plist . -read <パス> の出力 (パス → plist)。無いパスはレコードが無いと答える。
	// 名前だけの一覧 (dscl . -list /Users・/Groups) は、users・groups の名前と records のパスから作る。
	records map[string]string
	// fail に一致する (前方一致) コマンドは失敗させる。
	fail string
	// stuck なら、bootout しても loaded から外れない。
	stuck bool
	// disabled は launchd の無効の表 (ラベル → 無効か)。enable・disable が書き換え、print-disabled が読む。
	// 表に無いラベルは、印が付いていない (print-disabled の一覧に出ない)。無効のラベルは bootstrap が失敗する (実物と同じ)。
	disabled map[string]bool
	// oldDisabledForm なら、print-disabled が古い macOS の形 (`=> true` / `=> false`) で答える。
	oldDisabledForm bool
	// printDisabled が空でなければ、print-disabled は表を使わずにこれをそのまま返す。
	printDisabled string
	// missing なら、コマンドを起動できない (launchctl が無い OS)。
	missing bool
}

func (f *fakeCommander) Run(_ context.Context, argv []string) ([]byte, error) {
	line := Quote(argv)
	f.calls = append(f.calls, line)
	if f.missing {
		return nil, errors.New("exec: no such file or directory")
	}
	if f.fail != "" && strings.HasPrefix(line, f.fail) {
		return []byte("boom"), &ExitError{Argv: argv, Code: 1, Output: "boom"}
	}
	switch {
	case strings.HasPrefix(line, launchctlPath+" print system/"):
		out, ok := f.loaded[strings.TrimPrefix(argv[2], "system/")]
		if !ok {
			return nil, &ExitError{Argv: argv, Code: 113, Output: "Could not find service"}
		}
		return []byte(out), nil
	case strings.HasPrefix(line, launchctlPath+" bootout system/"):
		if !f.stuck {
			delete(f.loaded, strings.TrimPrefix(argv[2], "system/"))
		}
	case line == launchctlPath+" print-disabled system":
		if f.printDisabled != "" {
			return []byte(f.printDisabled), nil
		}
		return []byte(f.disabledOutput()), nil
	case strings.HasPrefix(line, launchctlPath+" enable system/"):
		f.setDisabled(strings.TrimPrefix(argv[2], "system/"), false)
	case strings.HasPrefix(line, launchctlPath+" disable system/"):
		f.setDisabled(strings.TrimPrefix(argv[2], "system/"), true)
	case strings.HasPrefix(line, launchctlPath+" bootstrap system "):
		label := strings.TrimSuffix(filepath.Base(argv[3]), ".plist")
		if f.disabled[label] {
			msg := "Bootstrap failed: 5: Input/output error"
			return []byte(msg), &ExitError{Argv: argv, Code: 5, Output: msg}
		}
		if f.loaded == nil {
			f.loaded = map[string]string{}
		}
		f.loaded[label] = ""
	case line == dsclPath+" . -list /Users UniqueID":
		return []byte(f.users), nil
	case line == dsclPath+" . -list /Groups PrimaryGroupID":
		return []byte(f.groups), nil
	case line == dsclPath+" . -list /Groups GroupMembership":
		return []byte(f.members), nil
	case line == dsclPath+" . -list /Users":
		return f.names("/Users/", f.users), nil
	case line == dsclPath+" . -list /Groups":
		return f.names("/Groups/", f.groups), nil
	case strings.HasPrefix(line, dsclPath+" -plist . -read "):
		out, ok := f.records[argv[len(argv)-1]]
		if !ok {
			msg := "<dscl_cmd> DS Error: -14136 (eDSRecordNotFound)"
			return []byte(msg), &ExitError{Argv: argv, Code: 56, Output: msg}
		}
		return []byte(out), nil
	}
	return nil, nil
}

func (f *fakeCommander) setDisabled(label string, disabled bool) {
	if f.disabled == nil {
		f.disabled = map[string]bool{}
	}
	f.disabled[label] = disabled
}

// disabledOutput は、無効の表から `launchctl print-disabled system` の出力を作る。
func (f *fakeCommander) disabledOutput() string {
	labels := slices.Sorted(maps.Keys(f.disabled))
	var b strings.Builder
	b.WriteString("disabled services = {\n")
	for _, label := range labels {
		value := map[bool]string{true: "disabled", false: "enabled"}[f.disabled[label]]
		if f.oldDisabledForm {
			value = map[bool]string{true: "true", false: "false"}[f.disabled[label]]
		}
		b.WriteString("\t\"" + label + "\" => " + value + "\n")
	}
	// 無効の一覧のあとに別の一覧を続ける。同じラベルがあっても、無効の一覧だけを読むことを確かめるため
	b.WriteString("}\n\nlogin item associations = {\n\t\"" + runnerLabel + "\" => disabled\n}\n")
	return b.String()
}

// names は、名前だけの一覧 (dscl . -list /Users など) の出力を、番号つきの一覧 ids と records のパスから作る。
// 実物と同じく、属性の無いレコードも名前だけ出る。
func (f *fakeCommander) names(prefix, ids string) []byte {
	var names []string
	for _, line := range strings.Split(ids, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			names = append(names, fields[0])
		}
	}
	for path := range f.records {
		if name, ok := strings.CutPrefix(path, prefix); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return []byte(strings.Join(names, "\n") + "\n")
}

// mutations は、記録したコマンドのうち読むだけのもの (launchctl print・print-disabled・dscl -list・dscl -read) を除いて返す。
func (f *fakeCommander) mutations() []string {
	var out []string
	for _, call := range f.calls {
		if strings.HasPrefix(call, launchctlPath+" print ") || strings.HasPrefix(call, launchctlPath+" print-disabled ") || strings.Contains(call, " -list") || strings.Contains(call, " -read ") {
			continue
		}
		out = append(out, call)
	}
	return out
}

func newManager(t *testing.T, cmd *fakeCommander) *Manager {
	t.Helper()
	l := DefaultLayout()
	l.LaunchDaemonsDir = t.TempDir()
	l.LogDir = t.TempDir()
	return &Manager{Layout: l, Cmd: cmd, Sleep: func(time.Duration) {}}
}

func stepLines(steps []Step) []string {
	lines := make([]string, len(steps))
	for i, s := range steps {
		lines[i] = s.String()
	}
	return lines
}

func testJob(t *testing.T, m *Manager) Job {
	t.Helper()
	job, err := m.Layout.RunnerJob("mac-01", m.Layout.RunnerDir("mac-01"))
	if err != nil {
		t.Fatal(err)
	}
	return job
}

const runnerLabel = "io.github.shinyaoguri.pochi.runner.mac-01"

// readyLog は、job のログファイルを用意済みにする (前に入れたときに作られたもの)。
func readyLog(t *testing.T, job Job) {
	t.Helper()
	if err := os.WriteFile(job.LogPath, []byte("前のログ\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// テストの job はランナーなので、ログはジョブを動かす _pochirunner の物にする。
func createLogLine(job Job) string {
	return Quote([]string{"/usr/bin/install", "-o", "_pochirunner", "-g", "_pochirunner", "-m", "644", "/dev/null", job.LogPath})
}

func TestPlanInstallFresh(t *testing.T) {
	cmd := &fakeCommander{}
	m := newManager(t, cmd)
	job := testJob(t, m)
	steps, err := m.PlanInstall(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	path := m.Layout.PlistPath(runnerLabel)
	data, _ := job.Plist()
	want := []string{
		Step{Kind: StepWriteFile, Path: path, Data: data}.String(),
		createLogLine(job),
		"/bin/launchctl enable system/" + runnerLabel,
		"/bin/launchctl bootstrap system " + path,
	}
	if got := stepLines(steps); !reflect.DeepEqual(got, want) {
		t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
	}
	// 計画を作るだけでは、マシンの状態を変えない
	if got := cmd.mutations(); len(got) != 0 {
		t.Errorf("計画の段階で状態を変えるコマンドを実行した: %q", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("計画の段階で plist を書いた")
	}

	var log bytes.Buffer
	if err := m.Apply(context.Background(), steps, &log); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, data) {
		t.Errorf("置かれた plist が違う:\n%s", written)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Errorf("plist の権限 = %o, want 644", info.Mode().Perm())
	}
	if got := cmd.mutations(); !reflect.DeepEqual(got, want[1:]) {
		t.Errorf("実行したコマンドが違う:\n got %q\nwant %q", got, want[1:])
	}
	// 実行する内容を、実行の記録として書き出す
	if !strings.Contains(log.String(), "/bin/launchctl bootstrap system "+path) {
		t.Errorf("実行した内容が記録に無い:\n%s", log.String())
	}
}

func TestPlanInstallUnchangedIsNoop(t *testing.T) {
	cmd := &fakeCommander{loaded: map[string]string{runnerLabel: ""}}
	m := newManager(t, cmd)
	job := testJob(t, m)
	readyLog(t, job)
	data, _ := job.Plist()
	if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), data, 0o644); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanInstall(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 0 {
		t.Errorf("変わっていないのに操作がある: %q", stepLines(steps))
	}
}

func TestPlanInstallChangedReloads(t *testing.T) {
	cmd := &fakeCommander{loaded: map[string]string{runnerLabel: ""}}
	m := newManager(t, cmd)
	job := testJob(t, m)
	readyLog(t, job)
	path := m.Layout.PlistPath(runnerLabel)
	if err := os.WriteFile(path, []byte("古い内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanInstall(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(context.Background(), steps, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/bin/launchctl bootout system/" + runnerLabel,
		"/bin/launchctl enable system/" + runnerLabel,
		"/bin/launchctl bootstrap system " + path,
	}
	if got := cmd.mutations(); !reflect.DeepEqual(got, want) {
		t.Errorf("実行したコマンドが違う:\n got %q\nwant %q", got, want)
	}
	data, _ := job.Plist()
	if written, _ := os.ReadFile(path); !bytes.Equal(written, data) {
		t.Errorf("plist が新しい内容になっていない:\n%s", written)
	}
	// 既にあったファイルの権限も、launchd が読む形にそろえる
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Errorf("plist の権限 = %o, want 644", info.Mode().Perm())
	}
}

// 同じ plist が置かれているが読み込まれていない (stop した) ときは、書き直さずに登録だけする。
func TestPlanInstallSameButNotLoaded(t *testing.T) {
	cmd := &fakeCommander{}
	m := newManager(t, cmd)
	job := testJob(t, m)
	readyLog(t, job)
	data, _ := job.Plist()
	path := m.Layout.PlistPath(runnerLabel)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanInstall(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/bin/launchctl enable system/" + runnerLabel,
		"/bin/launchctl bootstrap system " + path,
	}
	if got := stepLines(steps); !reflect.DeepEqual(got, want) {
		t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
	}
}

// Reloads は、PlanInstall の操作が、読み込み済みのサービスを launchd から外す (動いているプロセスが止まる) ときだけ真。
func TestReloads(t *testing.T) {
	tests := []struct {
		name   string
		loaded bool
		plist  []byte // nil なら置かれていない。
		log    bool
		want   bool
	}{
		{"初めて", false, nil, false, false},
		{"止めてある (同じ定義で読み込まれていない)", false, []byte("same"), true, false},
		{"変わっていない", true, []byte("same"), true, false},
		{"読み込み済みで定義が変わる", true, []byte("古い内容"), true, true},
		{"読み込み済みでログファイルが無い", true, []byte("same"), false, true},
		{"読み込まれていないで定義が変わる", false, []byte("古い内容"), true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &fakeCommander{loaded: map[string]string{}}
			if tt.loaded {
				cmd.loaded[runnerLabel] = ""
			}
			m := newManager(t, cmd)
			job := testJob(t, m)
			if tt.log {
				readyLog(t, job)
			}
			if tt.plist != nil {
				data := tt.plist
				if string(data) == "same" {
					data, _ = job.Plist()
				}
				if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			steps, err := m.PlanInstall(context.Background(), job)
			if err != nil {
				t.Fatal(err)
			}
			if got := Reloads(steps); got != tt.want {
				t.Errorf("Reloads = %v, want %v (操作: %q)", got, tt.want, stepLines(steps))
			}
		})
	}
}

func TestPlanInstallRejectsInvalidJob(t *testing.T) {
	m := newManager(t, &fakeCommander{})
	job := testJob(t, m)
	job.UserName = "root"
	if _, err := m.PlanInstall(context.Background(), job); err == nil {
		t.Error("root で動かす定義を受け付けた")
	}
}

// launchctl を起動できないときは、「読み込まれていない」と取り違えずに誤りを返す。
func TestPlanFailsWhenLaunchctlMissing(t *testing.T) {
	m := newManager(t, &fakeCommander{missing: true})
	if _, err := m.PlanInstall(context.Background(), testJob(t, m)); err == nil {
		t.Error("launchctl を起動できないのに計画ができた")
	}
	if _, err := m.Status(context.Background(), runnerLabel); err == nil {
		t.Error("launchctl を起動できないのに状態を返した")
	}
}

func TestApplyStopsAtFirstFailure(t *testing.T) {
	cmd := &fakeCommander{fail: "/bin/launchctl enable"}
	m := newManager(t, cmd)
	steps, err := m.PlanInstall(context.Background(), testJob(t, m))
	if err != nil {
		t.Fatal(err)
	}
	err = m.Apply(context.Background(), steps, &bytes.Buffer{})
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("err = %v, want 終了コード 1 の ExitError", err)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("誤りにコマンドの出力が無い: %v", err)
	}
	for _, call := range cmd.mutations() {
		if strings.Contains(call, "bootstrap") {
			t.Errorf("失敗のあとも続けて実行した: %q", cmd.mutations())
		}
	}
}

// bootout しても launchd から外れないときは、待ちの上限で諦める (永遠に待たない)。
func TestApplyWaitGivesUp(t *testing.T) {
	cmd := &fakeCommander{loaded: map[string]string{runnerLabel: ""}, stuck: true}
	m := newManager(t, cmd)
	var slept int
	m.Sleep = func(time.Duration) { slept++ }
	steps, err := m.PlanUninstall(context.Background(), runnerLabel)
	if err != nil {
		t.Fatal(err)
	}
	err = m.Apply(context.Background(), steps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "待っても") {
		t.Fatalf("err = %v, want 待ちの上限の誤り", err)
	}
	if slept != waitTries {
		t.Errorf("待った回数 = %d, want %d", slept, waitTries)
	}
}

func TestPlanUninstall(t *testing.T) {
	cmd := &fakeCommander{loaded: map[string]string{runnerLabel: ""}}
	m := newManager(t, cmd)
	path := m.Layout.PlistPath(runnerLabel)
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanUninstall(context.Background(), runnerLabel)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(context.Background(), steps, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got, want := cmd.mutations(), []string{"/bin/launchctl bootout system/" + runnerLabel}; !reflect.DeepEqual(got, want) {
		t.Errorf("実行したコマンドが違う:\n got %q\nwant %q", got, want)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plist が残っている")
	}

	// 2 回目は何もしない (冪等)
	steps, err = m.PlanUninstall(context.Background(), runnerLabel)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 0 {
		t.Errorf("登録されていないのに操作がある: %q", stepLines(steps))
	}
}

func TestPlanStartAndStop(t *testing.T) {
	ctx := context.Background()
	cmd := &fakeCommander{loaded: map[string]string{}}
	m := newManager(t, cmd)
	path := m.Layout.PlistPath(runnerLabel)

	// plist が無いサービスは操作できない
	if _, err := m.PlanStart(ctx, runnerLabel); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("PlanStart の err = %v, want ErrNotInstalled", err)
	}
	if _, err := m.PlanReregister(ctx, runnerLabel); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("PlanReregister の err = %v, want ErrNotInstalled", err)
	}
	if _, err := m.PlanStop(ctx, runnerLabel); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("PlanStop の err = %v, want ErrNotInstalled", err)
	}

	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		loaded bool
		plan   func(context.Context, string) ([]Step, error)
		want   []string
	}{
		{"止まっているものを start", false, m.PlanStart, []string{
			"/bin/launchctl enable system/" + runnerLabel,
			"/bin/launchctl bootstrap system " + path,
		}},
		{"読み込み済みのものを start", true, m.PlanStart, []string{
			"/bin/launchctl kickstart system/" + runnerLabel,
		}},
		{"読み込み済みのものを登録し直す", true, m.PlanReregister, []string{
			"/bin/launchctl bootout system/" + runnerLabel,
			"/bin/launchctl print system/" + runnerLabel + "  (失敗するまで繰り返す)",
			"/bin/launchctl enable system/" + runnerLabel,
			"/bin/launchctl bootstrap system " + path,
		}},
		{"登録が外れたものを登録し直す", false, m.PlanReregister, []string{
			"/bin/launchctl enable system/" + runnerLabel,
			"/bin/launchctl bootstrap system " + path,
		}},
		{"動いているものを stop", true, m.PlanStop, []string{
			"/bin/launchctl disable system/" + runnerLabel,
			"/bin/launchctl bootout system/" + runnerLabel,
			"/bin/launchctl print system/" + runnerLabel + "  (失敗するまで繰り返す)",
		}},
		{"止まっているものを stop", false, m.PlanStop, []string{
			"/bin/launchctl disable system/" + runnerLabel,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			delete(cmd.loaded, runnerLabel)
			if tt.loaded {
				cmd.loaded[runnerLabel] = ""
			}
			steps, err := tt.plan(ctx, runnerLabel)
			if err != nil {
				t.Fatal(err)
			}
			if got := stepLines(steps); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("操作が違う:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// 実機の `launchctl print system/<ラベル>` の出力を縮めたもの。
const printRunning = "system/x = {\n" +
	"\tactive count = 2\n" +
	"\tstate = running\n" +
	"\n" +
	"\tenvironment = {\n" +
	"\t\tstate = nested\n" +
	"\t\tpid = 1\n" +
	"\t}\n" +
	"\n" +
	"\tpid = 366\n" +
	"\tlast exit code = (never exited)\n" +
	"}\n"

const printWaiting = "system/x = {\n" +
	"\tstate = spawn scheduled\n" +
	"\tlast exit code = 78: EX_CONFIG\n" +
	"}\n"

func TestParseSpawnFailure(t *testing.T) {
	const last = "\tlast exit reason = OS_REASON_CODESIGNING\n\t\tstate = active\n\tjob state = spawn failed\n"
	if st := parsePrint([]byte("\tstate = not running\n" + last)); !st.SpawnFailed || st.SpawnFailure != "OS_REASON_CODESIGNING" {
		t.Errorf("起動失敗を拾えない: %+v", st)
	}
	// launchd が起動制約を取り直せないと、理由の行が無い (#427 の実機の出力)
	if st := parsePrint([]byte("\tstate = not running\n\tlast exit code = 78: EX_CONFIG\n\tjob state = spawn failed\n")); !st.SpawnFailed || st.SpawnFailure != "" {
		t.Errorf("理由の無い起動失敗を拾えない: %+v", st)
	}
	for _, state := range []string{"\tstate = xpcproxy\n\tpid = 42\n", "\tstate = xpcproxy\n", "\t\tstate = not running\n"} {
		if st := parsePrint([]byte(state + last)); st.SpawnFailed || st.SpawnFailure != "" {
			t.Errorf("起動途中か状態不明で前回の失敗を拾った: %+v", st)
		}
	}
}

func TestStatus(t *testing.T) {
	tests := []struct {
		name   string
		print  string // 空でなければ launchd に読み込まれている
		plist  bool
		log    func(t *testing.T, path string) // nil ならログファイルを作らない
		want   Status
		loaded bool
		// disabled なら、launchd の無効の印が付いている (stop した)。
		disabled bool
		// apply が nil でなければ、上の用意のあとに、その操作を当てる (失敗しても続ける)。
		apply func(t *testing.T, m *Manager, cmd *fakeCommander)
	}{
		{"動いている", printRunning, true, logFile, Status{State: StateRunning, PID: 366, LastExit: "(never exited)"}, true, false, nil},
		{"起こし直しを待っている", printWaiting, true, logFile, Status{State: StateWaiting, LastExit: "78: EX_CONFIG"}, true, false, nil},
		{"出力が読めなくても誤りにしない", "まったく別の形式", true, logFile, Status{State: StateWaiting}, true, false, nil},
		{"stop した", "", true, logFile, Status{State: StateStopped}, false, true, nil},
		// #145: 無効の印が無いのに読み込まれていないものは、管理者が止めたものではない
		{"無効の印が無いのに読み込まれていない", "", true, logFile, Status{State: StateNotStarted}, false, false, nil},
		{"登録されていない", "", false, nil, Status{State: StateNotInstalled}, false, false, nil},
		// #97: launchd はログを作り直さないので、起動できずに待ち続ける
		{"ログファイルが無い", printWaiting, true, nil,
			Status{State: StateWaiting, LastExit: "78: EX_CONFIG", Log: LogFileMissing}, true, false, nil},
		{"stop したままログファイルが無い", "", true, nil, Status{State: StateStopped, Log: LogFileMissing}, false, true, nil},
		{"ログファイルがシンボリックリンク", printRunning, true, func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(t.TempDir(), "先"), path); err != nil {
				t.Fatal(err)
			}
		}, Status{State: StateRunning, PID: 366, LastExit: "(never exited)", Log: LogFileReplaced}, true, false, nil},
		{"ログファイルがディレクトリ", printWaiting, true, func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, Status{State: StateWaiting, LastExit: "78: EX_CONFIG", Log: LogFileDirectory}, true, false, nil},
		// #145: plist を書いたあと bootstrap だけが失敗すると plist が残る。止めたものと取り違えない
		{"install の bootstrap が失敗した", "", false, logFile, Status{State: StateNotStarted}, false, false, applyInstallFailingBootstrap},
		{"install の bootstrap が失敗したあと stop した", "", false, logFile, Status{State: StateStopped}, false, false,
			func(t *testing.T, m *Manager, cmd *fakeCommander) {
				applyInstallFailingBootstrap(t, m, cmd)
				applyPlan(t, m, m.PlanStop)
			}},
		{"stop したあと start した", printRunning, true, logFile, Status{State: StateWaiting}, true, false,
			func(t *testing.T, m *Manager, cmd *fakeCommander) {
				applyPlan(t, m, m.PlanStop)
				applyPlan(t, m, m.PlanStart)
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &fakeCommander{loaded: map[string]string{}}
			if tt.loaded {
				cmd.loaded[runnerLabel] = tt.print
			}
			if tt.disabled {
				cmd.setDisabled(runnerLabel, true)
			}
			m := newManager(t, cmd)
			if tt.plist {
				if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tt.log != nil {
				tt.log(t, m.Layout.LogPath(runnerLabel))
			}
			if tt.apply != nil {
				tt.apply(t, m, cmd)
			}
			got, err := m.Status(context.Background(), runnerLabel)
			if err != nil {
				t.Fatal(err)
			}
			tt.want.Label = runnerLabel
			if got != tt.want {
				t.Errorf("Status = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// applyInstallFailingBootstrap は、ランナーの install を、bootstrap だけが失敗するようにして当てる (plist は書かれる)。
func applyInstallFailingBootstrap(t *testing.T, m *Manager, cmd *fakeCommander) {
	t.Helper()
	cmd.fail = launchctlPath + " bootstrap"
	defer func() { cmd.fail = "" }()
	steps, err := m.PlanInstall(context.Background(), testJob(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(context.Background(), steps, &bytes.Buffer{}); err == nil {
		t.Fatal("bootstrap が失敗するはずなのに、install が成功した")
	}
	if _, err := os.Stat(m.Layout.PlistPath(runnerLabel)); err != nil {
		t.Fatalf("plist が残っていない: %v", err)
	}
}

// applyPlan は、plan が返す runnerLabel の操作を当てる。
func applyPlan(t *testing.T, m *Manager, plan func(context.Context, string) ([]Step, error)) {
	t.Helper()
	steps, err := plan(context.Background(), runnerLabel)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(context.Background(), steps, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

// launchctl print-disabled の出力は版で形が違う。どちらの形も読み、読めないときは止まっていると決めつけずに誤りにする (#145)。
func TestStatusReadsPrintDisabled(t *testing.T) {
	const other = "io.github.shinyaoguri.pochi.runner.mac-02"
	tests := []struct {
		name string
		out  string
		want State // 空なら誤り
	}{
		{"新しい形で無効", "disabled services = {\n\t\"" + runnerLabel + "\" => disabled\n}\n", StateStopped},
		{"新しい形で有効", "disabled services = {\n\t\"" + runnerLabel + "\" => enabled\n}\n", StateNotStarted},
		{"古い形で無効", "disabled services = {\n\t\"" + runnerLabel + "\" => true\n}\n", StateStopped},
		{"古い形で有効", "disabled services = {\n\t\"" + runnerLabel + "\" => false\n}\n", StateNotStarted},
		{"一覧に無い", "disabled services = {\n\t\"" + other + "\" => disabled\n}\n", StateNotStarted},
		{"一覧が空", "disabled services = {\n}\n", StateNotStarted},
		{"名前の前方一致では取らない", "disabled services = {\n\t\"" + runnerLabel + "0\" => disabled\n}\n", StateNotStarted},
		{"値を読めない", "disabled services = {\n\t\"" + runnerLabel + "\" => maybe\n}\n", ""},
		{"見出しが無い", "\"" + runnerLabel + "\" => disabled\n", ""},
		{"空", "\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &fakeCommander{printDisabled: tt.out}
			m := newManager(t, cmd)
			if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := m.Status(context.Background(), runnerLabel)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("読めない出力なのに状態 %q を返した", got.State)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.State != tt.want {
				t.Errorf("State = %q, want %q", got.State, tt.want)
			}
		})
	}

	// 表から作る出力も、古い形で読める (enable・disable が書き換える表と、Status の判定が噛み合う)
	cmd := &fakeCommander{oldDisabledForm: true}
	m := newManager(t, cmd)
	if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	applyPlan(t, m, m.PlanStop)
	if got, err := m.Status(context.Background(), runnerLabel); err != nil || got.State != StateStopped {
		t.Errorf("Status = %+v, %v, want stopped", got, err)
	}
}

// print-disabled を実行できないときは、誤りにする (止まっているとも、起動していないとも決めつけない)。
// 読み込まれているときと plist が無いときは、print-disabled を読まない。
func TestStatusPrintDisabledFails(t *testing.T) {
	cmd := &fakeCommander{fail: launchctlPath + " print-disabled"}
	m := newManager(t, cmd)
	if _, err := m.Status(context.Background(), runnerLabel); err != nil {
		t.Errorf("plist が無いのに print-disabled を読んで誤りになった: %v", err)
	}
	if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Status(context.Background(), runnerLabel); err == nil {
		t.Errorf("print-disabled を読めないのに状態 %q を返した", got.State)
	}
	cmd.loaded = map[string]string{runnerLabel: printRunning}
	if got, err := m.Status(context.Background(), runnerLabel); err != nil || got.State != StateRunning {
		t.Errorf("読み込み済みなのに Status = %+v, %v", got, err)
	}
}

// logFile は、使えるログファイルを置く。
func logFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("前のログ\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLogFileStateFix(t *testing.T) {
	tests := []struct {
		state LogFileState
		want  string
	}{
		{LogFileOK, ""},
		{LogFileMissing, "sudo pochi service install agent で作り直す"},
		{LogFileReplaced, "sudo pochi service install agent で作り直す"},
		{LogFileDirectory, "中を確かめて取り除いてから、sudo pochi service install agent で作り直す"},
	}
	for _, tt := range tests {
		if got := tt.state.Fix("agent"); got != tt.want {
			t.Errorf("%v.Fix = %q, want %q", tt.state, got, tt.want)
		}
	}
}

// ClassifyLogFile は、「無い」以外の誤りを飲み込まない。
func TestClassifyLogFileKeepsOtherErrors(t *testing.T) {
	denied := &fs.PathError{Op: "lstat", Path: "/x", Err: fs.ErrPermission}
	if _, err := ClassifyLogFile(nil, denied); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err = %v, want 権限の不足", err)
	}
}

func TestLabels(t *testing.T) {
	m := newManager(t, &fakeCommander{})
	for _, name := range []string{
		"io.github.shinyaoguri.pochi.runner.b.plist",
		"io.github.shinyaoguri.pochi.agent.plist",
		"com.example.other.plist",
		"io.github.shinyaoguri.pochi.agent.plist.bak",
	} {
		if err := os.WriteFile(filepath.Join(m.Layout.LaunchDaemonsDir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := m.Labels()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"io.github.shinyaoguri.pochi.agent", "io.github.shinyaoguri.pochi.runner.b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Labels = %q, want %q", got, want)
	}

	// 置き場が無くても誤りにしない
	m.Layout.LaunchDaemonsDir = filepath.Join(t.TempDir(), "none")
	if got, err := m.Labels(); err != nil || len(got) != 0 {
		t.Errorf("Labels = %q, %v, want 空", got, err)
	}
}

func TestTargets(t *testing.T) {
	tests := []struct {
		target string
		label  string // 空なら誤り
	}{
		{"agent", "io.github.shinyaoguri.pochi.agent"},
		{"runner/mac-01", "io.github.shinyaoguri.pochi.runner.mac-01"},
		{"runner/" + strings.Repeat("a", 64), "io.github.shinyaoguri.pochi.runner." + strings.Repeat("a", 64)},
		{"runner/" + strings.Repeat("a", 65), ""},
		{"runner/", ""},
		{"runner/a.b", ""},
		{"runner/../x", ""},
		{"runner/-a", ""},
		{"runner", ""},
		{"", ""},
	}
	for _, tt := range tests {
		got, err := ParseTarget(tt.target)
		if tt.label == "" {
			if err == nil {
				t.Errorf("ParseTarget(%q) = %q, 誤りになるはず", tt.target, got)
			}
			continue
		}
		if err != nil || got != tt.label {
			t.Errorf("ParseTarget(%q) = %q, %v, want %q", tt.target, got, err, tt.label)
		}
		if back := Target(got); back != tt.target {
			t.Errorf("Target(%q) = %q, want %q", got, back, tt.target)
		}
	}
	if got := Target("com.example.other"); got != "com.example.other" {
		t.Errorf("pochi のラベルでないものはそのまま返す: %q", got)
	}
}

func TestQuote(t *testing.T) {
	tests := []struct {
		argv []string
		want string
	}{
		{[]string{"/bin/chmod", "-R", "go-rwx", "/var/pochi/runners/a"}, "/bin/chmod -R go-rwx /var/pochi/runners/a"},
		{[]string{"dscl", ".", "-create", "/Users/_pochi", "Password", "*"}, "dscl . -create /Users/_pochi Password '*'"},
		{[]string{"x", "pochi runner", "", "it's"}, `x 'pochi runner' '' 'it'\''s'`},
	}
	for _, tt := range tests {
		if got := Quote(tt.argv); got != tt.want {
			t.Errorf("Quote(%q) = %s, want %s", tt.argv, got, tt.want)
		}
	}
}

// 置き場が隠しユーザーの所有だった頃に差し替えられたログファイルは、消して作り直す (#54)。
// 差し替えた先 (リンクの先・もう 1 つの名前) には触れない。
func TestPlanInstallReplacesTamperedLog(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(t *testing.T, path, victim string)
	}{
		{"シンボリックリンク", func(t *testing.T, path, victim string) {
			if err := os.Symlink(victim, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"ほかに名前を持つファイル", func(t *testing.T, path, victim string) {
			if err := os.Link(victim, path); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &fakeCommander{loaded: map[string]string{runnerLabel: ""}}
			m := newManager(t, cmd)
			job := testJob(t, m)
			data, _ := job.Plist()
			if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), data, 0o644); err != nil {
				t.Fatal(err)
			}
			victim := filepath.Join(t.TempDir(), "victim")
			if err := os.WriteFile(victim, []byte("守るもの"), 0o644); err != nil {
				t.Fatal(err)
			}
			tc.tamper(t, job.LogPath, victim)

			// plist が同じで読み込み済みでも、ログを作り直してから起こし直す
			steps, err := m.PlanInstall(context.Background(), job)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{
				"/bin/launchctl bootout system/" + runnerLabel,
				"/bin/launchctl print system/" + runnerLabel + "  (失敗するまで繰り返す)",
				job.LogPath + " を削除する",
				createLogLine(job),
				"/bin/launchctl enable system/" + runnerLabel,
				Quote([]string{"/bin/launchctl", "bootstrap", "system", m.Layout.PlistPath(runnerLabel)}),
			}
			if got := stepLines(steps); !reflect.DeepEqual(got, want) {
				t.Fatalf("操作が違う:\n got %q\nwant %q", got, want)
			}
			// 消すのは名前だけで、差し替えた先は残る
			if err := m.Apply(context.Background(), steps[2:3], &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(job.LogPath); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("差し替えられたログが残っている: %v", err)
			}
			if got, _ := os.ReadFile(victim); string(got) != "守るもの" {
				t.Errorf("差し替えた先が変わった: %q", got)
			}
		})
	}
}

// ログがあれば作り直さない (それまでのログを残す)。無ければ、読み込み済みでも作ってから起こし直す。
func TestPlanInstallLogMissingWhileLoaded(t *testing.T) {
	cmd := &fakeCommander{loaded: map[string]string{runnerLabel: ""}}
	m := newManager(t, cmd)
	job := testJob(t, m)
	data, _ := job.Plist()
	if err := os.WriteFile(m.Layout.PlistPath(runnerLabel), data, 0o644); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanInstall(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if got := stepLines(steps); !slices.Contains(got, createLogLine(job)) || slices.Contains(got, job.LogPath+" を削除する") {
		t.Errorf("ログを作るだけの操作になっていない: %q", got)
	}
}

func TestPlanInstallRejectsLogDirectory(t *testing.T) {
	m := newManager(t, &fakeCommander{})
	job := testJob(t, m)
	if err := os.Mkdir(job.LogPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PlanInstall(context.Background(), job); err == nil {
		t.Error("ログの場所がディレクトリなのに計画した")
	}
}

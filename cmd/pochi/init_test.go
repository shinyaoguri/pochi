package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configsync"
	"github.com/shinyaoguri/pochi/internal/ghapp"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// fakeInitGitHub は GitHub にもマシンにも触らない initGitHub。AddRunner は、置き場に印だけを置く。
type fakeInitGitHub struct {
	layout service.Layout
	names  []string
	// sync は SyncConfig が順に返す結果。最後の 1 つは繰り返す。
	sync    []func() (*config.Config, error)
	synced  int
	added   []runner.Spec
	failAdd int // 0 でなければ、その回数目の AddRunner を失敗させる
	closed  int
	// groups は RunnerGroups が返す結果 (nil なら、refs をどれも Default と同じ全 private の group として返す)。
	// groupsErr はその誤り。groupRefs は渡された refs。
	groups    []runner.GroupUse
	groupsErr error
	groupRefs []runner.GroupRef
}

func (g *fakeInitGitHub) RunnerGroups(_ context.Context, refs []runner.GroupRef) ([]runner.GroupUse, error) {
	g.groupRefs = refs
	if g.groupsErr != nil {
		return nil, g.groupsErr
	}
	if g.groups != nil {
		return g.groups, nil
	}
	uses := make([]runner.GroupUse, len(refs))
	for i, ref := range refs {
		uses[i] = runner.GroupUse{Ref: ref, Found: true,
			Group: runner.Group{ID: int64(i + 1), Name: ref.Name, Visibility: "all", Repositories: -1}}
	}
	return uses, nil
}

func (g *fakeInitGitHub) InstallationID() int64 { return 777 }

func (g *fakeInitGitHub) RunnerNames(context.Context) ([]string, error) { return g.names, nil }

func (g *fakeInitGitHub) SyncConfig(context.Context) (*config.Config, error) {
	i := min(g.synced, len(g.sync)-1)
	g.synced++
	return g.sync[i]()
}

func (g *fakeInitGitHub) AddRunner(_ context.Context, spec runner.Spec) (runner.Instance, error) {
	g.added = append(g.added, spec)
	if g.failAdd == len(g.added) {
		return runner.Instance{}, errors.New("config.sh が失敗した")
	}
	return placeRunner(g.layout, spec)
}

// placeRunner は、spec のランナーを登録済みとして置き場に置く (印だけ)。
func placeRunner(layout service.Layout, spec runner.Spec) (runner.Instance, error) {
	entries, _ := os.ReadDir(layout.RunnersDir)
	name := fmt.Sprintf("%s-%d", spec.MachineID, len(entries)+1)
	dir := layout.RunnerDir(name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return runner.Instance{}, err
	}
	labels := `[]`
	if len(spec.Labels) > 0 {
		labels = `["` + strings.Join(spec.Labels, `","`) + `"]`
	}
	marker := fmt.Sprintf(`{"version":1,"name":%q,"machine_id":%q,"scope":%q,"group":%q,"labels":%s,"runner_version":"2.338.2","registered":true}`,
		name, spec.MachineID, spec.Scope, spec.Group, labels)
	if err := os.WriteFile(filepath.Join(dir, runner.MarkerName), []byte(marker), 0o600); err != nil {
		return runner.Instance{}, err
	}
	return runner.Instance{Name: name, MachineID: spec.MachineID, Scope: spec.Scope, Group: spec.Group,
		Labels: spec.Labels, RunnerVersion: "2.338.2", Registered: true, Dir: dir}, nil
}

func (g *fakeInitGitHub) Close() { g.closed++ }

type initFixture struct {
	t      *testing.T
	layout service.Layout
	cmd    *recordingCommander
	gh     *fakeInitGitHub
	deps   initDeps

	// created は createApp に渡された Options。createErr は、鍵を保存したあとに createApp が返すエラー。
	created   []ghapp.Options
	createErr error
	// openErr は、隠しユーザーの段が GitHub への口を開くときのエラー。
	openErr error
	// ranAs は、隠しユーザーとして起こしたコマンド。
	ranAs  [][]string
	waited int
	// activity は、エージェントが返す判定 (問い合わせた回数ごと。尽きたら最後のものを返す)。無ければ、どのランナーも idle。
	// activityErr は問い合わせの誤り。activityCalls は問い合わせた回数、activityAsked は最後に問い合わせた名前。
	activity      []map[string]string
	activityErr   error
	activityCalls int
	activityAsked []string
	// reload は、隠しユーザーの段 runner-reload の代わり (runner_reload_test.go)。nil なら、受付を止められない organization として断る。
	reload func(ctx context.Context, user string, args []string, stdout, stderr io.Writer) error
}

// goodConfig は、fixture のマシン (mac-mini・App ID 123456) の、ランナー 1 つの設定を返す。
func goodConfig() (*config.Config, error) {
	return &config.Config{
		Version: config.Version, ID: "mac-mini",
		Sync:    config.Sync{Interval: config.DefaultSyncInterval},
		GitHub:  config.GitHub{AppID: testApp.ID},
		Runners: []config.Runner{{Scope: "org:mylab", Group: config.DefaultRunnerGroup, Count: 1}},
	}, nil
}

// newInitFixture は、一時ディレクトリを置き場にした initDeps を返す。root として実行した形にしてある。
func newInitFixture(t *testing.T) *initFixture {
	t.Helper()
	root := t.TempDir()
	layout := service.DefaultLayout()
	layout.RunnersDir = filepath.Join(root, "runners")
	layout.RunnerHomeDir = filepath.Join(root, "runner-home")
	layout.JobsDir = filepath.Join(root, "jobs")
	layout.SecretsDir = filepath.Join(root, "secrets")
	layout.ConfigDir = filepath.Join(root, "config")
	layout.HooksDir = filepath.Join(root, "hooks")
	layout.HookInboxDir = filepath.Join(root, "hooks", "inbox")
	layout.MachineFile = filepath.Join(root, "machine.json")
	layout.MaintenanceFile = filepath.Join(root, "maintenance.json")
	layout.ReloadFile = filepath.Join(root, "reload.json")
	layout.SudoersFile = filepath.Join(root, "sudoers.d", "pochi")
	layout.InitLockFile = filepath.Join(root, "init.lock")
	layout.InitStageLockFile = filepath.Join(root, "init-stage.lock")
	layout.LaunchDaemonsDir = filepath.Join(root, "LaunchDaemons")
	layout.LogDir = filepath.Join(root, "Logs")
	for _, dir := range []string{layout.RunnersDir, layout.SecretsDir, layout.LaunchDaemonsDir, layout.LogDir, filepath.Dir(layout.SudoersFile)} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := &initFixture{t: t, layout: layout, cmd: &recordingCommander{loaded: map[string]string{}}}
	f.gh = &fakeInitGitHub{layout: layout, sync: []func() (*config.Config, error){goodConfig}}
	f.deps = initDeps{
		goos:          "darwin",
		goarch:        "arm64",
		hostSupported: true,
		euid:          0,
		username:      func() (string, error) { return "root", nil },
		hostname:      func() (string, error) { return "Mac-mini.local", nil },
		executable:    func() (string, error) { return "/usr/local/bin/pochi", nil },
		service: &service.Manager{Layout: layout, Cmd: f.cmd, Sleep: func(time.Duration) {},
			CheckBinary: func(string) error { return nil }},
		local: &runner.Manager{Layout: layout},
		createApp: func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error) {
			f.created = append(f.created, opts)
			if err := opts.SaveKey(ctx, testApp, []byte(testPEM())); err != nil {
				return ghapp.Result{App: testApp}, fmt.Errorf("%w: %w", ghapp.ErrKeyNotSaved, err)
			}
			return ghapp.Result{App: testApp, InstallationID: 777}, f.createErr
		},
		openBrowser: func(string) error {
			t.Error("テストでブラウザを開こうとした")
			return nil
		},
		rootOwned:     func(string) bool { return true },
		legacyRunners: func() (bool, error) { return false, nil },
		github: func(context.Context, machine.Machine) (initGitHub, error) {
			if f.openErr != nil {
				return nil, f.openErr
			}
			return f.gh, nil
		},
		after: func(time.Duration) <-chan time.Time {
			if f.waited++; f.waited > 100 {
				t.Fatal("設定リポジトリを待ち続けている")
			}
			ch := make(chan time.Time, 1)
			ch <- time.Time{}
			return ch
		},
		now: time.Now,
		runnerActivity: func(_ context.Context, names []string) (map[string]string, error) {
			f.activityCalls++
			f.activityAsked = names
			if f.activityErr != nil {
				return nil, f.activityErr
			}
			if len(f.activity) == 0 {
				idle := map[string]string{}
				for _, name := range names {
					idle[name] = "idle"
				}
				return idle, nil
			}
			return f.activity[min(f.activityCalls, len(f.activity))-1], nil
		},
	}
	// 隠しユーザーとして同じコマンドを起こす代わりに、ユーザーだけを変えて入り直す
	f.deps.runAs = func(ctx context.Context, user string, argv []string, stdout, stderr io.Writer) error {
		f.ranAs = append(f.ranAs, argv)
		if argv[1] == runnerReloadCommand {
			if f.reload == nil {
				return errors.New("追加の runner group を作れない")
			}
			return f.reload(ctx, user, argv[2:], stdout, stderr)
		}
		child := f.deps
		child.euid = 250
		child.username = func() (string, error) { return user, nil }
		if code := initMain(ctx, child, argv[2:], stdout, stderr); code != exitOK {
			return fmt.Errorf("exit status %d", code)
		}
		return nil
	}
	return f
}

func (f *initFixture) run(args ...string) (code int, stdout, stderr string) {
	f.t.Helper()
	var out, errOut bytes.Buffer
	code = initMain(context.Background(), f.deps, args, &out, &errOut)
	if all := out.String() + errOut.String(); strings.Contains(all, "PRIVATE KEY") {
		f.t.Errorf("出力に秘密鍵が出ている:\n%s", all)
	}
	return code, out.String(), errOut.String()
}

// runAsUser は、user として (root でなく) init を実行する。sudo -u <user> pochi init で直接呼んだ形。
func (f *initFixture) runAsUser(user string, args ...string) (code int, stdout, stderr string) {
	f.t.Helper()
	deps := f.deps
	deps.euid = 250
	deps.username = func() (string, error) { return user, nil }
	var out, errOut bytes.Buffer
	code = initMain(context.Background(), deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func (f *initFixture) keyPath() string {
	return filepath.Join(f.layout.SecretsDir, "app-private-key.pem")
}

// markLoaded は、置かれた plist の LaunchDaemon を、launchd に登録済みとして扱わせる。
func (f *initFixture) markLoaded() {
	f.t.Helper()
	entries, err := os.ReadDir(f.layout.LaunchDaemonsDir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, entry := range entries {
		f.cmd.loaded[strings.TrimSuffix(entry.Name(), ".plist")] = "\tstate = running\n"
	}
}

func (f *initFixture) machine() machine.Machine {
	f.t.Helper()
	m, err := machine.Load(f.layout.MachineFile)
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// bootstrapped は、label の LaunchDaemon を launchd に登録したか (置き場のパスは引用符で囲まれることがあるので、ファイル名で見る)。
func (f *initFixture) bootstrapped(label string) bool {
	return slices.ContainsFunc(f.cmd.calls, func(call string) bool {
		return strings.HasPrefix(call, "/bin/launchctl bootstrap system ") && strings.Contains(call, "/"+label+".plist")
	})
}

func (f *initFixture) hasCall(sub string) bool {
	for _, call := range f.cmd.calls {
		if strings.Contains(call, sub) {
			return true
		}
	}
	return false
}

func accessFailure() (*config.Config, error) {
	return nil, &configsync.Failure{Kind: configsync.FailureAccess, Message: "リポジトリが無い (404)"}
}

// 新しいマシンで、App の作成からランナーの LaunchDaemon までを 1 回で終える。やり直しても何も作り直さない。
func TestInitFreshThenRerun(t *testing.T) {
	f := newInitFixture(t)
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)\n%s", code, errOut, out)
	}
	// マシン ID はホスト名から作る
	want := machine.Machine{ID: "mac-mini", Org: "mylab", AppID: testApp.ID, AppSlug: testApp.Slug,
		ConfigRepo: machine.Repo{Owner: "mylab", Name: "pochi-config-mac-mini", Branch: "main"}}
	if got := f.machine(); !reflect.DeepEqual(got, want) {
		t.Errorf("machine.json = %+v, want %+v", got, want)
	}
	if _, err := ghauth.LoadPrivateKey(f.keyPath()); err != nil {
		t.Errorf("秘密鍵を読めない: %v", err)
	}
	if len(f.created) != 1 || f.created[0].Org != "mylab" || f.created[0].MachineID != "mac-mini" {
		t.Errorf("createApp の呼ばれ方 = %+v", f.created)
	}
	// 隠しユーザーの段は、同じ引数の同じコマンド
	if len(f.ranAs) != 1 || strings.Join(f.ranAs[0], " ") != "/usr/local/bin/pochi init --org mylab" {
		t.Errorf("隠しユーザーとして起こしたコマンド = %q", f.ranAs)
	}
	if len(f.gh.added) != 1 || f.gh.added[0].MachineID != "mac-mini" || f.gh.added[0].Scope != "org:mylab" ||
		f.gh.added[0].Group != config.DefaultRunnerGroup {
		t.Errorf("AddRunner = %+v", f.gh.added)
	}
	if f.gh.closed != 1 {
		t.Errorf("Close の回数 = %d", f.gh.closed)
	}
	agent := f.layout.PlistPath(agentLabel)
	run := f.layout.PlistPath("io.github.shinyaoguri.pochi.runner.mac-mini-1")
	for _, path := range []string{agent, run, f.layout.SudoersFile} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("置かれていない: %v", err)
		}
	}
	// 順序: ユーザー → ジョブの作業領域の置き場 → sudoers の検査 (_pochi の段がランナーを _pochirunner として入れるのに使う) →
	// 鍵の所有者 → エージェント → ランナーの作業領域 (ジョブのユーザーとして作る。#105・0040) → ランナー
	areaDirs := f.layout.JobAreaDirs("mac-mini-1")
	order := []string{
		"/usr/bin/dscl . -create /Groups/_pochi",
		"/usr/sbin/dseditgroup -o edit -a _pochi -t user _pochirunner",
		"/usr/bin/install -d -o _pochirunner -g _pochirunner -m 700 " + f.layout.RunnerHomeDir,
		"/usr/bin/install -d -o _pochirunner -g _pochirunner -m 700 " + f.layout.JobsDir,
		"/usr/sbin/visudo -cf " + f.layout.SudoersFile + ".tmp",
		"/usr/sbin/chown -R -h _pochi:_pochi " + f.keyPath(),
		"/bin/launchctl bootstrap system " + agent,
	}
	for _, p := range areaDirs {
		order = append(order, "/usr/bin/sudo -n -u _pochirunner /bin/mkdir -p -m 700 "+p.Path)
	}
	order = append(order, "/bin/launchctl bootstrap system "+run)
	// 共有のホーム (_pochirunner のアカウントのホーム) の中には、もう作らない
	if f.hasCall("/bin/mkdir -p -m 700 " + f.layout.RunnerHomeDir + "/") {
		t.Errorf("共有のホームの中にフォルダを作った: %q", f.cmd.mutations())
	}
	at := -1
	calls := f.cmd.mutations()
	for _, want := range order {
		found := -1
		for i, call := range calls {
			if call == want {
				found = i
				break
			}
		}
		if found <= at {
			t.Errorf("%q が順序どおりに実行されていない (位置 %d、前の位置 %d): %q", want, found, at, calls)
		}
		at = found
	}
	// 隠しユーザーが置ける木を、root として再帰的に chown しない
	if f.hasCall("chown -R -h _pochi:_pochi " + f.layout.RunnersDir) {
		t.Errorf("ランナーのディレクトリを chown した: %q", calls)
	}
	checkAll(t, "stdout", out, "1. [root]", "GitHub App \"pochi-mylab-mac-mini\" をこの Mac のブラウザで作り",
		"マシン ID mac-mini は、mylab のランナー名と重なっていません", "pochi.yaml を確かめました",
		"mac-mini-1 を登録しました", "初期設定が終わりました")

	// やり直し: 何も作り直さない。ランナーの作業領域は、あれば (ジョブが権限を変えていても) 作る操作を出さない。
	// 偽物のコマンドは作らないので、1 回目で作られたことにする
	f.markLoaded()
	if err := os.Mkdir(f.layout.JobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range areaDirs {
		if err := os.Mkdir(p.Path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.cmd.calls = nil
	code, out, errOut = f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("2 回目の終了コード = %d (stderr: %s)", code, errOut)
	}
	if len(f.created) != 1 || len(f.gh.added) != 1 {
		t.Errorf("やり直しで作り直した: createApp %d 回、AddRunner %d 回", len(f.created), len(f.gh.added))
	}
	for _, call := range f.cmd.mutations() {
		// 置き場の install -d と、鍵の所有者の当て直しだけは毎回行う (何度行っても同じ)。
		// 偽物の dscl はユーザーを覚えないので、ユーザーとメンバーの作成も毎回出る
		if !strings.HasPrefix(call, "/usr/bin/install -d ") && !strings.Contains(call, f.keyPath()) &&
			!strings.Contains(call, "dscl") && !strings.Contains(call, "dseditgroup") {
			t.Errorf("やり直しで実行した: %q", call)
		}
	}
	checkAll(t, "stdout", out, "済み (App ID 123456)", "ランナーは pochi.yaml の数だけそろっています")

	// 保存済みの内容と食い違う指定では止まる
	code, _, errOut = f.run("--org", "mylab", "--id", "other")
	if code != exitError {
		t.Errorf("別の --id の終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "すでに別の内容で初期設定されています", "マシン ID が mac-mini (指定は other)")
	for args, want := range map[string]string{
		"--org otherlab":                      "organization が mylab (指定は otherlab)",
		"--org mylab --app-id 5":              "App ID が 123456 (指定は 5)",
		"--org mylab --config-repo elsewhere": "設定リポジトリが mylab/pochi-config-mac-mini (main) (指定は mylab/elsewhere (main))",
		"--org mylab --config-branch dev":     "(指定は mylab/pochi-config-mac-mini (dev))",
	} {
		if code, _, errOut := f.run(strings.Fields(args)...); code != exitError || !strings.Contains(errOut, want) {
			t.Errorf("%s: 終了コード %d、stderr が %q を含まない:\n%s", args, code, want, errOut)
		}
	}
	if len(f.ranAs) != 2 {
		t.Errorf("食い違いのあとで隠しユーザーの段を起こした: %d 回", len(f.ranAs))
	}
	// organization の大文字と小文字の違いは、食い違いにしない
	if code, _, errOut := f.run("--org", "MyLab"); code != exitOK {
		t.Errorf("--org MyLab の終了コード = %d (stderr: %s)", code, errOut)
	}
}

// --id を省いたやり直しは、ホスト名ではなく保存済みのマシン ID を使う。
func TestInitRerunUsesSavedID(t *testing.T) {
	f := newInitFixture(t)
	lab := func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.ID = "lab-1"
		return cfg, nil
	}
	f.gh.sync = []func() (*config.Config, error){lab}
	if code, _, errOut := f.run("--org", "mylab", "--id", "lab-1", "--config-repo", "infra"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	f.markLoaded()
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stdout", out, "マシン ID: lab-1", "mylab/infra (main)")
	if got := f.machine(); got.ID != "lab-1" || got.ConfigRepo.Name != "infra" || len(f.gh.added) != 1 || f.gh.added[0].MachineID != "lab-1" {
		t.Errorf("machine.json = %+v、AddRunner = %+v", got, f.gh.added)
	}
}

// 管理者権限が無い・--dry-run のときは、行う操作を見せるだけで何も変えない。
func TestInitShowsPlanOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		euid     int
		args     []string
		wantCode int
	}{
		"非 root":           {501, []string{"--org", "mylab", "--id", "lab-1"}, exitError},
		"root の --dry-run": {0, []string{"--org", "mylab", "--id", "lab-1", "--dry-run"}, exitOK},
	} {
		t.Run(name, func(t *testing.T) {
			f := newInitFixture(t)
			f.deps.euid = tc.euid
			f.deps.username = func() (string, error) { return "admin", nil }
			code, out, errOut := f.run(tc.args...)
			if code != tc.wantCode {
				t.Fatalf("終了コード = %d, want %d (stderr: %s)", code, tc.wantCode, errOut)
			}
			checkAll(t, "stdout", out, "マシン ID: lab-1", "1. [root]", "6. [root]", "pochi-config-lab-1",
				"/usr/bin/dscl . -create /Groups/_pochi", "sudo で許す", "launchctl bootstrap")
			if tc.euid != 0 {
				checkAll(t, "stderr", errOut, "sudo を付けて実行し直してください")
			}
			if got := f.cmd.mutations(); len(got) != 0 {
				t.Errorf("実行した: %q", got)
			}
			if len(f.created) != 0 || len(f.ranAs) != 0 || len(f.gh.added) != 0 {
				t.Error("App の作成か、隠しユーザーの段に進んだ")
			}
			for _, path := range []string{f.layout.MachineFile, f.keyPath(), f.layout.SudoersFile} {
				if _, err := os.Lstat(path); err == nil {
					t.Errorf("%s を作った", path)
				}
			}
		})
	}
}

// 隠しユーザーが --dry-run を付けたときも、表示するだけ。
func TestInitDryRunAsRunnerUser(t *testing.T) {
	f := newInitFixture(t)
	f.deps.euid = 250
	f.deps.username = func() (string, error) { return "_pochi", nil }
	if code, out, _ := f.run("--org", "mylab", "--dry-run"); code != exitOK || !strings.Contains(out, "1. [root]") {
		t.Errorf("終了コード = %d\n%s", code, out)
	}
	if f.gh.synced != 0 {
		t.Error("--dry-run で GitHub に問い合わせた")
	}
	// 初期設定の前に隠しユーザーとして呼ぶと、先に行うことを案内する
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "先に sudo pochi init --org mylab") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
}

func TestInitUsageErrors(t *testing.T) {
	for args, want := range map[string]string{
		"":                            "--org は必須です",
		"--org mylab extra":           "余分な引数",
		"--org mylab --timeout 0s":    "--timeout は正の時間",
		"--org mylab --app-id -1":     "--app-id は正の整数",
		"--org mylab --template nope": "<owner>/<repo> の形",
		"--org mylab --id Bad_ID":     "--id:",
		"--org mylab --id a-very-long-machine-id-123": "--id:",
		"--org my_lab":                  "my_lab",
		"--org mylab --config-repo a/b": "a/b",
		"--org mylab --app-name x":      "マシン ID",
		"--org mylab --nope":            "使い方:",
	} {
		f := newInitFixture(t)
		code, _, errOut := f.run(strings.Fields(args)...)
		if code != exitUsage || !strings.Contains(errOut, want) || !strings.Contains(errOut, "使い方:") {
			t.Errorf("%q: 終了コード = %d、stderr が %q を含まない:\n%s", args, code, want, errOut)
		}
		if len(f.cmd.calls) != 0 || len(f.created) != 0 {
			t.Errorf("%q: 使い方の誤りなのに実行した", args)
		}
	}
	f := newInitFixture(t)
	if code, out, _ := f.run("--help"); code != exitOK || !strings.Contains(out, "使い方:") {
		t.Errorf("--help: 終了コード = %d\n%s", code, out)
	}
}

func TestInitHostnameDefault(t *testing.T) {
	f := newInitFixture(t)
	f.deps.hostname = func() (string, error) { return "---", nil }
	code, _, errOut := f.run("--org", "mylab", "--dry-run")
	if code != exitUsage || !strings.Contains(errOut, "--id で指定してください") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
	f.deps.hostname = func() (string, error) { return "", errors.New("no hostname") }
	code, _, errOut = f.run("--org", "mylab", "--dry-run")
	if code != exitUsage || !strings.Contains(errOut, "ホスト名を取れません") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
	// --id を付ければ、ホスト名は要らない
	if code, out, errOut := f.run("--org", "mylab", "--id", "lab-2", "--dry-run"); code != exitOK || !strings.Contains(out, "マシン ID: lab-2") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
}

func TestInitRefusesOtherOS(t *testing.T) {
	f := newInitFixture(t)
	f.deps.goos = "linux"
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "macOS でだけ使えます") || len(f.cmd.calls) != 0 {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
	if code, _, _ := f.run("--org", "mylab", "--id", "Bad"); code != exitUsage {
		t.Errorf("誤った --id の終了コード = %d", code)
	}
}

// Intel の Mac (amd64 の pochi) では、何も変えずに止める (docs/decisions/0037)。
func TestInitRefusesIntel(t *testing.T) {
	f := newInitFixture(t)
	f.deps.goarch = "amd64"
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "Apple シリコン") || len(f.cmd.calls) != 0 {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
}

// 負荷を取れないビルド (cgo 無し) の pochi では、何も変えずに止める (#111)。
func TestInitRefusesWithoutHostSampling(t *testing.T) {
	f := newInitFixture(t)
	f.deps.hostSupported = false
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "負荷を取れないビルド") || len(f.cmd.calls) != 0 {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
}

// App を作ったあとインストールを見届けられなくても、鍵と設定は残り、やり直しで続きから進む。
func TestInitResumeAfterNotInstalled(t *testing.T) {
	f := newInitFixture(t)
	f.createErr = fmt.Errorf("%w: 時間切れ", ghapp.ErrNotInstalled)
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "インストールを確認できませんでした", testApp.InstallURL)
	if strings.Contains(errOut, "権限が足りないとは限りません") {
		t.Errorf("作成後の承認待ちを、作成前の期限切れとして案内した:\n%s", errOut)
	}
	if f.machine().AppID != testApp.ID || len(f.ranAs) != 0 {
		t.Errorf("machine.json が無いか、先の段へ進んだ (ranAs %d)", len(f.ranAs))
	}

	// まだインストールされていない間は、隠しユーザーの段がインストール先を案内して止まる
	f.createErr = nil
	f.openErr = fmt.Errorf("%w: mylab", ghauth.ErrNotInstalled)
	code, _, errOut = f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "https://github.com/apps/"+testApp.Slug+"/installations/new", "同じコマンドをやり直してください")
	if f.hasCall("launchctl bootstrap") {
		t.Error("隠しユーザーの段が終わっていないのに LaunchDaemon を登録した")
	}

	f.openErr = nil
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
	}
	if len(f.created) != 1 || len(f.gh.added) != 1 {
		t.Errorf("createApp %d 回、AddRunner %d 回", len(f.created), len(f.gh.added))
	}
}

// ブラウザを開く前に、どの organization に・どのアカウントで・何を求めて App を作るかを見せる (#181)。
func TestInitBriefsBeforeOpeningBrowser(t *testing.T) {
	f := newInitFixture(t)
	create := f.deps.createApp
	var before string
	f.deps.createApp = func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error) {
		// ここからブラウザを開く。それより前に出ている分だけを見る
		before = opts.Out.(*bytes.Buffer).String()
		return create(ctx, opts)
	}
	if code, _, errOut := f.run("--org", "mylab", "--timeout", "20m"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "ブラウザを開く前の出力", before,
		"organization: mylab", "この Mac のブラウザで操作します", "mylab の owner", `App "pochi-mylab-mac-mini" が求める権限`,
		"Self-hosted runners (organization): Read and write・Actions: Read-only・Contents: Read-only",
		"インストールが owner の承認待ち", "最長 20m0s", "--timeout")
	// 求める権限は、manifest の権限から作る (表示と実際がずれない)
	for name := range ghapp.Permissions() {
		if _, ok := appPermissionLabels[name]; !ok {
			t.Errorf("権限 %s の表記が無い", name)
		}
	}
}

// App の作成を見届ける前に期限が切れたら、権限不足と決めつけず、確かめる先と、App があるかで分かれるやり直し方を示す。
// 作成後の承認待ち (ErrNotInstalled) とは案内を分ける。何も作られていないので、やり直しで App の作成から続ける (#181)。
func TestInitAppNotCreated(t *testing.T) {
	for _, tt := range []struct {
		name  string
		cause error
		want  string
	}{
		{"期限切れ", context.DeadlineExceeded, "15m0s 待っても見届けられませんでした"},
		{"中断", context.Canceled, "見届ける前に止めました"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInitFixture(t)
			create := f.deps.createApp
			f.deps.createApp = func(_ context.Context, opts ghapp.Options) (ghapp.Result, error) {
				f.created = append(f.created, opts)
				return ghapp.Result{}, fmt.Errorf("%w (待つのをやめた): %w", ghapp.ErrNotCreated, tt.cause)
			}
			code, _, errOut := f.run("--org", "mylab")
			if code != exitError {
				t.Fatalf("終了コード = %d", code)
			}
			checkAll(t, "stderr", errOut, tt.want, "権限が足りないとは限りません", "この Mac 以外",
				"https://github.com/organizations/mylab/settings/apps\n", `"pochi-mylab-mac-mini"`,
				"無ければ: そのまま同じコマンドをやり直してください", "--app-id <App ID> --key <取得した PEM>", "App を削除して")
			if strings.Contains(errOut, "インストールを確認できませんでした") {
				t.Errorf("作成前の期限切れを、作成後の承認待ちとして案内した:\n%s", errOut)
			}
			if _, err := os.Stat(f.layout.MachineFile); err == nil || len(f.ranAs) != 0 {
				t.Errorf("machine.json があるか、先の段へ進んだ (ranAs %d)", len(f.ranAs))
			}

			f.deps.createApp = create
			if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
				t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
			}
			if len(f.created) != 2 || len(f.gh.added) != 1 {
				t.Errorf("createApp %d 回、AddRunner %d 回", len(f.created), len(f.gh.added))
			}
		})
	}
}

// 鍵は置けたがマシン側の設定を書けなかったら、--app-id で続きから進める。
func TestInitResumeAfterMachineFileFailure(t *testing.T) {
	f := newInitFixture(t)
	good := f.layout.MachineFile
	bad := filepath.Join(filepath.Dir(good), "missing", "machine.json")
	f.layout.MachineFile = bad
	f.deps.service.Layout.MachineFile = bad
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "マシン側の設定を書けませんでした", "--app-id 123456", testApp.InstallURL)
	if _, err := os.Lstat(f.keyPath()); err != nil {
		t.Fatalf("鍵が残っていない: %v", err)
	}

	f.layout.MachineFile = good
	f.deps.service.Layout.MachineFile = good
	// 鍵だけがある: どの App の鍵か分からないので、--app-id を求める
	code, _, errOut = f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "どの App の鍵かが分かりません") || len(f.created) != 1 {
		t.Fatalf("終了コード = %d (createApp %d 回)、stderr:\n%s", code, len(f.created), errOut)
	}
	code, out, errOut := f.run("--org", "mylab", "--app-id", "123456")
	if code != exitOK {
		t.Fatalf("--app-id の終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stdout", out, "既にある GitHub App (App ID 123456) を使う", "マシン側の設定を")
	if m := f.machine(); m.AppID != 123456 || m.AppSlug != "" || len(f.created) != 1 {
		t.Errorf("machine.json = %+v (createApp %d 回)", m, len(f.created))
	}
	// 隠しユーザーの段にも --app-id が渡る
	if got := strings.Join(f.ranAs[len(f.ranAs)-1], " "); got != "/usr/local/bin/pochi init --org mylab --app-id 123456" {
		t.Errorf("隠しユーザーとして起こしたコマンド = %q", got)
	}
}

// 鍵を保存できなかったら、発行し直した鍵を --app-id --key で渡して続きから進める。
func TestInitResumeAfterKeyFailure(t *testing.T) {
	f := newInitFixture(t)
	if err := os.Chmod(f.layout.SecretsDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(f.layout.SecretsDir, 0o700) })
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "秘密鍵を保存できませんでした", "--app-id 123456 --key", testApp.SettingsURL)
	// 鍵を置けなかったら、App ID だけを残すこともしない
	if _, err := os.Lstat(f.layout.MachineFile); err == nil {
		t.Error("鍵が無いのに machine.json を書いた")
	}
	if err := os.Chmod(f.layout.SecretsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// --key が無ければ求める
	code, _, errOut = f.run("--org", "mylab", "--app-id", "123456")
	if code != exitUsage || !strings.Contains(errOut, "--key で指定してください") {
		t.Fatalf("終了コード = %d、stderr:\n%s", code, errOut)
	}
	src := filepath.Join(t.TempDir(), "new.pem")
	if err := os.WriteFile(src, []byte(testPEM()), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := f.run("--org", "mylab", "--app-id", "123456", "--key", src)
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	if !f.hasCall("/usr/bin/install -o _pochi -g _pochi -m 600 " + src + " " + f.keyPath()) {
		t.Errorf("鍵を写していない: %q", f.cmd.mutations())
	}
	checkAll(t, "stdout", out, "元の秘密鍵 ("+src+") は消してください")
	if len(f.created) != 1 {
		t.Errorf("createApp %d 回", len(f.created))
	}
}

// マシン側の設定はあるのに鍵が無いときは、発行し直した鍵を求める。
func TestInitMissingKey(t *testing.T) {
	f := newInitFixture(t)
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	if err := os.Remove(f.keyPath()); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "秘密鍵が "+f.keyPath()+" にありません", "--key <取得した PEM>",
		"https://github.com/organizations/mylab/settings/apps/"+testApp.Slug)
	if len(f.created) != 1 || len(f.ranAs) != 1 {
		t.Errorf("作り直したか、先の段へ進んだ: createApp %d 回、ranAs %d 回", len(f.created), len(f.ranAs))
	}
	src := filepath.Join(t.TempDir(), "new.pem")
	if err := os.WriteFile(src, []byte(testPEM()), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := f.run("--org", "mylab", "--key", src); code != exitOK {
		t.Fatalf("--key の終了コード = %d (stderr: %s)", code, errOut)
	}
	// 鍵が通常のファイルでなければ止まる
	if err := os.Mkdir(f.keyPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := f.run("--org", "mylab"); code != exitError || !strings.Contains(errOut, "通常のファイルでない") {
		t.Errorf("終了コード = %d、stderr:\n%s", code, errOut)
	}
}

// 隠しユーザーが置いた鍵 (root の所有でない・ほかに名前がある) の所有者を、root として変えない。
func TestInitDoesNotChownForeignKey(t *testing.T) {
	f := newInitFixture(t)
	f.deps.rootOwned = func(path string) bool {
		if path != f.keyPath() {
			t.Errorf("rootOwned(%q)", path)
		}
		return false
	}
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	if f.hasCall("chown") || f.hasCall("chmod") {
		t.Errorf("chown / chmod した: %q", f.cmd.mutations())
	}
}

// 隠しユーザーの段は、job hooks のスクリプトをこの版のものに置き直す。前の版で足したランナーにも片付けを効かせる (docs/decisions/0040)。
func TestInitRewritesJobHooks(t *testing.T) {
	f := newInitFixture(t)
	started := filepath.Join(f.layout.HooksDir, "job-started.sh")
	if err := os.MkdirAll(f.layout.HooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 前の版が置いた hook (片付けを呼ばない)
	if err := os.WriteFile(started, []byte("#!/bin/sh\nPOCHI_JOBHOOK_KIND='started'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	body, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "POCHI_JOBHOOK_CLEANER='"+f.layout.BinPath+"'") {
		t.Errorf("hook が置き直されていない:\n%s", body)
	}
}

// organization に、このマシンに無い <マシン ID>-<連番> のランナーがあれば止まる。
func TestInitRunnerNameCollision(t *testing.T) {
	f := newInitFixture(t)
	f.gh.names = []string{"other-1", "mac-mini-10", "Mac-Mini-2", "mac-mini-x", "mac-mini-3-1", "xmac-mini-1"}
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "このマシンには無いランナー Mac-Mini-2・mac-mini-10 が登録されています", "--allow-existing-runners", "--id <別の ID>")
	for _, not := range []string{"other-1", "mac-mini-x", "mac-mini-3-1", "xmac-mini-1"} {
		if strings.Contains(errOut, not) {
			t.Errorf("%s を重なりとして扱った:\n%s", not, errOut)
		}
	}
	if len(f.gh.added) != 0 || f.gh.synced != 0 || f.hasCall("launchctl bootstrap") {
		t.Error("重なっているのに先へ進んだ")
	}

	code, out, errOut := f.run("--org", "mylab", "--allow-existing-runners")
	if code != exitOK {
		t.Fatalf("--allow-existing-runners の終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stdout", out, "このマシンの以前の登録として扱います")

	// このマシンにあるランナーの名前は、重なりにしない
	f.gh.names = []string{"mac-mini-1"}
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Errorf("自分のランナーで止まった: %d (stderr: %s)", code, errOut)
	}
}

// 設定リポジトリが用意されるまで、作り方を表示して待つ。
func TestInitWaitsForConfigRepo(t *testing.T) {
	f := newInitFixture(t)
	other := func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.ID, cfg.GitHub.AppID = "your-machine-id", 1
		return cfg, nil
	}
	invalid := func() (*config.Config, error) {
		return nil, &configsync.Failure{Kind: configsync.FailureInvalid, Message: "pochi.yaml:3: version が無い"}
	}
	temporary := func() (*config.Config, error) {
		return nil, &configsync.Failure{Kind: configsync.FailureTemporary, Message: "GitHub が 503 を返した"}
	}
	f.gh.sync = []func() (*config.Config, error){accessFailure, accessFailure, temporary, other, invalid, goodConfig}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	if f.gh.synced != 6 || f.waited != 5 {
		t.Errorf("SyncConfig %d 回、待ち %d 回", f.gh.synced, f.waited)
	}
	checkAll(t, "stdout", out,
		"設定リポジトリ mylab/pochi-config-mac-mini (main) を読めません",
		"https://github.com/new?owner=mylab&name=pochi-config-mac-mini&visibility=private&template_owner=shinyaoguri&template_name=pochi-config-template",
		"B. 空のリポジトリを作り",
		"https://github.com/organizations/mylab/settings/installations/777",
		"id: mac-mini\n", "app_id: 123456\n", "scope: org:mylab\n",
		"一時的な失敗", "GitHub が 503 を返した",
		"このマシンのものになっていません", `id が "your-machine-id"`,
		"id: your-machine-id  →  id: mac-mini\n", "github.app_id: 1  →  github.app_id: 123456\n",
		"検査を通りません", "     pochi.yaml:3: version が無い",
		"pochi.yaml を確かめました")
	// 検査がランナーを待つことの案内は、このマシンのものでないときだけ (読めない・検査を通らないときには出さない)
	if n := strings.Count(out, "POCHI_VALIDATE_RUNS_ON"); n != 1 {
		t.Errorf("検査を動かすランナーの案内を %d 回表示した", n)
	}
	// 同じ案内を繰り返し表示しない
	if n := strings.Count(out, "を読めません"); n != 1 {
		t.Errorf("読めない案内を %d 回表示した", n)
	}
	// 表示する雛形は、このマシンの設定として検査を通る
	yaml, err := initialConfig(f.machine())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, string(yaml)) {
		t.Errorf("雛形がそのまま表示されていない:\n%s", yaml)
	}
	cfg, problems := config.Parse(yaml)
	if len(problems) > 0 || len(cfg.Validate()) > 0 {
		t.Fatalf("雛形が検査を通らない: %v %v\n%s", problems, cfg.Validate(), yaml)
	}
	if err := f.machine().CheckConfig(cfg); err != nil || len(cfg.Runners) != 1 || cfg.Runners[0].Count != 1 {
		t.Errorf("雛形がこのマシンのものでない: %v, %+v", err, cfg)
	}
}

// 既にある pochi.yaml が app_id だけ違うときは、その行だけの直し方を示し、雛形で上書きさせない (#223)。
// 雛形を見せると、group・count・labels が既定に戻り、organization のほかのリポジトリのジョブがこの Mac に来る。
func TestInitConfigMismatchShowsOnlyLinesToFix(t *testing.T) {
	f := newInitFixture(t)
	stale := func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.GitHub.AppID = 6179880
		cfg.Runners = []config.Runner{{Scope: "org:mylab", Group: "pochi", Count: 2, Labels: []string{"pochi-check"}}}
		return cfg, nil
	}
	f.gh.sync = []func() (*config.Config, error){stale, goodConfig}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stdout", out,
		"このマシンのものになっていません",
		"次の行だけを直してください",
		"github.app_id: 6179880  →  github.app_id: 123456\n",
		// 検査がこの Mac のランナーを待っていても、直す PR をマージしてよいと添える (#231)
		"変数 POCHI_VALIDATE_RUNS_ON", "ランナーが登録されるまで始まりません", "中身を確かめてマージしてかまいません",
		"必須のチェック")
	// 合っている id の行は直させない
	if strings.Contains(out, "id: mac-mini  →") {
		t.Errorf("合っている id の直し方を表示した:\n%s", out)
	}
	// 雛形 (ランナー 1 つ・group: Default) を表示しない
	yaml, err := initialConfig(f.machine())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, string(yaml)) || strings.Contains(out, "group: "+config.DefaultRunnerGroup) {
		t.Errorf("雛形を表示した:\n%s", out)
	}
}

// 読めた設定が無いまま、このマシンのものでないと分かったときも (雛形を示す側)、直す PR の検査がこの Mac の
// ランナーを待っていればマージしてよいと添える (#231)。
func TestConfigHelpOtherMachineWithoutConfigMentionsValidateRunner(t *testing.T) {
	m := machine.Machine{ID: "mac-mini", Org: "mylab", AppID: testApp.ID,
		ConfigRepo: machine.Repo{Owner: "mylab", Name: "pochi-config-mac-mini", Branch: "main"}}
	cause := fmt.Errorf("%w: pochi.yaml の id が \"your-machine-id\"", machine.ErrOtherMachine)
	got := (&initCmd{}).configHelp(m, 777, nil, cause)
	checkAll(t, "configHelp", got,
		"このマシンのものになっていません",
		"次の内容に書き換えてください",
		"変数 POCHI_VALIDATE_RUNS_ON", "ランナーが登録されるまで始まりません", "中身を確かめてマージしてかまいません",
		"必須のチェック")
}

// ランナーが空の列 (template の runners: [] のまま) なら、id・app_id の直し方に、ランナー 1 つの足し方を添える。
func TestInitConfigMismatchAddsRunnersWhenEmpty(t *testing.T) {
	f := newInitFixture(t)
	template := func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.ID, cfg.GitHub.AppID, cfg.Runners = "my-mac", 1, nil
		return cfg, nil
	}
	f.gh.sync = []func() (*config.Config, error){template, goodConfig}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stdout", out,
		"id: my-mac  →  id: mac-mini\n",
		"github.app_id: 1  →  github.app_id: 123456\n",
		"ランナーがありません",
		"runners:\n  - scope: org:mylab\n")
}

func TestInitConfigRepoFlags(t *testing.T) {
	f := newInitFixture(t)
	f.gh.sync = []func() (*config.Config, error){accessFailure, goodConfig}
	code, out, errOut := f.run("--org", "mylab", "--id", "mac-mini", "--config-repo", "infra", "--config-branch", "prod", "--template", "")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	if got := f.machine().ConfigRepo; got != (machine.Repo{Owner: "mylab", Name: "infra", Branch: "prod"}) {
		t.Errorf("ConfigRepo = %+v", got)
	}
	checkAll(t, "stdout", out, "https://github.com/new?owner=mylab&name=infra&visibility=private\n", "ブランチ prod がある", "(prod ブランチの直下に置く)")
	if strings.Contains(out, "template_owner") || strings.Contains(out, "A. template") {
		t.Errorf("--template を空にしたのに template を案内した:\n%s", out)
	}

	g := newInitFixture(t)
	g.gh.sync = []func() (*config.Config, error){accessFailure, goodConfig}
	_, out, _ = g.run("--org", "mylab", "--template", "acme/tpl")
	checkAll(t, "stdout", out, "&template_owner=acme&template_name=tpl\n")
}

// 待つ時間を過ぎたら止まり、やり直せば続きから進む。
func TestInitConfigRepoTimeout(t *testing.T) {
	f := newInitFixture(t)
	f.gh.sync = []func() (*config.Config, error){accessFailure}
	f.deps.after = func(time.Duration) <-chan time.Time { return nil }
	code, _, errOut := f.run("--org", "mylab", "--timeout", "30ms")
	if code != exitError {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "待つのをやめました", "_pochi として行う段が終わりませんでした")
	if len(f.gh.added) != 0 || f.hasCall("launchctl bootstrap") || f.gh.closed != 1 {
		t.Errorf("先へ進んだか、片付けていない (closed %d)", f.gh.closed)
	}
	f.gh.sync = []func() (*config.Config, error){goodConfig}
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK || len(f.created) != 1 || len(f.gh.added) != 1 {
		t.Errorf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
	}
}

// ランナーの導入が途中で失敗したら、やり直しで足りない分だけを足す。
func TestInitResumeAfterRunnerFailure(t *testing.T) {
	f := newInitFixture(t)
	three := func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners = []config.Runner{
			{Scope: "org:mylab", Group: "default", Count: 2},
			{Scope: "org:mylab", Group: "gpu", Labels: []string{"GPU", "macos"}, Count: 1},
			{Scope: "org:elsewhere", Group: "default", Count: 1},
		}
		return cfg, nil
	}
	f.gh.sync = []func() (*config.Config, error){three}
	f.gh.failAdd = 2
	code, out, errOut := f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "config.sh が失敗した") {
		t.Fatalf("終了コード = %d、stderr:\n%s", code, errOut)
	}
	if len(f.gh.added) != 2 || f.hasCall("launchctl bootstrap") {
		t.Errorf("AddRunner %d 回 / LaunchDaemon を登録した", len(f.gh.added))
	}
	checkAll(t, "stdout", out, "mac-mini-1 を登録しました")

	f.gh.failAdd = 0
	code, out, errOut = f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
	}
	// 1 回目に入った 1 つは数え、残りの default 1 つと gpu 1 つだけを足す
	if len(f.gh.added) != 4 || f.gh.added[2].Group != "default" || f.gh.added[3].Group != "gpu" ||
		strings.Join(f.gh.added[3].Labels, ",") != "GPU,macos" {
		t.Errorf("AddRunner = %+v", f.gh.added)
	}
	checkAll(t, "stdout", out, "runners[2] (org:elsewhere) は mylab 以外への登録なので")
	for _, name := range []string{"mac-mini-1", "mac-mini-2", "mac-mini-3"} {
		if !f.hasCall("launchctl bootstrap system " + f.layout.PlistPath("io.github.shinyaoguri.pochi.runner."+name)) {
			t.Errorf("%s を LaunchDaemon にしていない", name)
		}
	}

	// ラベルの並びと大文字小文字が違うだけなら、同じランナーとして数える。数が減っても消さない
	f.markLoaded()
	f.gh.sync = []func() (*config.Config, error){func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners = []config.Runner{{Scope: "org:mylab", Group: "gpu", Labels: []string{"MacOS", "gpu"}, Count: 1}}
		return cfg, nil
	}}
	if code, out, _ := f.run("--org", "mylab"); code != exitOK || len(f.gh.added) != 4 || !strings.Contains(out, "そろっています") {
		t.Errorf("終了コード = %d、AddRunner %d 回\n%s", code, len(f.gh.added), out)
	}
	// 指定 (group) の違うランナーは数に入れず、足りない分を足す
	f.gh.sync = []func() (*config.Config, error){func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners = []config.Runner{{Scope: "org:mylab", Group: "other", Count: 1}}
		return cfg, nil
	}}
	if code, _, _ := f.run("--org", "mylab"); code != exitOK || len(f.gh.added) != 5 || f.gh.added[4].Group != "other" {
		t.Errorf("終了コード = %d、AddRunner = %+v", code, f.gh.added)
	}
	// runners が空なら置かない
	f.gh.sync = []func() (*config.Config, error){func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners = nil
		return cfg, nil
	}}
	if code, out, _ := f.run("--org", "mylab"); code != exitOK || !strings.Contains(out, "runners が空なので") {
		t.Errorf("終了コード = %d\n%s", code, out)
	}
}

// 最初の登録の前に、使う runner group ごとに利用範囲を見せる。公開許可は警告して、確かめられなくても、登録は止めない (#250)。
func TestInitShowsRunnerGroups(t *testing.T) {
	groupsConfig := func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners = []config.Runner{
			{Scope: "org:mylab", Group: "Default", Count: 1},
			{Scope: "org:mylab", Group: "default", Labels: []string{"gpu"}, Count: 1}, // 同じ group は 1 度だけ引く
			{Scope: "org:mylab", Group: "lab", Count: 1},
			{Scope: "org:elsewhere", Group: "other", Count: 1}, // ほかの organization の group は引かない
		}
		return cfg, nil
	}
	tests := []struct {
		name    string
		groups  []runner.GroupUse
		err     error
		want    []string
		notWant []string
	}{
		{"全 private と限定", []runner.GroupUse{
			{Ref: runner.GroupRef{Name: "Default"}, Found: true, Group: runner.Group{ID: 1, Name: "Default", Visibility: "all", Repositories: -1}},
			{Ref: runner.GroupRef{Name: "lab"}, Found: true, Group: runner.Group{ID: 4, Name: "lab", Visibility: "selected", Repositories: 2,
				RestrictedToWorkflows: true, SelectedWorkflows: 1}},
		}, nil, []string{
			"Default: すべてのリポジトリ・公開リポジトリを許さない・ワークフローの制限なし",
			"確かめる画面: https://github.com/organizations/mylab/settings/actions/runner-groups/1",
			"公開でないリポジトリなら、どれからでもジョブが来ます",
			"lab: 選んだリポジトリ 2 件・公開リポジトリを許さない・ワークフローを 1 件に限る",
			"runner-groups/4",
			"同じユーザー (_pochirunner)",
		}, []string{"警告"}},
		{"公開許可と対象なし", []runner.GroupUse{
			{Ref: runner.GroupRef{Name: "Default"}, Found: true, Group: runner.Group{ID: 1, Name: "Default", Visibility: "all",
				AllowsPublicRepositories: true, Repositories: -1}},
			{Ref: runner.GroupRef{Name: "lab"}, Found: true, Group: runner.Group{ID: 4, Name: "lab", Visibility: "selected", Repositories: 0}},
		}, nil, []string{
			"警告: 公開リポジトリのジョブも受け取ります", "Allow public repositories をオフ",
			"警告: 選んだリポジトリが 0 件なので、ジョブが来ません",
			"同じユーザー (_pochirunner)",
		}, nil},
		{"知らない範囲と見つからない group", []runner.GroupUse{
			{Ref: runner.GroupRef{Name: "Default"}, Found: true, Group: runner.Group{ID: 1, Name: "Default", Visibility: "internal", Repositories: -1}},
			{Ref: runner.GroupRef{Name: "lab"}},
		}, nil, []string{
			"範囲を読めません",
			"runner group lab が mylab に見つからないので、確かめられません",
			"https://github.com/organizations/mylab/settings/actions/runner-groups\n",
		}, []string{"警告"}},
		{"権限不足", nil, fmt.Errorf("runner: mylab の runner group の一覧を取得できない: %w: 403 Forbidden", runner.ErrGroupsForbidden), []string{
			"確かめられません (runner: mylab の runner group の一覧を取得できない", "403 Forbidden",
			"登録は続けます。次の画面で確かめてください: https://github.com/organizations/mylab/settings/actions/runner-groups\n",
			"同じユーザー (_pochirunner)",
		}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInitFixture(t)
			f.gh.sync = []func() (*config.Config, error){groupsConfig}
			f.gh.groups, f.gh.groupsErr = tt.groups, tt.err
			code, out, errOut := f.run("--org", "mylab")
			if code != exitOK {
				t.Fatalf("終了コード = %d (stderr: %s)\n%s", code, errOut, out)
			}
			checkAll(t, "stdout", out, tt.want...)
			for _, w := range tt.notWant {
				if strings.Contains(out, w) {
					t.Errorf("stdout に %q が出ている:\n%s", w, out)
				}
			}
			if want := []runner.GroupRef{{Name: "Default"}, {Name: "lab"}}; !slices.Equal(f.gh.groupRefs, want) {
				t.Errorf("引いた group = %+v, want %+v", f.gh.groupRefs, want)
			}
			// 範囲を見せてから登録する。警告があっても、確かめられなくても、登録は止めない
			shown := strings.Index(out, "5. この Mac にジョブを送れるリポジトリの範囲")
			added := strings.Index(out, "5. ランナーを導入して登録します")
			if shown < 0 || added < shown {
				t.Errorf("範囲を見せる前に登録した:\n%s", out)
			}
			if len(f.gh.added) != 3 {
				t.Errorf("AddRunner = %+v", f.gh.added)
			}
		})
	}

	// この organization に登録するランナーが無ければ、問い合わせない
	f := newInitFixture(t)
	f.gh.sync = []func() (*config.Config, error){func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners = nil
		return cfg, nil
	}}
	if code, out, _ := f.run("--org", "mylab"); code != exitOK || f.gh.groupRefs != nil || strings.Contains(out, "runner group") {
		t.Errorf("終了コード = %d、引いた group = %+v\n%s", code, f.gh.groupRefs, out)
	}
}

// 登録の途中で止まった作りかけのランナーは、起動しない。
func TestInitSkipsIncompleteRunner(t *testing.T) {
	f := newInitFixture(t)
	dir := f.layout.RunnerDir("mac-mini-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := `{"version":1,"name":"mac-mini-1","machine_id":"mac-mini","scope":"org:mylab","group":"Default","labels":[],"runner_version":"2.338.2","registered":false}`
	if err := os.WriteFile(filepath.Join(dir, runner.MarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stderr", errOut, "mac-mini-1 は登録の途中で止まった作りかけ")
	// 作りかけは数に入れず、新しく 1 つ足す
	if len(f.gh.added) != 1 || f.hasCall("pochi.runner.mac-mini-1.plist") || !f.hasCall("pochi.runner.mac-mini-2.plist") {
		t.Errorf("AddRunner %d 回: %q", len(f.gh.added), f.cmd.mutations())
	}
}

// LaunchDaemon の登録に失敗したら、やり直しで登録だけを行う。
func TestInitResumeAfterLaunchctlFailure(t *testing.T) {
	f := newInitFixture(t)
	f.cmd.failOn = "launchctl bootstrap"
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || !strings.Contains(errOut, "pochi init:") {
		t.Fatalf("終了コード = %d、stderr:\n%s", code, errOut)
	}
	f.cmd.failOn = ""
	f.cmd.calls = nil
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
	}
	if len(f.created) != 1 || len(f.gh.added) != 1 || !f.hasCall("launchctl bootstrap system "+f.layout.PlistPath(agentLabel)) {
		t.Errorf("createApp %d 回、AddRunner %d 回: %q", len(f.created), len(f.gh.added), f.cmd.mutations())
	}
	checkAll(t, "stdout", out, "初期設定が終わりました")
}

// 隠しユーザーへ切り替えられなければ、バイナリの置き場を案内して止まる。
func TestInitRunAsFailure(t *testing.T) {
	f := newInitFixture(t)
	f.deps.runAs = func(context.Context, string, []string, io.Writer, io.Writer) error {
		return errors.New("fork/exec /usr/local/bin/pochi: permission denied")
	}
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError || f.hasCall("launchctl bootstrap") {
		t.Fatalf("終了コード = %d", code)
	}
	checkAll(t, "stderr", errOut, "permission denied", "_pochi が実行できる場所")
}

// sudoers を置けない場所のバイナリでは、何も変えずに止まる。_pochi の段がランナーを _pochirunner として入れるのに、この許可が要るため。
func TestInitStopsWithoutSudoers(t *testing.T) {
	f := newInitFixture(t)
	f.deps.service.CheckBinary = func(string) error { return errors.New("所有者が uid 0 でない") }
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
	}
	checkAll(t, "stderr", errOut, "所有者が uid 0 でない", "sudo ./pochi install")
	if got := f.cmd.mutations(); len(got) != 0 {
		t.Errorf("止まる前に状態を変えた: %q", got)
	}
	if len(f.created) != 0 {
		t.Error("止まる前に App を作った")
	}
}

// sudoers を置けない原因ごとに、効く操作を案内する (#184)。置き直しで直らない原因 (上のディレクトリ・sudo の版) では、
// 置き直しを案内しない。どれも状態を変えずに止まる。
func TestInitSudoersCauses(t *testing.T) {
	const bin = "/usr/local/bin/pochi"
	parent := func(problem service.PathProblem) error {
		return &service.UntrustedPathError{Bin: bin, Path: "/usr/local/bin", Problem: problem, Perm: 0o775, UID: 501, WantUID: 0}
	}
	reinstall := "sudo ./pochi install で /usr/local/bin/pochi に置いた pochi で実行してください"
	for _, tt := range []struct {
		name string
		// check は CheckBinary が返す誤り、sudoV は sudo -V の出力 (空なら対応する版)、exe は実行している pochi
		check   error
		sudoV   string
		failOn  string
		exe     string
		want    []string
		noReins bool
	}{
		{name: "置き場のバイナリ自身の所有者", check: &service.UntrustedPathError{Bin: bin, Path: bin, Problem: service.PathOwner, UID: 501}, exe: bin,
			want: []string{"の所有者が uid 0 でない", reinstall}},
		{name: "置き場の外の pochi", check: &service.UntrustedPathError{Bin: "/opt/homebrew/bin/pochi", Path: "/opt/homebrew/bin", Problem: service.PathOwner, UID: 501},
			exe: "/opt/homebrew/bin/pochi", want: []string{reinstall}},
		{name: "上のディレクトリの所有者", check: parent(service.PathOwner), exe: bin, noReins: true,
			want: []string{"原因は /usr/local/bin/pochi の上のディレクトリ /usr/local/bin です", "所有者が root でない (いまは uid 501)",
				"pochi は所有者も権限も変えません", "置き直しても直りません", "ls -ld /usr/local/bin", "Intel 版の Homebrew",
				"この Mac の管理者が決めてください", "sudo chown root:wheel /usr/local/bin"}},
		{name: "上のディレクトリの書き込み権限", check: parent(service.PathWritable), exe: bin, noReins: true,
			want: []string{"root 以外も書ける (権限 0775)", "sudo chmod go-w /usr/local/bin", "置き直しても直りません"}},
		{name: "上のディレクトリがリンク", check: parent(service.PathSymlink), exe: bin, noReins: true,
			want: []string{"シンボリックリンク", "root の所有の (リンクでない) ディレクトリにしてから"}},
		{name: "sudo が古い", sudoV: "Sudo version 1.9.5p2\n", exe: bin, noReins: true,
			want: []string{"sudo 1.9.5 は", "1.9.10 以降の sudo を使います", "/usr/bin/sudo -V の 1 行目", "macOS を更新してから", "置き直しても直りません"}},
		{name: "sudo の版が分からない", failOn: "sudo -V", exe: bin, noReins: true,
			want: []string{"sudo の版が分からない", `"Sudo version 1.9.10" 以降`, "置き直しても直りません"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInitFixture(t)
			f.deps.service.CheckBinary = func(string) error { return tt.check }
			f.cmd.sudoVersion, f.cmd.failOn = tt.sudoV, tt.failOn
			f.deps.executable = func() (string, error) { return tt.exe, nil }
			code, _, errOut := f.run("--org", "mylab")
			if code != exitError {
				t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
			}
			checkAll(t, "stderr", errOut, append([]string{"sudo の許可", "を置けません"}, tt.want...)...)
			if tt.noReins && strings.Contains(errOut, "pochi install") {
				t.Errorf("置き直しでは直らないのに、置き直しを案内した:\n%s", errOut)
			}
			if got := f.cmd.mutations(); len(got) != 0 || len(f.created) != 0 {
				t.Errorf("止まる前に状態を変えた: %q (createApp %d 回)", got, len(f.created))
			}
		})
	}
}

// ランナーの置き場が _pochi の物 (ユーザーを分ける前の置き方) なら、何も変えずに止まり、入れ直しを案内する。
func TestInitStopsOnLegacyLayout(t *testing.T) {
	for _, tt := range []struct {
		name   string
		legacy func() (bool, error)
		want   string
	}{
		{"古い置き方", func() (bool, error) { return true, nil }, "sudo pochi uninstall"},
		{"確かめられない", func() (bool, error) { return false, errors.New("読めない") }, "読めない"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInitFixture(t)
			f.deps.legacyRunners = tt.legacy
			code, _, errOut := f.run("--org", "mylab")
			if code != exitError {
				t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
			}
			checkAll(t, "stderr", errOut, tt.want)
			if got := f.cmd.mutations(); len(got) != 0 {
				t.Errorf("止まる前に状態を変えた: %q", got)
			}
		})
	}
}

// 同じ Mac の init が重なっても、ランナーを設定の数より多く登録しない (#122)。
// 先に動いた方が設定を待っている間 (SyncConfig の中) に、後発の init を最後まで動かす。
// 後発は、sudo pochi init (root) でも、sudo -u _pochi pochi init (隠しユーザーの段を直接) でも止まる。
func TestInitOverlappingRuns(t *testing.T) {
	for _, later := range []string{"root", "_pochi"} {
		t.Run(later, func(t *testing.T) {
			f := newInitFixture(t)
			var (
				ran               bool
				code              int
				laterOut, laterEr string
			)
			f.gh.sync = []func() (*config.Config, error){func() (*config.Config, error) {
				if !ran {
					ran = true
					if later == "root" {
						code, laterOut, laterEr = f.run("--org", "mylab")
					} else {
						code, laterOut, laterEr = f.runAsUser("_pochi", "--org", "mylab")
					}
				}
				return goodConfig()
			}}
			first, out, errOut := f.run("--org", "mylab")
			if first != exitOK {
				t.Fatalf("先発の終了コード = %d (stderr: %s)\n%s", first, errOut, out)
			}
			if !ran {
				t.Fatal("後発の init を動かせていない")
			}
			if code != exitError {
				t.Errorf("後発の終了コード = %d、want %d\nstdout: %s\nstderr: %s", code, exitError, laterOut, laterEr)
			}
			checkAll(t, "後発の stderr", laterEr, "ほかの pochi init が動いています", "同じコマンドをやり直してください")
			if len(f.created) != 1 || len(f.gh.added) != 1 {
				t.Errorf("重複した: createApp %d 回、AddRunner %d 回", len(f.created), len(f.gh.added))
			}
			list, err := f.deps.local.List()
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 1 {
				t.Errorf("手元のランナー = %+v、1 台のはず", list)
			}

			// 先発が終われば鍵は外れていて、やり直しても何も増えない
			f.markLoaded()
			f.cmd.calls = nil
			code, out, errOut = f.run("--org", "mylab")
			if code != exitOK {
				t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, errOut)
			}
			if len(f.created) != 1 || len(f.gh.added) != 1 {
				t.Errorf("やり直しで増えた: createApp %d 回、AddRunner %d 回", len(f.created), len(f.gh.added))
			}
			checkAll(t, "やり直しの stdout", out, "ランナーは pochi.yaml の数だけそろっています")
		})
	}
}

// 鍵を取る前に読んだマシン側の設定は使わない。読んでから鍵を取るまでの間に先の init が終わったら、
// その結果 (作った App) を読み直して続きから進む (#122)。
func TestInitRereadsMachineAfterLock(t *testing.T) {
	f := newInitFixture(t)
	username := f.deps.username
	ran := false
	// username は、マシン側の設定を読んだあと・鍵を取る前に呼ばれる。そこで先の init を最後まで動かす
	f.deps.username = func() (string, error) {
		if !ran {
			ran = true
			if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
				t.Fatalf("先の init の終了コード = %d (stderr: %s)", code, errOut)
			}
		}
		return username()
	}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)\n%s", code, errOut, out)
	}
	if len(f.created) != 1 || len(f.gh.added) != 1 {
		t.Errorf("重複した: createApp %d 回、AddRunner %d 回", len(f.created), len(f.gh.added))
	}
	checkAll(t, "stdout", out, "済み (App ID 123456)")
}

// 設定を待っている間に、動いているエージェントがランナーを補ったら、その分は足さない (#122)。
// 待つ前に取った一覧ではなく、待った後に取り直した一覧で、足りない分を決める。
func TestInitRelistsRunnersAfterWaitingForConfig(t *testing.T) {
	f := newInitFixture(t)
	f.gh.sync = []func() (*config.Config, error){
		func() (*config.Config, error) {
			// エージェントのリコンサイルが、設定どおりのランナーを 1 つ置いた
			if _, err := placeRunner(f.layout, runner.Spec{MachineID: "mac-mini", Scope: "org:mylab", Group: config.DefaultRunnerGroup}); err != nil {
				t.Fatal(err)
			}
			return accessFailure()
		},
		goodConfig,
	}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)\n%s", code, errOut, out)
	}
	if len(f.gh.added) != 0 {
		t.Errorf("待つ前の一覧で足した: AddRunner = %+v", f.gh.added)
	}
	checkAll(t, "stdout", out, "ランナーは pochi.yaml の数だけそろっています")
	// エージェントが置いたランナーも、LaunchDaemon として登録する
	if _, err := os.Stat(f.layout.PlistPath("io.github.shinyaoguri.pochi.runner.mac-mini-1")); err != nil {
		t.Errorf("ランナーの plist が無い: %v", err)
	}
}

// 鍵を持つ init がいる間は、root でも隠しユーザーでも、何も変えずに止まる。
// 先に動いていた方が異常終了したら (鍵のファイルが残っていても)、同じコマンドで続けられる。
func TestInitLock(t *testing.T) {
	for _, tc := range []struct {
		user string
		lock func(service.Layout) string
	}{
		{"root", func(l service.Layout) string { return l.InitLockFile }},
		{"_pochi", func(l service.Layout) string { return l.InitStageLockFile }},
	} {
		t.Run(tc.user, func(t *testing.T) {
			f := newInitFixture(t)
			if tc.user == "_pochi" {
				// 隠しユーザーの段は、マシン側の設定と鍵が済んでから
				if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
					t.Fatalf("1 回目の終了コード = %d (stderr: %s)", code, errOut)
				}
				if err := os.RemoveAll(f.layout.RunnerDir("mac-mini-1")); err != nil {
					t.Fatal(err)
				}
			}
			before, synced, created := len(f.gh.added), f.gh.synced, len(f.created)
			f.cmd.calls = nil
			run := func() (int, string, string) {
				if tc.user == "root" {
					return f.run("--org", "mylab")
				}
				return f.runAsUser(tc.user, "--org", "mylab")
			}

			release, err := lockFile(tc.lock(f.layout))
			if err != nil {
				t.Fatal(err)
			}
			code, out, errOut := run()
			if code != exitError {
				t.Errorf("鍵があるときの終了コード = %d (stdout: %s)", code, out)
			}
			checkAll(t, "stderr", errOut, "ほかの pochi init が動いています", tc.lock(f.layout))
			if len(f.cmd.mutations()) > 0 || len(f.created) != created || len(f.gh.added) != before || f.gh.synced != synced {
				t.Errorf("鍵があるのに進めた: 実行 %q、createApp %d 回、AddRunner %d 回、SyncConfig %d 回",
					f.cmd.mutations(), len(f.created)-created, len(f.gh.added)-before, f.gh.synced-synced)
			}

			// 鍵を持っていたプロセスが終わった (ファイルは残る)
			release()
			if _, err := os.Stat(tc.lock(f.layout)); err != nil {
				t.Fatalf("鍵のファイルが無い: %v", err)
			}
			if code, out, errOut := run(); code != exitOK {
				t.Fatalf("鍵が外れた後の終了コード = %d (stderr: %s)\n%s", code, errOut, out)
			}
			if len(f.gh.added) != before+1 {
				t.Errorf("AddRunner %d 回、want %d", len(f.gh.added), before+1)
			}
		})
	}
}

// job hook の受け口の既定が、エージェントの読む場所と同じ。
func TestHookInboxMatchesAgentDefault(t *testing.T) {
	if got, want := service.DefaultLayout().HookInboxDir, defaultHookInbox(); got != want {
		t.Errorf("Layout.HookInboxDir = %q、エージェントの既定は %q", got, want)
	}
}

// checkAll は、got が wants のすべてを含むことを確かめる。
func checkAll(t *testing.T, name, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s が %q を含まない:\n%s", name, want, got)
		}
	}
}

// liveGitHub は、マシン側の設定と秘密鍵から、インストール ID を引き、ランナーの一覧と設定リポジトリを同じトークンで読む。
func TestOpenInitGitHub(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/orgs/mylab/installation":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
				t.Errorf("App の JWT で呼んでいない")
			}
			fmt.Fprint(w, `{"id":777,"app_id":123456,"account":{"login":"mylab"}}`)
		case "/app/installations/777/access_tokens":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"token":"ghs_dummy","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case "/orgs/mylab/actions/runners":
			fmt.Fprint(w, `{"total_count":1,"runners":[{"id":1,"name":"mac-mini-1"}]}`)
		case "/orgs/mylab/actions/runner-groups":
			fmt.Fprint(w, `{"total_count":1,"runner_groups":[{"id":1,"name":"Default","visibility":"all","default":true}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := newInitFixture(t)
	if err := ghauth.SavePrivateKey(f.keyPath(), []byte(testPEM())); err != nil {
		t.Fatal(err)
	}
	m := machine.Machine{ID: "mac-mini", Org: "mylab", AppID: testApp.ID,
		ConfigRepo: machine.Repo{Owner: "mylab", Name: "pochi-config-mac-mini", Branch: "main"}}
	gh, err := openInitGitHub(f.layout, srv.URL, func() (string, error) { return "/usr/local/bin/pochi", nil })(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	live := gh.(*liveGitHub)
	if gh.InstallationID() != 777 {
		t.Errorf("InstallationID = %d", gh.InstallationID())
	}
	names, err := gh.RunnerNames(context.Background())
	if err != nil || len(names) != 1 || names[0] != "mac-mini-1" {
		t.Errorf("RunnerNames = %v, %v", names, err)
	}
	// runner group も同じトークンで、マシン側の設定の organization から引く
	uses, err := gh.RunnerGroups(context.Background(), []runner.GroupRef{{Name: "default"}})
	if err != nil || len(uses) != 1 || !uses[0].Found || uses[0].Group.ID != 1 || uses[0].Group.Access() != runner.AccessPrivate {
		t.Errorf("RunnerGroups = %+v, %v", uses, err)
	}
	// 設定リポジトリが無ければ、読めない (access) として返る。待てば直る失敗と区別できる
	var failure *configsync.Failure
	if _, err := gh.SyncConfig(context.Background()); !errors.As(err, &failure) || failure.Kind != configsync.FailureAccess {
		t.Errorf("SyncConfig のエラー = %v", err)
	}
	if !slices.ContainsFunc(paths, func(p string) bool { return strings.Contains(p, "/repos/mylab/pochi-config-mac-mini/") }) {
		t.Errorf("設定リポジトリを読みに行っていない: %q", paths)
	}
	// 設定の確認は使い捨てのディレクトリへ取り、片付ける (エージェントの置き場には触らない)
	if _, err := os.Stat(live.tmp); err != nil {
		t.Fatal(err)
	}
	gh.Close()
	if _, err := os.Stat(live.tmp); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("使い捨てのディレクトリが残っている: %v", err)
	}

	// App が organization に入っていなければ、ghauth.ErrNotInstalled で分かる
	m.Org = "elsewhere"
	if _, err := openInitGitHub(f.layout, srv.URL, func() (string, error) { return "/usr/local/bin/pochi", nil })(context.Background(), m); !errors.Is(err, ghauth.ErrNotInstalled) {
		t.Errorf("インストールされていないときのエラー = %v", err)
	}
	// 鍵が無ければ、GitHub へ行かずに止まる
	if err := os.Remove(f.keyPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := openInitGitHub(f.layout, srv.URL, func() (string, error) { return "/usr/local/bin/pochi", nil })(context.Background(), m); err == nil {
		t.Error("鍵が無いのに開けた")
	}
}

// sameRunner は、リコンサイルと同じ規則でランナーの形を比べる (#56)。
// scope (organization 名) とラベルは大文字小文字を区別せず、ラベルの並び順と重複も問わない。
func TestSameRunnerFollowsReconcileRule(t *testing.T) {
	inst := runner.Instance{MachineID: "m1", Scope: "org:MyLab", Group: config.DefaultRunnerGroup, Labels: []string{"gpu", "Fast"}}
	cases := []struct {
		name string
		r    config.Runner
		want bool
	}{
		{"同じ", config.Runner{Scope: "org:MyLab", Group: config.DefaultRunnerGroup, Labels: []string{"gpu", "Fast"}}, true},
		{"scope の大文字小文字だけが違う", config.Runner{Scope: "org:mylab", Group: config.DefaultRunnerGroup, Labels: []string{"gpu", "Fast"}}, true},
		{"ラベルの並び・大文字小文字・重複だけが違う", config.Runner{Scope: "org:MyLab", Group: config.DefaultRunnerGroup, Labels: []string{"fast", "GPU", "gpu"}}, true},
		{"organization が違う", config.Runner{Scope: "org:other", Group: config.DefaultRunnerGroup, Labels: []string{"gpu", "Fast"}}, false},
		{"グループが違う", config.Runner{Scope: "org:MyLab", Group: "ci", Labels: []string{"gpu", "Fast"}}, false},
		{"ラベルが違う", config.Runner{Scope: "org:MyLab", Group: config.DefaultRunnerGroup, Labels: []string{"gpu"}}, false},
	}
	for _, tc := range cases {
		if got := sameRunner(inst, "m1", tc.r); got != tc.want {
			t.Errorf("%s: sameRunner = %v, want %v", tc.name, got, tc.want)
		}
	}
	if sameRunner(inst, "m2", cases[0].r) {
		t.Error("マシン ID が違うのに同じランナーと見なした")
	}
}

func runnerLabelOf(name string) string { return "io.github.shinyaoguri.pochi.runner." + name }

// newInstalledFixture は、初期設定を終えて、エージェントと count 台のランナーが launchd に読み込まれた Mac を返す。
// stale に挙げたランナーは、前の版が置いた定義 (plist) のままにしてある (6 の段で入れ直しが要る)。
func newInstalledFixture(t *testing.T, count int, stale ...string) *initFixture {
	t.Helper()
	f := newInitFixture(t)
	f.gh.sync = []func() (*config.Config, error){func() (*config.Config, error) {
		cfg, _ := goodConfig()
		cfg.Runners[0].Count = count
		return cfg, nil
	}}
	if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
		t.Fatalf("初期設定の終了コード = %d (stderr: %s)", code, errOut)
	}
	f.markLoaded()
	// ランナーの作業領域は 1 回目で作られたことにする (偽物のコマンドは作らない)
	if err := os.Mkdir(f.layout.JobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= count; i++ {
		for _, p := range f.layout.JobAreaDirs(fmt.Sprintf("mac-mini-%d", i)) {
			if err := os.Mkdir(p.Path, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range stale {
		f.writeStalePlist(runnerLabelOf(name))
	}
	f.cmd.calls = nil
	f.activityCalls = 0
	return f
}

// writeStalePlist は、label の plist を前の版が置いた内容にする。
func (f *initFixture) writeStalePlist(label string) {
	f.t.Helper()
	if err := os.WriteFile(f.layout.PlistPath(label), []byte("前の版の plist"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// 6 の段: 読み込み済みのランナーを入れ直す (動いているジョブが止まる) 直前に、エージェントの判定を問い合わせる (#152・#248)。
// idle と判定されなかったランナーは置き直さず、理由と名前を出して終了コード 1 で終わる。エージェントとほかのランナーは進める。
func TestInitHoldsRunnerReplacement(t *testing.T) {
	both := []string{"mac-mini-1", "mac-mini-2"}
	type answer = map[string]string
	tests := []struct {
		name        string
		activity    []answer
		activityErr error
		// held は置き直さないランナー。calls は問い合わせる回数。
		held   []string
		calls  int
		stdout []string
		stderr []string
	}{
		{"ジョブを実行中", []answer{{"mac-mini-1": "busy", "mac-mini-2": "idle"}}, nil, []string{"mac-mini-1"}, 1, nil,
			[]string{"ジョブを実行中なので", "(mac-mini-1)", "ジョブが終わってから", "sudo pochi setup"}},
		{"エージェントに届かない", nil, errors.New("connection refused"), both, 1, nil,
			[]string{"connection refused", "(mac-mini-1, mac-mini-2)", "ジョブが終わってから", "sudo pochi setup", "pochi service status"}},
		{"判定を返さない古い版", nil, fmt.Errorf("問い合わせ: %w", errActivityUnsupported), both, 1, nil,
			[]string{"古い版", "(mac-mini-1, mac-mini-2)", "入れ直したあとのやり直し"}},
		{"ジョブを実行中でない", nil, nil, nil, 1, nil, nil},
		{"ほかのマシンのランナーだけが実行中", []answer{{"other-1": "busy", "mac-mini-1": "idle", "mac-mini-2": "idle"}}, nil, nil, 1, nil, nil},
		// 起こし直した直後のエージェントは、一覧を確かめ終えるまで分からないと答える
		{"分からない間は待ち、確かめられたら進める", []answer{
			{"mac-mini-1": "unknown", "mac-mini-2": "idle"},
			{"mac-mini-1": "unknown", "mac-mini-2": "idle"},
			{"mac-mini-1": "idle", "mac-mini-2": "idle"},
		}, nil, nil, 3, []string{"待っています"}, nil},
		{"待っているうちに実行中と分かる", []answer{
			{"mac-mini-1": "unknown", "mac-mini-2": "idle"},
			{"mac-mini-1": "busy", "mac-mini-2": "idle"},
		}, nil, []string{"mac-mini-1"}, 2, nil, []string{"ジョブを実行中なので", "(mac-mini-1)"}},
		{"待っても分からない", []answer{{"mac-mini-1": "unknown", "mac-mini-2": "idle"}}, nil, []string{"mac-mini-1"}, activityRetries + 1, nil,
			[]string{"まだ確かめられておらず", "(mac-mini-1)", "pochi doctor"}},
		{"応答に名前が無い", []answer{{"mac-mini-2": "idle"}}, nil, []string{"mac-mini-1"}, activityRetries + 1, nil,
			[]string{"まだ確かめられておらず", "(mac-mini-1)"}},
		{"知らない値", []answer{{"mac-mini-1": "idle", "mac-mini-2": "draining"}}, nil, []string{"mac-mini-2"}, activityRetries + 1, nil,
			[]string{"(mac-mini-2)"}},
		// 実行中のものがあれば、どのみちやり直しになるので、分からないものを待たない
		{"実行中があれば待たない", []answer{{"mac-mini-1": "busy", "mac-mini-2": "unknown"}}, nil, both, 1, nil,
			[]string{"ジョブを実行中なので、LaunchDaemon を入れ直していません (mac-mini-1)", "まだ確かめられておらず", "(mac-mini-2)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInstalledFixture(t, 2, "mac-mini-1", "mac-mini-2")
			f.writeStalePlist(agentLabel)
			f.activity, f.activityErr = tt.activity, tt.activityErr
			code, out, errOut := f.run("--org", "mylab")
			want := exitOK
			if len(tt.held) > 0 {
				want = exitError
			}
			if code != want {
				t.Fatalf("終了コード = %d、want %d (stderr: %s)", code, want, errOut)
			}
			if f.activityCalls != tt.calls {
				t.Errorf("エージェントに問い合わせた回数 = %d、want %d", f.activityCalls, tt.calls)
			}
			// 問い合わせるのは、入れ直すランナーだけ
			if !slices.Equal(f.activityAsked, both) {
				t.Errorf("問い合わせた名前 = %q", f.activityAsked)
			}
			// エージェントは入れ直す (エージェント自身はジョブを持たない)
			if !f.hasCall("launchctl bootout system/"+agentLabel) || !f.bootstrapped(agentLabel) {
				t.Errorf("エージェントを入れ直していない: %q", f.cmd.mutations())
			}
			for _, name := range []string{"mac-mini-1", "mac-mini-2"} {
				label := runnerLabelOf(name)
				bootout := f.hasCall("launchctl bootout system/" + label)
				data, err := os.ReadFile(f.layout.PlistPath(label))
				if err != nil {
					t.Fatal(err)
				}
				stale := string(data) == "前の版の plist"
				if slices.Contains(tt.held, name) {
					if bootout || !stale || f.bootstrapped(label) {
						t.Errorf("%s を置き直した (bootout %v、plist が前の版のまま %v): %q", name, bootout, stale, f.cmd.mutations())
					}
				} else if !bootout || stale {
					t.Errorf("%s を置き直していない (bootout %v、plist が前の版のまま %v): %q", name, bootout, stale, f.cmd.mutations())
				}
			}
			for _, s := range tt.stderr {
				check(t, "stderr", errOut, s)
			}
			for _, s := range tt.stdout {
				check(t, "stdout", out, s)
			}
			if len(tt.held) > 0 && strings.Contains(out, "初期設定が終わりました") {
				t.Errorf("置き直していないのに、終わったと表示した:\n%s", out)
			}
		})
	}
}

// 置き直しが要らないとき (初めての導入・定義が同じ・エージェントだけが変わる) は、エージェントに問い合わせない。
// エージェントが応答しなくても、エージェント単体の修復を止めない。
func TestInitSkipsAgentStateWithoutRunnerReplacement(t *testing.T) {
	unreachable := errors.New("connection refused")
	t.Run("初めての導入", func(t *testing.T) {
		f := newInitFixture(t)
		f.activityErr = unreachable
		if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
		}
		if f.activityCalls != 0 {
			t.Errorf("エージェントに %d 回問い合わせた", f.activityCalls)
		}
	})
	t.Run("定義が同じ", func(t *testing.T) {
		f := newInstalledFixture(t, 1)
		f.activityErr = unreachable
		if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
		}
		if f.activityCalls != 0 || f.hasCall("launchctl bootout") {
			t.Errorf("エージェントに %d 回問い合わせた / bootout した: %q", f.activityCalls, f.cmd.mutations())
		}
	})
	t.Run("エージェントだけが変わる", func(t *testing.T) {
		f := newInstalledFixture(t, 1)
		f.writeStalePlist(agentLabel)
		f.activityErr = unreachable
		if code, _, errOut := f.run("--org", "mylab"); code != exitOK {
			t.Fatalf("終了コード = %d (stderr: %s)", code, errOut)
		}
		if f.activityCalls != 0 || !f.hasCall("launchctl bootout system/"+agentLabel) {
			t.Errorf("エージェントに %d 回問い合わせた / エージェントを入れ直していない: %q", f.activityCalls, f.cmd.mutations())
		}
	})
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configrepo"
	"github.com/shinyaoguri/pochi/internal/ghapp"
	"github.com/shinyaoguri/pochi/internal/machine"
)

const testAdminToken = "gho_testadmintoken"

// fakeAdmin は adminRepos の偽物。設定リポジトリの状態を持ち、呼ばれた操作を events に記録する。
type fakeAdmin struct {
	t      *testing.T
	events *[]string
	// exists は設定リポジトリがあるか。repoErr があれば Repo はそれを返す。
	exists  bool
	repoErr error
	// createErr は Create が返す誤り。
	createErr error
	// file は pochi.yaml の中身 (nil なら無い)。fileErr があれば File はそれを返す。
	file    []byte
	fileErr error
	putErr  error
	// empty は、リポジトリにブランチが 1 つも無いか (template の複製に失敗して残ったものなど)。書き込むと false になる。
	// emptyErr があれば Empty はそれを返す。waitErr は WaitBranch が返す誤り。
	empty    bool
	emptyErr error
	waitErr  error
	// puts は PutFile に渡された中身と sha。
	puts    [][]byte
	putSHAs []string
	inst    configrepo.Installation
	instErr error
	added   [][2]int64
}

func (a *fakeAdmin) log(format string, args ...any) {
	*a.events = append(*a.events, fmt.Sprintf(format, args...))
}

func (a *fakeAdmin) Repo(_ context.Context, owner, name string) (configrepo.Repo, error) {
	a.log("Repo %s/%s", owner, name)
	switch {
	case a.repoErr != nil:
		return configrepo.Repo{}, a.repoErr
	case !a.exists:
		return configrepo.Repo{}, configrepo.ErrNotFound
	}
	return configrepo.Repo{ID: 42, Private: true}, nil
}

func (a *fakeAdmin) Create(_ context.Context, owner, name, template string) (configrepo.Repo, error) {
	a.log("Create %s/%s %s", owner, name, template)
	if a.createErr != nil {
		return configrepo.Repo{}, a.createErr
	}
	a.exists = true
	return configrepo.Repo{ID: 42, Private: true}, nil
}

func (a *fakeAdmin) WaitBranch(_ context.Context, _, _, branch string) error {
	a.log("WaitBranch %s", branch)
	return a.waitErr
}

func (a *fakeAdmin) Empty(_ context.Context, owner, name string) (bool, error) {
	a.log("Empty %s/%s", owner, name)
	return a.empty, a.emptyErr
}

func (a *fakeAdmin) File(_ context.Context, _, _, branch, path string) (configrepo.File, error) {
	a.log("File %s:%s", branch, path)
	switch {
	case a.fileErr != nil:
		return configrepo.File{}, a.fileErr
	case a.file == nil:
		return configrepo.File{}, configrepo.ErrNotFound
	}
	return configrepo.File{Content: a.file, SHA: "sha-1"}, nil
}

func (a *fakeAdmin) PutFile(_ context.Context, _, _, branch, path string, content []byte, sha, _ string) error {
	a.log("PutFile %s:%s", branch, path)
	if a.putErr != nil {
		return a.putErr
	}
	a.puts = append(a.puts, content)
	a.putSHAs = append(a.putSHAs, sha)
	a.file = content
	if a.empty {
		a.empty, a.fileErr = false, nil
	}
	return nil
}

func (a *fakeAdmin) Installation(_ context.Context, org string, appID int64) (configrepo.Installation, error) {
	a.log("Installation %s %d", org, appID)
	return a.inst, a.instErr
}

func (a *fakeAdmin) AddToInstallation(_ context.Context, installationID, repoID int64) error {
	a.log("AddToInstallation %d %d", installationID, repoID)
	a.added = append(a.added, [2]int64{installationID, repoID})
	return nil
}

// withAdmin は、fixture に管理者の認証を使えるようにする。createApp も events に記録する。
func withAdmin(f *initFixture) (*fakeAdmin, *[]string) {
	events := &[]string{}
	admin := &fakeAdmin{t: f.t, events: events, inst: configrepo.Installation{ID: 777}}
	f.deps.adminToken = func(context.Context) (string, error) { return testAdminToken, nil }
	f.deps.adminRepos = func(token string) adminRepos {
		if token != testAdminToken {
			f.t.Errorf("adminRepos に渡ったトークン = %q", token)
		}
		return admin
	}
	create := f.deps.createApp
	f.deps.createApp = func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error) {
		*events = append(*events, "createApp")
		return create(ctx, opts)
	}
	return admin, events
}

func indexOf(events []string, prefix string) int {
	return slices.IndexFunc(events, func(e string) bool { return strings.HasPrefix(e, prefix) })
}

func TestInitPreparesConfigRepoBeforeApp(t *testing.T) {
	f := newInitFixture(t)
	admin, events := withAdmin(f)
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
	}
	create, app, put := indexOf(*events, "Create mylab/pochi-config-mac-mini shinyaoguri/pochi-config-template"), indexOf(*events, "createApp"), indexOf(*events, "PutFile main:pochi.yaml")
	if create < 0 || app < 0 || put < 0 || !(create < app && app < put) {
		t.Fatalf("順序が違う (リポジトリ → App → pochi.yaml): %q", *events)
	}
	if indexOf(*events, "WaitBranch main") < 0 {
		t.Errorf("作ったあとにブランチを待っていない: %q", *events)
	}
	want, err := initialConfig(f.machine())
	if err != nil {
		t.Fatal(err)
	}
	if len(admin.puts) != 1 || string(admin.puts[0]) != string(want) || admin.putSHAs[0] != "" {
		t.Errorf("書いた pochi.yaml = %q (sha %q), want initialConfig", admin.puts, admin.putSHAs)
	}
	if len(admin.added) != 1 || admin.added[0] != [2]int64{777, 42} {
		t.Errorf("インストール先に足したもの = %v", admin.added)
	}
	// トークンは表示にも、隠しユーザーの段の引数にも出さない
	if strings.Contains(out+errOut, testAdminToken) {
		t.Error("出力にトークンが出た")
	}
	for _, argv := range f.ranAs {
		if strings.Contains(strings.Join(argv, " "), testAdminToken) {
			t.Errorf("隠しユーザーの段の引数にトークンがある: %q", argv)
		}
	}
	for _, s := range []string{"を、shinyaoguri/pochi-config-template から作りました", "pochi.yaml を置きました", "インストール先に入れました"} {
		if !strings.Contains(out, s) {
			t.Errorf("出力に %q が無い:\n%s", s, out)
		}
	}
}

func TestInitKeepsCorrectConfig(t *testing.T) {
	f := newInitFixture(t)
	admin, events := withAdmin(f)
	admin.exists = true
	admin.inst.AllRepositories = true
	// App を作った後でないと App ID が決まらないので、File が呼ばれたときに、このマシンの設定を返す
	f.deps.adminRepos = func(string) adminRepos {
		return &correctConfigAdmin{fakeAdmin: admin, f: f}
	}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
	}
	if indexOf(*events, "Create") >= 0 || len(admin.puts) > 0 || len(admin.added) > 0 {
		t.Errorf("あるもの・正しいものを作り直した: %q", *events)
	}
	if !strings.Contains(out, "このマシンのものになっています") || !strings.Contains(out, "All repositories") {
		t.Errorf("出力:\n%s", out)
	}
}

// correctConfigAdmin は、File の時点で保存済みのマシン側の設定から、このマシンの正しい pochi.yaml を返す。
type correctConfigAdmin struct {
	*fakeAdmin
	f *initFixture
}

func (a *correctConfigAdmin) File(ctx context.Context, owner, name, branch, path string) (configrepo.File, error) {
	body, err := initialConfig(a.f.machine())
	if err != nil {
		a.f.t.Fatal(err)
	}
	a.fakeAdmin.file = body
	return a.fakeAdmin.File(ctx, owner, name, branch, path)
}

func templateConfig(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "templates", "config", config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestInitFillsTemplatePlaceholders(t *testing.T) {
	f := newInitFixture(t)
	admin, _ := withAdmin(f)
	admin.exists = true
	admin.file = templateConfig(t)
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
	}
	if len(admin.puts) != 1 || admin.putSHAs[0] != "sha-1" {
		t.Fatalf("書き換え: %d 回 (sha %q)", len(admin.puts), admin.putSHAs)
	}
	cfg, problems := config.Parse(admin.puts[0])
	if problems != nil {
		t.Fatalf("書き換えた pochi.yaml が検査を通らない: %v\n%s", problems, admin.puts[0])
	}
	if err := f.machine().CheckConfig(cfg); err != nil || len(cfg.Runners) != 1 || cfg.Runners[0].Scope != "org:mylab" {
		t.Errorf("書き換えた設定 = %+v (%v)", cfg, err)
	}
	if !strings.Contains(string(admin.puts[0]), "# この Mac に置くランナー") {
		t.Errorf("template のコメントを消した:\n%s", admin.puts[0])
	}
}

func TestInitDoesNotOverwriteOtherConfig(t *testing.T) {
	f := newInitFixture(t)
	admin, _ := withAdmin(f)
	admin.exists = true
	admin.file = []byte("version: 1\nid: other-mac\ngithub:\n  app_id: 99\nrunners: []\n")
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
	}
	if len(admin.puts) != 0 {
		t.Errorf("別のマシンの設定を書き換えた: %q", admin.puts)
	}
	if !strings.Contains(out, "書き換えません") {
		t.Errorf("出力:\n%s", out)
	}
}

func TestInitStopsWhenRepoExistsButUnreadable(t *testing.T) {
	f := newInitFixture(t)
	admin, events := withAdmin(f)
	admin.createErr = fmt.Errorf("%w: mylab/pochi-config-mac-mini", configrepo.ErrExists)
	code, _, errOut := f.run("--org", "mylab")
	if code != exitError {
		t.Fatalf("終了コード %d, want %d", code, exitError)
	}
	if indexOf(*events, "createApp") >= 0 {
		t.Errorf("読めないリポジトリのまま App を作った: %q", *events)
	}
	if !strings.Contains(errOut, "あなたの GitHub の認証では読めません") || !strings.Contains(errOut, "--config-repo") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

func TestInitWithoutAdminAuthKeepsManualFlow(t *testing.T) {
	f := newInitFixture(t)
	f.deps.adminToken = func(context.Context) (string, error) {
		return "", fmt.Errorf("%w: gh が見つからない", errNoAdminAuth)
	}
	f.deps.adminRepos = func(string) adminRepos {
		t.Error("認証が無いのに、管理者の口を開いた")
		return nil
	}
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "設定リポジトリは用意しません") || !strings.Contains(out, "gh が見つからない") {
		t.Errorf("出力:\n%s", out)
	}
}

func TestInitAdminFailuresFallBack(t *testing.T) {
	cases := map[string]func(a *fakeAdmin){
		"リポジトリを確かめられない":    func(a *fakeAdmin) { a.repoErr = errors.New("500 boom") },
		"リポジトリを作れない":       func(a *fakeAdmin) { a.createErr = errors.New("403 admin access") },
		"pochi.yaml を書けない": func(a *fakeAdmin) { a.exists, a.putErr = true, errors.New("409 conflict") },
		"ブランチが無い":          func(a *fakeAdmin) { a.exists, a.fileErr = true, fmt.Errorf("%w: main", configrepo.ErrNoBranch) },
		"インストールを確かめられない":   func(a *fakeAdmin) { a.exists, a.instErr = true, errors.New("403") },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newInitFixture(t)
			admin, events := withAdmin(f)
			setup(admin)
			code, out, errOut := f.run("--org", "mylab")
			// 4 の段 (App から読めるかの確認) とランナーの導入まで進む
			if code != exitOK || indexOf(*events, "createApp") < 0 || len(f.gh.added) == 0 {
				t.Fatalf("終了コード %d・events %q・ランナー %d\n%s\n%s", code, *events, len(f.gh.added), out, errOut)
			}
		})
	}
}

// template の複製に失敗すると、GitHub はリポジトリだけを残し、中身は空のままになる (#295)。
// 作った直後でも、前の回に残ったものでも、このマシンの pochi.yaml を最初のコミットとして書く。
func TestInitWritesConfigToEmptyRepo(t *testing.T) {
	noBranch := fmt.Errorf("%w: main", configrepo.ErrNoBranch)
	cases := map[string]struct {
		setup   func(a *fakeAdmin)
		created bool
	}{
		"作った直後に空のまま":  {func(a *fakeAdmin) { a.empty, a.fileErr, a.waitErr = true, noBranch, noBranch }, true},
		"前の回の空が残っている": {func(a *fakeAdmin) { a.exists, a.empty, a.fileErr = true, true, noBranch }, false},
		// 空のリポジトリへの応答が「ブランチが無い」と見分けられなくても、空だと確かめられれば書く
		"読めない理由が別の誤り": {func(a *fakeAdmin) {
			a.exists, a.empty, a.fileErr = true, true, errors.New("409 Git Repository is empty.")
		}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newInitFixture(t)
			admin, events := withAdmin(f)
			tc.setup(admin)
			code, out, errOut := f.run("--org", "mylab")
			if code != exitOK {
				t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
			}
			if got := indexOf(*events, "Create ") >= 0; got != tc.created {
				t.Errorf("リポジトリを作った = %v, want %v", got, tc.created)
			}
			want, err := initialConfig(f.machine())
			if err != nil {
				t.Fatal(err)
			}
			if len(admin.puts) != 1 || string(admin.puts[0]) != string(want) || admin.putSHAs[0] != "" {
				t.Fatalf("書いた pochi.yaml = %q (sha %q), want 1 回で\n%s", admin.puts, admin.putSHAs, want)
			}
			if len(admin.added) != 1 {
				t.Errorf("App のインストール先に足した回数 = %d, want 1", len(admin.added))
			}
			// 検査の CI が無いことを黙っていない
			for _, s := range []string{"空だった", "templates/config"} {
				if !strings.Contains(out, s) {
					t.Errorf("出力に %q が無い:\n%s", s, out)
				}
			}
			if got := strings.Contains(out, "複製"); got != tc.created {
				t.Errorf("複製が終わらなかったことの表示 = %v, want %v:\n%s", got, tc.created, out)
			}
		})
	}
}

// 中身のあるリポジトリと、空だと確かめられないリポジトリには書かない。
func TestInitDoesNotWriteWhenRepoIsNotKnownEmpty(t *testing.T) {
	noBranch := fmt.Errorf("%w: main", configrepo.ErrNoBranch)
	cases := map[string]func(a *fakeAdmin){
		"見るブランチだけが無い": func(a *fakeAdmin) { a.exists, a.fileErr = true, noBranch },
		"空かを確かめられない":  func(a *fakeAdmin) { a.exists, a.fileErr, a.emptyErr = true, noBranch, errors.New("500 boom") },
		"読めないが空ではない":  func(a *fakeAdmin) { a.exists, a.fileErr = true, errors.New("500 boom") },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newInitFixture(t)
			admin, events := withAdmin(f)
			setup(admin)
			code, out, errOut := f.run("--org", "mylab")
			if code != exitOK {
				t.Fatalf("終了コード %d\n%s\n%s", code, out, errOut)
			}
			if indexOf(*events, "Empty ") < 0 {
				t.Errorf("空かを確かめていない: %q", *events)
			}
			if len(admin.puts) != 0 {
				t.Errorf("pochi.yaml を書いた: %q", admin.puts)
			}
			if !strings.Contains(out, "4 の段で、置く内容を表示します") {
				t.Errorf("手で置く案内が無い:\n%s", out)
			}
		})
	}
}

// writeLastKnownGood は、エージェントの設定の置き場 (last-known-good) に、pochi.yaml が content のリビジョンを置く
// (configsync の置き場の形: current が指す revisions/<sha>/pochi.yaml)。
func writeLastKnownGood(t *testing.T, dir string, content []byte) {
	t.Helper()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	rev := filepath.Join(dir, "revisions", sha)
	if err := os.MkdirAll(rev, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rev, config.FileName), content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "current"), []byte(sha+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// 設定リポジトリがあり、App から読めている Mac でやり直す (setup を修復の入口として打つ) と、管理者の gh を求めない (#226)。
// gh が要るのは、作る・pochi.yaml を書く・App のインストール先に足すときだけ。
func TestInitSkipsAdminAuthWhenConfigRepoIsReadable(t *testing.T) {
	noAuth := func(calls *int) func(context.Context) (string, error) {
		return func(context.Context) (string, error) {
			*calls++
			return "", fmt.Errorf("%w: admin として gh auth token が失敗した", errNoAdminAuth)
		}
	}
	for _, tt := range []struct {
		name string
		// lkg は、1 回目のあとで last-known-good に置く pochi.yaml (nil なら置かない)
		lkg     func(m machine.Machine) []byte
		wantGh  bool
		wantOut string
	}{
		{"このマシンの pochi.yaml を取り込み済み", func(m machine.Machine) []byte {
			body, err := initialConfig(m)
			if err != nil {
				t.Fatal(err)
			}
			return body
		}, false, "管理者の gh の認証は使いません"},
		// 境界: App から読めたことが分からない・このマシンのものでないなら、従来どおり gh を求める
		{"last-known-good が無い", nil, true, "設定リポジトリは用意しません"},
		{"別のマシンの pochi.yaml", func(m machine.Machine) []byte {
			m.ID = "other-mac"
			body, err := initialConfig(m)
			if err != nil {
				t.Fatal(err)
			}
			return body
		}, true, "設定リポジトリは用意しません"},
		{"App ID が違う", func(m machine.Machine) []byte {
			m.AppID++
			body, err := initialConfig(m)
			if err != nil {
				t.Fatal(err)
			}
			return body
		}, true, "設定リポジトリは用意しません"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInitFixture(t)
			calls := 0
			f.deps.adminToken = noAuth(&calls)
			if code, out, errOut := f.run("--org", "mylab"); code != exitOK {
				t.Fatalf("1 回目の終了コード %d\n%s\n%s", code, out, errOut)
			}
			if tt.lkg != nil {
				writeLastKnownGood(t, f.layout.ConfigDir, tt.lkg(f.machine()))
			}
			f.markLoaded()
			calls = 0
			code, out, errOut := f.run("--org", "mylab")
			if code != exitOK {
				t.Fatalf("2 回目の終了コード %d\n%s\n%s", code, out, errOut)
			}
			if got := calls > 0; got != tt.wantGh {
				t.Errorf("管理者の gh を求めた = %v, want %v", got, tt.wantGh)
			}
			if !strings.Contains(out, tt.wantOut) {
				t.Errorf("出力に %q が無い:\n%s", tt.wantOut, out)
			}
			if !tt.wantGh && strings.Contains(out, "設定リポジトリは用意しません") {
				t.Errorf("失敗のような表示が出た:\n%s", out)
			}
			// 4 の段 (App から読めるかの確認) は省かない
			if !strings.Contains(out, "pochi.yaml を確かめました") {
				t.Errorf("4 の段を飛ばした:\n%s", out)
			}
		})
	}
}

// 設定リポジトリを作れなかったとき、理由に合わせて考えられることを示す (#182)。GitHub の状態だけで原因を決めつけない。
func TestInitAdminFailureHints(t *testing.T) {
	forbidden := &configrepo.APIError{Op: "リポジトリを作る", Status: "403 Forbidden", StatusCode: 403, Message: "You need admin access to the organization"}
	candidates := "GitHub の応答だけでは、どれかは決まりません"
	for _, tt := range []struct {
		name    string
		setup   func(f *initFixture)
		want    []string
		notWant []string
	}{
		{"gh の認証を使えない", func(f *initFixture) {
			f.deps.adminToken = func(context.Context) (string, error) {
				return "", fmt.Errorf("%w: %s として gh auth token が失敗した", errNoAdminAuth, "admin")
			}
		}, []string{"設定リポジトリは用意しません", "gh auth login でログインしてから同じコマンドをやり直す"}, []string{candidates}},
		{"403", func(f *initFixture) { a, _ := withAdmin(f); a.createErr = forbidden },
			[]string{"You need admin access", candidates, "リポジトリを作る権限が無い", "gh auth refresh -s repo", "SAML SSO",
				"template shinyaoguri/pochi-config-template を、あなたのアカウントで読めない", "作れる人に頼めます"},
			[]string{"ログインが切れている", "一時的な失敗"}},
		{"404 (template を使わない)", func(f *initFixture) {
			a, _ := withAdmin(f)
			a.createErr = &configrepo.APIError{Op: "リポジトリを作る", Status: "404 Not Found", StatusCode: 404, Message: "Not Found"}
		}, []string{candidates}, []string{"template shinyaoguri"}},
		{"401", func(f *initFixture) {
			a, _ := withAdmin(f)
			a.createErr = &configrepo.APIError{Op: "リポジトリを作る", Status: "401 Unauthorized", StatusCode: 401, Message: "Bad credentials"}
		}, []string{"ログインが切れているかもしれません", "gh auth status"}, []string{candidates}},
		{"届かない", func(f *initFixture) {
			a, _ := withAdmin(f)
			a.createErr = errors.New("configrepo: リポジトリを作る: GitHub に届かない: dial tcp: i/o timeout")
		}, []string{"一時的な失敗かもしれません"}, []string{candidates}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInitFixture(t)
			tt.setup(f)
			args := []string{"--org", "mylab"}
			if strings.Contains(tt.name, "template を使わない") {
				args = append(args, "--template", "")
			}
			code, out, errOut := f.run(args...)
			if code != exitOK || len(f.gh.added) != 1 {
				t.Fatalf("終了コード %d・ランナー %d\n%s\n%s", code, len(f.gh.added), out, errOut)
			}
			// 2 の段の表示だけを見る (4 の段の案内と混ぜない)
			stage2, _, _ := strings.Cut(out, "== 3〜5.")
			checkAll(t, "2 の段", stage2, append(tt.want, "作れる人に頼む内容を表示して待ちます")...)
			for _, s := range tt.notWant {
				if strings.Contains(stage2, s) {
					t.Errorf("2 の段に %q がある:\n%s", s, stage2)
				}
			}
		})
	}
}

// 作れない人には、作れる人に頼む内容と待つ期限を示す。待っている間に別の人が用意すれば、そのまま続きから進む (#182)。
func TestInitConfigRepoPreparedBySomeoneElse(t *testing.T) {
	f := newInitFixture(t)
	admin, events := withAdmin(f)
	admin.createErr = &configrepo.APIError{Op: "リポジトリを作る", Status: "403 Forbidden", StatusCode: 403}
	f.gh.sync = []func() (*config.Config, error){accessFailure, accessFailure, goodConfig}
	code, out, errOut := f.run("--org", "mylab", "--timeout", "20m")
	if code != exitOK || len(f.gh.added) != 1 || f.gh.synced != 3 {
		t.Fatalf("終了コード %d・ランナー %d・確認 %d 回\n%s\n%s", code, len(f.gh.added), f.gh.synced, out, errOut)
	}
	checkAll(t, "stdout", out,
		"自分で作れるとき", "自分で作れないとき: mylab にリポジトリを作れる人 (organization の owner など) に、次を頼んでください",
		"トークンや秘密鍵を渡す必要はありません",
		"organization mylab に、private なリポジトリ pochi-config-mac-mini を作る。template shinyaoguri/pochi-config-template から作ってよい",
		"ブランチ main の直下に、下の pochi.yaml を置く",
		"GitHub App "+testApp.Slug+" のインストール先に、このリポジトリを足す", "https://github.com/organizations/mylab/settings/installations/777",
		"最長 20m0s 待ちます", "--timeout で変えられます", "--verify-timeout とは別", "待っている間に用意されれば、そのまま続きから進みます",
		"pochi.yaml を確かめました")
	// 頼む内容に、トークンや秘密鍵の受け渡しを求める文言を入れない
	for _, bad := range []string{"トークンを渡", "秘密鍵を渡して", testAdminToken, "PRIVATE KEY"} {
		if strings.Contains(out+errOut, bad) {
			t.Errorf("出力に %q がある", bad)
		}
	}
	if indexOf(*events, "PutFile") >= 0 {
		t.Errorf("作れなかったリポジトリに書こうとした: %q", *events)
	}
}

// 期限までに用意されなければ止まり (ランナーは登録しない)、延ばし方と再開の仕方を示す。やり直せば App を作り直さずに続きから進む (#182)。
func TestInitConfigRepoRequestTimeout(t *testing.T) {
	f := newInitFixture(t)
	admin, _ := withAdmin(f)
	admin.createErr = &configrepo.APIError{Op: "リポジトリを作る", Status: "403 Forbidden", StatusCode: 403}
	f.gh.sync = []func() (*config.Config, error){accessFailure}
	f.deps.after = func(time.Duration) <-chan time.Time { return nil }
	code, out, errOut := f.run("--org", "mylab", "--timeout", "30ms")
	if code != exitError || len(f.gh.added) != 0 || f.hasCall("launchctl bootstrap") {
		t.Fatalf("終了コード %d・ランナー %d\n%s\n%s", code, len(f.gh.added), out, errOut)
	}
	checkAll(t, "stdout", out, "最長 30ms 待ちます", "時間切れや Ctrl-C で止まったときは、用意してから同じコマンドをやり直してください")
	checkAll(t, "stderr", errOut, "待つのをやめました", "context deadline exceeded", "用意されてから)、同じコマンドをやり直してください",
		"--timeout 1h の形で指定します (いまは 30ms)")

	// 別の人が用意したあとのやり直し: 2 の段は作るのをもう一度試み (まだ作れない)、4 の段で読めて進む
	f.gh.sync = []func() (*config.Config, error){goodConfig}
	if code, out, errOut := f.run("--org", "mylab"); code != exitOK || len(f.created) != 1 || len(f.gh.added) != 1 {
		t.Fatalf("やり直し: 終了コード %d・createApp %d 回・ランナー %d\n%s\n%s", code, len(f.created), len(f.gh.added), out, errOut)
	}
}

func TestInitResumesConfigRepoAfterAppNotInstalled(t *testing.T) {
	f := newInitFixture(t)
	admin, events := withAdmin(f)
	f.createErr = fmt.Errorf("%w: 時間切れ", ghapp.ErrNotInstalled)
	if code, _, _ := f.run("--org", "mylab"); code != exitError {
		t.Fatalf("1 回目の終了コード %d", code)
	}
	if indexOf(*events, "PutFile") >= 0 {
		t.Errorf("App のインストールを確かめる前に pochi.yaml を書いた: %q", *events)
	}
	f.createErr = nil
	*events = nil
	code, out, errOut := f.run("--org", "mylab")
	if code != exitOK {
		t.Fatalf("2 回目の終了コード %d\n%s\n%s", code, out, errOut)
	}
	if indexOf(*events, "Create") >= 0 || indexOf(*events, "createApp") >= 0 {
		t.Errorf("やり直しで作り直した: %q", *events)
	}
	if len(admin.puts) != 1 {
		t.Errorf("やり直しで pochi.yaml を %d 回書いた, want 1", len(admin.puts))
	}
	// 3 回目は、何も書かない (コミットを増やさない)
	*events = nil
	if code, _, _ := f.run("--org", "mylab"); code != exitOK || len(admin.puts) != 1 {
		t.Errorf("3 回目: 終了コード %d、書いた回数 %d", code, len(admin.puts))
	}
}

func TestInitDryRunDoesNotUseAdminAuth(t *testing.T) {
	f := newInitFixture(t)
	f.deps.adminToken = func(context.Context) (string, error) {
		t.Error("--dry-run で管理者の認証を読んだ")
		return "", errNoAdminAuth
	}
	if code, out, _ := f.run("--org", "mylab", "--dry-run"); code != exitOK || !strings.Contains(out, "管理者の gh の認証で用意する") {
		t.Errorf("終了コード %d\n%s", code, out)
	}
}

func TestTemplatePlaceholdersMatchTemplate(t *testing.T) {
	cfg, problems := config.Parse(templateConfig(t))
	if problems != nil {
		t.Fatal(problems)
	}
	if cfg.ID != templateMachineID || cfg.GitHub.AppID != templateAppID {
		t.Errorf("templates/config/pochi.yaml の仮の値が id %q・app_id %d (init が書き換えるのは %q・%d)",
			cfg.ID, cfg.GitHub.AppID, templateMachineID, templateAppID)
	}
}

func TestFillTemplate(t *testing.T) {
	m := machine.Machine{ID: "mac-mini", Org: "mylab", AppID: 123456}
	tmpl := templateConfig(t)

	t.Run("ランナーを書き足した template は、ランナーを変えない", func(t *testing.T) {
		in := strings.Replace(string(tmpl), "\nrunners: []\n", "\nrunners:\n  - scope: org:mylab\n    count: 2\n    labels: [gpu]\n", 1)
		out, ok := fillTemplate([]byte(in), m)
		if !ok {
			t.Fatal("書き換えられない")
		}
		cfg, problems := config.Parse(out)
		if problems != nil || len(cfg.Runners) != 1 || cfg.Runners[0].Count != 2 || len(cfg.Runners[0].Labels) != 1 {
			t.Errorf("ランナー = %+v (%v)", cfg, problems)
		}
	})
	for name, in := range map[string]string{
		"仮の値でない id":       strings.Replace(string(tmpl), "id: my-mac", "id: lab-mac", 1),
		"仮の値でない app_id":   strings.Replace(string(tmpl), "app_id: 1", "app_id: 5", 1),
		"検査を通らない":         string(tmpl) + "\nunknown_key: 1\n",
		"別の organization": strings.Replace(string(tmpl), "\nrunners: []\n", "\nrunners:\n  - scope: org:other\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if in == string(tmpl) {
				t.Fatal("置き換えが当たっていない")
			}
			if out, ok := fillTemplate([]byte(in), m); ok {
				t.Errorf("書き換えた:\n%s", out)
			}
		})
	}
}

func TestAdminTokenSource(t *testing.T) {
	admin := &user.User{Uid: "501", Gid: "20", Username: "admin", HomeDir: "/Users/admin"}
	base := func() (adminTokenSource, *[][]string) {
		var ran [][]string
		return adminTokenSource{
			getenv:     func(k string) string { return map[string]string{"SUDO_USER": "admin"}[k] },
			lookup:     func(string) (*user.User, error) { return admin, nil },
			executable: func(path string) bool { return path == "/opt/homebrew/bin/gh" },
			run: func(_ context.Context, u *user.User, argv []string) ([]byte, error) {
				if u != admin {
					t.Errorf("gh を %s として実行した", u.Username)
				}
				ran = append(ran, argv)
				return []byte(testAdminToken + "\n"), nil
			},
		}, &ran
	}

	s, ran := base()
	token, err := s.token(context.Background())
	if err != nil || token != testAdminToken {
		t.Fatalf("token = %q, %v", token, err)
	}
	if want := []string{"/opt/homebrew/bin/gh", "auth", "token", "--hostname", "github.com"}; len(*ran) != 1 || !slices.Equal((*ran)[0], want) {
		t.Errorf("実行した = %q", *ran)
	}

	cases := map[string]func(s *adminTokenSource){
		"SUDO_USER が無い":    func(s *adminTokenSource) { s.getenv = func(string) string { return "" } },
		"SUDO_USER が root": func(s *adminTokenSource) { s.getenv = func(string) string { return "root" } },
		"管理者が root": func(s *adminTokenSource) {
			s.lookup = func(string) (*user.User, error) { return &user.User{Uid: "0"}, nil }
		},
		"gh が無い": func(s *adminTokenSource) { s.executable = func(string) bool { return false } },
		"gh が失敗する": func(s *adminTokenSource) {
			s.run = func(context.Context, *user.User, []string) ([]byte, error) {
				return []byte(testAdminToken), errors.New("exit 1")
			}
		},
		"出力が空": func(s *adminTokenSource) {
			s.run = func(context.Context, *user.User, []string) ([]byte, error) { return nil, nil }
		},
		"出力が 2 語": func(s *adminTokenSource) {
			s.run = func(context.Context, *user.User, []string) ([]byte, error) { return []byte("gho_a gho_b"), nil }
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := base()
			setup(&s)
			token, err := s.token(context.Background())
			if !errors.Is(err, errNoAdminAuth) || token != "" {
				t.Errorf("token = %q, %v, want errNoAdminAuth", token, err)
			}
			if err != nil && strings.Contains(err.Error(), testAdminToken) {
				t.Errorf("誤りの文面にトークンがある: %v", err)
			}
		})
	}
}

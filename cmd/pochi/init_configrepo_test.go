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
	return nil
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

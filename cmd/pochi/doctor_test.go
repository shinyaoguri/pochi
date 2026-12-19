package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

func TestDoctor(t *testing.T) {
	results := []doctor.Result{
		{ID: doctor.FileVault, Title: "FileVault", Status: doctor.Warning, Detail: "無効", Hint: "有効にする"},
		{ID: doctor.Firewall, Title: "ファイアウォール", Status: doctor.OK, Detail: "有効"},
		{ID: doctor.Sudoers, Title: "sudo", Detail: "読む権限が無い", Hint: "sudo pochi doctor"},
	}
	for _, tt := range []struct {
		name       string
		goos       string
		args       []string
		code       int
		stdout     string
		stderr     string
		wantCalled bool
	}{
		{"警告があっても 0", "darwin", nil, exitOK, "[警告] FileVault\n    無効\n    → 有効にする\n[問題なし] ファイアウォール\n    有効\n" +
			"[調べられない] sudo\n    読む権限が無い\n    → sudo pochi doctor\n\n警告 1 件、調べられない 1 件、問題なし 1 件\n", "", true},
		{"ヘルプ", "darwin", []string{"--help"}, exitOK, "終了コードは 0", "", false},
		{"余計な引数", "darwin", []string{"filevault"}, exitUsage, "", "引数は取りません", false},
		{"未知のフラグ", "linux", []string{"--fix"}, exitUsage, "", "pochi doctor", false},
		{"macOS でない", "linux", nil, exitError, "", "macOS でだけ", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			deps := doctorDeps{goos: tt.goos, run: func(context.Context) []doctor.Result {
				called = true
				return results
			}}
			var stdout, stderr bytes.Buffer
			if code := doctorMain(context.Background(), deps, tt.args, &stdout, &stderr); code != tt.code {
				t.Errorf("終了コード = %d, want %d", code, tt.code)
			}
			check(t, "stdout", stdout.String(), tt.stdout)
			check(t, "stderr", stderr.String(), tt.stderr)
			if called != tt.wantCalled {
				t.Errorf("検査を動かしたか = %v, want %v", called, tt.wantCalled)
			}
		})
	}
}

// Ctrl-C で止めたときは、途中の結果を結論のように見せない。
func TestDoctorInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	deps := doctorDeps{goos: "darwin", run: func(context.Context) []doctor.Result {
		cancel()
		return []doctor.Result{{Title: "FileVault"}}
	}}
	var stdout, stderr bytes.Buffer
	if code := doctorMain(ctx, deps, nil, &stdout, &stderr); code != exitError {
		t.Errorf("終了コード = %d", code)
	}
	check(t, "stdout", stdout.String(), "")
	check(t, "stderr", stderr.String(), "中断しました")
}

func TestDoctorWorkflows(t *testing.T) {
	root := t.TempDir()
	write := func(p, body string) {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".github/workflows/ci.yml", `on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - name: Install
        run: npm ci
      - if: runner.os == 'Linux'
        run: sudo apt-get install -y libfoo
`)
	write(".github/workflows/broken.yml", "jobs:\n\tx: 1\n")

	// macOS でなくても診断する (deps.run は呼ばない)
	deps := doctorDeps{goos: "linux", run: func(context.Context) []doctor.Result {
		t.Error("この Mac の検査を動かした")
		return nil
	}}
	var stdout, stderr bytes.Buffer
	if code := doctorMain(context.Background(), deps, []string{"--workflows", root}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d, stderr = %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"この Mac に何が入っているかは調べていません",
		"ワークフローとスクリプトは実行していません",
		".github/workflows/broken.yml\n  [要確認] このファイルは読めない\n      .github/workflows/broken.yml:2: タブ文字の字下げ",
		"  ジョブ test (3 行目。runs-on: ubuntu-latest — いまは GitHub ホスト。3 ステップ)\n",
		"    [用意が要る] npm [nodejs]\n        Node.js (ワークフローで準備)。前に用意するステップが無い\n" +
			"        .github/workflows/ci.yml:8 ステップ 2「Install」\n        → 前に actions/setup-node を置く\n",
		"    [macOS では動かない] ステップ\n",
		"    [問題なし] actions/checkout@v7 [command-line-tools]\n",
		"2 ファイル・1 ジョブ・3 ステップを調べました。非対応 0 件、用意が要る 1 件、要確認 1 件、問題なし 1 件 (macOS では動かないもの 1 件)",
		"静的な診断で分からないこと:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("出力に %q が無い:\n%s", want, out)
		}
	}
	// macOS では動かないステップの sudo・apt-get は数えない
	if strings.Contains(out, "[非対応]") {
		t.Errorf("非対応が出ている:\n%s", out)
	}
	// 用意が要るものの対処は出すが、問題なしの対処は出さない
	if strings.Index(out, "[問題なし]") < strings.Index(out, "[用意が要る]") {
		t.Errorf("重いものから並んでいない:\n%s", out)
	}
}

func TestDoctorWorkflowsErrors(t *testing.T) {
	deps := doctorDeps{goos: "darwin"}
	for _, tt := range []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"ワークフローが無い", []string{"--workflows", t.TempDir()}, exitError, ".github/workflows が見つかりません"},
		{"リポジトリが 2 つ", []string{"--workflows", "a", "b"}, exitUsage, "1 つだけ"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := doctorMain(context.Background(), deps, tt.args, &stdout, &stderr); code != tt.code {
				t.Errorf("終了コード = %d, want %d", code, tt.code)
			}
			check(t, "stderr", stderr.String(), tt.stderr)
		})
	}
	var stdout bytes.Buffer
	doctorMain(context.Background(), deps, []string{"--help"}, &stdout, &bytes.Buffer{})
	check(t, "stdout", stdout.String(), "pochi doctor --workflows [--this-mac] [<リポジトリ>]")

	// --this-mac は --workflows と一緒のときだけ、macOS でだけ
	called := false
	macDeps := func(goos string) doctorDeps {
		return doctorDeps{goos: goos, thisMac: func() thisMac { called = true; return thisMac{} }}
	}
	for _, tt := range []struct {
		name, goos string
		args       []string
		code       int
		stderr     string
	}{
		{"--workflows が無い", "darwin", []string{"--this-mac"}, exitUsage, "--this-mac は --workflows と一緒に使います"},
		{"macOS でない", "linux", []string{"--workflows", "--this-mac", t.TempDir()}, exitError, "macOS でだけ使えます"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := doctorMain(context.Background(), macDeps(tt.goos), tt.args, &stdout, &stderr); code != tt.code {
				t.Errorf("終了コード = %d, want %d", code, tt.code)
			}
			check(t, "stderr", stderr.String(), tt.stderr)
		})
	}
	if called {
		t.Error("誤りなのにこの Mac を調べた")
	}
}

// --this-mac を付けると、「標準で提供」「管理者が選択」の道具を、この Mac のジョブの PATH で探し、見込みとは別の行に出す (#170)。
func TestDoctorWorkflowsThisMac(t *testing.T) {
	root := t.TempDir()
	full := filepath.Join(root, ".github", "workflows", "ci.yml")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(`on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - run: ffmpeg -version
      - run: latexmk -pdf main.tex
      - run: jq . a.json
      - run: xcodebuild -version
      - run: ffprobe x.mp4
`), 0o644); err != nil {
		t.Fatal(err)
	}
	const path = "/opt/homebrew/bin:/usr/bin:/bin"
	files := map[string]fs.FileMode{
		"/opt/homebrew/bin/ffmpeg":    0o755,
		"/opt/homebrew/bin/ffprobe":   0o755,
		"/Library/TeX/texbin/latexmk": 0o755, "/Library/TeX/texbin/lualatex": 0o755,
		"/usr/bin/git": 0o755, "/usr/bin/clang": 0o755, "/usr/bin/make": 0o755,
		"/usr/bin/xcrun": 0o755,
	}
	stats := 0
	stat := func(p string) (fs.FileInfo, error) {
		stats++
		if p == "/opt/homebrew/bin/xcodebuild" {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrPermission}
		}
		if m, ok := files[p]; ok {
			return fakeMode(m), nil
		}
		return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
	}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	run := func(noMachine bool, args ...string) string {
		deps := doctorDeps{goos: "darwin", thisMac: func() thisMac {
			return thisMac{Host: "mac-mini-1", Path: path, Now: now, Stat: stat, NoMachine: noMachine, MachineFile: "/var/pochi/machine.json"}
		}}
		var stdout, stderr bytes.Buffer
		if code := doctorMain(context.Background(), deps, args, &stdout, &stderr); code != exitOK {
			t.Fatalf("終了コード = %d, stderr = %s", code, stderr.String())
		}
		return stdout.String()
	}

	out := run(false, "--workflows", "--this-mac", root)
	for _, want := range []string{
		"[用意が要る] などの判定は、ランナーの標準環境 (docs/design/runner-environment.md) に照らした見込みです",
		"  この Mac: mac-mini-1\n  ジョブの PATH: " + path + "\n  調べた時刻: 2026-12-14 10:00:00 UTC\n",
		"実行はしていません", "ほかの Mac には当てはまりません", "ジョブ (_pochirunner) の権限ではありません",
		// 見込みはそのままで、実測を別の行に出す
		"    [用意が要る] ffmpeg [ffmpeg]\n        FFmpeg (管理者が選択)。この Mac に入っているかを管理者に確かめる\n" +
			"        .github/workflows/ci.yml:7 ステップ 2\n" +
			"        この Mac (実測): ある — /opt/homebrew/bin/ffmpeg・/opt/homebrew/bin/ffprobe\n        → 管理者が brew install ffmpeg",
		// PATH の外にあるもの
		"この Mac (実測): ある — /Library/TeX/texbin/latexmk (ジョブの PATH の外)・/Library/TeX/texbin/lualatex (ジョブの PATH の外)",
		// 標準で提供でも、無ければ無いと出す
		"    [問題なし] jq [jq]\n        jq を使う",
		"この Mac (実測): 無い — jq が見つからない。標準で提供のものなので、管理者が sudo pochi setup で揃える",
		// 権限で探しきれないものは、ある・無いと言い切らない
		"この Mac (実測): 調べられない — xcodebuild を探しきれない: stat /opt/homebrew/bin/xcodebuild: permission denied",
		"この Mac (実測): ある — /usr/bin/git・/usr/bin/clang・/usr/bin/make",
		"この Mac (実測) では、道具 5 項目のうち、ある 3 項目・無い 1 項目・調べられない 1 項目でした",
		"ほかの Mac に入っているもの",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("出力に %q が無い:\n%s", want, out)
		}
	}
	if strings.Contains(out, "この Mac に何が入っているかは調べていません") || strings.Contains(out, "マシン側の設定") {
		t.Errorf("照らしたのに、照らさないときの文面が出た:\n%s", out)
	}
	// 同じ項目 (ffmpeg と ffprobe は FFmpeg) は、何度出ても 1 回だけ探し、どの判定にも実測の行を付ける
	if n := strings.Count(out, "/opt/homebrew/bin/ffmpeg・/opt/homebrew/bin/ffprobe"); n != 2 {
		t.Errorf("FFmpeg の実測の行が %d 回 (想定は 2):\n%s", n, out)
	}
	countStats := func(steps string) int {
		repo := t.TempDir()
		wf := filepath.Join(repo, ".github", "workflows", "ci.yml")
		if err := os.MkdirAll(filepath.Dir(wf), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wf, []byte("on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n"+steps), 0o644); err != nil {
			t.Fatal(err)
		}
		stats = 0
		run(false, "--workflows", "--this-mac", repo)
		return stats
	}
	once := countStats("      - run: ffmpeg -version\n")
	if twice := countStats("      - run: ffmpeg -version\n      - run: ffprobe a.mp4\n      - run: ffmpeg -i a\n"); once == 0 || twice != once {
		t.Errorf("FFmpeg を 1 回で stat %d 回、3 か所で %d 回 (項目ごとに 1 回だけ探していない)", once, twice)
	}

	// pochi の設定が無い Mac では、ランナーの Mac でないかもしれないと添える
	if out := run(true, "--workflows", "--this-mac", root); !strings.Contains(out, "マシン側の設定 (/var/pochi/machine.json) がありません") {
		t.Errorf("設定が無いことを出さない:\n%s", out)
	}

	// 照らさないときは今のまま: 見込みと明示し、実測の行も出さず、この Mac も調べない
	stats = 0
	out = run(false, "--workflows", root)
	if !strings.Contains(out, "この Mac に何が入っているかは調べていません") || strings.Contains(out, "この Mac (実測)") || stats != 0 {
		t.Errorf("照らさないのに実測を出した (stat %d 回):\n%s", stats, out)
	}
	if !strings.Contains(out, "ランナーの Mac で --this-mac を付けると探す") {
		t.Errorf("--this-mac を案内しない:\n%s", out)
	}
}

type fakeMode fs.FileMode

func (m fakeMode) Name() string       { return "" }
func (m fakeMode) Size() int64        { return 0 }
func (m fakeMode) Mode() fs.FileMode  { return fs.FileMode(m) }
func (m fakeMode) ModTime() time.Time { return time.Time{} }
func (m fakeMode) IsDir() bool        { return fs.FileMode(m).IsDir() }
func (m fakeMode) Sys() any           { return nil }

// pochi doctor の更新の項目は、エージェントの状態の配信の agent.update を読む。古いエージェントの配信には無い。
func TestAgentUpdateAt(t *testing.T) {
	srv := newStateServer(t, strings.Replace(stateWith(), `"startedAt":"2026-12-02T09:00:00Z"}`,
		`"startedAt":"2026-12-02T09:00:00Z","update":{"mode":"pinned","target":"0.4.0","status":"held",`+
			`"last":{"target":"0.4.0","outcome":"failed","reason":"broken","at":"2026-12-02T08:00:00Z"}}}`, 1))
	u, err := agentUpdateAt(srv.URL + "/v1/state")(context.Background())
	if err != nil || u == nil || u.Status != protocol.UpdateHeld || *u.Target != "0.4.0" || u.Last == nil || *u.Last.Reason != "broken" {
		t.Fatalf("agent.update = %+v, %v", u, err)
	}

	srv.set(stateWith())
	if u, err := agentUpdateAt(srv.URL + "/v1/state")(context.Background()); err != nil || u != nil {
		t.Errorf("update の無い配信で %+v, %v", u, err)
	}
	if _, err := agentUpdateAt(srv.URL + "/v1/other")(context.Background()); err == nil {
		t.Error("読めない配信で誤りにならない")
	}
}

// runner group の利用範囲の項目は、エージェントと同じ machineTokens でトークンを取り、マシン側の設定の organization を読む (#250)。
func TestDoctorGitHub(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/orgs/mylab/installation":
			fmt.Fprint(w, `{"id":777,"app_id":123456,"account":{"login":"mylab"}}`)
		case "/app/installations/777/access_tokens":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"token":"ghs_dummy","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case "/orgs/mylab/actions/runner-groups/3/runners":
			if r.Header.Get("Authorization") != "Bearer ghs_dummy" {
				t.Errorf("インストールトークンで呼んでいない")
			}
			fmt.Fprint(w, `{"total_count":1,"runners":[{"id":1,"name":"mac-mini-1"}]}`)
		case "/orgs/mylab/actions/runner-groups":
			fmt.Fprint(w, `{"total_count":1,"runner_groups":[{"id":3,"name":"lab","visibility":"selected"}]}`)
		case "/orgs/mylab/actions/runner-groups/3/repositories":
			fmt.Fprint(w, `{"total_count":2,"repositories":[{"name":"a"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	layout := service.DefaultLayout()
	layout.SecretsDir = t.TempDir()
	if err := ghauth.SavePrivateKey(filepath.Join(layout.SecretsDir, "app-private-key.pem"), []byte(testPEM())); err != nil {
		t.Fatal(err)
	}
	m := machine.Machine{ID: "mac-mini", Org: "mylab", AppID: testApp.ID}
	gh, err := doctorGitHub(layout, srv.URL)(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	uses, missing, err := gh.GroupsOfRunners(context.Background(), m.Org, []string{"mac-mini-1"})
	if err != nil || len(missing) != 0 || len(uses) != 1 || uses[0].Group.Access() != runner.AccessSelected || uses[0].Group.Repositories != 2 {
		t.Errorf("GroupsOfRunners = %+v, %q, %v", uses, missing, err)
	}

	// 鍵が無ければ、GitHub へ行かずに止まる (doctor は「初期設定のあとで」と案内する)
	paths = nil
	layout.SecretsDir = t.TempDir()
	if _, err := doctorGitHub(layout, srv.URL)(context.Background(), m); !errors.Is(err, fs.ErrNotExist) || len(paths) != 0 {
		t.Errorf("鍵が無いときの誤り = %v (問い合わせ %q)", err, paths)
	}
	// pochi doctor は、この口を付けて検査する
	if newDoctor(layout).OpenGitHub == nil {
		t.Error("pochi doctor が runner group を調べる口を持たない")
	}
}

func TestDoctorJobUser(t *testing.T) {
	layout := service.DefaultLayout()
	run := func(ctx context.Context, user string, argv []string, stdout, stderr io.Writer) error {
		if user != layout.RunnerUser || stderr != io.Discard {
			t.Fatal("実行ユーザーまたは診断の出力先が違う")
		}
		if argv[0] == "/bin/test" {
			return exec.CommandContext(ctx, "/bin/test", "1", "=", "2").Run()
		}
		fmt.Fprint(stdout, "200")
		return nil
	}
	c := newDoctor(layout)
	if c.RunAsJob != nil {
		t.Fatal("定期検査にジョブ用ユーザーへの切り替えがある")
	}
	enableJobChecks(c, 501, run)
	if c.RunAsJob != nil {
		t.Fatal("一般ユーザーで切り替えを試みる")
	}
	enableJobChecks(c, 0, run)
	asJob := c.RunAsJob
	if asJob == nil {
		t.Fatal("root の検査が無い")
	}
	if s, code, err := asJob(t.Context(), []string{"/usr/bin/curl"}); err != nil || code != 0 || s != "200" {
		t.Fatalf("通信結果: %q %d %v", s, code, err)
	}
	if s, code, err := asJob(t.Context(), []string{"/bin/test"}); err != nil || code != 1 || s != "" {
		t.Fatalf("権限の検査: %q %d %v", s, code, err)
	}
}

package workflowcheck

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// repo は files (根からの相対パス → 中身) を一時ディレクトリに書き、その根を返す。
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func check(t *testing.T, files map[string]string) *Report {
	t.Helper()
	rep, err := Check(repo(t, files))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return rep
}

func findJob(t *testing.T, rep *Report, file, job string) Job {
	t.Helper()
	for _, f := range rep.Files {
		if f.Path != ".github/workflows/"+file {
			continue
		}
		if f.Err != "" {
			t.Fatalf("%s が読めない: %s", file, f.Err)
		}
		for _, j := range f.Jobs {
			if j.ID == job {
				return j
			}
		}
	}
	t.Fatalf("%s のジョブ %s が無い", file, job)
	return Job{}
}

// want は、ジョブにある (はずの) 判定。Item は空なら比べない。
type want struct {
	status  Status
	subject string
	item    runnerenv.ID
	// at は、根拠の場所の 1 つ (「ファイル:行」で始まる)。空なら比べない。
	at string
}

func expect(t *testing.T, j Job, ws ...want) {
	t.Helper()
	for _, w := range ws {
		found := false
		for _, f := range j.Findings {
			if f.Subject != w.subject || f.Status != w.status || (w.item != "" && f.Item != w.item) {
				continue
			}
			if w.at != "" {
				ok := false
				for _, l := range f.Where {
					if strings.HasPrefix(l.String(), w.at) {
						ok = true
					}
				}
				if !ok {
					t.Errorf("ジョブ %s の [%s] %s の場所に %s が無い: %v", j.ID, w.status.Label(), w.subject, w.at, f.Where)
				}
			}
			found = true
		}
		if !found {
			t.Errorf("ジョブ %s に [%s] %s が無い。あるもの:\n%s", j.ID, w.status.Label(), w.subject, dumpFindings(j))
		}
	}
}

// expectNone は、subject についての判定が無いことを確かめる。
func expectNone(t *testing.T, j Job, subjects ...string) {
	t.Helper()
	for _, s := range subjects {
		for _, f := range j.Findings {
			if f.Subject == s {
				t.Errorf("ジョブ %s に [%s] %s があってはいけない", j.ID, f.Status.Label(), s)
			}
		}
	}
}

func dumpFindings(j Job) string {
	var b strings.Builder
	for _, f := range j.Findings {
		b.WriteString("  [" + f.Status.Label() + "] " + f.Subject + " (" + string(f.Item) + ") " + f.Detail + "\n")
	}
	return b.String()
}

const wf = ".github/workflows/"

func TestCheckReady(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "ci.yml": `name: CI
on: [push]
jobs:
  build:
    runs-on: [self-hosted, macOS, ARM64]
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-node@v7
        with: { node-version: 24, cache: npm }
      - run: |
          npm ci
          npx tsc
          gh release view | jq .name > out.json
      - uses: actions/cache@v5
      - uses: ./.github/actions/notify
      - run: ./scripts/build.sh
`,
		".github/actions/notify/action.yml": "name: notify\nruns:\n  using: node24\n  main: index.js\n",
		"scripts/build.sh":                  "#!/bin/bash\nset -eu\ngtar -czf a.tgz dist\nmake all\n",
	})
	j := findJob(t, rep, "ci.yml", "build")
	if j.RunsOnNote != "セルフホスト" || j.Steps != 6 {
		t.Errorf("runs-on の読み方 %q、ステップ %d", j.RunsOnNote, j.Steps)
	}
	expect(t, j,
		want{OK, "actions/checkout@v7", "command-line-tools", ".github/workflows/ci.yml:7 ステップ 1"},
		want{OK, "actions/setup-node@v7", "nodejs", ""},
		want{OK, "npm", "nodejs", ".github/workflows/ci.yml:11 ステップ 3"},
		want{OK, "npx", "nodejs", ".github/workflows/ci.yml:12"},
		want{OK, "gh", "gh", ".github/workflows/ci.yml:13"},
		want{OK, "jq", "jq", ""},
		want{OK, "actions/cache@v5", "", ""},
		want{OK, "./.github/actions/notify", "", ""},
		want{OK, "scripts/build.sh", "", ""},
		want{OK, "gtar", "gnu-tar", "scripts/build.sh:3 (ステップ 6 から)"},
		want{OK, "make", "command-line-tools", "scripts/build.sh:4"},
	)
	c := rep.Count()
	if c[NeedsSetup]+c[Unsupported]+c[NeedsReview] != 0 {
		t.Errorf("問題なしだけのはず: %v\n%s", c, dumpFindings(j))
	}
}

func TestCheckMissingTools(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "deploy.yml": `on: push
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          lfs: true
      - run: npm ci
      - name: 動画
        run: ffmpeg -i in.mov out.mp4
      - uses: actions/upload-pages-artifact@v4
      - uses: cloudflare/wrangler-action@v4
      - run: python -m build && pip install x
      - run: python3 tools/gen.py
      - run: latexmk main.tex
`,
	})
	j := findJob(t, rep, "deploy.yml", "deploy")
	if j.RunsOnNote != "いまは GitHub ホスト" {
		t.Errorf("runs-on の読み方 = %q", j.RunsOnNote)
	}
	expect(t, j,
		want{OK, "actions/checkout@v7 (lfs: true)", "git-lfs", ""},
		want{NeedsSetup, "npm", "nodejs", ".github/workflows/deploy.yml:9 ステップ 2"},
		want{NeedsSetup, "ffmpeg", "ffmpeg", ".github/workflows/deploy.yml:11 ステップ 3「動画」"},
		want{OK, "actions/upload-pages-artifact@v4", "gnu-tar", ""},
		want{NeedsSetup, "cloudflare/wrangler-action@v4", "nodejs", ""},
		want{NeedsSetup, "python", "python", ""},
		want{NeedsSetup, "pip", "python", ""},
		want{NeedsReview, "python3", "python", ""},
		want{NeedsSetup, "latexmk", "tex", ""},
	)
	for _, f := range j.Findings {
		if f.Status == NeedsSetup && f.Hint == "" {
			t.Errorf("[用意が要る] %s に対処が無い", f.Subject)
		}
	}
}

func TestCheckUnsupported(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "linux.yml": `on: push
jobs:
  test:
    runs-on: ubuntu-24.04
    container: node:24
    services:
      db:
        image: postgres
    steps:
      - run: sudo apt-get update && sudo apt-get install -y ffmpeg
      - run: brew install ffmpeg
      - uses: actions/setup-python@v6
      - run: python -m pytest
      - uses: docker://alpine:3
      - uses: docker/build-push-action@v7
      - run: xcode-select -s /Applications/Xcode_26.app
      - run: systemctl start x
      - run: docker compose up
`,
	})
	j := findJob(t, rep, "linux.yml", "test")
	expect(t, j,
		want{Unsupported, "container:", "containers", ".github/workflows/linux.yml:5"},
		want{Unsupported, "services:", "containers", ""},
		want{Unsupported, "sudo", "sudo", ".github/workflows/linux.yml:10"},
		want{Unsupported, "apt-get", "apt", ""},
		want{Unsupported, "brew install", "brew-install-in-job", ""},
		want{Unsupported, "actions/setup-python@v6", "setup-python", ""},
		want{OK, "python", "python", ""}, // setup-python が用意したことにして、二重に数えない
		want{Unsupported, "docker://alpine:3", "containers", ""},
		want{Unsupported, "docker/build-push-action@v7", "containers", ""},
		want{Unsupported, "xcode-select -s", "sudo", ""},
		want{Unsupported, "systemctl", "", ""},
		want{Unsupported, "docker", "containers", ""},
	)
	// ffmpeg は apt-get の引数で、コマンドとしては呼んでいない
	expectNone(t, j, "ffmpeg")
	// 非対応は、道具の不足 (用意が要る) とは分けて数える
	for _, f := range j.Findings {
		if f.Status == NeedsSetup {
			t.Errorf("用意が要るものは無いはず: %s", f.Subject)
		}
	}
}

func TestCheckConditional(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "matrix.yml": `on: push
jobs:
  test:
    strategy:
      matrix:
        os: [ubuntu-latest, macos-latest]
    runs-on: ${{ matrix.os }}
    steps:
      - if: runner.os == 'Linux'
        run: sudo apt-get install -y libfoo
      - if: ${{ runner.os == 'macOS' }}
        run: ffmpeg -version
      - if: matrix.os == 'ubuntu-latest'
        run: gh --version
      - if: github.event_name == 'push'
        run: jq --version
      - if: runner.os == 'Windows'
        shell: pwsh
        run: Get-ChildItem
  linux-only:
    if: false
    runs-on: ubuntu-latest
    steps:
      - run: sudo apt-get install x
`,
	})
	j := findJob(t, rep, "matrix.yml", "test")
	if !strings.Contains(j.RunsOnNote, "式で決まる (matrix.os: ubuntu-latest, macos-latest)") {
		t.Errorf("runs-on の読み方 = %q", j.RunsOnNote)
	}
	expect(t, j,
		want{NotOnMac, "ステップ", "", ".github/workflows/matrix.yml:9 ステップ 1"},
		want{NotOnMac, "ステップ", "", ".github/workflows/matrix.yml:17 ステップ 5"},
		want{NeedsSetup, "ffmpeg", "ffmpeg", ""},
		want{NeedsReview, "OS で分かれるステップ", "", ".github/workflows/matrix.yml:13 ステップ 3"},
		want{OK, "gh", "gh", ""},
		want{OK, "jq", "jq", ""},
	)
	// macOS では動かないステップの apt-get・sudo・pwsh は数えない
	expectNone(t, j, "apt-get", "sudo", "shell: pwsh")
	// github.event_name は OS の分岐ではないので、要確認にしない
	for _, f := range j.Findings {
		for _, l := range f.Where {
			if f.Status == NeedsReview && l.Line == 15 {
				t.Errorf("event_name の条件を要確認にした: %s", f.Subject)
			}
		}
	}
	lo := findJob(t, rep, "matrix.yml", "linux-only")
	expect(t, lo, want{NotOnMac, "ジョブ", "", ""})
	if lo.Steps != 0 {
		t.Errorf("動かないジョブのステップを数えた: %d", lo.Steps)
	}
}

func TestCheckUndecidable(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "misc.yml": `on: push
jobs:
  misc:
    runs-on: [self-hosted, linux, x64]
    steps:
      - uses: someone/do-things@v1
      - uses: ${{ inputs.action }}
      - run: ./scripts/missing.sh
      - run: $TOOL build
      - uses: ./.github/actions/nope
      - working-directory: ${{ inputs.dir }}
        run: ./build.sh
      - run: hugo --minify
      - run: echo "unterminated
      - if: steps.x.outputs.y ==
        run: make
  call:
    uses: other/repo/.github/workflows/x.yml@main
  local-call:
    uses: ./.github/workflows/reusable.yml
`,
		wf + "reusable.yml": "on: workflow_call\njobs:\n  r:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make\n",
	})
	j := findJob(t, rep, "misc.yml", "misc")
	expect(t, j,
		want{NeedsReview, "runs-on: linux, x64", "", ""},
		want{NeedsReview, "someone/do-things@v1", "", ".github/workflows/misc.yml:6 ステップ 1"},
		want{NeedsReview, "${{ inputs.action }}", "", ""},
		want{NeedsReview, "scripts/missing.sh", "", ""},
		want{NeedsReview, "$TOOL", "", ""},
		want{NeedsReview, "./.github/actions/nope", "", ""},
		want{NeedsReview, "./build.sh", "", ""},
		want{NeedsReview, "hugo", "", ""},
		want{NeedsReview, "run:", "", ".github/workflows/misc.yml:14"},
		want{NeedsReview, "if:", "", ""},
		want{OK, "make", "command-line-tools", ""}, // 読めない if: は、動くものとして診断を続ける
	)
	expect(t, findJob(t, rep, "misc.yml", "call"), want{NeedsReview, "other/repo/.github/workflows/x.yml@main", "", ""})
	expect(t, findJob(t, rep, "misc.yml", "local-call"), want{OK, "./.github/workflows/reusable.yml", "", ""})
}

func TestCheckBrokenYAML(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "a-broken.yml": "on: push\njobs:\n  x:\n\truns-on: ubuntu-latest\n",
		wf + "b-dup.yaml":   "on: push\non: pull_request\n",
		wf + "c-nojobs.yml": "on: push\n",
		wf + "d-good.yml":   "on: push\njobs:\n  g:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make\n",
		wf + "notes.txt":    "読まない",
	})
	if len(rep.Files) != 4 {
		t.Fatalf("ファイルの数 = %d、.yml・.yaml の 4 つのはず", len(rep.Files))
	}
	for i, w := range []struct {
		line int
		msg  string
	}{{4, "タブ"}, {2, "重複"}, {1, "jobs:"}} {
		f := rep.Files[i]
		if f.ErrLine != w.line || !strings.Contains(f.Err, w.msg) {
			t.Errorf("%s: %d 行目 %q、%d 行目の %q のはず", f.Path, f.ErrLine, f.Err, w.line, w.msg)
		}
	}
	// 壊れたファイルがあっても、ほかのファイルは診断を続ける
	expect(t, findJob(t, rep, "d-good.yml", "g"), want{OK, "make", "", ""})
	if c := rep.Count(); c[NeedsReview] != 3 {
		t.Errorf("読めないファイルは要確認に数える: %v", c)
	}
}

func TestCheckFollowsCompositeAndScripts(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "ci.yml": `on: push
jobs:
  build:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v7
      - uses: ./.github/actions/media
      - run: bash scripts/outer.sh
      - working-directory: tools
        run: ./run.sh
      - run: npm ci
`,
		".github/actions/media/action.yml": `name: media
runs:
  using: composite
  steps:
    - uses: actions/setup-node@v7
    - shell: bash
      run: ${{ github.action_path }}/encode.sh
`,
		".github/actions/media/encode.sh": "#!/usr/bin/env bash\nffmpeg -i a b\n",
		"scripts/outer.sh":                ". \"$(dirname \"$0\")/lib.sh\"\nhelper\nsource scripts/py.sh\n",
		"scripts/lib.sh":                  "helper() {\n  xcodebuild -version\n}\n",
		"scripts/py.sh":                   "#!/usr/bin/env python3\nprint('x')\n",
		"tools/run.sh":                    "gh api user\n",
	})
	j := findJob(t, rep, "ci.yml", "build")
	expect(t, j,
		want{OK, "./.github/actions/media", "", ""},
		want{OK, "actions/setup-node@v7", "nodejs", ".github/actions/media/action.yml:5 ステップ 1 (ステップ 2 から)"},
		want{OK, ".github/actions/media/encode.sh", "", ""},
		want{NeedsSetup, "ffmpeg", "ffmpeg", ".github/actions/media/encode.sh:2 (ステップ 2 から)"},
		want{OK, "scripts/outer.sh", "", ""},
		want{NeedsSetup, "xcodebuild", "xcode", "scripts/lib.sh:2 (ステップ 3 から)"},
		want{NeedsReview, "python3", "python", ""}, // #! の行が python3
		want{OK, "gh", "gh", "tools/run.sh:1 (ステップ 4 から)"},
		// 複合アクションの中の setup-node が、後ろのステップの npm を用意する
		want{OK, "npm", "nodejs", ".github/workflows/ci.yml:11"},
	)
	// lib.sh で定義した関数 helper は、外の道具ではない
	expectNone(t, j, "helper")
}

func TestCheckCompositeCycle(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "ci.yml":            "on: push\njobs:\n  a:\n    runs-on: x\n    steps:\n      - uses: ./act\n",
		"act/action.yml":         "runs:\n  using: composite\n  steps:\n    - uses: ./act\n",
		"scripts/self.sh":        "bash scripts/self.sh\n",
		wf + "loop.yml":          "on: push\njobs:\n  b:\n    runs-on: x\n    steps:\n      - run: bash scripts/self.sh\n",
		"docker-act/action.yaml": "runs:\n  using: docker\n  image: Dockerfile\n",
		wf + "docker.yml":        "on: push\njobs:\n  c:\n    runs-on: x\n    steps:\n      - uses: ./docker-act\n",
	})
	expect(t, findJob(t, rep, "ci.yml", "a"), want{NeedsReview, "./act", "", ""})
	expect(t, findJob(t, rep, "loop.yml", "b"), want{NeedsReview, "scripts/self.sh", "", ""})
	expect(t, findJob(t, rep, "docker.yml", "c"), want{Unsupported, "./docker-act", "containers", ""})
}

func TestCheckProvidesInstalledCommands(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "ci.yml": `on: push
jobs:
  a:
    runs-on: x
    steps:
      - uses: actions/setup-node@v7
      - run: |
          npm install -g wrangler@3
          wrangler deploy
          corepack enable
          pnpm i
      - uses: actions/setup-go@v7
      - run: go install golang.org/x/tools/cmd/stringer@latest && stringer -h
      - uses: astral-sh/setup-uv@v7
        with:
          python-version: "3.13"
      - run: python -V
`,
	})
	j := findJob(t, rep, "ci.yml", "a")
	expect(t, j,
		want{OK, "wrangler", "", ""},
		want{OK, "pnpm", "nodejs", ""},
		want{OK, "stringer", "", ""},
		want{OK, "python", "python", ""},
	)
}

func TestCheckNoSecretsInReport(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "ci.yml": `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    env:
      API_KEY: sk-live-ENVSECRET
    steps:
      - uses: someone/deploy@v1
        with:
          token: ghp_WITHSECRET
      - run: |
          curl -H "Authorization: Bearer sk-ARGSECRET" https://x && TOKEN=sk-ASSIGNSECRET node a.js
`,
	})
	j := findJob(t, rep, "ci.yml", "a")
	// 診断はしている (判定が出ている) うえで、値が出ていないことを見る
	expect(t, j, want{NeedsReview, "someone/deploy@v1", "", ""}, want{NeedsSetup, "node", "nodejs", ""})
	var b strings.Builder
	for _, f := range rep.Files {
		for _, j := range f.Jobs {
			b.WriteString(j.RunsOn + j.RunsOnNote)
			for _, fd := range j.Findings {
				b.WriteString(fd.Subject + fd.Detail + fd.Hint)
				for _, l := range fd.Where {
					b.WriteString(l.String())
				}
			}
		}
	}
	for _, s := range []string{"ENVSECRET", "WITHSECRET", "ARGSECRET", "ASSIGNSECRET"} {
		if strings.Contains(b.String(), s) {
			t.Errorf("結果に %s が出ている", s)
		}
	}
}

func TestCheckNoWorkflows(t *testing.T) {
	if _, err := Check(t.TempDir()); !errors.Is(err, ErrNoWorkflows) {
		t.Errorf("置き場が無い: %v", err)
	}
	if _, err := Check(repo(t, map[string]string{wf + "README.md": "x"})); !errors.Is(err, ErrNoWorkflows) {
		t.Errorf(".yml が無い: %v", err)
	}
}

// 判定は重いものから並ぶ。
func TestCheckOrder(t *testing.T) {
	rep := check(t, map[string]string{
		wf + "ci.yml": "on: push\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: make\n      - run: hugo\n      - run: ffmpeg\n      - run: sudo true\n",
	})
	j := findJob(t, rep, "ci.yml", "a")
	var got []Status
	for _, f := range j.Findings {
		got = append(got, f.Status)
	}
	wantOrder := []Status{Unsupported, NeedsSetup, NeedsReview, OK}
	if len(got) != len(wantOrder) {
		t.Fatalf("判定 = %v\n%s", got, dumpFindings(j))
	}
	for i := range got {
		if got[i] != wantOrder[i] {
			t.Errorf("順 = %v, want %v", got, wantOrder)
			break
		}
	}
}

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/doctor"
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
	check(t, "stdout", stdout.String(), "pochi doctor --workflows [<リポジトリ>]")
}

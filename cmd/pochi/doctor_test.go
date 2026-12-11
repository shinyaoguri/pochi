package main

import (
	"bytes"
	"context"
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

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string // 含まれるべき文字列 (空なら stdout が空であること)
		wantStderr string // 含まれるべき文字列 (空なら stderr が空であること)
	}{
		{"版", []string{"--version"}, exitOK, "pochi " + version + "\n", ""},
		{"ヘルプ", []string{"--help"}, exitOK, "agent", ""},
		{"引数なしは使い方の誤り", nil, exitUsage, "", "使い方"},
		{"agent のヘルプ", []string{"agent", "--help"}, exitOK, "pochi agent [フラグ]", ""},
		{"service は操作が要る", []string{"service"}, exitUsage, "", "pochi service install"},
		{"未知のサブコマンド", []string{"nope"}, exitUsage, "", `未知のサブコマンド "nope"`},
		{"runner は操作が要る", []string{"runner"}, exitUsage, "", "pochi runner add"},
		{"未知のフラグ", []string{"--nope"}, exitUsage, "", "nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("終了コード = %d, want %d (stderr: %s)", code, tt.wantCode, stderr.String())
			}
			check(t, "stdout", stdout.String(), tt.wantStdout)
			check(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

func check(t *testing.T, name, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s は空のはず: %q", name, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, %q を含まない", name, got, want)
	}
}

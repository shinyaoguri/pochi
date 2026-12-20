package main

import (
	"bytes"
	"runtime/debug"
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
		{"廃止した導入用入口", []string{"app-setup"}, exitUsage, "", `未知のサブコマンド "app-setup"`},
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

func TestResolveVersion(t *testing.T) {
	built := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Path: "github.com/shinyaoguri/pochi", Version: v}}, true
		}
	}
	tests := []struct {
		name     string
		injected string
		read     func() (*debug.BuildInfo, bool)
		want     string
	}{
		{"リリースのビルドは -ldflags の版", "0.2.0", built("v0.0.0-20261211154143-539ec83dedf9"), "0.2.0"},
		{"go install はタグの版", unknownVersion, built("v0.1.0"), "0.1.0"},
		{"go build はコミットから作った版", unknownVersion, built("v0.1.1-0.20261211154143-539ec83dedf9+dirty"), "0.1.1-0.20261211154143-539ec83dedf9+dirty"},
		{"版の無いビルド", unknownVersion, built("(devel)"), unknownVersion},
		{"版が空", unknownVersion, built(""), unknownVersion},
		{"空で上書きされた", "", built("v0.1.0"), "0.1.0"},
		{"ビルドの情報が読めない", unknownVersion, func() (*debug.BuildInfo, bool) { return nil, false }, unknownVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveVersion(tt.injected, tt.read); got != tt.want {
				t.Errorf("resolveVersion(%q) = %q, want %q", tt.injected, got, tt.want)
			}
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

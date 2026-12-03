package service

import (
	"context"
	"strings"
	"testing"
)

func TestCheckSudoVersion(t *testing.T) {
	for _, out := range []string{
		"Sudo version 1.9.10\n",
		"Sudo version 1.9.17p2\nSudoers policy plugin version 1.9.17p2\n",
		"Sudo version 1.10.0\n",
		"Sudo version 2.0.0\n",
		"Sudo version 1.9.100\n",
	} {
		if err := CheckSudoVersion([]byte(out)); err != nil {
			t.Errorf("%q を弾いた: %v", out, err)
		}
	}
	for out, want := range map[string]string{
		"Sudo version 1.9.9\n":                 "対応していない",
		"Sudo version 1.9.5p2\n":               "対応していない",
		"Sudo version 1.8.31\n":                "対応していない",
		"Sudo version 0.9.99\n":                "対応していない",
		"":                                     "版が分からない",
		"sudo: command not found\n":            "版が分からない",
		"Sudoers policy plugin version 1.9.17": "版が分からない",
		"Sudo version 1.9\n":                   "版が分からない",
	} {
		if err := CheckSudoVersion([]byte(out)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: エラー %v が %q を含まない", out, err, want)
		}
	}
}

// 引数の正規表現に対応しない古い sudo では、sudoers を置かない (バイナリの検査より先に分かる)。
func TestPlanSudoersRefusesOldSudo(t *testing.T) {
	m, cmd := sudoersManager(t)
	m.CheckBinary = func(string) error { return nil }
	cmd.sudoVersion = "Sudo version 1.9.5p2\n"
	steps, err := m.PlanSudoers(context.Background(), testBin)
	if err == nil || len(steps) != 0 || !strings.Contains(err.Error(), "1.9.10") {
		t.Errorf("古い sudo で置こうとした: %+v, %v", steps, err)
	}
	// 対応している版なら置く
	cmd.sudoVersion = ""
	steps, err = m.PlanSudoers(context.Background(), testBin)
	if err != nil || len(steps) != 1 || steps[0].Kind != StepInstallSudoers {
		t.Errorf("steps = %+v, %v", steps, err)
	}
	// 文面に、環境変数を持ち込ませる指定を足していない
	for _, bad := range []string{"SETENV", "env_keep", "ALL : ALL", "NOPASSWD: ALL"} {
		if strings.Contains(string(steps[0].Data), bad) {
			t.Errorf("sudoers の文面に %q がある:\n%s", bad, steps[0].Data)
		}
	}
}

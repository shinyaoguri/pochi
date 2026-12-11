package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 設定リポジトリの雛形 (templates/config) は、そのまま pochi validate を通る。
func TestTemplateIsValid(t *testing.T) {
	dir := filepath.Join("..", "..", "templates", "config")
	cfg, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("雛形が検査を通らない:\n%v", err)
	}
	if len(cfg.Runners) != 0 {
		t.Errorf("雛形はランナーを置かない状態から始める: %+v", cfg.Runners)
	}
	// 雛形の CI が pochi validate を呼んでいること (呼ばなくなったら、設定リポジトリは無検査になる)
	workflow, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", "validate.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workflow), "run: pochi validate") {
		t.Errorf("雛形のワークフローが pochi validate を呼んでいない")
	}
	// organization も調べる (マシンが登録できない scope を、マージ前に止める)
	if !strings.Contains(string(workflow), `--org "${{ github.repository_owner }}"`) {
		t.Errorf("雛形のワークフローが --org にリポジトリの owner を渡していない")
	}
}

// 雛形の pochi.yaml にコメントで載せたランナーの例も、コメントを外せばそのまま読める。
func TestTemplateRunnerExampleIsValid(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "templates", "config", FileName))
	if err != nil {
		t.Fatal(err)
	}
	before, example, found := strings.Cut(string(data), "runners: []\n")
	if !found || !strings.HasPrefix(example, "# runners:\n") {
		t.Fatal("雛形に `runners: []` と、そのあとのコメントの例が無い")
	}
	var uncommented strings.Builder
	for _, line := range strings.SplitAfter(example, "\n") {
		uncommented.WriteString(strings.TrimPrefix(line, "# "))
	}
	cfg, problems := Parse([]byte(before + uncommented.String()))
	if problems != nil {
		t.Fatalf("雛形の例が読めない:\n%v", problems)
	}
	if len(cfg.Runners) != 1 || cfg.Runners[0].Scope != "org:my-org" {
		t.Errorf("雛形の例から読めた設定がおかしい: %+v", cfg.Runners)
	}
}

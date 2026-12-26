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
	// 検査の前に pochi の版を出す (#277)。最新のリリースは実行のたびに変わり得るので、検査が失敗しても版を追えるようにする。
	// Go の版は setup-go が出すので、ここでは見ない
	versionAt := strings.Index(string(workflow), "pochi --version\n")
	validateAt := strings.Index(string(workflow), "run: pochi validate")
	if versionAt < 0 || versionAt > validateAt {
		t.Errorf("雛形のワークフローが pochi validate の前に pochi --version を出していない")
	}
	// go install の @latest は最も新しいタグを選び、先行版まで入る。壊れた先行版が、設定を前の版へ戻す PR の検査を止めてしまう (#333)
	if strings.Contains(string(workflow), "cmd/pochi@latest") || !strings.Contains(string(workflow), "/pochi/releases/latest)") {
		t.Errorf("雛形のワークフローが、公開中の最新のリリースの pochi を入れていない")
	}
	// 検査するランナーは変数で切り替えられ、既定は GitHub ホストのランナー (#104)。
	// 変数の名前は利用者が organization に設定する約束なので変えない。既定を自分のランナーにすると、
	// ランナーが壊れたときに直す設定の PR を検査できなくなる。
	const runsOn = `runs-on: ${{ vars.POCHI_VALIDATE_RUNS_ON && fromJSON(vars.POCHI_VALIDATE_RUNS_ON) || 'ubuntu-latest' }}`
	if !strings.Contains(string(workflow), runsOn+"\n") {
		t.Errorf("雛形のワークフローの runs-on が %s ではない", runsOn)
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

// 雛形の pochi.yaml にコメントで載せた update の例も、コメントを外せばそのまま読める (docs/decisions/0045)。
func TestTemplateUpdateExampleIsValid(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "templates", "config", FileName))
	if err != nil {
		t.Fatal(err)
	}
	before, rest, found := strings.Cut(string(data), "# update:\n")
	if !found {
		t.Fatal("雛形に、コメントの update の例が無い")
	}
	example, after, _ := strings.Cut("update:\n"+rest, "\n\n")
	uncommented := strings.ReplaceAll(example, "\n#   ", "\n  ")
	cfg, problems := Parse([]byte(before + uncommented + "\n\n" + after))
	if problems != nil {
		t.Fatalf("雛形の例が読めない:\n%v\n%s", problems, uncommented)
	}
	if !cfg.Update.Latest() {
		t.Errorf("雛形の例から読めた update がおかしい: %+v", cfg.Update)
	}
}

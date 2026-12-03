package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Command は実行するコマンド 1 つ。
type Command struct {
	// Argv は実行するコマンド。先頭は絶対パス。
	Argv []string
	// Dir は作業ディレクトリ。
	Dir string
	// Env は渡す環境変数 (`KEY=value`)。呼んだプロセスの環境は引き継がない。
	Env []string
}

// Commander はコマンド実行の境界。config.sh の実行はすべてここを通る。
// テストでは記録するだけの実装に差し替える。
//
// internal/service の Commander と分けてあるのは、config.sh が実行時の環境 (PATH など) を
// ランナーのディレクトリに写し取るので、作業ディレクトリと環境変数を明示して渡す必要があるため。
type Commander interface {
	// Run は cmd を実行し、標準出力と標準エラーを合わせたものを返す。
	// コマンドが 0 以外で終わったときは *ExitError を返す。
	Run(ctx context.Context, cmd Command) ([]byte, error)
}

// ExitError は、コマンドが 0 以外の終了コードで終わったことを表す。
// 引数にはトークンが入るので、エラーには載せない。
type ExitError struct {
	// Program は実行したコマンド (引数を除く)。
	Program string
	Code    int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s が終了コード %d で失敗", e.Program, e.Code)
}

// ExecCommander は os/exec で実際にコマンドを実行する Commander。
type ExecCommander struct{}

// Run は Commander の実装。
func (ExecCommander) Run(ctx context.Context, cmd Command) ([]byte, error) {
	if len(cmd.Argv) == 0 {
		return nil, errors.New("runner: 実行するコマンドが空")
	}
	c := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.Dir = cmd.Dir
	// nil のままだと呼んだプロセスの環境を引き継ぐので、空でも空の列を渡す
	c.Env = append([]string{}, cmd.Env...)
	out, err := c.CombinedOutput()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, &ExitError{Program: cmd.Argv[0], Code: exitErr.ExitCode()}
	}
	return out, err
}

// maxOutputInError は、エラーに載せるコマンドの出力の上限 (末尾から)。
const maxOutputInError = 2000

// commandError は、コマンドの失敗に出力の末尾を添えたエラーを作る。secret (トークン) が出力に
// 混ざっていても表に出ないよう伏せる。
func commandError(err error, out []byte, secret string) error {
	text := strings.TrimSpace(string(out))
	if secret != "" {
		text = strings.ReplaceAll(text, secret, "***")
	}
	if len(text) > maxOutputInError {
		text = "…" + text[len(text)-maxOutputInError:]
	}
	if text == "" {
		return err
	}
	return fmt.Errorf("%w:\n%s", err, text)
}

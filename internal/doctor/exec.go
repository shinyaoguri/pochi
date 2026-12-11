package doctor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/shinyaoguri/pochi/internal/service"
)

// waitDelay は、打ち切ったコマンドの後始末を待つ時間。
const waitDelay = time.Second

// ExecCommander は os/exec で実際にコマンドを実行する service.Commander。service.ExecCommander との違いは 2 つ。
//
//   - 打ち切ったあと、残った子プロセスが出力を握っていても waitDelay で戻る (常駐するエージェントから呼ぶため)
//   - 出力を照合するので、言語の設定に左右されないよう LC_ALL=C で動かす
type ExecCommander struct{}

// Run は service.Commander の実装。
func (ExecCommander) Run(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("doctor: 実行するコマンドが空")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, &service.ExitError{Argv: argv, Code: exitErr.ExitCode(), Output: string(out)}
	}
	return out, err
}

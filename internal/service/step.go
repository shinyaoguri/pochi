package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Commander はコマンド実行の境界。dscl・launchctl などマシンに触る呼び出しはすべてここを通る。
// テストでは記録するだけの実装に差し替える。
type Commander interface {
	// Run は argv を実行し、標準出力と標準エラーを合わせたものを返す。
	// コマンドが 0 以外で終わったときは *ExitError を返す。
	Run(ctx context.Context, argv []string) ([]byte, error)
}

// ExitError は、コマンドが 0 以外の終了コードで終わったことを表す。
// 起動できなかった (コマンドが無いなど) 場合とは区別する。
type ExitError struct {
	Argv   []string
	Code   int
	Output string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("%s が終了コード %d で失敗", Quote(e.Argv), e.Code)
	if out := strings.TrimSpace(e.Output); out != "" {
		msg += ": " + out
	}
	return msg
}

// ExecCommander は os/exec で実際にコマンドを実行する Commander。
type ExecCommander struct{}

// Run は Commander の実装。
func (ExecCommander) Run(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("service: 実行するコマンドが空")
	}
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, &ExitError{Argv: argv, Code: exitErr.ExitCode(), Output: string(out)}
	}
	return out, err
}

// StepKind は Step の種類。
type StepKind int

const (
	// StepRun は Argv を 1 回実行する。
	StepRun StepKind = iota
	// StepWaitFail は Argv が 0 以外で終わるまで繰り返す (サービスが launchd から消えるのを待つ)。
	StepWaitFail
	// StepWriteFile は Path に Data を書く。
	StepWriteFile
	// StepRemoveFile は Path を消す。
	StepRemoveFile
	// StepInstallSudoers は Data を visudo で検査し、通ったら Path (sudoers の drop-in) に 0440 で置く。
	StepInstallSudoers
	// StepRunInteractive は Argv を、端末の入出力につないで実行する (パスワードを聞くコマンド。Manager.Interactive)。
	StepRunInteractive
	// StepReplaceDir は、From のディレクトリを Path に置く。Path にあったものは退けてから消す (同じボリュームの rename)。
	StepReplaceDir
	// StepRemoveAll は Path を中身ごと消す。
	StepRemoveAll
)

// Step はマシンの状態を変える操作 1 つ。組み立てる側は実行せず、Manager.Apply が実行する。
type Step struct {
	Kind StepKind
	// Desc は何のための操作か。
	Desc string
	// Argv は StepRun・StepWaitFail で実行するコマンド。
	Argv []string
	// Path と Data は StepWriteFile・StepRemoveFile の対象。
	Path string
	Data []byte
	// From は StepReplaceDir で置くもの。
	From string
}

// String は実行する内容を 1 行で返す。コマンドはシェルにそのまま貼れる形にする。
func (s Step) String() string {
	switch s.Kind {
	case StepWaitFail:
		return Quote(s.Argv) + "  (失敗するまで繰り返す)"
	case StepWriteFile:
		return fmt.Sprintf("%s へ書き込む (%d バイト、0644)", s.Path, len(s.Data))
	case StepRemoveFile:
		return s.Path + " を削除する"
	case StepInstallSudoers:
		return fmt.Sprintf("%s へ書き込む (%d バイト、0440。先に %s -cf で検査する)", s.Path, len(s.Data), visudoPath)
	case StepRunInteractive:
		return Quote(s.Argv) + "  (端末で入力を求めます)"
	case StepReplaceDir:
		return Quote([]string{s.From}) + " を " + Quote([]string{s.Path}) + " に置く (あれば入れ替える)"
	case StepRemoveAll:
		return Quote([]string{s.Path}) + " を中身ごと削除する"
	default:
		return Quote(s.Argv)
	}
}

func run(desc string, argv ...string) Step {
	return Step{Kind: StepRun, Desc: desc, Argv: argv}
}

// Quote は argv をシェルに貼れる 1 行にする。表示のためだけに使い、実行には使わない。
func Quote(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		if arg != "" && !strings.ContainsFunc(arg, needsQuote) {
			quoted[i] = arg
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func needsQuote(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return false
	}
	return !strings.ContainsRune("_-./:=+,@", r)
}

// 待ちの上限。bootout は普通すぐ終わるが、実行中のジョブを畳む間は残る。
const (
	waitInterval = 200 * time.Millisecond
	waitTries    = 150
)

// Apply は steps を順に実行する。各 step の内容を実行の前に w へ書き、失敗したらそこで止める。
// 途中で止まっても、同じ計画を作り直して実行すれば続きから収束する (どの操作も冪等にしてある)。
func (m *Manager) Apply(ctx context.Context, steps []Step, w io.Writer) error {
	for i, step := range steps {
		fmt.Fprintf(w, "[%d/%d] %s\n      %s\n", i+1, len(steps), step.Desc, step)
		if err := m.applyStep(ctx, step); err != nil {
			return fmt.Errorf("service: %s: %w", step.Desc, err)
		}
	}
	return nil
}

func (m *Manager) applyStep(ctx context.Context, step Step) error {
	switch step.Kind {
	case StepRun:
		_, err := m.Cmd.Run(ctx, step.Argv)
		return err
	case StepWaitFail:
		for range waitTries {
			_, err := m.Cmd.Run(ctx, step.Argv)
			var exitErr *ExitError
			if errors.As(err, &exitErr) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			m.sleep(waitInterval)
		}
		return fmt.Errorf("%s が %s 待っても成功し続けている", Quote(step.Argv), waitInterval*waitTries)
	case StepWriteFile:
		if err := os.WriteFile(step.Path, step.Data, 0o644); err != nil {
			return err
		}
		// 既にあるファイルは WriteFile が権限を変えないので、そろえる。
		// launchd は group・other が書ける plist を読まない
		return os.Chmod(step.Path, 0o644)
	case StepRemoveFile:
		err := os.Remove(step.Path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	case StepInstallSudoers:
		return m.installSudoers(ctx, step.Path, step.Data)
	case StepRunInteractive:
		if m.Interactive == nil {
			return errors.New("端末での入力が要る操作は、ここでは実行できない")
		}
		return m.Interactive(ctx, step.Argv)
	case StepReplaceDir:
		return replaceDir(step.From, step.Path)
	case StepRemoveAll:
		return os.RemoveAll(step.Path)
	default:
		return fmt.Errorf("未知の操作 %d", step.Kind)
	}
}

// replaceDir は from を to に置く。to にあったものは、隣の印付きの名前へ退けてから消す。
// 置けなければ、退けたものを戻す。from と to は同じボリュームに置く (rename で移すため)。
func replaceDir(from, to string) error {
	old := filepath.Join(filepath.Dir(to), "."+filepath.Base(to)+".old")
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	moved := false
	switch err := os.Rename(to, old); {
	case err == nil:
		moved = true
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := os.Rename(from, to); err != nil {
		if moved {
			if rerr := os.Rename(old, to); rerr != nil {
				return fmt.Errorf("%w (退けた %s を戻せない: %v)", err, old, rerr)
			}
		}
		return err
	}
	return os.RemoveAll(old)
}

func (m *Manager) sleep(d time.Duration) {
	if m.Sleep != nil {
		m.Sleep(d)
		return
	}
	time.Sleep(d)
}

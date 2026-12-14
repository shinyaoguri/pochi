package reconcile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/service"
)

// DefaultSudoPath は sudo の場所。PATH からは探さない。
const DefaultSudoPath = "/usr/bin/sudo"

// RunnerNamePattern は、SudoServices が sudo 越しに操作するランナー名の形 (POSIX の拡張正規表現)。
// マシン ID の規則 (英小文字・数字・ハイフン、先頭と末尾は英小文字か数字、24 文字まで — internal/config) に、
// ハイフンと連番 (1〜999、先頭に 0 を付けない — internal/runner) を続けたもの。
//
// sudoers の規則 (docs/decisions/0024) が引数に許す形と同じにしてある。pochi が自分で付ける名前は必ずこの形になるので、
// 合わない名前は sudo に渡す前に弾く (sudoers の側で断られて「管理者権限が要る」と見分けが付かなくなるのを避ける)。
const RunnerNamePattern = `[a-z0-9]([a-z0-9-]{0,22}[a-z0-9])?-[1-9][0-9]{0,2}`

var sudoRunnerNameRE = regexp.MustCompile(`^` + RunnerNamePattern + `$`)

// SudoServices は Services の実装。LaunchDaemon の登録と解除を、sudoers が `_pochi` に許した 2 つのコマンドで行う
// (docs/decisions/0024)。
//
//	sudo -n <Pochi> service install runner/<名前>
//	sudo -n <Pochi> service uninstall runner/<名前>
//
// `-n` を付けるので、パスワードを聞かれることは無い。sudoers の規則がまだ置かれていない・この引数を許していないときは、
// ErrNeedsAdmin を包んだ誤りを返す (Reconciler は人の操作を待つ状態にする)。許されているかは、実行の前に
// `sudo -n -l <コマンド>` で確かめる。こうすると、sudo が断ったのか、許されたコマンドが失敗したのかを、
// sudo の文言を読まずに終了コードだけで見分けられる。
//
// LaunchDaemon の様子 (State) は launchctl と plist を読むだけで、sudo は使わない。
type SudoServices struct {
	// Manager は LaunchDaemon の状態を読むのに使う (Status だけ)。Manager.Cmd で sudo も実行する。
	Manager *service.Manager
	// Pochi は pochi のバイナリの絶対パス。sudoers の規則に書いたパスと、文字どおり同じにする。
	Pochi string
	// Sudo は sudo の場所。空なら DefaultSudoPath。
	Sudo string
}

// State は Services の実装。止めてあるのか起動していないだけなのかは、launchd の無効の印で決まる
// (service.Manager.Status。読めなければ誤り)。
func (s *SudoServices) State(ctx context.Context, name string) (ServiceState, error) {
	label, err := service.RunnerLabel(name)
	if err != nil {
		return ServiceNotInstalled, err
	}
	st, err := s.Manager.Status(ctx, label)
	if err != nil {
		return ServiceNotInstalled, err
	}
	switch st.State {
	case service.StateNotInstalled:
		return ServiceNotInstalled, nil
	case service.StateRunning, service.StateWaiting:
		return ServiceLoaded, nil
	case service.StateStopped:
		return ServiceStopped, nil
	case service.StateNotStarted:
		return ServiceNotStarted, nil
	}
	return ServiceNotInstalled, fmt.Errorf("reconcile: ランナー %s の LaunchDaemon の様子 %q を読めない", name, st.State)
}

// Install は Services の実装。dir がランナーの既定の置き場 (Layout.RunnerDir) でなければ断る
// (sudoers が許すコマンドは置き場を引数に取らず、名前から決める)。
func (s *SudoServices) Install(ctx context.Context, name, dir string) error {
	if want := s.Manager.Layout.RunnerDir(name); dir != want {
		return fmt.Errorf("reconcile: ランナー %s のディレクトリが %s でない (%s)", name, want, dir)
	}
	return s.sudo(ctx, "install", name)
}

// Uninstall は Services の実装。
func (s *SudoServices) Uninstall(ctx context.Context, name string) error {
	return s.sudo(ctx, "uninstall", name)
}

func (s *SudoServices) sudo(ctx context.Context, verb, name string) error {
	if !sudoRunnerNameRE.MatchString(name) {
		return fmt.Errorf("reconcile: ランナー名 %q は <マシン ID>-<連番> の形でないので、sudo では操作しない", name)
	}
	if !filepath.IsAbs(s.Pochi) || filepath.Clean(s.Pochi) != s.Pochi {
		return fmt.Errorf("reconcile: pochi のパス %q が正規化済みの絶対パスでない", s.Pochi)
	}
	sudo := s.Sudo
	if sudo == "" {
		sudo = DefaultSudoPath
	}
	command := []string{s.Pochi, "service", verb, "runner/" + name}

	// 許されているかを先に確かめる。許されていなければ 0 以外で終わる (パスワードが要る場合も、-n なので聞かずに終わる)
	if _, err := s.Manager.Cmd.Run(ctx, append([]string{sudo, "-n", "-l"}, command...)); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: sudo が `%s` を許していない (sudoers の規則を確かめるか、管理者が sudo を付けて実行する): %v",
			ErrNeedsAdmin, service.Quote(command), err)
	}
	if _, err := s.Manager.Cmd.Run(ctx, append([]string{sudo, "-n"}, command...)); err != nil {
		return fmt.Errorf("reconcile: `%s` に失敗: %w", service.Quote(command), err)
	}
	return nil
}

// runnerUserWaitDelay は、取り消したあと runner-user (と sudo) が終わるのを待つ長さ。過ぎたら SIGKILL で打ち切り、出力も閉じる。
// テストで縮める。
var runnerUserWaitDelay = 10 * time.Second

// RunnerUserExec は、argv を実行し、stdin を標準入力に渡して、標準出力と標準エラーを分けて返す。
// 0 以外で終わったときは誤りを返す。実物は ExecRunnerUser。
type RunnerUserExec func(ctx context.Context, argv []string, stdin []byte) (stdout, stderr []byte, err error)

// ExecRunnerUser は os/exec で実行する RunnerUserExec。呼んだプロセスの環境は引き継がない
// (sudo は env_reset で、ランナーのユーザーの環境を作り直す)。
//
// ctx が取り消されたら、SIGKILL ではなく SIGTERM を送る。sudo は SIGTERM を子 (runner-user) へ中継するので、
// 子は取得を取り消して一時ファイルを片付けて終わる。SIGKILL だと sudo だけが死に、子が残って出力を握り、戻らなくなる。
// runnerUserWaitDelay のうちに終わらなければ、SIGKILL で打ち切り、出力も閉じて戻る (#147)。
func ExecRunnerUser(ctx context.Context, argv []string, stdin []byte) (stdout, stderr []byte, err error) {
	if len(argv) == 0 {
		return nil, nil, errors.New("reconcile: 実行するコマンドが空")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = runnerUserWaitDelay
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.Bytes(), errOut.Bytes(), err
}

// SudoRunnerUser は runner.Switcher の実装。`pochi runner-user …` を、sudoers がエージェントのユーザーに許した規則で、
// ランナーのユーザーとして実行する (docs/decisions/0036)。
//
//	sudo -n -u <RunnerUser> <Pochi> runner-user add
//	sudo -n -u <RunnerUser> <Pochi> runner-user remove|forget <名前>
//
// SudoServices と同じく、許されているかを `sudo -n -l` で先に確かめ、許されていなければ ErrNeedsAdmin を包んだ誤りを返す。
// トークンは標準入力で渡すので、sudo のログにも argv にも残らない。
type SudoRunnerUser struct {
	// RunnerUser はランナーのユーザー。
	RunnerUser string
	// Pochi は pochi のバイナリの絶対パス。sudoers の規則に書いたパスと、文字どおり同じにする。
	Pochi string
	// Sudo は sudo の場所。空なら DefaultSudoPath。
	Sudo string
	// Exec はコマンドの実行先。nil なら ExecRunnerUser。
	Exec RunnerUserExec
}

// Run は runner.Switcher の実装。
func (s *SudoRunnerUser) Run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	if !filepath.IsAbs(s.Pochi) || filepath.Clean(s.Pochi) != s.Pochi {
		return nil, fmt.Errorf("reconcile: pochi のパス %q が正規化済みの絶対パスでない", s.Pochi)
	}
	if s.RunnerUser == "" || s.RunnerUser == "root" {
		return nil, fmt.Errorf("reconcile: ランナーのユーザー %q には切り替えない", s.RunnerUser)
	}
	if err := checkRunnerUserArgs(args); err != nil {
		return nil, err
	}
	sudo := s.Sudo
	if sudo == "" {
		sudo = DefaultSudoPath
	}
	run := s.Exec
	if run == nil {
		run = ExecRunnerUser
	}
	command := append([]string{s.Pochi}, args...)
	prefix := []string{sudo, "-n", "-u", s.RunnerUser}

	if _, stderr, err := run(ctx, append(append(slices.Clone(prefix), "-l"), command...), nil); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: sudo が %s として `%s` を許していない (sudoers の規則を確かめるか、管理者が sudo pochi init をやり直す): %v %s",
			ErrNeedsAdmin, s.RunnerUser, service.Quote(command), err, strings.TrimSpace(string(stderr)))
	}
	stdout, stderr, err := run(ctx, append(slices.Clone(prefix), command...), stdin)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// 子の標準エラーには、トークンを伏せた誤りだけが出る (runner の commandError)
		return nil, fmt.Errorf("`%s` に失敗: %w: %s", service.Quote(command), err, strings.TrimSpace(string(stderr)))
	}
	return stdout, nil
}

// checkRunnerUserArgs は、sudoers の規則が許す形 (`runner-user add`・`runner-user remove|forget <名前>`) かを確かめる。
// 合わない引数は sudo に渡す前に弾く (sudo に断られて「管理者権限が要る」と見分けが付かなくなるのを避ける)。
func checkRunnerUserArgs(args []string) error {
	switch {
	case len(args) == 2 && args[0] == service.RunnerUserCommand && args[1] == "add":
		return nil
	case len(args) == 3 && args[0] == service.RunnerUserCommand && (args[1] == "remove" || args[1] == "forget") &&
		sudoRunnerNameRE.MatchString(args[2]):
		return nil
	}
	return fmt.Errorf("reconcile: `%s` は、sudo でランナーのユーザーとして実行する形でない", strings.Join(args, " "))
}

package reconcile

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"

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
// 登録されているかどうか (Installed) は launchctl と plist を読むだけで、sudo は使わない。
type SudoServices struct {
	// Manager は LaunchDaemon の状態を読むのに使う (Status だけ)。Manager.Cmd で sudo も実行する。
	Manager *service.Manager
	// Pochi は pochi のバイナリの絶対パス。sudoers の規則に書いたパスと、文字どおり同じにする。
	Pochi string
	// Sudo は sudo の場所。空なら DefaultSudoPath。
	Sudo string
}

// Installed は Services の実装。
func (s *SudoServices) Installed(ctx context.Context, name string) (bool, error) {
	label, err := service.RunnerLabel(name)
	if err != nil {
		return false, err
	}
	st, err := s.Manager.Status(ctx, label)
	if err != nil {
		return false, err
	}
	// 止めてあるだけ (plist はある) のものも、登録されているものとして扱う
	return st.State != service.StateNotInstalled, nil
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

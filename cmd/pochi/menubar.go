package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/shinyaoguri/pochi/internal/service"
)

const menubarUsage = `pochi menubar — この Mac のランナーをメニューバーに表示する

使い方 (ログイン中のユーザーで、sudo を付けずに実行):
  pochi menubar       今だけ起動する。終了するまで端末を使う
  pochi menubar on    今すぐ起動し、ログイン時にも起動する (導入済みの pochi で実行)
  pochi menubar off   自動起動を解除し、そこから起動したメニューを終了する
`

const menubarLabel = service.LabelPrefix + "menubar"

func runMenubar(args []string, stdout, stderr io.Writer) int {
	mode := ""
	if len(args) > 0 {
		mode = args[0]
		if len(args) != 1 {
			fmt.Fprint(stderr, menubarUsage)
			return exitUsage
		}
		switch mode {
		case "-h", "--help":
			fmt.Fprint(stdout, menubarUsage)
			return exitOK
		case "on", "off", "--version":
		default:
			fmt.Fprint(stderr, menubarUsage)
			return exitUsage
		}
	}
	if err := menubar(mode, runtime.GOOS, os.Geteuid(), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "pochi menubar: %v\n", err)
		return exitError
	}
	return exitOK
}

func menubar(mode, goos string, uid int, stdout, stderr io.Writer) error {
	if goos != "darwin" {
		return errors.New("macOS でだけ使えます")
	}
	if uid == 0 {
		return errors.New("ログイン中のユーザーで sudo を付けずに実行してください")
	}
	if mode != "off" && len(menubarBinary) == 0 {
		return errors.New("このビルドにはメニューがありません。リリース版か、メニューを含めたビルドを使ってください")
	}
	if mode == "on" || mode == "off" {
		bin := service.DefaultLayout().BinPath
		if mode == "on" {
			src, err := os.Executable()
			if err != nil {
				return err
			}
			self, srcErr := os.Stat(src)
			installed, dstErr := os.Stat(bin)
			if srcErr != nil || dstErr != nil || !os.SameFile(self, installed) {
				return fmt.Errorf("導入後に %s menubar on を実行してください", bin)
			}
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err = menubarLogin(home, uid, bin, mode == "on", func(args ...string) error {
			cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
			data, err := cmd.CombinedOutput()
			if err != nil {
				// print が「そのサービスは無い」を返す。権限不足などを未登録と取り違えない。
				if args[0] == "print" && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 113 {
					return os.ErrNotExist
				}
				return fmt.Errorf("launchctl %s: %w %s", args[0], err, strings.TrimSpace(string(data)))
			}
			return nil
		})
		if err == nil {
			fmt.Fprintf(stdout, "メニューバーのログイン時起動: %s\n", mode)
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return startMenubar(ctx, menubarBinary, mode, stdout, stderr)
}

// リリースに含めた実行ファイルだけを本人の一時ディレクトリから起こす。
// 別途インストールせず、次の起動時には更新・復旧後の CLI に含まれる版を使う。
func startMenubar(ctx context.Context, binary, mode string, stdout, stderr io.Writer) error {
	dir, err := os.MkdirTemp("", "pochi-menubar-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	name := filepath.Join(dir, "pochi-menubar")
	if err := os.WriteFile(name, []byte(binary), 0700); err != nil {
		return err
	}
	args := []string{version}
	if mode == "--version" {
		args = append(args, mode)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// ログイン時はこのユーザーの GUI セッションでのみ起動する。メニューを終了しても起こし直さない。
// 他の設定と同じ名前なら上書き・停止せず、登録に失敗したときは同じ操作をやり直せるようにする。
func menubarLogin(home string, uid int, bin string, on bool, launch func(...string) error) error {
	dir := filepath.Join(home, "Library", "LaunchAgents")
	name := filepath.Join(dir, menubarLabel+".plist")
	domain := fmt.Sprintf("gui/%d", uid)
	target := domain + "/" + menubarLabel
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>menubar</string></array>
  <key>RunAtLoad</key><true/>
  <key>LimitLoadToSessionType</key><string>Aqua</string>
</dict>
</plist>
`, menubarLabel, bin)
	info, err := os.Lstat(name)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !on {
			return nil
		}
		// 別の場所から登録された同名のサービスを、次回の off で止めない。
		if err := launch("print", target); err == nil {
			return fmt.Errorf("%s は既に別の設定から起動されています", target)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString(plist)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			os.Remove(name)
			return err
		}
	case err != nil:
		return err
	default:
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s は通常のファイルではありません", name)
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if string(data) != plist {
			return fmt.Errorf("%s は pochi の設定と異なるため変更しません", name)
		}
		if err := launch("print", target); err == nil {
			if err := stopMenubar(target, launch); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !on {
		return os.Remove(name)
	}
	return launch("bootstrap", domain, name)
}

// bootout は解除の完了前に返る。直後の bootstrap が入出力エラーになるので、
// 既存の LaunchDaemon と同様に print で消えるまで確かめる。未登録以外のエラーは返す。
func stopMenubar(target string, launch func(...string) error) error {
	if err := launch("bootout", target); err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := launch("print", target); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s の解除が完了しません。しばらくしてから再実行してください", target)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

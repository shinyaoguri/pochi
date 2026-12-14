//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// runAsUser は argv を name のユーザーの uid・gid・補助グループで、env だけを環境にして実行し、出力を out へ流す。root から呼ぶ。
// 作業ディレクトリは home。標準入力はつながない (brew などが入力を待って止まらないように)。
func runAsUser(ctx context.Context, name, home string, argv, env []string, out io.Writer) error {
	u, err := user.Lookup(name)
	if err != nil {
		return fmt.Errorf("ユーザー %s が見つからない: %w", name, err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return err
	}
	if uid == 0 {
		return errors.New("root では実行しない")
	}
	groups, err := supplementaryGroups(u)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}}
	cmd.Dir = home
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// fileOwner は path (リンクはたどらない) の所有者のユーザー名を返す。
func fileOwner(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("%s の所有者を読めない", path)
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(st.Uid), 10))
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// createNew は path を新しく作って書き込み用に開く (0600。既にあれば fs.ErrExist。リンクはたどらない)。
func createNew(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}

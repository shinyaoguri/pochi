//go:build unix

package main

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// runAsAdmin は argv を管理者 u の uid・gid で実行し、標準出力を返す。root から呼ぶ。
// 環境は管理者の HOME と固定の PATH だけにし、root のシェルの環境は引き継がない。
func runAsAdmin(ctx context.Context, u *user.User, argv []string) ([]byte, error) {
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	if uid == 0 {
		return nil, errors.New("root では実行しない")
	}
	groups, err := supplementaryGroups(u)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}}
	cmd.Dir = u.HomeDir
	cmd.Env = []string{
		"HOME=" + u.HomeDir,
		"USER=" + u.Username,
		"LOGNAME=" + u.Username,
		"PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin",
		"GH_PROMPT_DISABLED=1",
		"GH_NO_UPDATE_NOTIFIER=1",
	}
	cmd.Stdin = nil
	cmd.Stderr = io.Discard
	return cmd.Output()
}

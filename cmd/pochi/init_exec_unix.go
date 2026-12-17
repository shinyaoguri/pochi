//go:build unix

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"sort"
	"strconv"
	"syscall"

	"github.com/shinyaoguri/pochi/internal/service"
)

// execAs は、argv を別のユーザーとして実行する関数を返す。root から呼ぶ (ユーザーの切り替えは root にしかできない)。
//
// sudo は呼ばず、子プロセスの uid・gid を直接決める (docs/decisions/0025)。作業ディレクトリと環境変数は、
// LaunchDaemon のエージェントに渡すもの (service.Layout.AgentJob) にそろえ、呼んだ管理者のシェルの環境は引き継がない。
// 補助グループは、LaunchDaemon (InitGroups) と同じくユーザーのものを与える。エージェントのユーザーは、ランナーのグループの
// 権限でランナーの印を読む (docs/decisions/0036)。
func execAs(layout service.Layout) func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error {
	run := execAsWithInput(layout)
	return func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error {
		return run(ctx, username, argv, nil, stdout, stderr)
	}
}

// execAsWithInput は execAs と同じで、子プロセスの標準入力に stdin を渡す (nil なら何も渡さない)。
// 秘密 (閲覧のトークンの入ったリンクなど) を、ほかのユーザーからプロセスの一覧で見える引数に載せずに渡すのに使う。
func execAsWithInput(layout service.Layout) func(ctx context.Context, username string, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return func(ctx context.Context, username string, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
		u, err := user.Lookup(username)
		if err != nil {
			return fmt.Errorf("ユーザー %s が見つからない: %w", username, err)
		}
		uid, err := strconv.ParseUint(u.Uid, 10, 32)
		if err != nil {
			return fmt.Errorf("ユーザー %s の uid %q を読めない", username, u.Uid)
		}
		gid, err := strconv.ParseUint(u.Gid, 10, 32)
		if err != nil {
			return fmt.Errorf("ユーザー %s の gid %q を読めない", username, u.Gid)
		}
		if uid == 0 {
			return fmt.Errorf("ユーザー %s が root になっている", username)
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		groups, err := supplementaryGroups(u)
		if err != nil {
			return err
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}}
		cmd.Dir = layout.HomeDir
		cmd.Env = jobEnv(layout, argv[0])
		if username == layout.RunnerUser {
			// ジョブのユーザーは、エージェントのホームに入れない。自分のアカウントのホームで動かす
			// (確かめる環境は、子プロセスへ渡すときに envprobe が LaunchDaemon と同じ値にする)
			cmd.Dir = layout.RunnerHomeDir
			cmd.Env = []string{"HOME=" + layout.RunnerHomeDir, "USER=" + username, "LOGNAME=" + username, "PATH=" + service.JobPath()}
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
		return cmd.Run()
	}
}

// supplementaryGroups は、u が属するグループの gid を返す (initgroups(3) と同じく、ディレクトリサービスに問い合わせる)。
func supplementaryGroups(u *user.User) ([]uint32, error) {
	ids, err := u.GroupIds()
	if err != nil {
		return nil, fmt.Errorf("ユーザー %s のグループを引けない: %w", u.Username, err)
	}
	groups := make([]uint32, 0, len(ids))
	for _, id := range ids {
		gid, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("ユーザー %s のグループ %q を読めない", u.Username, id)
		}
		groups = append(groups, uint32(gid))
	}
	return groups, nil
}

// rootOwnedFile は、path が root の所有で、ほかに名前 (ハードリンク) を持たない通常のファイルかを返す。
// シンボリックリンクはたどらない。隠しユーザーが書ける場所にあるものを root として chown する前に確かめる。
func rootOwnedFile(path string) bool { return ownedSingleFile(path, 0) }

// ownedSingleFile は rootOwnedFile の本体。テストできるよう、期待する所有者を引数で受け取る。
func ownedSingleFile(path string, uid uint32) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uid && st.Nlink == 1
}

// jobEnv は、LaunchDaemon のエージェントに渡すのと同じ環境変数を KEY=value の列で返す。
func jobEnv(layout service.Layout, bin string) []string {
	var env []string
	for key, value := range layout.AgentJob(bin).Environment {
		env = append(env, key+"="+value)
	}
	sort.Strings(env)
	return env
}

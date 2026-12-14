package main

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
)

// adminMembership は、いまのアカウントがこの Mac の管理者グループ (admin) に入っているか。
// macOS の既定の sudoers は admin グループに sudo を許すので、入っていなければ sudo を使えないことが多い。
type adminMembership int

const (
	adminUnknown adminMembership = iota
	adminMember
	adminNotMember
)

// adminCheck は、いまのアカウントの名前と管理者グループへの所属を返す。nil は「分からない」(テストが、動かしている Mac を見ないように)。
type adminCheck func() (account string, member adminMembership)

func (c adminCheck) status() (string, adminMembership) {
	if c == nil {
		return "", adminUnknown
	}
	return c()
}

// currentAdmin は、macOS の id コマンドで、いまのアカウントが admin グループに入っているかを調べる。
// os/user は cgo の無いビルドでディレクトリサービスのグループを見ないので、id に聞く。分からなければ adminUnknown。
func currentAdmin() (string, adminMembership) {
	if runtime.GOOS != "darwin" {
		return "", adminUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name, err := exec.CommandContext(ctx, "/usr/bin/id", "-un").Output()
	if err != nil {
		return "", adminUnknown
	}
	groups, err := exec.CommandContext(ctx, "/usr/bin/id", "-Gn").Output()
	if err != nil {
		return strings.TrimSpace(string(name)), adminUnknown
	}
	if slices.Contains(strings.Fields(string(groups)), "admin") {
		return strings.TrimSpace(string(name)), adminMember
	}
	return strings.TrimSpace(string(name)), adminNotMember
}

// printNeedRoot は、管理者権限が要るのに sudo を付けずに実行されたときの案内を出す (#178)。
// sudo を付け忘れた人と、sudo を使えない人の両方に、次にすることが分かるようにする。
// 管理者グループに入っていないと分かったときだけ、そのことを先に伝える (sudoers を変えた Mac もあるので、決めつけない)。
func printNeedRoot(w io.Writer, cmd, what string, admin adminCheck) {
	fmt.Fprintf(w, "\n%s: 管理者権限が要るので何も実行していません。\n", cmd)
	account, member := admin.status()
	if member == adminNotMember {
		if account != "" {
			account = " (" + account + ") "
		}
		fmt.Fprintf(w, "このアカウント%sは、この Mac の管理者グループ (admin) に入っていません。\n", account)
	}
	fmt.Fprintf(w, "  この Mac で sudo を使えるアカウントなら: %sでよければ、sudo を付けて実行し直してください\n", what)
	fmt.Fprintln(w, "  sudo を使えないアカウントなら: この Mac の管理者に、pochi の導入を依頼してください")
}

package main

import (
	"errors"
	"fmt"

	"github.com/shinyaoguri/pochi/internal/service"
)

// sudoersError は、1 の段で sudo の許可 (sudoers) を置けない誤り err に、原因に合う直し方を添える (#184)。
// 置き直し (pochi install) で直るのは、実行している pochi が置き場に無いか、置き場のファイル自身に問題があるときだけ。
// sudo の版と、置き場の上のディレクトリは、置き直しでは変わらないので、置き直しを案内しない。
// 共有のディレクトリは pochi が自分で変えない (ほかのソフトが使っていることがある)。直すかは、この Mac の管理者が決める。
func sudoersError(l service.Layout, bin string, err error) error {
	return fmt.Errorf("%s に sudo の許可 (%s) を置けません: %w\n  ランナーの導入と削除は、この許可で %s に切り替えて行います。\n%s",
		l.User, l.SudoersFile, err, l.RunnerUser, sudoersHelp(l, bin, err))
}

// sudoersHelp は sudoersError の直し方の部分。
func sudoersHelp(l service.Layout, bin string, err error) string {
	var old *service.SudoTooOldError
	var path *service.UntrustedPathError
	switch {
	case errors.As(err, &old):
		return fmt.Sprintf(`  pochi は %s 以降の sudo を使います (sudoers の引数を正規表現で縛るため)。pochi を置き直しても直りません。
  使う sudo は macOS に入っている /usr/bin/sudo で、版は /usr/bin/sudo -V の 1 行目で確かめられます。
  /usr/bin/sudo は macOS の更新で新しくなります。macOS を更新してから、同じコマンドをやり直してください`, service.MinSudoVersion())

	case errors.Is(err, service.ErrSudoVersionUnknown):
		return fmt.Sprintf(`  /usr/bin/sudo -V を実行して、1 行目に "Sudo version %s" 以降の版が出るかを確かめてください。
  出ないときは、/usr/bin/sudo が macOS に入っているものかを確かめます。pochi を置き直しても直りません`, service.MinSudoVersion())

	case errors.As(err, &path) && bin == l.BinPath && path.InParent():
		return parentDirHelp(l, path)
	}
	// 実行している pochi が置き場に無い (./pochi や Homebrew の pochi)、か、置き場のファイル自身の問題。置き直しで直る
	return fmt.Sprintf("  sudo ./pochi install で %s に置いた pochi で実行してください (置き直すと、所有者と権限もそろいます)", l.BinPath)
}

// parentDirHelp は、置き場の上のディレクトリが CheckSudoersBinary を通らないときの案内。
func parentDirHelp(l service.Layout, e *service.UntrustedPathError) string {
	var problem, fix string
	switch e.Problem {
	case service.PathWritable:
		problem = fmt.Sprintf("root 以外も書ける (権限 %04o)", e.Perm)
		fix = "sudo chmod go-w " + e.Path
	case service.PathOwner:
		owner := "分からない"
		if e.UID >= 0 {
			owner = fmt.Sprintf("uid %d", e.UID)
		}
		problem = fmt.Sprintf("所有者が root でない (いまは %s)", owner)
		fix = "sudo chown root:wheel " + e.Path
	case service.PathSymlink:
		problem = "シンボリックリンク"
	case service.PathNotDir:
		problem = "ディレクトリでない"
	default:
		problem = "確かめられない"
	}
	b := fmt.Sprintf(`  原因は %s の上のディレクトリ %s です: %s。
  このディレクトリは pochi の置き場でなく共有のものなので、pochi は所有者も権限も変えません。pochi を置き直しても直りません。
  このディレクトリの中のファイルを置き換えられる人は、root として何でも実行できてしまうため、sudo の許可を置きません。
  ls -ld %s で、いまの所有者と権限を確かめられます。`, l.BinPath, e.Path, problem, e.Path)
	if fix == "" {
		return b + `
  この Mac の管理者と相談して、root の所有の (リンクでない) ディレクトリにしてから、同じコマンドをやり直してください`
	}
	return b + fmt.Sprintf(`
  直すかは、この Mac の管理者が決めてください。直す前に、管理者の権限 (sudo なし) でこのディレクトリに書き込むソフト
  (Intel 版の Homebrew など) が無いかを確かめます。あると、直したあとでそのソフトの更新が失敗します。
  無いと確かめられたら、次で直してから、同じコマンドをやり直してください:
    %s`, fix)
}

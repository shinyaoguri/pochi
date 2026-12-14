package envsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

const (
	// xcodeSelect は xcode-select の場所。PATH に頼らない。
	xcodeSelect = "/usr/bin/xcode-select"
	// noDeveloperDir は、`xcode-select -p` が開発者ツールを見つけられないときの文言 (版で大文字・小文字が違う)。終了コードは 2。
	// internal/doctor の checkCommandLineTools と同じ判定 (doctor は読むだけなので、そちらは入れない)。
	noDeveloperDir     = "unable to get active developer directory"
	noDeveloperDirCode = 2
	// cltInstaller は、`xcode-select --install` が開く Apple のインストール画面のアプリ。動いているかを pgrep -f で見る
	// (プロセス名は 16 文字で切られるので、-x では探せない)。
	cltInstaller = "/Install Command Line Developer Tools.app/"
	// cltPoll は、入り終わったかを見直す間隔。
	cltPoll = 5 * time.Second
	// cltStartGrace は、画面のアプリが現れるのを待つ長さ。これを過ぎても現れず、入ってもいなければ、閉じられたとみなす。
	cltStartGrace = 30 * time.Second
	// DefaultCLTTimeout は、画面を出してから入り終わるまで待つ既定の長さ (取得は数 GB で、回線しだいで十数分かかる)。
	DefaultCLTTimeout = 30 * time.Minute
)

// consoleDevice は、GUI でログインしているユーザーが持つ端末。
const consoleDevice = "/dev/console"

// inspectCLT は、Command Line Tools (か Xcode) が入っているかを `xcode-select -p` で調べる。
// /usr/bin/git などは、入っていなくても導入を促すだけの代わりのものとしてあるので、PATH では探さない。
// 呼んだ人の DEVELOPER_DIR に左右されず、ジョブが使うマシンの既定を見るよう、外してから呼ぶ。
func (s *Setup) inspectCLT(ctx context.Context, it runnerenv.Item) Status {
	out, code, err := s.Machine.Run(ctx, []string{"/usr/bin/env", "-u", "DEVELOPER_DIR", xcodeSelect, "-p"})
	out = strings.TrimSpace(out)
	switch {
	case err != nil:
		return Status{Item: it, State: Unknown, Detail: fmt.Sprintf("xcode-select を実行できない: %v", err)}
	case code == noDeveloperDirCode && strings.Contains(strings.ToLower(out), noDeveloperDir):
		return Status{Item: it, State: Missing, Detail: "入っていない (git・clang はジョブから使えない)"}
	case code != 0 || !strings.HasPrefix(out, "/") || strings.Contains(out, "\n"):
		return Status{Item: it, State: Unknown, Detail: fmt.Sprintf("xcode-select -p が想定と違う (終了コード %d: %q)", code, out)}
	}
	info, err := s.Machine.Stat(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Status{Item: it, State: Missing, Detail: fmt.Sprintf("xcode-select が示す %s が無い", out)}
	case err != nil:
		return Status{Item: it, State: Unknown, Detail: fmt.Sprintf("%s を調べられない: %v", out, err)}
	case !info.IsDir():
		return Status{Item: it, State: Unknown, Detail: fmt.Sprintf("xcode-select が示す %s がディレクトリでない", out)}
	}
	return Status{Item: it, State: Present, Detail: out}
}

// installCLT は、Apple のインストール画面を管理者の画面に出し、入り終わるまで待つ。
// 画面を出せない (GUI でログインしているのが管理者でない)・閉じられた・時間切れ・中断のときは *Incomplete を返す。
func (s *Setup) installCLT(ctx context.Context, it runnerenv.Item, admin Admin) error {
	resume := "済んだら、同じコマンド (sudo pochi setup) をやり直す。済んだものは飛ばして続きから進む"
	console, err := s.Machine.Owner(consoleDevice)
	if err != nil || console != admin.Name {
		who := console
		switch {
		case err != nil:
			who = "分からない"
		case console == "root" || console == "loginwindow" || console == "_mbsetupuser":
			who = "だれもログインしていない"
		}
		return &Incomplete{
			Reason: fmt.Sprintf("Command Line Tools が入っていません。Apple のインストール画面を出すには、%s が GUI でログインしている必要があります (いま GUI にいるのは: %s)", admin.Name, who),
			Next: []string{
				admin.Name + " で GUI にログインし、その画面のターミナルで sudo pochi setup をやり直す (インストール画面が出る)",
				"または、その画面のターミナルで xcode-select --install を実行して入れる",
				resume,
			},
		}
	}

	fmt.Fprintf(s.Out, "Apple のインストール画面 (Command Line Tools) を出します。画面の「インストール」を押し、使用許諾に同意してください。\n")
	var out strings.Builder
	err = s.Machine.RunAs(ctx, admin, []string{xcodeSelect, "--install"}, adminEnv(admin, nil), &out)
	// 画面を出せたときも、既に出ているときも 0 以外で終わることがあるので、結果は入ったかどうかと画面のアプリで判断する
	if err != nil && !strings.Contains(out.String(), "install requested") && !strings.Contains(strings.ToLower(out.String()), "already") {
		return &Incomplete{
			Reason: fmt.Sprintf("Apple のインストール画面を出せませんでした (%v: %s)", err, strings.TrimSpace(out.String())),
			Next:   []string{"GUI のターミナルで xcode-select --install を実行して入れる", resume},
		}
	}

	timeout := s.CLTTimeout
	if timeout <= 0 {
		timeout = DefaultCLTTimeout
	}
	start := s.Machine.Now()
	deadline := start.Add(timeout)
	seen := false
	fmt.Fprintf(s.Out, "入り終わるのを待っています (最長 %s。Ctrl-C で止めても、同じコマンドで続きから進められます)\n", timeout)
	for {
		if st := s.inspectCLT(ctx, it); st.State == Present {
			fmt.Fprintf(s.Out, "Command Line Tools が入りました (%s)\n", st.Detail)
			return nil
		}
		_, code, err := s.Machine.Run(ctx, []string{"/usr/bin/pgrep", "-f", cltInstaller})
		running := err == nil && code == 0
		seen = seen || running
		now := s.Machine.Now()
		switch {
		case !running && (seen || now.Sub(start) >= cltStartGrace):
			return &Incomplete{
				Reason: "Apple のインストール画面が閉じられましたが、Command Line Tools は入っていません (キャンセルか、入れるのに失敗した)",
				Next:   []string{"もう一度 sudo pochi setup を実行し、画面の「インストール」を押す", resume},
			}
		case !now.Before(deadline):
			return &Incomplete{
				Reason: fmt.Sprintf("%s 待ちましたが、Command Line Tools は入り終わっていません", timeout),
				Next:   []string{"画面の進み具合を確かめ、入り終わるのを待つ (長く待つなら --clt-timeout を延ばす)", resume},
			}
		}
		if err := s.Machine.Sleep(ctx, cltPoll); err != nil {
			return &Incomplete{
				Reason: "Command Line Tools が入るのを待っている途中で止めました",
				Next:   []string{"画面が出ていれば、そのまま入れ終える", resume},
			}
		}
	}
}

// adminEnv は、管理者として動かすときの環境。root のシェルの環境は引き継がない。
func adminEnv(admin Admin, extra []string) []string {
	env := []string{
		"HOME=" + admin.Home,
		"USER=" + admin.Name,
		"LOGNAME=" + admin.Name,
		"PATH=/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin",
	}
	return append(env, extra...)
}

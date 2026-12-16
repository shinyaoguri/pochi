package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// 実行するコマンドは絶対パスで呼ぶ。root で動かされたときに、PATH に置かれた同名のものを拾わないようにする。
// どれも設定を読むだけで、管理者権限は要らない。
const (
	fdesetupPath  = "/usr/bin/fdesetup"
	launchctlPath = "/bin/launchctl"
	firewallPath  = "/usr/libexec/ApplicationFirewall/socketfilterfw"
	plutilPath    = "/usr/bin/plutil"
	envPath       = "/usr/bin/env"
	xcodeSelPath  = "/usr/bin/xcode-select"
)

// 調べられなかったときの、次の手。
const (
	hintRoot = "sudo pochi doctor で実行すると調べられる"
	hintInit = "sudo pochi init のあとで調べる"
)

// run はコマンドを実行し、前後の空白を除いた出力と終了コードを返す。起動できなければ err を返す。
func (c *Checker) run(ctx context.Context, argv ...string) (out string, code int, err error) {
	raw, err := c.Cmd.Run(ctx, argv)
	out = strings.TrimSpace(string(raw))
	var exitErr *service.ExitError
	if errors.As(err, &exitErr) {
		return out, exitErr.Code, nil
	}
	return out, 0, err
}

// unexpected は、コマンドの結果が知っている形でなかったときの結果。版の違いで文言が変わっても「問題なし」にしない。
func unexpected(hint, command, out string, code int) finding {
	line, _, _ := strings.Cut(out, "\n")
	return unknown(hint, "%s の結果を読めない (終了コード %d: %q)", command, code, line)
}

// checkFileVault は、起動ボリュームの暗号化を調べる。
// `fdesetup isactive` は、有効なら true と 0、無効なら false と 1 を返すと man page にある。
func (c *Checker) checkFileVault(ctx context.Context) finding {
	const settings = "システム設定 > プライバシーとセキュリティ > FileVault"
	out, code, err := c.run(ctx, fdesetupPath, "isactive")
	switch {
	case err != nil:
		return unknown(settings+" で確かめる", "fdesetup を実行できない: %v", err)
	case code == 0 && out == "true":
		return ok("有効")
	case code == 1 && out == "false":
		return warning(settings+" で有効にする (有効にすると、再起動のあと誰かがロックを解くまでランナーは動かない)",
			"無効。GitHub App の秘密鍵が、暗号化されずにディスクに載っている")
	}
	return unexpected(settings+" で確かめる", "fdesetup isactive", out, code)
}

// launchctlNotFound は、`launchctl print` が、サービスが読み込まれていないときに返す終了コード
// (`launchctl error 113` = Could not find specified service)。
const launchctlNotFound = 113

// checkSharing は、macOS の共有サービスが launchd に読み込まれているかで、有効かを調べる。
func (c *Checker) checkSharing(ctx context.Context, name, label, plist string) finding {
	settings := "システム設定 > 一般 > 共有 > " + name
	// この macOS に無いラベルを問い合わせても「読み込まれていない」と返る。名前が変わっただけのものを
	// 「問題なし」としないよう、定義があることを先に確かめる
	if _, err := c.lstat(plist); err != nil {
		return unknown(settings+" で確かめる", "この macOS でのサービスの定義 (%s) を確かめられない", plist)
	}
	out, code, err := c.run(ctx, launchctlPath, "print", "system/"+label)
	switch {
	case err != nil:
		return unknown(settings+" で確かめる", "launchctl を実行できない: %v", err)
	case code == 0:
		return warning("使っていなければ "+settings+" をオフにする", "有効。ネットワークからこの Mac に入れる")
	case code == launchctlNotFound:
		return ok("無効")
	}
	return unexpected(settings+" で確かめる", "launchctl print system/"+label, out, code)
}

func (c *Checker) checkRemoteLogin(ctx context.Context) finding {
	return c.checkSharing(ctx, "リモートログイン", "com.openssh.sshd", "/System/Library/LaunchDaemons/ssh.plist")
}

func (c *Checker) checkScreenSharing(ctx context.Context) finding {
	return c.checkSharing(ctx, "画面共有", "com.apple.screensharing", "/System/Library/LaunchDaemons/com.apple.screensharing.plist")
}

// firewallRE は `socketfilterfw --getglobalstate` の出力 (`Firewall is enabled. (State = 1)` など)。
var firewallRE = regexp.MustCompile(`^Firewall is ([a-z]+)\b.*\(State = ([0-9]+)\)$`)

// checkFirewall は、アプリケーションファイアウォールを調べる。
func (c *Checker) checkFirewall(ctx context.Context) finding {
	const settings = "システム設定 > ネットワーク > ファイアウォール"
	out, code, err := c.run(ctx, firewallPath, "--getglobalstate")
	if err != nil {
		return unknown(settings+" で確かめる", "socketfilterfw を実行できない: %v", err)
	}
	if match := firewallRE.FindStringSubmatch(out); code == 0 && match != nil {
		// 言葉と番号の両方が知っている組み合わせのときだけ決める。1 は有効、2 は「すべての受信接続をブロック」
		switch word, state := match[1], match[2]; {
		case word == "disabled" && state == "0":
			return warning(settings+" で有効にする", "無効")
		case word == "enabled" && state == "1", word != "disabled" && state == "2":
			return ok("有効")
		}
	}
	return unexpected(settings+" で確かめる", "socketfilterfw --getglobalstate", out, code)
}

// noDeveloperDir は、`xcode-select -p` が、開発者ツールが見つからないときに出す文言 (macOS の版で大文字・小文字が違う)。
// そのときの終了コードは 2。
const (
	noDeveloperDir     = "unable to get active developer directory"
	noDeveloperDirCode = 2
)

// checkCommandLineTools は、Xcode Command Line Tools (か Xcode) が入っているかを、`xcode-select -p` で調べる。
//
// 入っていないと、/usr/bin の git・python3・clang は呼ぶとインストールを促すだけの代わりのもので、ジョブからは使えない。
// actions/checkout は git が無いとみなして REST API で取り、作業ツリーに .git が無くなる (#103)。
//
// 呼んだ人の DEVELOPER_DIR に左右されず、ジョブが使うマシンの既定を見るよう、外してから呼ぶ。
// `xcode-select -p` は示す場所が無くても成功するので、その場所があることも確かめる。
func (c *Checker) checkCommandLineTools(ctx context.Context) finding {
	const (
		command = "xcode-select -p"
		check   = "xcode-select -p で確かめる"
	)
	install := fmt.Sprintf("GUI のあるセッションで、管理者が xcode-select --install を実行する。入れたあと、ランナーを起こし直さなくても %s のジョブから使える",
		c.Layout.RunnerUser)
	broken := fmt.Sprintf("ジョブ (%s) から git・python3・clang を使えない。actions/checkout は REST API で取るので、作業ツリーに .git が無い",
		c.Layout.RunnerUser)

	out, code, err := c.run(ctx, envPath, "-u", "DEVELOPER_DIR", xcodeSelPath, "-p")
	switch {
	case err != nil:
		return unknown(check, "xcode-select を実行できない: %v", err)
	case code == noDeveloperDirCode && strings.Contains(strings.ToLower(out), noDeveloperDir):
		return warning(install, "入っていない。%s", broken)
	case code != 0 || !strings.HasPrefix(out, "/") || strings.Contains(out, "\n"):
		return unexpected(check, command, out, code)
	}
	info, err := c.lstat(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return warning(install+" (Xcode を消したのなら、sudo xcode-select --reset で選び直す)",
			"xcode-select が示す %s が無い。%s", out, broken)
	case err != nil:
		return unknown(check, "%s を調べられない: %s", out, message(err))
	case !info.IsDir():
		return unknown(check, "xcode-select が示す %s がディレクトリでない", out)
	}
	return ok("入っている (%s)", out)
}

// checkDataPermissions は、pochi の置き場の所有者・グループ・権限を、用意する側 (service.Layout.Dirs) の値と比べる。
// ランナーごとの作業領域の中 (service.Layout.JobAreaDirs) は、ジョブがいつでも変えられる持ち物なので見ない (docs/decisions/0036・0040)。
// エージェントのユーザーが、ランナーのグループに入っていること (ランナーの印と受け口を読むのに要る) も確かめる。
func (c *Checker) checkDataPermissions(context.Context) finding {
	if _, err := c.lstat(c.Layout.DataDir); errors.Is(err, fs.ErrNotExist) {
		return unknown(hintInit, "%s がまだ無い", c.Layout.DataDir)
	}
	var problems, skipped []string
	denied, legacy := false, false
	for _, dir := range c.Layout.Dirs() {
		info, err := c.lstat(dir.Path)
		if err != nil {
			reason := "調べられない"
			switch {
			case isDenied(err):
				denied, reason = true, "読む権限が無い"
			case errors.Is(err, fs.ErrNotExist):
				reason = "無い"
			}
			skipped = append(skipped, fmt.Sprintf("%s (%s)", dir.Path, reason))
			continue
		}
		uid, err := c.lookupUID(dir.Owner)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (ユーザー %s が分からない)", dir.Path, dir.Owner))
			continue
		}
		gid, err := c.lookupGID(dir.Group)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (グループ %s が分からない)", dir.Path, dir.Group))
			continue
		}
		if err := dir.Check(info, uid, gid); err != nil {
			problems = append(problems, message(err))
			if dir.Path == c.Layout.RunnersDir && c.ownedBy(info, c.Layout.User) {
				legacy = true
			}
		}
	}
	if problem, ok := c.checkMembership(); !ok {
		skipped = append(skipped, problem)
	} else if problem != "" {
		problems = append(problems, problem)
	}

	hint := "sudo pochi init をやり直して用意し直す"
	switch {
	case legacy:
		// ランナーのユーザーを分ける前 (docs/decisions/0036) の置き方。ランナーのディレクトリの中まで持ち主が違うので、入れ直す
		return warning("ランナーのユーザーを分ける前の置き方。sudo pochi uninstall のあと sudo pochi init で入れ直す",
			"%s", strings.Join(problems, "、"))
	case len(problems) > 0:
		return warning(hint, "%s", strings.Join(problems, "、"))
	case denied:
		return unknown(hintRoot, "調べられない場所がある: %s", strings.Join(skipped, "、"))
	case len(skipped) > 0:
		return unknown(hint, "調べられない場所がある: %s", strings.Join(skipped, "、"))
	}
	return ok("どれも想定どおり")
}

// checkLogFiles は、登録されている LaunchDaemon ごとに、ログファイルが用意したとき (service.Layout.LogPlacement) のままかを調べる。
//
// launchd はログを LaunchDaemon の UserName として開き、root の所有の置き場には作り直せない。消えたり、開けない持ち主に
// 変わったりすると、ジョブは EX_CONFIG で起動しなくなる (#97)。エージェントが動いている間は、ランナーのログが消えたことを
// 画面の警告で知らせられる。エージェント自身のログが消えると起動しないので、CLI でしか気付けない。
func (c *Checker) checkLogFiles(context.Context) finding {
	labels, err := c.Layout.InstalledLabels()
	switch {
	case isDenied(err):
		return unknown(hintRoot, "%s を読む権限が無い", c.Layout.LaunchDaemonsDir)
	case err != nil:
		return unknown("", "%s", message(err))
	case len(labels) == 0:
		return unknown(hintInit, "登録されている LaunchDaemon がまだ無い")
	}
	var problems, hints, skipped []string
	denied := false
	for _, label := range labels {
		p := c.Layout.LogPlacement(label)
		info, err := c.lstat(p.Path)
		state, err := service.ClassifyLogFile(info, err)
		if err != nil {
			reason := "調べられない"
			if isDenied(err) {
				denied, reason = true, "読む権限が無い"
			}
			skipped = append(skipped, fmt.Sprintf("%s (%s)", p.Path, reason))
			continue
		}
		if state != service.LogFileOK {
			problems = append(problems, fmt.Sprintf("%s が%s", p.Path, state))
			hints = append(hints, state.Fix(service.Target(label)))
			continue
		}
		uid, err := c.lookupUID(p.Owner)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (ユーザー %s が分からない)", p.Path, p.Owner))
			continue
		}
		gid, err := c.lookupGID(p.Group)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (グループ %s が分からない)", p.Path, p.Group))
			continue
		}
		if err := p.Check(info, uid, gid); err != nil {
			// 作り直すと中身 (それまでのログ) が消えるので、pochi service install は持ち主を直さない。手で直す
			problems = append(problems, message(err))
			hints = append(hints, fmt.Sprintf("sudo chown %s:%s %s と sudo chmod %o %s で直す", p.Owner, p.Group, p.Path, p.Mode.Perm(), p.Path))
		}
	}

	switch {
	case len(problems) > 0:
		return warning(strings.Join(hints, "。"), "%s", strings.Join(problems, "、"))
	case denied:
		return unknown(hintRoot, "調べられないログファイルがある: %s", strings.Join(skipped, "、"))
	case len(skipped) > 0:
		return unknown("", "調べられないログファイルがある: %s", strings.Join(skipped, "、"))
	}
	return ok("%d 個のログファイルがどれも想定どおり", len(labels))
}

// ownedBy は、info の持ち主が name のユーザーかを返す。分からなければ false。
func (c *Checker) ownedBy(info fs.FileInfo, name string) bool {
	uid, err := c.lookupUID(name)
	if err != nil {
		return false
	}
	return service.OwnerUID(info) == uid
}

// checkMembership は、エージェントのユーザーがランナーのグループに入っているかを調べる。入っていなければ problem を返す。
// 調べられなければ ok が false で、problem に理由を返す。
func (c *Checker) checkMembership() (problem string, ok bool) {
	l := c.Layout
	gid, err := c.lookupGID(l.RunnerGroup)
	if err != nil {
		return fmt.Sprintf("グループ %s が分からない", l.RunnerGroup), false
	}
	member, err := c.inGroup(l.User, gid)
	switch {
	case err != nil:
		return fmt.Sprintf("%s のグループを調べられない", l.User), false
	case !member:
		return fmt.Sprintf("%s が %s のグループに入っていない (ランナーの印と job hooks の受け口を読めない)", l.User, l.RunnerGroup), true
	}
	return "", true
}

// checkPrivateKey は、秘密鍵のファイルを開かずに、読むときと同じ条件 (ghauth) を満たすかを調べる。
func (c *Checker) checkPrivateKey(context.Context) finding {
	uid, err := c.lookupUID(c.Layout.User)
	if err != nil {
		var missing user.UnknownUserError
		if errors.As(err, &missing) {
			return unknown(hintInit, "ユーザー %s がまだ無い", c.Layout.User)
		}
		return unknown("", "ユーザー %s を調べられない: %v", c.Layout.User, err)
	}
	err = c.checkKey(c.KeyPath, uid)
	switch {
	case err == nil:
		return ok("%s だけが読める", c.Layout.User)
	case errors.Is(err, ghauth.ErrInsecureKeyFile):
		return warning(fmt.Sprintf("sudo chown %s:%s と sudo chmod 600 で直す。ほかの人に読まれたおそれがあれば、App の設定画面で鍵を作り直す",
			c.Layout.User, c.Layout.Group), "%s", message(err))
	case isDenied(err):
		return unknown(hintRoot, "%s を読む権限が無い", c.KeyPath)
	case errors.Is(err, fs.ErrNotExist):
		return unknown(hintInit, "%s がまだ無い", c.KeyPath)
	}
	return unknown("", "%s", message(err))
}

// checkSudoers は、エージェントに許した sudo の条件を調べる: sudoers が pochi の置いた文面のままで、
// 許しているバイナリを隠しユーザーが書き換えられないこと (service.CheckSudoersBinary)。
//
// 文面は root でないと読めない (0440)。読めなければ、既定の置き場のバイナリに問題が無くても「問題なし」とは言わない。
func (c *Checker) checkSudoers(context.Context) finding {
	place := c.Layout.SudoersPlacement()
	info, err := c.lstat(place.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := c.lstat(c.Layout.PlistPath(service.AgentLabel())); err != nil {
			return unknown(hintInit, "エージェントの LaunchDaemon も %s もまだ無い", place.Path)
		}
		reason := ""
		binErr := c.checkBinary(c.Layout.BinPath)
		if binErr != nil {
			reason = fmt.Sprintf(" (置けない理由: %s)", message(binErr))
		}
		return warning(c.sudoersFix(binErr, true), "%s が無い%s。エージェントは、設定の変更に合わせてランナーの LaunchDaemon を増減できない", place.Path, reason)
	case isDenied(err):
		return unknown(hintRoot, "%s を調べる権限が無い", place.Path)
	case err != nil:
		return unknown("", "%s を調べられない: %v", place.Path, err)
	}
	uid, err := c.lookupUID(place.Owner)
	if err != nil {
		return unknown("", "ユーザー %s を調べられない: %v", place.Owner, err)
	}
	gid, err := c.lookupGID(place.Group)
	if err != nil {
		return unknown("", "グループ %s を調べられない: %v", place.Group, err)
	}
	if err := place.Check(info, uid, gid); err != nil {
		return warning(sudoersReinstall, "%s", message(err))
	}

	bin, readable := c.Layout.BinPath, true
	data, err := c.readFile(place.Path)
	switch {
	case isDenied(err):
		readable = false
	case err != nil:
		return unknown("", "%s を読めない: %v", place.Path, err)
	default:
		if bin, err = service.SudoersBinary(c.Layout, data); err != nil {
			return warning(sudoersReinstall, "%s が、pochi の置く文面と違う", place.Path)
		}
	}

	err = c.checkBinary(bin)
	switch {
	case isDenied(err), !readable && errors.Is(err, fs.ErrNotExist):
		// 読めない文面が、既定の置き場でないバイナリを指しているかもしれない
		return unknown(hintRoot, "許しているバイナリを確かめられない: %s", message(err))
	case err != nil:
		return warning(c.sudoersFix(err, false), "%s に sudo を許したバイナリの条件を満たさない: %s", c.Layout.User, message(err))
	case !readable:
		return unknown(hintRoot, "%s に問題は無いが、%s の文面を読む権限が無い", bin, place.Path)
	}
	return ok("%s のランナーの登録・解除と、%s としての導入・削除だけを許している", bin, c.Layout.RunnerUser)
}

// sudoersReinstall は、sudoers の検査の直し方の既定。置き直すと、置き場のファイルの所有者と権限がそろい、sudoers も書き直される。
const sudoersReinstall = "sudo pochi install で置き直し、sudo pochi service install agent を実行する"

// sudoersFix は、sudoers の検査の直し方を、バイナリの検査の誤り binErr の原因に合わせて返す (#191。init の sudoersHelp と同じ方針)。
// missing は sudoers がまだ無いこと。置き直し (pochi install) で直るのは、置き場のファイル自身か、別の場所のバイナリを許しているときだけ。
// 置き場の上のディレクトリ (/usr/local/bin) は共有のもので、置き直しでは変わらず、pochi も変えない。直すかは管理者が決める。
// doctor は sudo を呼ばないので、sudo の版 (service.SudoTooOldError) はここでは分からない。
func (c *Checker) sudoersFix(binErr error, missing bool) string {
	var path *service.UntrustedPathError
	if !errors.As(binErr, &path) || !path.InParent() || path.Bin != c.Layout.BinPath || path.Problem == service.PathUnreadable {
		return sudoersReinstall
	}
	b := fmt.Sprintf("原因は上のディレクトリ %s で、置き直しでは直らない (共有のディレクトリなので、pochi は所有者も権限も変えない)。", path.Path)
	if fix := path.FixCommand(); fix != "" {
		b += fmt.Sprintf("管理者の権限 (sudo なし) でそこへ書くソフト (Intel 版の Homebrew など) が無いと確かめてから、管理者が %s で直す", fix)
	} else {
		b += "この Mac の管理者と相談して、root の所有の (リンクでない) ディレクトリにする"
	}
	if missing {
		b += "。そのあと sudo pochi service install agent を実行する"
	}
	return b
}

// RunnerUpdateGrace は、新しい版が公開されてから、古いランナーを警告にするまでの猶予。
// ランナーは、ジョブを受け取ったときか、受け取らなければ公開から 1 週間のうちに自分で更新する (GitHub の文書)。
// それに 3 日の余裕を足した。
const RunnerUpdateGrace = 10 * 24 * time.Hour

// checkRunnerVersion は、導入済みのランナーが最新の版かを調べる。
//
// 新しい版が出た直後は、どのランナーも古い。自分で更新するのを待つ間 (RunnerUpdateGrace) は、更新が止まっているのかを
// 見分けられないので「調べられない」にする。公開された時刻が分からなければ、猶予は置かない。
func (c *Checker) checkRunnerVersion(ctx context.Context) finding {
	list, err := c.Runners.List()
	switch {
	case isDenied(err):
		return unknown(hintRoot, "%s を読む権限が無い", c.Layout.RunnersDir)
	case err != nil:
		return unknown("", "%s", message(err))
	}
	versions := map[string]string{}
	var names, skipped []string
	for _, inst := range list {
		if !inst.Registered {
			continue // 登録の途中で止まった作りかけ。動いていない
		}
		version, err := c.Runners.InstalledVersion(inst)
		if err != nil {
			skipped = append(skipped, message(err))
			continue
		}
		names = append(names, inst.Name)
		versions[inst.Name] = version
	}
	if len(names) == 0 {
		if len(skipped) > 0 {
			return unknown("", "%s", strings.Join(skipped, "、"))
		}
		// 比べるものが無ければ、GitHub にも問い合わせない
		return unknown(hintInit, "導入済みのランナーが無い")
	}

	latest, err := c.Runners.LatestRelease(ctx)
	if err != nil {
		return unknown("ネットワークを確かめて、しばらくしてからやり直す", "%s", message(err))
	}
	var old []string
	for _, name := range names {
		older, err := runner.OlderVersion(versions[name], latest.Version)
		if err != nil {
			skipped = append(skipped, message(err))
		} else if older {
			old = append(old, fmt.Sprintf("%s (%s)", name, versions[name]))
		}
	}
	if deadline := latest.PublishedAt.Add(RunnerUpdateGrace); len(old) > 0 && c.now().Before(deadline) {
		return unknown(fmt.Sprintf("待つだけでよい。ランナーは普通、公開から 1 週間のうちに自分で更新する。%s を過ぎても古いままなら警告にする",
			deadline.Local().Format(time.DateOnly)),
			"最新の %s より古いが、公開されたばかりなので、更新が止まっているのかはまだ分からない: %s", latest.Version, strings.Join(old, "、"))
	}
	switch {
	case len(old) > 0:
		return warning("ランナーは普通、自分で更新する。ランナーのログを確かめるか作り直す",
			"最新の %s より古い: %s", latest.Version, strings.Join(old, "、"))
	case len(skipped) > 0:
		return unknown("", "%s", strings.Join(skipped, "、"))
	}
	return ok("どれも最新 (%s)", latest.Version)
}

// checkUpdateHeld は、設定リポジトリの update.version で選んだ版に、やり直さない失敗で届かずに止まっていないかを調べる
// (docs/decisions/0045)。
//
// 結果のファイルだけで決めると、管理者が設定を manual や別の版に変えたあとも、古い失敗で警告し続ける。
// 設定・最新の版・結果を合わせて決めたエージェントの判断 (agent.update) を読む。
func (c *Checker) checkUpdateHeld(ctx context.Context) finding {
	if c.Update == nil {
		return unknown("", "エージェントの状態を読む口が無い")
	}
	u, err := c.Update(ctx)
	switch {
	case err != nil:
		return unknown("エージェントが動いているかを sudo launchctl print system/"+service.AgentLabel()+" で確かめる",
			"エージェントの状態を読めない: %s", message(err))
	case u == nil:
		return unknown(hintInit+"。済んでいれば、エージェントが自動更新を持つ版かを pochi --version で確かめる",
			"エージェントが pochi の更新を扱っていない")
	}
	last := u.Last
	if u.Status == protocol.UpdateHeld && u.Target != nil && last != nil && last.Target == *u.Target && last.Outcome == "failed" {
		reason := "理由不明"
		if last.Reason != nil {
			reason = *last.Reason
		}
		return warning("pochi update status で理由を確かめ、docs/guide/update.md の「失敗したとき」に従う (設定で別の版を選ぶか、この Mac で sudo pochi setup を実行する)",
			"v%s への更新が %s で失敗し、この版ではもう自動で試さない", last.Target, reason)
	}
	switch {
	case u.Mode == protocol.UpdateManual:
		return ok("自動では更新しない設定")
	case u.Status == protocol.UpdateHeld:
		return ok("この pochi は自動では更新しない (手元でビルドした版)")
	case u.Target != nil:
		return ok("v%s へ向かっている (%s)", *u.Target, u.Status)
	}
	return ok("適用する版をまだ調べている (%s)", u.Status)
}

// checkDisplayAppVersion は、表示専用ユーザーを使う Mac で、pochi が置いた表示アプリが pochi と同じ版かを調べる (docs/decisions/0047)。
// 表示アプリを置けなくても本体の更新は戻さないので、食い違いはここで気付く。
func (c *Checker) checkDisplayAppVersion(ctx context.Context) finding {
	m, err := machine.Load(c.Layout.MachineFile)
	switch {
	case errors.Is(err, machine.ErrNotInitialized):
		return unknown(hintInit, "この Mac はまだ初期設定されていない")
	case err != nil:
		return unknown("", "マシン側の設定を読めない: %s", message(err))
	case !m.DisplayUser:
		return ok("表示専用ユーザーを使っていない (pochi は表示アプリを置かない)")
	}
	const fix = "sudo pochi setup で、pochi と同じ版の表示アプリを置き直す"
	bin := c.Layout.DisplayAppBinary()
	if _, err := c.lstat(bin); errors.Is(err, fs.ErrNotExist) {
		return warning(fix, "表示専用ユーザーを使うのに、表示アプリ %s が無い", c.Layout.DisplayApp)
	} else if err != nil {
		return unknown("", "表示アプリを確かめられない: %s", message(err))
	}
	info := filepath.Join(c.Layout.DisplayApp, "Contents", "Info.plist")
	out, err := c.Cmd.Run(ctx, []string{plutilPath, "-extract", "CFBundleShortVersionString", "raw", "-o", "-", info})
	var exitErr *service.ExitError
	switch {
	case errors.As(err, &exitErr):
		return warning(fix, "表示アプリの版を読めない (%s)", strings.TrimSpace(exitErr.Output))
	case err != nil:
		return unknown("", "plutil を実行できない: %s", message(err))
	}
	got := strings.TrimSpace(string(out))
	switch {
	case !dist.IsRelease(c.Version):
		return ok("手元でビルドした pochi なので、版は比べない (表示アプリは v%s)", got)
	case got != c.Version:
		return warning(fix, "表示アプリが v%s で、pochi の v%s と違う", got, c.Version)
	}
	return ok("v%s (pochi と同じ)", got)
}

// checkForkPRApproval は、確かめる画面を案内する。
//
// 設定を返す API (`GET /orgs/{org}/actions/permissions/fork-pr-contributor-approval`) には organization の
// Administration: read が要り、pochi の App は持たない。権限は増やさないので、いつも「調べられない」になる
// (docs/decisions/0032)。
func (c *Checker) checkForkPRApproval(context.Context) finding {
	org := "<org>"
	if m, err := machine.Load(c.Layout.MachineFile); err == nil {
		org = m.Org
	}
	return unknown(
		fmt.Sprintf("https://github.com/organizations/%s/settings/actions の「Approval for running fork pull request workflows from contributors」"+
			"で、Require approval for all external contributors を選ぶ", org),
		"pochi の GitHub App には、この設定を読む権限 (Administration: read) を持たせていない")
}

// message は、ほかのパッケージの誤りから、先頭のパッケージ名 (`service: ` など) を除いて表示用にする。
func message(err error) string {
	text := err.Error()
	for _, prefix := range []string{"service: ", "ghauth: ", "runner: ", "maintenance: "} {
		text = strings.TrimPrefix(text, prefix)
	}
	return text
}

package doctor

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// workRoots は配置の根だけを渡す。ジョブが置いたファイルには降りない。
func (c *Checker) workRoots() ([]string, bool) {
	roots := []string{c.Layout.JobsDir, c.Layout.RunnersDir}
	for _, root := range roots {
		info, err := c.lstat(root)
		if err != nil || !info.IsDir() {
			return nil, false
		}
	}
	return roots, true
}

func (c *Checker) checkBackup(ctx context.Context) finding {
	const hint = "Time Machine のオプションで作業先の扱いとバックアップの時間帯を確認する"
	roots, known := c.workRoots()
	if !known {
		return unknown(hint, "作業先を確認できない")
	}
	included := 0
	incomplete := false
	for _, root := range roots {
		out, code, err := c.run(ctx, "/usr/bin/tmutil", "isexcluded", root)
		flag, path, ok := strings.Cut(out, " ")
		path = strings.TrimSpace(path)
		// tmutil は /var の実体を返すことがある。ジョブ所有のリンクはたどらない。
		same := path == root || (strings.HasPrefix(root, "/var/") && path == "/private"+root)
		if err != nil || code != 0 || !ok || !same || (flag != "[Excluded]" && flag != "[Included]") {
			incomplete = true
			continue
		}
		if flag == "[Included]" {
			included++
		}
	}
	if included == 0 && incomplete {
		return unknown(hint, "作業先のバックアップ対象を判別できない")
	}
	if included == 0 {
		return ok("両方の作業先がバックアップ対象外")
	}
	out, code, err := c.run(ctx, "/usr/bin/tmutil", "status")
	if err == nil && code == 0 {
		var running string
		for line := range strings.Lines(out) {
			if s := strings.TrimSpace(line); strings.HasPrefix(s, "Running ") {
				if running != "" {
					return unknown(hint, "バックアップ状態が一意に決まらない")
				}
				running = s
			}
		}
		switch running {
		case "Running = 1;":
			return warning(hint, "作業先 %d か所が対象で、バックアップが進行中。ディスクの利用が重なる可能性がある", included)
		case "Running = 0;":
			if incomplete {
				return unknown(hint, "一部の作業先のバックアップ対象を判別できない")
			}
			return ok("作業先 %d か所が対象。現在バックアップは動いていない", included)
		}
	}
	return unknown(hint, "作業先 %d か所が対象だが、バックアップの実行状態を確認できない", included)
}

func (c *Checker) checkSpotlight(ctx context.Context, activity func(context.Context) pressure) finding {
	const hint = "作業先の Spotlight 検索結果と、アクティビティモニタで索引作成の負荷を確認する"
	roots, known := c.workRoots()
	if !known {
		return unknown(hint, "作業先を確認できない")
	}
	// mdutil -s はボリューム単位。ここでは既に索引で見つかる項目の件数だけを問い合わせる。
	indexed, incomplete := false, false
	for _, root := range roots {
		// mdfind は権限の無い領域でも 0 件を返しうる。
		if _, code, err := c.run(ctx, "/bin/test", "-r", root, "-a", "-x", root); err != nil || code != 0 {
			incomplete = true
			continue
		}
		out, code, err := c.run(ctx, "/usr/bin/mdfind", "-count", "-onlyin", root, `kMDItemFSName == "*"`)
		n, parseErr := strconv.ParseUint(out, 10, 64)
		if err != nil || code != 0 || parseErr != nil {
			incomplete = true
			continue
		}
		indexed = indexed || n > 0
	}
	if !indexed && incomplete {
		return unknown(hint, "作業先の検索結果の件数を確認できない")
	}
	if !indexed {
		return ok("作業先に検索で見つかる項目は無い (除外設定は未判定)")
	}
	load := activity(ctx)
	if !load.known {
		return unknown(hint, "作業先に検索結果があるが、索引作成の負荷を測れない")
	}
	if load.spotlight {
		return warning(hint, "作業先に検索結果があり、Mac の高負荷と Spotlight の負荷が重なった。索引作成中の場所は特定できない")
	}
	if incomplete {
		return unknown(hint, "一部の作業先の検索結果を確認できない")
	}
	return ok("作業先に検索結果があるが、観測中に Spotlight の負荷による競合の兆候は無い")
}

func (c *Checker) checkAutoInstall(ctx context.Context) finding {
	const hint = "システム設定のソフトウェアアップデートと管理ポリシーを確認し、計画した再起動の前に sudo pochi maintenance on で受付を休止する"
	out, code, err := c.run(ctx, plutilPath, "-extract", "AutomaticallyInstallMacOSUpdates", "raw", "-expect", "bool", "/Library/Preferences/com.apple.SoftwareUpdate.plist")
	if err == nil && code == 0 {
		switch out {
		case "true":
			return warning(hint, "ローカルの自動インストール設定が有効。更新に伴う再起動でジョブが中断する可能性がある")
		case "false":
			return ok("ローカルの自動インストール設定は無効 (管理ポリシーと再起動予定は未判定)")
		}
	}
	return unknown(hint, "ローカルの自動インストール設定を確認できない")
}

func (c *Checker) checkJobHTTPS(ctx context.Context) finding {
	if c.RunAsJob == nil {
		return unknown(hintRoot, "ジョブ用ユーザーで通信できる権限が無い")
	}
	const hint = "GitHub の稼働状況と、ジョブ用ユーザーの DNS・VPN・プロキシ・通信フィルタを確認する"
	// -q を必ず先頭に置いてユーザーの curl 設定を読まない。認証せず、転送先をたどらない。
	missing := false
	for _, domain := range []string{"github.com", "api.github.com"} {
		out, code, err := c.RunAsJob(ctx, []string{"/usr/bin/curl", "-q", "--silent", "--head", "--max-time", "4", "--output", "/dev/null", "--write-out", "%{http_code}", "https://" + domain + "/"})
		if err != nil {
			missing = true
			continue
		}
		switch code {
		case 0:
			switch out {
			case "200":
				continue
			case "403", "407", "451":
				return warning(hint, "%s への HTTPS が拒否された (HTTP %s)", domain, out)
			default:
				missing = true
			}
		case 5, 6:
			return warning(hint, "%s への接続で名前を解決できない", domain)
		case 7:
			return warning(hint, "%s に接続できない", domain)
		case 35, 60:
			return warning(hint, "%s との TLS 接続を確立できない", domain)
		default:
			missing = true
		}
	}
	if missing {
		return unknown(hint, "GitHub への HTTPS を確認できない (起動失敗・時間切れ・想定外の応答など)")
	}
	return ok("github.com と api.github.com に認証なしで HTTPS 接続できた")
}

func (c *Checker) checkJobAccess(ctx context.Context) finding {
	if c.RunAsJob == nil {
		return unknown(hintRoot, "ジョブ用ユーザーで権限を調べられない")
	}
	const hint = "ランナーの権限とセキュリティ製品の拒否記録を確認する。書き込みと道具の起動は sudo pochi setup で確かめる"
	list, err := c.Runners.List()
	if err != nil {
		return unknown(hint, "登録済みランナーの一覧を読めない")
	}
	var checked, failed int
	var incomplete bool
	for _, inst := range list {
		if !inst.Registered {
			continue
		}
		if ctx.Err() != nil || !service.ManagedRunnerName(inst.Name) {
			incomplete = true
			continue
		}
		// ジョブが作ったリンクを root でたどらない。run.sh の実行やファイルの作成もしない。
		area := c.Layout.JobArea(inst.Name)
		script := filepath.Join(c.Layout.RunnerDir(inst.Name), "run.sh")
		argv := []string{"/bin/test", "-f", script, "-a", "-x", script}
		for _, path := range []string{area.Home, area.Tmp, runner.WorkDir(c.Layout, inst.Name)} {
			argv = append(argv, "-a", "-d", path, "-a", "-w", path, "-a", "-x", path)
		}
		_, code, err := c.RunAsJob(ctx, argv)
		switch {
		case err != nil:
			incomplete = true
		case code == 1:
			failed++
		case code == 0:
			checked++
		default:
			incomplete = true
		}
	}
	if failed > 0 {
		return warning(hint, "%d 台で作業先を使用できないか、run.sh の実行権限が無い", failed)
	}
	if checked == 0 || incomplete {
		return unknown(hint, "登録済みランナーの権限を確認できない (対象なし、または検査できないランナーがある)")
	}
	return ok("%d 台で HOME・TMPDIR・_work の書き込みと移動、run.sh の実行に必要な権限がある", checked)
}

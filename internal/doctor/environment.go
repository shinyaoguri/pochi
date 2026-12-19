package doctor

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// 電源の 2 項目は、1 回の診断の中だけ同じ設定を読む。次の定期検査には持ち越さない。
func (c *Checker) environmentItems() []item {
	var once sync.Once
	var custom string
	power := func(ctx context.Context, key string) (int, bool) {
		once.Do(func() {
			if out, code, err := c.run(ctx, "/usr/bin/pmset", "-g", "custom"); err == nil && code == 0 {
				custom = out
			}
		})
		return acValue(custom, key)
	}
	// Spotlight と仮想環境は同じ時間帯の負荷を使う。
	var observe sync.Once
	var load pressure
	activity := func(ctx context.Context) pressure {
		observe.Do(func() { load = c.observePressure(ctx) })
		return load
	}
	return []item{
		{ACSleep, "本体の自動スリープ", func(ctx context.Context) finding {
			const hint = "システム設定の電源またはバッテリーで、電源接続中の自動スリープを確認する"
			minutes, found := power(ctx, "sleep")
			if !found {
				return unknown(hint, "AC 電源の sleep 設定を読み取れない")
			}
			if minutes == 0 {
				return ok("AC 電源ではタイマーによるスリープは無効")
			}
			// -g の sleep は現在の電源の値で、一時的な抑止の注記も付く。全体の上書きだけを見る。
			out, code, err := c.run(ctx, "/usr/bin/pmset", "-g")
			if err != nil || code != 0 || !sleepTimerApplies(out) {
				return unknown(hint, "AC 電源で %d 分の設定だが、システム全体でスリープが許可されているか確認できない", minutes)
			}
			return warning(hint, "AC 電源で %d 分。待機中にスリープするとジョブを受け取れない", minutes)
		}},
		{PowerRestart, "停電後の自動起動", func(ctx context.Context) finding {
			const hint = "システム設定で停電後の自動起動に対応しているかと、電源復旧時の動作を確認する"
			value, found := power(ctx, "autorestart")
			if !found || value > 1 {
				return unknown(hint, "AC 電源の autorestart 設定を読み取れない")
			}
			if value == 0 {
				return warning(hint, "無効。停電後に手動で電源を入れるまでジョブを受け取れない")
			}
			return ok("停電後の自動起動が有効")
		}},
		{WorkSpace, "ジョブの作業先の空き", c.checkWorkSpace},
		{OtherRunners, "管理外のランナー", c.checkOtherRunners},
		{TimeMachine, "Time Machine と作業先", c.checkBackup},
		{Spotlight, "Spotlight と作業先", func(ctx context.Context) finding { return c.checkSpotlight(ctx, activity) }},
		{VMLoad, "Docker・仮想マシンの負荷", func(ctx context.Context) finding { return checkVM(activity(ctx)) }},
		{MacOSAutoInstall, "macOS 更新の自動インストール", c.checkAutoInstall},
		{JobHTTPS, "ジョブ用ユーザーの GitHub 接続", c.checkJobHTTPS},
		{JobAccess, "ジョブ用ユーザーの作業先と起動権限", c.checkJobAccess},
	}
}

// pmset -g custom の AC Power 節だけを読む。displaysleep や autorestartatconnect は別の設定。
func acValue(out, key string) (int, bool) {
	var ac, seen, found bool
	var value int
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, ":") {
			ac = line == "AC Power:"
			if ac && seen {
				return 0, false
			}
			seen = seen || ac
			continue
		}
		fields := strings.Fields(line)
		if !ac || len(fields) == 0 || fields[0] != key {
			continue
		}
		if found || len(fields) != 2 {
			return 0, false
		}
		n, err := strconv.ParseUint(fields[1], 10, 31)
		if err != nil {
			return 0, false
		}
		value, found = int(n), true
	}
	return value, found
}

func sleepTimerApplies(out string) bool {
	if !strings.HasPrefix(out, "System-wide power settings:") || !strings.Contains(out, "Currently in use:") {
		return false
	}
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.EqualFold(fields[0], "SleepDisabled") && (len(fields) != 2 || fields[1] != "0") {
			return false
		}
	}
	return true
}

func (c *Checker) checkWorkSpace(context.Context) finding {
	ws, err := c.readWork([]string{c.Layout.JobsDir, c.Layout.RunnersDir})
	if err != nil {
		return unknown("初期設定と作業先の権限を確認し、sudo pochi doctor で調べ直す", "作業領域とランナーの置き場の両方の空きを確認できない")
	}
	// ADR-0062・0063 の逼迫の境界。表示は切り捨て、境界直下を 10 GiB と表示しない。
	const minimum = 10 << 30
	if ws.AvailBytes < minimum {
		return warning("作業先の空きを確保し、同時に実行するジョブ数を見直す", "空き %d MiB (10 GiB 未満)。ビルド中に容量が尽きるおそれがある", ws.AvailBytes>>20)
	}
	return ok("空き %d GiB (作業先のうち少ない方)", ws.AvailBytes>>30)
}

// 自己更新後の bin は bin.<版> へのリンクになる。実行ファイルもリンク先も開かない。
var listenerBin = regexp.MustCompile(`^bin(\.[0-9]+\.[0-9]+\.[0-9]+)?$`)

func (c *Checker) checkOtherRunners(ctx context.Context) finding {
	const hint = "アクティビティモニタで Runner.Listener の実行ユーザーと配置を確認し、同時に動かす台数を見直す"
	// comm に引数は含まれない。起動に失敗しても出力やエラーの中身を表示しない。
	out, code, err := c.run(ctx, "/bin/ps", "-Aww", "-o", "uid=,comm=")
	if err != nil || code != 0 || out == "" {
		return unknown(hint, "実行中のプロセスを調べられない")
	}
	managed := sync.OnceValues(func() (int, map[string]bool) {
		uid, err := c.lookupUID(c.Layout.RunnerUser)
		if err != nil {
			return 0, nil
		}
		list, err := c.Runners.List()
		if err != nil {
			return 0, nil
		}
		names := make(map[string]bool)
		for _, inst := range list {
			names[inst.Name] = inst.Registered
		}
		return uid, names
	})
	root := c.Layout.RunnersDir
	var others int
	var uncertain bool
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		i := strings.IndexAny(line, " \t")
		if i < 1 {
			uncertain = true
			continue
		}
		uid, err := strconv.ParseUint(line[:i], 10, 32)
		if err != nil {
			uncertain = true
			continue
		}
		path := strings.TrimSpace(line[i:])
		if path == "(Runner.Listener)" || path == "" {
			uncertain = true
			continue
		}
		if filepath.Base(path) != "Runner.Listener" {
			continue
		}
		bin := filepath.Dir(path)
		if !filepath.IsAbs(path) || !listenerBin.MatchString(filepath.Base(bin)) {
			uncertain = true
			continue
		}
		// macOS では /var が /private/var として見えることがある。
		dir := filepath.Dir(bin)
		if strings.HasPrefix(root, "/var/") && strings.HasPrefix(dir, "/private/var/") {
			dir = strings.TrimPrefix(dir, "/private")
		}
		name, inside := strings.CutPrefix(dir, root+"/")
		if !inside {
			others++
			continue
		}
		user, names := managed()
		if int(uid) != user || !names[name] {
			uncertain = true
		}
	}
	if others > 0 {
		return warning(hint, "pochi の置き場の外で %d 件のランナーが稼働中。ジョブが重なると CPU やメモリを取り合うおそれがある", others)
	}
	if uncertain {
		return unknown(hint, "ランナーの配置または実行ユーザーを判別できない")
	}
	return ok("調べた範囲に管理外のランナーは無い")
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobstats"
	"github.com/shinyaoguri/pochi/internal/server"
)

const statsUsage = `pochi stats — ジョブの処理件数・実行時間・ランナーの稼働率・負荷を期間ごとに見る (枠数の推奨を添える)

この Mac のエージェントが記録したものを集計して表示する (sudo は要らない。手順と数字の読み方は docs/guide/stats.md)。
期間の端は 10 分の区切りへ広げる。記録は 92 日 (多ければ 16 MiB) まで残る。

使い方:
  pochi stats [--since <長さ> | --from <時刻> [--to <時刻>]] [--json]

フラグ:
  --since <長さ>  いまから遡る長さ (既定 24h)。例: 90m・6h・7d
  --from <時刻>   期間の始まり。例: 2026-12-15・2026-12-15T09:00・2026-12-15T09:00:00+09:00
  --to <時刻>     期間の終わり (既定はいま)。--from と一緒に使う
  --json         集計を JSON で出す
`

const (
	// defaultStatsSince は、期間を指定しないときに遡る長さ。
	defaultStatsSince = 24 * time.Hour
	// maxStatsSince は、1 回に集計できる長さ。記録を保持する長さと同じ。
	maxStatsSince = jobstats.DefaultRetention
	// statsTimeout は集計を待つ上限。記録 (最大 16 MiB) を読み直して集計するので、状態の読み取りより長くする。
	statsTimeout = 30 * time.Second
)

// statsDeps は `pochi stats` の、テストで差し替えるところ。
type statsDeps struct {
	// url はエージェントの集計 (server.StatsPath) の URL。
	url string
	now func() time.Time
	// loc は、時刻を読み書きするタイムゾーン。
	loc *time.Location
}

// statsURL は、この Mac のエージェントの集計の URL。
func statsURL() string {
	return "http://" + defaultListen + server.StatsPath
}

func runStats(args []string, stdout, stderr io.Writer) int {
	return statsMain(context.Background(), statsDeps{url: statsURL(), now: time.Now, loc: time.Local}, args, stdout, stderr)
}

func statsMain(ctx context.Context, deps statsDeps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pochi stats", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	since := fs.String("since", "", "")
	fromFlag := fs.String("from", "", "")
	toFlag := fs.String("to", "", "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, statsUsage)
			return exitOK
		}
		fmt.Fprint(stderr, statsUsage)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi stats: 余計な引数 %q\n\n%s", fs.Arg(0), statsUsage)
		return exitUsage
	}
	from, to, err := statsPeriod(deps.now(), deps.loc, *since, *fromFlag, *toFlag)
	if err != nil {
		fmt.Fprintf(stderr, "pochi stats: %v\n\n%s", err, statsUsage)
		return exitUsage
	}

	body, err := fetchStats(ctx, deps.url, from, to)
	if err != nil {
		fmt.Fprintf(stderr, "pochi stats: %v\n", err)
		return exitError
	}
	if *asJSON {
		stdout.Write(body)
		return exitOK
	}
	var s jobstats.Summary
	if err := json.Unmarshal(body, &s); err != nil {
		fmt.Fprintf(stderr, "pochi stats: エージェントの集計を読めません: %v\n", err)
		return exitError
	}
	renderStats(stdout, s, deps.loc)
	return exitOK
}

// statsPeriod はフラグから期間を決める。--since と --from は一緒に使えない。--to は --from と一緒に使う。
func statsPeriod(now time.Time, loc *time.Location, since, fromText, toText string) (from, to time.Time, err error) {
	switch {
	case since != "" && fromText != "":
		return from, to, errors.New("--since と --from は一緒に使えません")
	case toText != "" && fromText == "":
		return from, to, errors.New("--to は --from と一緒に使います")
	case fromText != "":
		if from, err = parseStatsTime(fromText, loc); err != nil {
			return from, to, fmt.Errorf("--from %s: %w", fromText, err)
		}
		to = now
		if toText != "" {
			if to, err = parseStatsTime(toText, loc); err != nil {
				return from, to, fmt.Errorf("--to %s: %w", toText, err)
			}
		}
	default:
		d := defaultStatsSince
		if since != "" {
			if d, err = parseStatsDuration(since); err != nil {
				return from, to, fmt.Errorf("--since %s: %w", since, err)
			}
		}
		from, to = now.Add(-d), now
	}
	switch {
	case !from.Before(to):
		return from, to, errors.New("期間の始まりが終わりより前になっていません")
	case to.Sub(from) > maxStatsSince:
		return from, to, fmt.Errorf("期間は %d 日までです (記録を保持する長さ)", int(maxStatsSince.Hours()/24))
	}
	return from, to, nil
}

// parseStatsDuration は 90m・6h・7d の形の長さを読む (d は 24 時間)。
func parseStatsDuration(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return 0, errors.New("90m・6h・7d の形で、0 より長く書いてください")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, errors.New("90m・6h・7d の形で、0 より長く書いてください")
	}
	return d, nil
}

// parseStatsTime は時刻を読む。タイムゾーンの無い書き方は loc の時刻として読む。
func parseStatsTime(s string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("2026-12-15・2026-12-15T09:00・RFC 3339 のどれかの形で書いてください")
}

// fetchStats はエージェントに期間の集計を問い合わせ、応答の本文を返す。
func fetchStats(ctx context.Context, base string, from, to time.Time) ([]byte, error) {
	q := url.Values{"from": {from.UTC().Format(time.RFC3339)}, "to": {to.UTC().Format(time.RFC3339)}}
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("エージェントに届きません。動いているかを pochi service status で確かめてください: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errors.New("エージェントが集計を返しません。記録していない (記録の置き場を開けなかった・集計を知らない古い版) ときです。" +
			"エージェントのログ (/Library/Logs/pochi/agent.log) の「ジョブの集計」の行を確かめてください")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("エージェントが %s を返しました: %s", resp.Status, strings.TrimSpace(string(body)))
	case err != nil:
		return nil, fmt.Errorf("エージェントの集計を読めません: %w", err)
	}
	return body, nil
}

// renderStats は集計を人が読む文にする。時刻は loc で書く。
func renderStats(w io.Writer, s jobstats.Summary, loc *time.Location) {
	var b bytes.Buffer
	clock := func(t time.Time) string { return t.In(loc).Format("2006-01-02 15:04") }
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }

	p("期間: %s 〜 %s (%s。10 分単位)", clock(s.From), clock(s.To), formatSeconds(s.To.Sub(s.From).Seconds()))
	if s.To.After(s.GeneratedAt) {
		p("  期間はまだ終わっていません。%s までの集計です", clock(s.GeneratedAt))
	}

	j := s.Jobs
	p("")
	p("ジョブ (終わった時刻の期間に数える)")
	perHour := "—"
	if j.PerHour != nil {
		perHour = strconv.FormatFloat(*j.PerHour, 'f', -1, 64) + " 件"
	}
	p("  終わったジョブ: %d 件 (1 時間あたり %s)", j.Completed, perHour)
	if j.Completed > 0 {
		p("    成功 %d・失敗 %d・キャンセル %d・その他 %d・結果不明 %d", j.Success, j.Failure, j.Cancelled, j.Other, j.Unknown)
		p("    うち再試行 (2 回目以降の試行) %d 件・期間より前に始まったもの %d 件", j.Retried, j.StartedBefore)
	}
	p("  期間の終わりに実行中: %d 件", j.RunningAtEnd)
	if j.EndUnknown > 0 {
		p("  終わった時刻が分からない: %d 件 (終了の hook が届かず、次のジョブか OS の再起動で終わったと分かったもの)", j.EndUnknown)
	}

	d := s.Duration
	p("")
	p("実行時間 (標本 %d 件: GitHub の記録 %d・hook の時刻 %d。測れなかったもの %d)", d.N, d.FromAPI, d.FromHook, d.Missing)
	switch {
	case d.N == 0:
		p("  標本がありません")
	case d.Median == nil:
		p("  範囲 %s 〜 %s (5 件未満なので中央値は出しません)", formatSeconds(*d.Min), formatSeconds(*d.Max))
	default:
		line := fmt.Sprintf("  最小 %s・中央値 %s", formatSeconds(*d.Min), formatSeconds(*d.Median))
		if d.P90 != nil {
			line += "・p90 " + formatSeconds(*d.P90)
		}
		p("%s・最大 %s", line, formatSeconds(*d.Max))
	}

	u := s.Runners
	p("")
	p("ランナーの稼働 (状態を計測できた %s / %s)", formatSeconds(u.Measured), formatSeconds(u.Span))
	if u.Utilization != nil {
		p("  稼働率: %s (busy %s / idle と busy の合計 %s)", formatPercent(*u.Utilization), formatSeconds(u.Busy), formatSeconds(u.Idle+u.Busy))
	} else {
		p("  稼働率: — (接続していたランナーを計測できていません)")
	}
	p("  分母に入れないもの: 未接続 (offline) %s・状態不明 %s", formatSeconds(u.Offline), formatSeconds(u.Unknown))
	if u.Measured > 0 && len(u.Concurrency) > 0 {
		var parts []string
		for n, secs := range u.Concurrency {
			parts = append(parts, fmt.Sprintf("%d 台 %s", n, formatPercent(secs/u.Measured)))
		}
		p("  同時に busy だった数 (計測できた時間に占める割合): %s", strings.Join(parts, "・"))
	}
	if len(u.PerRunner) > 0 {
		p("  ランナーごと:")
		for _, r := range u.PerRunner {
			rate := "—"
			if r.Utilization != nil {
				rate = formatPercent(*r.Utilization)
			}
			p("    %s  稼働率 %s  busy %s・idle %s・offline %s・不明 %s", r.Name, rate,
				formatSeconds(r.Busy), formatSeconds(r.Idle), formatSeconds(r.Offline), formatSeconds(r.Unknown))
		}
	}

	renderLoad(p, s.Load, u.Span)

	c := s.Config
	p("")
	p("構成 (設定のリビジョンと枠数 = runners[].count の合計)")
	if c.AtStart != nil {
		p("  期間の始まり: 枠 %d (リビジョン %s)", c.AtStart.Slots, shortRevision(c.AtStart.Revision))
	} else if len(c.Changes) == 0 {
		p("  記録がありません (設定の同期をしていない動かし方か、記録より前)")
	}
	for _, ch := range c.Changes {
		p("  %s から 枠 %d (リビジョン %s)", clock(ch.At), ch.Slots, shortRevision(ch.Revision))
	}

	p("")
	p("読むときの注意")
	for _, note := range s.Notes {
		p("  - %s", statsNote(note, s, clock))
	}
	p("  - 割り当てを待った時間 (キュー) は記録していません。GitHub で確かめる手順は docs/guide/stats.md にあります")

	renderAdvice(p, s, clock)
	w.Write(b.Bytes())
}

// renderAdvice は枠数の推奨 (jobstats.Advice。docs/decisions/0062) を文にする。推奨を見せるだけで、枠数は変えない。
func renderAdvice(p func(string, ...any), s jobstats.Summary, clock func(time.Time) string) {
	a := s.Advice
	p("")
	p("推奨 (参考)")
	if a.Verdict == "" {
		p("  エージェントが推奨を返しません (推奨を知らない古い版です)")
		return
	}
	verdicts := map[string]string{
		jobstats.VerdictIncrease: "増枠 — 1 枠増やすと、処理が進む見込みがあります",
		jobstats.VerdictKeep:     "維持 — いまの枠数のままにします",
		jobstats.VerdictDecrease: "減枠 — 1 枠減らすことを勧めます",
		jobstats.VerdictHold:     "保留 — 判断の材料が足りません",
	}
	verdict, ok := verdicts[a.Verdict]
	if !ok {
		verdict = a.Verdict
	}
	p("  判断: %s", verdict)
	current := "不明"
	if a.CurrentSlots != nil {
		current = strconv.Itoa(*a.CurrentSlots)
	}
	switch {
	case a.SuggestedSlots == nil:
		p("  枠数: %s (推奨は出しません)", current)
	case a.CurrentSlots != nil && *a.SuggestedSlots == *a.CurrentSlots:
		p("  枠数: %s (このまま)", current)
	default:
		p("  枠数: %s → %d", current, *a.SuggestedSlots)
	}
	end := s.To
	if s.GeneratedAt.Before(end) {
		end = s.GeneratedAt
	}
	p("  もとにした期間: %s 〜 %s (状態を計測できた %s・負荷を計測できた %s・終わったジョブ %d 件)", clock(s.From), clock(end),
		formatSeconds(a.Basis.RunnerMeasured), formatSeconds(a.Basis.LoadMeasured), a.Basis.CompletedJobs)
	if a.Basis.AllBusyShare != nil && a.CurrentSlots != nil {
		p("  全部の枠 (%d) が同時に busy だった時間: %s (状態を計測できた時間の %s)", *a.CurrentSlots, formatSeconds(a.Basis.AllBusy), formatPercent(*a.Basis.AllBusyShare))
	}
	p("  理由:")
	short := false
	for _, r := range a.Reasons {
		p("    - %s", adviceReason(r, a))
		switch r {
		case jobstats.ReasonShortObservation, jobstats.ReasonShortLoad, jobstats.ReasonFewJobs, jobstats.ReasonShortAllBusyLoad:
			short = true
		}
	}
	if short {
		if s.To.Sub(s.From) < 7*24*time.Hour {
			p("  期間が短いと判断できません。7 日ほどの期間で確かめてください (pochi stats --since 7d)")
		} else {
			p("  記録が貯まってから、もう一度確かめてください")
		}
	}
	p("  pochi は枠数を自動では変えません。変えるときは、設定リポジトリの pochi.yaml の runners[].count を直します (ランナーは登録し直されます)。")
	p("  戻すときは count を元の値に戻します。変えたあとは、変えた時刻からの期間 (--from) で比べ直してください")
}

// adviceReason は推奨の理由 (jobstats.Reason*) を文にする。しきい値は jobstats の値から書く。
func adviceReason(reason string, a jobstats.Advice) string {
	b := a.Basis
	full := b.AllBusyLoad
	if full == nil {
		full = &jobstats.LoadByBusy{}
	}
	pct := func(v float64) string { return strconv.FormatFloat(math.Round(v*1000)/10, 'f', -1, 64) + "%" }
	hours := func(d time.Duration) string { return formatSeconds(d.Seconds()) }
	perHour := func(v *float64) string {
		if v == nil {
			return "未確認"
		}
		return formatBytes(*v)
	}
	workMin := "未確認"
	if b.WorkAvailMin != nil {
		workMin = formatBytes(float64(*b.WorkAvailMin))
	}
	share := "—"
	if b.AllBusyShare != nil {
		share = formatPercent(*b.AllBusyShare)
	}
	high := pct(jobstats.HighLoad)
	switch reason {
	case jobstats.ReasonSlotsUnknown:
		return "期間の枠数の記録がありません (設定の同期をしていない動かし方か、記録より前)"
	case jobstats.ReasonNoSlots:
		return "期間の枠数が 0 です"
	case jobstats.ReasonConfigChanged:
		return "期間の途中で枠数が変わり、前と後の数字が混ざっています。変えたあとの期間を --from で選んでください"
	case jobstats.ReasonShortObservation:
		return fmt.Sprintf("ランナーの状態を計測できたのが %s で、%s に足りません", formatSeconds(b.RunnerMeasured), hours(jobstats.AdviceMinObserved))
	case jobstats.ReasonNoLoad:
		return "負荷を計測できていません (負荷を取れなかった・負荷を記録しない版だった)"
	case jobstats.ReasonShortLoad:
		return fmt.Sprintf("負荷を計測できたのが %s で、%s に足りません", formatSeconds(b.LoadMeasured), hours(jobstats.AdviceMinLoad))
	case jobstats.ReasonFewJobs:
		return fmt.Sprintf("終わったジョブが %d 件で、%d 件に足りません", b.CompletedJobs, jobstats.AdviceMinJobs)
	case jobstats.ReasonShortAllBusyLoad:
		return fmt.Sprintf("全部の枠が busy だった間に負荷を計測できたのが %s で、%s に足りません", formatSeconds(full.Measured), hours(jobstats.AdviceMinAllBusyLoad))
	case jobstats.ReasonSwapPressure:
		limits := fmt.Sprintf("書き出し %s 以上・読み込み %s 以上", formatBytes(jobstats.AdvicePressureSwapOut), formatBytes(jobstats.AdvicePressureSwapIn))
		if jobstats.AdvicePressureSwapOut == jobstats.AdvicePressureSwapIn {
			limits = fmt.Sprintf("どちらも %s 以上", formatBytes(jobstats.AdvicePressureSwapOut))
		}
		return fmt.Sprintf("全部の枠が busy だった間、スワップへの書き出しが 1 時間あたり %s、読み込みが %s です (%s。メモリが足りず、書き出しと読み戻しを繰り返しています)",
			perHour(full.SwapOutPerHour), perHour(full.SwapInPerHour), limits)
	case jobstats.ReasonThermalPressure:
		return fmt.Sprintf("全部の枠が busy だった間、熱状態が serious 以上だった時間が %s です (%s 以上。macOS が性能を絞っています)",
			percentOrDash(full.ThermalSerious), pct(jobstats.AdvicePressureThermal))
	case jobstats.ReasonMemoryPressure:
		return fmt.Sprintf("全部の枠が busy だった間、メモリの使用率が %s 以上だった時間が %s で (%s 以上)、スワップへの書き出しもあります",
			high, percentOrDash(full.MemHigh), pct(jobstats.AdvicePressureMemHigh))
	case jobstats.ReasonDiskPressure:
		return fmt.Sprintf("作業先の空きが最小 %s まで減りました (%s 未満)", workMin, formatBytes(jobstats.AdvicePressureWork))
	case jobstats.ReasonAtMinimum:
		return "枠は 1 つなので、これより減らせません。ジョブの中身 (並列度・キャッシュ) か、この Mac に割り当てるジョブを見直してください"
	case jobstats.ReasonNotSaturated:
		return fmt.Sprintf("全部の枠が同時に busy だった時間は %s で、%s に届きません。増やしても処理は進みにくく、空きがあることは減らす理由にもしません",
			share, pct(jobstats.AdviceSaturatedShare))
	case jobstats.ReasonSaturated:
		return fmt.Sprintf("全部の枠が同時に busy だった時間は %s です (%s 以上)", share, pct(jobstats.AdviceSaturatedShare))
	case jobstats.ReasonHeadroom:
		return fmt.Sprintf("その間も CPU 平均 %s・%s 以上 %s、スワップへの書き出し 1 時間あたり %s、熱状態 fair 以上 %s、メモリ %s 以上 %s で余力があり、作業先の空きも最小 %s あります",
			percentOrDash(full.CPUMean), high, percentOrDash(full.CPUHigh), perHour(full.SwapOutPerHour), percentOrDash(full.ThermalElevated),
			high, percentOrDash(full.MemHigh), workMin)
	case jobstats.ReasonCPUBusy:
		return fmt.Sprintf("全部の枠が busy だった間、CPU の平均が %s・%s 以上だった時間が %s です (平均 %s 未満・%s 未満でないと増やしません)",
			percentOrDash(full.CPUMean), high, percentOrDash(full.CPUHigh), pct(jobstats.AdviceCPUMean), pct(jobstats.AdviceCPUHigh))
	case jobstats.ReasonSwapActive:
		return fmt.Sprintf("全部の枠が busy だった間、スワップへの書き出しが 1 時間あたり %s です (%s 未満でないと増やしません)",
			perHour(full.SwapOutPerHour), formatBytes(jobstats.AdviceSwapOut))
	case jobstats.ReasonSwapUnmeasured:
		return fmt.Sprintf("全部の枠が busy だった間にスワップを計測できたのが %s で、%s に足りません。計測できていないものは余力とみなしません",
			formatSeconds(full.SwapMeasured), hours(jobstats.AdvicePressureMin))
	case jobstats.ReasonThermalElevated:
		return fmt.Sprintf("全部の枠が busy だった間、熱状態が fair 以上だった時間が %s です (%s 未満でないと増やしません)",
			percentOrDash(full.ThermalElevated), pct(jobstats.AdviceThermalElevated))
	case jobstats.ReasonMemoryHigh:
		return fmt.Sprintf("全部の枠が busy だった間、メモリの使用率が %s 以上だった時間が %s です (%s 未満でないと増やしません)",
			high, percentOrDash(full.MemHigh), pct(jobstats.AdviceMemHigh))
	case jobstats.ReasonWorkUnmeasured:
		return "作業先の空きを計測できていません。計測できていないものは余力とみなしません"
	case jobstats.ReasonWorkLow:
		return fmt.Sprintf("作業先の空きが最小 %s です (%s 以上でないと増やしません)", workMin, formatBytes(jobstats.AdviceWork))
	case jobstats.ReasonQueueUnobserved:
		return "割り当てを待った時間 (キュー) は記録していません。枠がいっぱいだったことは、待ちがあったかもしれないことを示すだけです。" +
			"増やす前に、GitHub の Actions Performance Metrics で待ち時間を確かめてください"
	case jobstats.ReasonReregisters:
		return "count を変えると、ランナーが登録し直されます (増やせば新しいランナーが登録され、減らせば 1 つが登録を解除されて消えます)"
	}
	return reason
}

// renderLoad は負荷の積算を文にする。値の無いもの (分母が 0・未確認) は「—」「未確認」と書き、0 と書かない。
func renderLoad(p func(string, ...any), l jobstats.LoadSummary, span float64) {
	p("")
	p("負荷 (計測できた %s / %s)", formatSeconds(l.Measured), formatSeconds(span))
	if l.Measured == 0 {
		p("  計測できていません (エージェントが止まっていた・負荷を取れなかった・負荷を記録しない版だった)")
		return
	}
	high := strconv.Itoa(int(math.Round(jobstats.HighLoad*100))) + "%"
	p("  CPU: 平均 %s・%s 以上だった時間 %s", percentOrDash(l.CPUMean), high, percentOrDash(l.CPUHigh))
	p("  メモリ: 平均 %s・最大 %s・%s 以上だった時間 %s", percentOrDash(l.MemMean), percentOrDash(l.MemMax), high, percentOrDash(l.MemHigh))
	if l.SwapOut != nil && l.SwapOutPerHour != nil {
		used := "—"
		if l.SwapUsedMax != nil {
			used = formatBytes(float64(*l.SwapUsedMax))
		}
		in := "未確認"
		if l.SwapIn != nil && l.SwapInPerHour != nil {
			in = fmt.Sprintf("%s (1 時間あたり %s)", formatBytes(*l.SwapIn), formatBytes(*l.SwapInPerHour))
			if l.SwapInMeasured < l.SwapMeasured {
				in = fmt.Sprintf("%s (1 時間あたり %s。計測できた %s)", formatBytes(*l.SwapIn), formatBytes(*l.SwapInPerHour), formatSeconds(l.SwapInMeasured))
			}
		}
		p("  スワップ: 書き出し %s (1 時間あたり %s)・読み込み %s・使用の最大 %s (計測できた %s)",
			formatBytes(*l.SwapOut), formatBytes(*l.SwapOutPerHour), in, used, formatSeconds(l.SwapMeasured))
	} else {
		p("  スワップ: 未確認 (計測できていません)")
	}
	p("  熱状態: fair 以上だった時間 %s (serious 以上 %s)", percentOrDash(l.ThermalElevated), percentOrDash(l.ThermalSerious))
	if l.WorkAvailMin != nil {
		p("  作業先の空き: 最小 %s (計測できた %s)", formatBytes(float64(*l.WorkAvailMin)), formatSeconds(l.WorkMeasured))
	} else {
		p("  作業先の空き: 未確認 (計測できていません)")
	}
	if len(l.ByBusy) == 0 {
		return
	}
	p("  同時に busy だった数ごと (負荷を計測できた時間・CPU・メモリ・1 時間あたりのスワップの書き出しと読み込み・熱状態 fair 以上):")
	rate := func(v *float64) string {
		if v == nil {
			return "未確認"
		}
		return formatBytes(*v) + "/時"
	}
	for _, b := range l.ByBusy {
		p("    %d 台  %s  CPU 平均 %s・%s 以上 %s  メモリ 最大 %s・%s 以上 %s  書き出し %s・読み込み %s  fair 以上 %s",
			b.Busy, formatSeconds(b.Measured), percentOrDash(b.CPUMean), high, percentOrDash(b.CPUHigh),
			percentOrDash(b.MemMax), high, percentOrDash(b.MemHigh), rate(b.SwapOutPerHour), rate(b.SwapInPerHour), percentOrDash(b.ThermalElevated))
	}
}

// statsNote は、集計の注意 (jobstats.Note*) を文にする。
func statsNote(note string, s jobstats.Summary, clock func(time.Time) string) string {
	switch note {
	case jobstats.NoteNoRecords:
		return "記録がありません (エージェントが記録を始める前か、記録の置き場を開けていません)"
	case jobstats.NoteBeforeRecords:
		return fmt.Sprintf("期間の始まりが記録より前です。記録があるのは %s 以降です (記録は 92 日、多ければ 16 MiB まで残ります)", clock(*s.RecordsFrom))
	case jobstats.NoteNoMeasurement:
		return "この期間はランナーの状態を計測できていません (エージェントが止まっていた・記録より前)。稼働率は出せません"
	case jobstats.NotePartialMeasurement:
		return fmt.Sprintf("期間のうち %s は計測できていません (エージェントの停止・スリープ・記録より前)。稼働率は計測できた間だけのものです", formatSeconds(s.Runners.Unmeasured))
	case jobstats.NoteNoConnectedRunner:
		return "計測できた間、GitHub に接続していた (idle か busy の) ランナーがありません。稼働率は出せません"
	case jobstats.NoteNoJobs:
		return "この期間に終わったジョブはありません (ジョブが無かったか、このマシンに割り当てられなかった)"
	case jobstats.NoteFewSamples:
		return "実行時間の標本が 20 件未満です。5 件未満は範囲だけ、20 件未満は p90 を出しません"
	case jobstats.NoteEndUnknown:
		return "終わった時刻が分からないジョブは、終わったジョブの件数と実行時間に入れていません"
	case jobstats.NoteConfigChanged:
		return "期間の途中で構成が変わりました。比べるときは、変化の前と後で期間を分けてください (--from・--to)"
	case jobstats.NoteNoLoad:
		return "ランナーの状態を計測できた間に、負荷を計測できていません (負荷を取れなかった・負荷を記録しない版だった)。負荷の数字は出せません"
	case jobstats.NotePartialLoad:
		return fmt.Sprintf("ランナーの状態を計測できた間のうち %s は、負荷を計測できていません (負荷を取れなかった・負荷を記録しない版だった)。負荷の数字は計測できた間だけのものです",
			formatSeconds(max(s.Runners.Measured-s.Load.Measured, 0)))
	}
	return note
}

// formatSeconds は秒数を「1 時間 2 分」「3 分 4 秒」「5 秒」の形にする (上の 2 つの単位まで)。
func formatSeconds(secs float64) string {
	total := int64(math.Round(secs))
	days, hours, mins, s := total/86400, total%86400/3600, total%3600/60, total%60
	switch {
	case days > 0:
		return fmt.Sprintf("%d 日 %d 時間", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d 時間 %d 分", hours, mins)
	case mins > 0:
		return fmt.Sprintf("%d 分 %d 秒", mins, s)
	}
	return fmt.Sprintf("%d 秒", s)
}

// formatPercent は 0〜1 の割合を「35.2%」の形にする。
func formatPercent(v float64) string {
	return strconv.FormatFloat(math.Round(v*1000)/10, 'f', 1, 64) + "%"
}

// percentOrDash は割合を formatPercent で書く。値が無ければ「—」。
func percentOrDash(v *float64) string {
	if v == nil {
		return "—"
	}
	return formatPercent(*v)
}

// formatBytes はバイト数を「1.5 GiB」「512.0 MiB」「0 B」の形にする (1024 の累乗)。
func formatBytes(v float64) string {
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	if v < 1024 {
		return fmt.Sprintf("%d B", int64(math.Round(v)))
	}
	unit := ""
	for _, u := range units {
		v /= 1024
		unit = u
		if v < 1024 {
			break
		}
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + unit
}

// shortRevision は設定のリビジョンを 7 文字に縮める。
func shortRevision(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	if rev == "" {
		return "不明"
	}
	return rev
}

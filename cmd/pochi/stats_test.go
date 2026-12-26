package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobstats"
)

var statsNow = time.Date(2026, 12, 16, 9, 53, 0, 0, time.UTC)

func fp(v float64) *float64 { return &v }
func up(v uint64) *uint64   { return &v }

// sampleSummary は、24 時間の集計の例 (2 枠で、途中で 3 枠に増やした)。
func sampleSummary() jobstats.Summary {
	from := time.Date(2026, 12, 15, 9, 50, 0, 0, time.UTC)
	records := from.Add(-48 * time.Hour)
	s := jobstats.Summary{
		From: from, To: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), GeneratedAt: statsNow, RecordsFrom: &records,
		Jobs: jobstats.Jobs{Completed: 42, PerHour: fp(1.75), Success: 38, Failure: 3, Cancelled: 1, Retried: 2, StartedBefore: 1, RunningAtEnd: 1, EndUnknown: 1},
		Duration: jobstats.Distribution{N: 42, FromAPI: 40, FromHook: 2,
			Min: fp(12), Median: fp(184), P90: fp(550), Max: fp(902)},
		Runners: jobstats.Usage{
			Span: 86580, Measured: 85980, Unmeasured: 600, Idle: 120000, Busy: 51960, Offline: 0, Unknown: 60,
			Utilization: fp(0.3022), Concurrency: []float64{51588, 25794, 8598},
			PerRunner: []jobstats.RunnerUsage{
				{Name: "mac-mini-1-1", Idle: 51600, Busy: 34380, Utilization: fp(0.3998)},
				{Name: "mac-mini-1-2", Idle: 68400, Busy: 17580, Unknown: 60, Utilization: fp(0.2045)},
			},
		},
		Load: jobstats.LoadSummary{
			Measured: 85380, Unmeasured: 1200,
			LoadFigures: jobstats.LoadFigures{CPUMean: fp(0.352), CPUHigh: fp(0.021), MemMean: fp(0.61), MemMax: fp(0.883), MemHigh: fp(0),
				SwapOut: fp(1.5 * (1 << 30)), SwapOutPerHour: fp(64 * (1 << 20)), SwapIn: fp(768 * (1 << 20)), SwapInPerHour: fp(32 * (1 << 20)), ThermalElevated: fp(0.01), ThermalSerious: fp(0)},
			SwapMeasured: 85380, SwapInMeasured: 85380, SwapUsedMax: up(2 << 30), WorkMeasured: 85380, WorkAvailMin: up(120 << 30),
			ByBusy: []jobstats.LoadByBusy{
				{Busy: 0, Measured: 51300, SwapMeasured: 51300, SwapInMeasured: 51300, LoadFigures: jobstats.LoadFigures{CPUMean: fp(0.12), CPUHigh: fp(0), MemMean: fp(0.5), MemMax: fp(0.55), MemHigh: fp(0),
					SwapOut: fp(0), SwapOutPerHour: fp(0), SwapIn: fp(0), SwapInPerHour: fp(0), ThermalElevated: fp(0), ThermalSerious: fp(0)}},
				{Busy: 1, Measured: 25620, SwapMeasured: 25620, LoadFigures: jobstats.LoadFigures{CPUMean: fp(0.55), CPUHigh: fp(0.01), MemMean: fp(0.7), MemMax: fp(0.8), MemHigh: fp(0),
					SwapOut: fp(0), SwapOutPerHour: fp(0), ThermalElevated: fp(0.005), ThermalSerious: fp(0)}},
				{Busy: 2, Measured: 8460, LoadFigures: jobstats.LoadFigures{CPUMean: fp(0.93), CPUHigh: fp(0.18), MemMean: fp(0.8), MemMax: fp(0.883), MemHigh: fp(0),
					ThermalElevated: fp(0.05), ThermalSerious: fp(0)}},
			},
		},
		Config: jobstats.Config{
			AtStart: &jobstats.ConfigState{At: from.Add(-time.Hour), Revision: strings.Repeat("a", 40), Slots: 2},
			Changes: []jobstats.ConfigState{{At: time.Date(2026, 12, 15, 18, 20, 0, 0, time.UTC), Revision: strings.Repeat("b", 40), Slots: 3}},
			Mixed:   true,
		},
		Notes: []string{jobstats.NotePartialMeasurement, jobstats.NoteEndUnknown, jobstats.NoteConfigChanged, jobstats.NotePartialLoad},
	}
	s.Advice = jobstats.Advise(s)
	return s
}

// fakeStatsAgent は集計を返すエージェントの代わり。受けた問い合わせを覚える。
type fakeStatsAgent struct {
	srv     *httptest.Server
	queries []string
}

func newFakeStatsAgent(t *testing.T, status int, body any) *fakeStatsAgent {
	t.Helper()
	f := &fakeStatsAgent{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.queries = append(f.queries, r.URL.RawQuery)
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func runStatsWith(t *testing.T, url string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	deps := statsDeps{url: url, now: func() time.Time { return statsNow }, loc: time.UTC}
	code = statsMain(context.Background(), deps, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestStatsText(t *testing.T) {
	agent := newFakeStatsAgent(t, http.StatusOK, sampleSummary())
	code, out, errOut := runStatsWith(t, agent.srv.URL)
	if code != exitOK {
		t.Fatalf("code = %d: %s", code, errOut)
	}
	want := `期間: 2026-12-15 09:50 〜 2026-12-16 10:00 (1 日 0 時間。10 分単位)
  期間はまだ終わっていません。2026-12-16 09:53 までの集計です

ジョブ (終わった時刻の期間に数える)
  終わったジョブ: 42 件 (1 時間あたり 1.75 件)
    成功 38・失敗 3・キャンセル 1・その他 0・結果不明 0
    うち再試行 (2 回目以降の試行) 2 件・期間より前に始まったもの 1 件
  期間の終わりに実行中: 1 件
  終わった時刻が分からない: 1 件 (終了の hook が届かず、次のジョブか OS の再起動で終わったと分かったもの)

実行時間 (標本 42 件: GitHub の記録 40・hook の時刻 2。測れなかったもの 0)
  最小 12 秒・中央値 3 分 4 秒・p90 9 分 10 秒・最大 15 分 2 秒

ランナーの稼働 (状態を計測できた 23 時間 53 分 / 1 日 0 時間)
  稼働率: 30.2% (busy 14 時間 26 分 / idle と busy の合計 1 日 23 時間)
  分母に入れないもの: 未接続 (offline) 0 秒・状態不明 1 分 0 秒
  同時に busy だった数 (計測できた時間に占める割合): 0 台 60.0%・1 台 30.0%・2 台 10.0%
  ランナーごと:
    mac-mini-1-1  稼働率 40.0%  busy 9 時間 33 分・idle 14 時間 20 分・offline 0 秒・不明 0 秒
    mac-mini-1-2  稼働率 20.5%  busy 4 時間 53 分・idle 19 時間 0 分・offline 0 秒・不明 1 分 0 秒

負荷 (計測できた 23 時間 43 分 / 1 日 0 時間)
  CPU: 平均 35.2%・90% 以上だった時間 2.1%
  メモリ: 平均 61.0%・最大 88.3%・90% 以上だった時間 0.0%
  スワップ: 書き出し 1.5 GiB (1 時間あたり 64.0 MiB)・読み込み 768.0 MiB (1 時間あたり 32.0 MiB)・使用の最大 2.0 GiB (計測できた 23 時間 43 分)
  熱状態: fair 以上だった時間 1.0% (serious 以上 0.0%)
  作業先の空き: 最小 120.0 GiB (計測できた 23 時間 43 分)
  同時に busy だった数ごと (負荷を計測できた時間・CPU・メモリ・1 時間あたりのスワップの書き出しと読み込み・熱状態 fair 以上):
    0 台  14 時間 15 分  CPU 平均 12.0%・90% 以上 0.0%  メモリ 最大 55.0%・90% 以上 0.0%  書き出し 0 B/時・読み込み 0 B/時  fair 以上 0.0%
    1 台  7 時間 7 分  CPU 平均 55.0%・90% 以上 1.0%  メモリ 最大 80.0%・90% 以上 0.0%  書き出し 0 B/時・読み込み 未確認  fair 以上 0.5%
    2 台  2 時間 21 分  CPU 平均 93.0%・90% 以上 18.0%  メモリ 最大 88.3%・90% 以上 0.0%  書き出し 未確認・読み込み 未確認  fair 以上 5.0%

構成 (設定のリビジョンと枠数 = runners[].count の合計)
  期間の始まり: 枠 2 (リビジョン aaaaaaa)
  2026-12-15 18:20 から 枠 3 (リビジョン bbbbbbb)

読むときの注意
  - 期間のうち 10 分 0 秒 は計測できていません (エージェントの停止・スリープ・記録より前)。稼働率は計測できた間だけのものです
  - 終わった時刻が分からないジョブは、終わったジョブの件数と実行時間に入れていません
  - 期間の途中で構成が変わりました。比べるときは、変化の前と後で期間を分けてください (--from・--to)
  - ランナーの状態を計測できた間のうち 10 分 0 秒 は、負荷を計測できていません (負荷を取れなかった・負荷を記録しない版だった)。負荷の数字は計測できた間だけのものです
  - 割り当てを待った時間 (キュー) は記録していません。GitHub で確かめる手順は docs/guide/stats.md にあります

推奨 (参考)
  判断: 保留 — 判断の材料が足りません
  枠数: 3 (推奨は出しません)
  もとにした期間: 2026-12-15 09:50 〜 2026-12-16 09:53 (状態を計測できた 23 時間 53 分・負荷を計測できた 23 時間 43 分・終わったジョブ 42 件)
  理由:
    - 期間の途中で枠数が変わり、前と後の数字が混ざっています。変えたあとの期間を --from で選んでください
  pochi は枠数を自動では変えません。変えるときは、設定リポジトリの pochi.yaml の runners[].count を直します (ランナーは登録し直されます)。
  戻すときは count を元の値に戻します。変えたあとは、変えた時刻からの期間 (--from) で比べ直してください
`
	if out != want {
		t.Errorf("出力:\n%s\nwant:\n%s", out, want)
	}
	if len(agent.queries) != 1 || agent.queries[0] != "from=2026-12-15T09%3A53%3A00Z&to=2026-12-16T09%3A53%3A00Z" {
		t.Errorf("問い合わせ = %q (既定は 24 時間)", agent.queries)
	}
}

// 標本が少ない・計測できていないときは、値を出さずに理由を書く (0 % や 0 秒と書かない)。
func TestStatsTextWithoutValues(t *testing.T) {
	s := jobstats.Summary{
		From: statsNow.Add(-time.Hour).Truncate(10 * time.Minute), To: statsNow.Truncate(10 * time.Minute), GeneratedAt: statsNow,
		Jobs:     jobstats.Jobs{Completed: 3, PerHour: fp(3), Unknown: 3},
		Duration: jobstats.Distribution{N: 3, FromHook: 3, Min: fp(5), Max: fp(70)},
		Runners:  jobstats.Usage{Span: 3600, Unmeasured: 3600, Concurrency: []float64{}, PerRunner: []jobstats.RunnerUsage{}},
		Config:   jobstats.Config{Changes: []jobstats.ConfigState{}},
		Notes:    []string{jobstats.NoteNoRecords, jobstats.NoteNoMeasurement, jobstats.NoteFewSamples},
	}
	agent := newFakeStatsAgent(t, http.StatusOK, s)
	code, out, errOut := runStatsWith(t, agent.srv.URL, "--since", "1h")
	if code != exitOK {
		t.Fatalf("code = %d: %s", code, errOut)
	}
	for _, want := range []string{
		"範囲 5 秒 〜 1 分 10 秒 (5 件未満なので中央値は出しません)",
		"稼働率: — (接続していたランナーを計測できていません)",
		"記録がありません (設定の同期をしていない動かし方か、記録より前)",
		"この期間はランナーの状態を計測できていません",
		"実行時間の標本が 20 件未満です",
		"負荷 (計測できた 0 秒 / 1 時間 0 分)\n  計測できていません",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("出力に %q が無い:\n%s", want, out)
		}
	}
	if strings.Contains(out, "0.0%") || strings.Contains(out, "同時に busy") {
		t.Errorf("計測できていない値を 0 と書いた:\n%s", out)
	}
}

func TestStatsJSON(t *testing.T) {
	agent := newFakeStatsAgent(t, http.StatusOK, sampleSummary())
	code, out, _ := runStatsWith(t, agent.srv.URL, "--json", "--from", "2026-12-15", "--to", "2026-12-16T09:00")
	if code != exitOK {
		t.Fatalf("code = %d", code)
	}
	var s jobstats.Summary
	if err := json.Unmarshal([]byte(out), &s); err != nil || s.Jobs.Completed != 42 {
		t.Errorf("出力を集計として読めない: %v\n%s", err, out)
	}
	if agent.queries[0] != "from=2026-12-15T00%3A00%3A00Z&to=2026-12-16T09%3A00%3A00Z" {
		t.Errorf("問い合わせ = %q", agent.queries)
	}
}

func TestStatsPeriod(t *testing.T) {
	tokyo := time.FixedZone("JST", 9*3600)
	tests := []struct {
		since, from, to  string
		wantFrom, wantTo time.Time
		wantErr          string
	}{
		{wantFrom: statsNow.Add(-24 * time.Hour), wantTo: statsNow},
		{since: "90m", wantFrom: statsNow.Add(-90 * time.Minute), wantTo: statsNow},
		{since: "7d", wantFrom: statsNow.Add(-7 * 24 * time.Hour), wantTo: statsNow},
		{since: "92d", wantFrom: statsNow.Add(-92 * 24 * time.Hour), wantTo: statsNow},
		{from: "2026-12-15", wantFrom: time.Date(2026, 12, 15, 0, 0, 0, 0, tokyo), wantTo: statsNow},
		{from: "2026-12-15 09:00", to: "2026-12-15T18:30", wantFrom: time.Date(2026, 12, 15, 9, 0, 0, 0, tokyo), wantTo: time.Date(2026, 12, 15, 18, 30, 0, 0, tokyo)},
		{from: "2026-12-15T09:00:00Z", wantFrom: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), wantTo: statsNow},
		{since: "93d", wantErr: "92 日まで"},
		{since: "0s", wantErr: "0 より長く"},
		{since: "-1h", wantErr: "0 より長く"},
		{since: "xd", wantErr: "0 より長く"},
		{since: "1h", from: "2026-12-15", wantErr: "一緒に使えません"},
		{to: "2026-12-15", wantErr: "--from と一緒に"},
		{from: "yesterday", wantErr: "--from yesterday"},
		{from: "2026-12-15", to: "noon", wantErr: "--to noon"},
		{from: "2026-12-16T10:00:00Z", wantErr: "始まりが終わりより前"},
		{from: "2026-09-01", wantErr: "92 日まで"},
	}
	for _, tt := range tests {
		from, to, err := statsPeriod(statsNow, tokyo, tt.since, tt.from, tt.to)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("(%q, %q, %q): err = %v, want %q", tt.since, tt.from, tt.to, err, tt.wantErr)
			}
			continue
		}
		if err != nil || !from.Equal(tt.wantFrom) || !to.Equal(tt.wantTo) {
			t.Errorf("(%q, %q, %q) = %v, %v, %v", tt.since, tt.from, tt.to, from, to, err)
		}
	}
}

func TestStatsErrors(t *testing.T) {
	// 引数の誤りは、問い合わせずに使い方を出す
	agent := newFakeStatsAgent(t, http.StatusOK, sampleSummary())
	for _, args := range [][]string{{"extra"}, {"--since", "soon"}, {"--unknown"}} {
		code, _, errOut := runStatsWith(t, agent.srv.URL, args...)
		if code != exitUsage || !strings.Contains(errOut, "使い方:") {
			t.Errorf("%q: code = %d, stderr = %q", args, code, errOut)
		}
	}
	if len(agent.queries) != 0 {
		t.Errorf("引数の誤りで問い合わせた: %q", agent.queries)
	}
	if code, out, _ := runStatsWith(t, agent.srv.URL, "--help"); code != exitOK || !strings.Contains(out, "pochi stats [--since") {
		t.Errorf("--help: code = %d", code)
	}

	// エージェントが誤りを返した
	broken := newFakeStatsAgent(t, http.StatusInternalServerError, "internal error")
	if code, _, errOut := runStatsWith(t, broken.srv.URL); code != exitError || !strings.Contains(errOut, "500") {
		t.Errorf("500: code = %d, stderr = %q", code, errOut)
	}
	garbled := newFakeStatsAgent(t, http.StatusOK, "not a summary")
	if code, _, errOut := runStatsWith(t, garbled.srv.URL); code != exitError || !strings.Contains(errOut, "読めません") {
		t.Errorf("壊れた本文: code = %d, stderr = %q", code, errOut)
	}

	// エージェントが動いていない
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	if code, _, errOut := runStatsWith(t, "http://"+addr+"/v1/agent/stats"); code != exitError || !strings.Contains(errOut, "pochi service status") {
		t.Errorf("届かない: code = %d, stderr = %q", code, errOut)
	}
}

func TestFormatSeconds(t *testing.T) {
	for secs, want := range map[float64]string{
		0: "0 秒", 0.4: "0 秒", 59.6: "1 分 0 秒", 184: "3 分 4 秒", 3600: "1 時間 0 分", 86399: "23 時間 59 分", 90061: "1 日 1 時間",
	} {
		if got := formatSeconds(secs); got != want {
			t.Errorf("formatSeconds(%v) = %q, want %q", secs, got, want)
		}
	}
}

func TestFormatBytes(t *testing.T) {
	for v, want := range map[float64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536 << 10: "1.5 MiB", 64 << 20: "64.0 MiB", 120 << 30: "120.0 GiB", 3 << 40: "3.0 TiB",
	} {
		if got := formatBytes(v); got != want {
			t.Errorf("formatBytes(%v) = %q, want %q", v, got, want)
		}
	}
}

// adviceSummary は、2 枠で 24 時間ずっと計測でき、全部の枠が busy だった時間が半分の集計。change で負荷を変える。
func adviceSummary(change func(s *jobstats.Summary)) jobstats.Summary {
	from := time.Date(2026, 12, 15, 9, 50, 0, 0, time.UTC)
	s := jobstats.Summary{
		From: from, To: from.Add(24 * time.Hour), GeneratedAt: from.Add(24 * time.Hour),
		Jobs:    jobstats.Jobs{Completed: 120},
		Runners: jobstats.Usage{Span: 86400, Measured: 86400, Concurrency: []float64{21600, 21600, 43200}},
		Load: jobstats.LoadSummary{Measured: 86400, WorkMeasured: 86400, WorkAvailMin: up(80 << 30),
			ByBusy: []jobstats.LoadByBusy{{Busy: 2, Measured: 43200, SwapMeasured: 43200, SwapInMeasured: 43200, LoadFigures: jobstats.LoadFigures{
				CPUMean: fp(0.45), CPUHigh: fp(0.03), MemMean: fp(0.6), MemMax: fp(0.8), MemHigh: fp(0.02),
				SwapOut: fp(0), SwapOutPerHour: fp(0), SwapIn: fp(0), SwapInPerHour: fp(0), ThermalElevated: fp(0.01), ThermalSerious: fp(0)}}}},
		Config: jobstats.Config{AtStart: &jobstats.ConfigState{At: from.Add(-time.Hour), Revision: "abc", Slots: 2}, Changes: []jobstats.ConfigState{}},
		Notes:  []string{},
	}
	change(&s)
	s.Advice = jobstats.Advise(s)
	return s
}

// TestStatsAdviceText は、推奨の判断ごとの文を確かめる。どの判断でも、自動では変えないことと、変え方・戻し方を書く。
func TestStatsAdviceText(t *testing.T) {
	tests := []struct {
		name    string
		summary jobstats.Summary
		since   string
		want    []string
		absent  []string
	}{
		{"増枠", adviceSummary(func(*jobstats.Summary) {}), "", []string{
			"  判断: 増枠 — 1 枠増やすと、処理が進む見込みがあります\n  枠数: 2 → 3\n",
			"  全部の枠 (2) が同時に busy だった時間: 12 時間 0 分 (状態を計測できた時間の 50.0%)",
			"    - 全部の枠が同時に busy だった時間は 50.0% です (50% 以上)",
			"    - その間も CPU 平均 45.0%・90% 以上 3.0%、スワップへの書き出し 1 時間あたり 0 B、熱状態 fair 以上 1.0%、メモリ 90% 以上 2.0% で余力があり、作業先の空きも最小 80.0 GiB あります",
			"GitHub の Actions Performance Metrics で待ち時間を確かめてください",
			"    - count を変えると、ランナーが登録し直されます",
		}, []string{"--since 7d"}},
		{"減枠", adviceSummary(func(s *jobstats.Summary) {
			s.Load.ByBusy[0].SwapOutPerHour, s.Load.ByBusy[0].SwapInPerHour = fp(40<<30), fp(36<<30)
		}), "", []string{
			"  判断: 減枠 — 1 枠減らすことを勧めます\n  枠数: 2 → 1\n",
			"    - 全部の枠が busy だった間、スワップへの書き出しが 1 時間あたり 40.0 GiB、読み込みが 36.0 GiB です (どちらも 32.0 GiB 以上。メモリが足りず、書き出しと読み戻しを繰り返しています)",
		}, []string{"Actions Performance Metrics"}},
		{"枠が 1 つで逼迫", adviceSummary(func(s *jobstats.Summary) {
			s.Config.AtStart.Slots = 1
			s.Runners.Concurrency = []float64{43200, 43200}
			s.Load.ByBusy[0].Busy = 1
			s.Load.WorkAvailMin = up(5 << 30)
		}), "", []string{
			"  判断: 維持 — いまの枠数のままにします\n  枠数: 1 (このまま)\n",
			"    - 作業先の空きが最小 5.0 GiB まで減りました (10.0 GiB 未満)",
			"    - 枠は 1 つなので、これより減らせません",
		}, nil},
		{"維持 (枠がいっぱいでない)", adviceSummary(func(s *jobstats.Summary) { s.Runners.Concurrency = []float64{60000, 20000, 6400} }), "", []string{
			"  判断: 維持 — いまの枠数のままにします\n  枠数: 2 (このまま)\n",
			"    - 全部の枠が同時に busy だった時間は 7.4% で、50% に届きません。増やしても処理は進みにくく、空きがあることは減らす理由にもしません",
		}, nil},
		{"維持 (余力を確かめられない)", adviceSummary(func(s *jobstats.Summary) {
			s.Load.ByBusy[0].CPUMean = fp(0.75)
			s.Load.ByBusy[0].SwapMeasured, s.Load.ByBusy[0].SwapOut, s.Load.ByBusy[0].SwapOutPerHour = 0, nil, nil
			s.Load.WorkAvailMin = nil
		}), "", []string{
			"    - 全部の枠が busy だった間、CPU の平均が 75.0%・90% 以上だった時間が 3.0% です (平均 60% 未満・10% 未満でないと増やしません)",
			"    - 全部の枠が busy だった間にスワップを計測できたのが 0 秒 で、30 分 0 秒 に足りません。計測できていないものは余力とみなしません",
			"    - 作業先の空きを計測できていません。計測できていないものは余力とみなしません",
		}, nil},
		{"保留 (始めたばかり)", adviceSummary(func(s *jobstats.Summary) {
			s.To = s.From.Add(3 * time.Hour)
			s.Jobs.Completed, s.Runners.Measured, s.Load.Measured = 4, 3*3600, 2*3600
			s.Runners.Concurrency = []float64{3600, 3600, 3600}
		}), "3h", []string{
			"  判断: 保留 — 判断の材料が足りません\n  枠数: 2 (推奨は出しません)\n",
			"    - ランナーの状態を計測できたのが 3 時間 0 分 で、6 時間 0 分 に足りません",
			"    - 負荷を計測できたのが 2 時間 0 分 で、6 時間 0 分 に足りません",
			"    - 終わったジョブが 4 件で、20 件に足りません",
			"  全部の枠 (2) が同時に busy だった時間: 1 時間 0 分 (状態を計測できた時間の 33.3%)",
			"  期間が短いと判断できません。7 日ほどの期間で確かめてください (pochi stats --since 7d)",
		}, nil},
		{"保留 (枠数が分からない)", adviceSummary(func(s *jobstats.Summary) { s.Config.AtStart = nil }), "", []string{
			"  枠数: 不明 (推奨は出しません)",
			"    - 期間の枠数の記録がありません",
		}, []string{"全部の枠 (", "--since 7d"}},
		{"エージェントが推奨を返さない (古い版)", jobstats.Summary{Notes: []string{}}, "", []string{
			"推奨 (参考)\n  エージェントが推奨を返しません (推奨を知らない古い版です)\n",
		}, []string{"枠数:"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := newFakeStatsAgent(t, http.StatusOK, tt.summary)
			args := []string{}
			if tt.since != "" {
				args = append(args, "--since", tt.since)
			}
			code, out, errOut := runStatsWith(t, agent.srv.URL, args...)
			if code != exitOK {
				t.Fatalf("code = %d: %s", code, errOut)
			}
			advice := out[strings.Index(out, "推奨 (参考)"):]
			for _, want := range tt.want {
				if !strings.Contains(advice, want) {
					t.Errorf("推奨に %q が無い:\n%s", want, advice)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(advice, absent) {
					t.Errorf("推奨に %q がある:\n%s", absent, advice)
				}
			}
			if tt.summary.Advice.Verdict != "" && !strings.Contains(advice, "pochi は枠数を自動では変えません。変えるときは、設定リポジトリの pochi.yaml の runners[].count を直します") {
				t.Errorf("自動では変えないことを書いていない:\n%s", advice)
			}
		})
	}
}

package server

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// `pochi stats` が読む集計 (docs/decisions/0052)。期間を確かめてから集計を求め、その値を JSON で返す。
func TestStats(t *testing.T) {
	type asked struct{ from, to time.Time }
	var got []asked
	r := start(t, Options{Stats: func(from, to time.Time) (any, error) {
		got = append(got, asked{from, to})
		return map[string]int{"completed": 3}, nil
	}})
	q := url.Values{"from": {"2026-12-15T00:00:00Z"}, "to": {"2026-12-16T09:00:00+09:00"}}
	resp, body := r.get(StatsPath+"?"+q.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %q", resp.StatusCode, body)
	}
	if body != `{"completed":3}`+"\n" {
		t.Errorf("本文 = %q", body)
	}
	if resp.Header.Get("Content-Type") != "application/json; charset=utf-8" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("ヘッダー = %v", resp.Header)
	}
	want := asked{time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)}
	if len(got) != 1 || !got[0].from.Equal(want.from) || !got[0].to.Equal(want.to) {
		t.Errorf("集計を求めた期間 = %v", got)
	}

	// 期間の書き方の誤りは、集計を求めずに 400
	got = nil
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, query := range []url.Values{
		{},
		{"from": {"2026-12-15T00:00:00Z"}},
		{"to": {"2026-12-15T00:00:00Z"}},
		{"from": {"yesterday"}, "to": {"2026-12-15T00:00:00Z"}},
		{"from": {"2026-12-15T00:00:00Z"}, "to": {"2026-12-15T00:00:00Z"}},
		{"from": {"2026-12-16T00:00:00Z"}, "to": {"2026-12-15T00:00:00Z"}},
		{"from": {base.Format(time.RFC3339)}, "to": {base.Add(MaxStatsSpan + time.Second).Format(time.RFC3339)}},
	} {
		if resp, _ := r.get(StatsPath+"?"+query.Encode(), nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET ?%s = %d", query.Encode(), resp.StatusCode)
		}
	}
	if len(got) != 0 {
		t.Errorf("誤った問い合わせで集計を求めた: %v", got)
	}
	// 境界: ちょうど上限の長さなら答える
	limit := url.Values{"from": {base.Format(time.RFC3339)}, "to": {base.Add(MaxStatsSpan).Format(time.RFC3339)}}
	if resp, _ := r.get(StatsPath+"?"+limit.Encode(), nil); resp.StatusCode != http.StatusOK {
		t.Errorf("上限ちょうど = %d", resp.StatusCode)
	}

	// 自分のアドレス宛てでないものは、ほかの経路と同じく断る
	if resp, _ := r.get(StatsPath+"?"+q.Encode(), map[string]string{"Host": "evil.example"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("ほかの Host = %d", resp.StatusCode)
	}
}

// 集計できなかったときは 500 にし、理由はログにだけ出す。
func TestStatsError(t *testing.T) {
	var logs []string
	r := start(t, Options{
		Stats: func(from, to time.Time) (any, error) {
			return nil, errors.New("記録を読めない: /var/pochi/home/stats")
		},
		Logf: func(format string, args ...any) { logs = append(logs, format) },
	})
	q := url.Values{"from": {"2026-12-15T00:00:00Z"}, "to": {"2026-12-16T00:00:00Z"}}
	resp, body := r.get(StatsPath+"?"+q.Encode(), nil)
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(body, "/var/pochi") {
		t.Errorf("GET = %d %q", resp.StatusCode, body)
	}
	if len(logs) == 0 {
		t.Error("ログに出していない")
	}
}

// 集計を渡さない動かし方 (記録していない・古い版) では 404。pochi stats はこれを「記録していない」と読む。
func TestStatsWithoutSource(t *testing.T) {
	r := start(t, Options{})
	q := url.Values{"from": {"2026-12-15T00:00:00Z"}, "to": {"2026-12-16T00:00:00Z"}}
	if resp, _ := r.get(StatsPath+"?"+q.Encode(), nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

// 集計は、この Mac の中の pochi stats のためのもので、別の端末には見せない。
func TestLANDoesNotServeStats(t *testing.T) {
	f := startLAN(t, Options{Stats: func(from, to time.Time) (any, error) { return map[string]int{"completed": 3}, nil }})
	cookie := map[string]string{"Cookie": f.cookie()}
	q := url.Values{"from": {"2026-12-15T00:00:00Z"}, "to": {"2026-12-16T00:00:00Z"}}
	if resp, body := f.get(StatsPath+"?"+q.Encode(), cookie); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "completed") {
		t.Errorf("Cookie あり: GET %s = %d %q", StatsPath, resp.StatusCode, body)
	}
}

package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// MaxStatsSpan は、StatsPath で 1 回に集計できる期間の長さの上限。記録を保持する 92 日に、端を 10 分の区切りへ広げるぶんを足した長さ
// (docs/decisions/0052)。
const MaxStatsSpan = 93 * 24 * time.Hour

// serveStats は、クエリの from と to (RFC 3339) の期間の集計を返す。どちらも要る。
// 集計の中身はエージェントの配線が決めるもので、ここは期間の書き方だけを確かめる。
func (s *Server) serveStats(w http.ResponseWriter, r *http.Request) {
	if s.stats == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	from, errFrom := time.Parse(time.RFC3339, q.Get("from"))
	to, errTo := time.Parse(time.RFC3339, q.Get("to"))
	if errFrom != nil || errTo != nil || !from.Before(to) || to.Sub(from) > MaxStatsSpan {
		http.Error(w, "bad request: from と to を RFC 3339 で、from < to、93 日以内で渡してください", http.StatusBadRequest)
		return
	}
	body, err := s.stats(from, to)
	if err != nil {
		s.logf("server: 集計できない: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	data, err := json.Marshal(body)
	if err != nil {
		s.logf("server: 集計を JSON にできない: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setWriteDeadline(w, s.writeTimeout)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)+1))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(append(data, '\n'))
}

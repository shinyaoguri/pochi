package discord

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// 競合を待ち時間に頼らず再現する。2 台が読み終えた後で書く順を指定し、
// 送信済みの要求は deliver を呼んだ時点で届くものとする。
// HTTP の境界を通すのは判断に使う値だけ。実際の API の JSON の変換は扱わない。
type scenario struct {
	t               *testing.T
	now             time.Time
	github, discord http.Handler
	run             attempt
	posts           []message
	canRead         bool
}

func newScenario(t *testing.T) *scenario {
	s := &scenario{t: t, now: time.Unix(1000, 0), canRead: true, run: attempt{Run: target.Run, Number: 1}}
	s.github = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(s.run)
	})
	// 履歴が空のときと権限不足を見分けるための、スレッド冒頭の案内。
	guide := message{ID: "1", Thread: target.Thread, Author: "admin"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /messages", func(w http.ResponseWriter, r *http.Request) {
		history := []message{}
		if s.canRead {
			history = append(append(history, s.posts...), guide)
		}
		json.NewEncoder(w).Encode(history)
	})
	// 期限は模擬試験用。Discord の仕様は「直近数分」で、具体的な長さは決めていない。
	type receipt struct {
		index int
		at    time.Time
	}
	seen := map[string]receipt{}
	mux.HandleFunc("POST /messages", func(w http.ResponseWriter, r *http.Request) {
		var req creation
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if hit, ok := seen[req.Nonce]; ok && req.EnforceNonce && req.Nonce != "" && s.now.Sub(hit.at) < time.Minute {
			json.NewEncoder(w).Encode(s.posts[hit.index])
			return
		}
		p := message{ID: strconv.Itoa(2 + len(s.posts)), Author: target.Bot, Thread: target.Thread, Mark: req.Mark}
		seen[req.Nonce] = receipt{len(s.posts), s.now}
		s.posts = append(s.posts, p)
		json.NewEncoder(w).Encode(p)
	})
	mux.HandleFunc("PATCH /messages/{id}", func(w http.ResponseWriter, r *http.Request) {
		for i, p := range s.posts {
			if p.ID == r.PathValue("id") {
				// Discord は試行番号を知らない。届いた順に上書きする。
				if err := json.NewDecoder(r.Body).Decode(&s.posts[i].Mark); err != nil {
					t.Fatal(err)
				}
				json.NewEncoder(w).Encode(s.posts[i])
				return
			}
		}
		http.NotFound(w, r)
	})
	s.discord = mux
	return s
}

func exchange[T any](t *testing.T, api http.Handler, method, path string, body any) T {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(b)))
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: %d", method, path, w.Code)
	}
	var result T
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (s *scenario) check(mac string, observed int, pending bool, want action) decision {
	s.t.Helper()
	latest := exchange[attempt](s.t, s.github, "GET", "/run", nil)
	history := exchange[[]message](s.t, s.discord, "GET", "/messages", nil)
	complete := len(history) > 0 && history[len(history)-1].ID == "1"
	got := target.decide(mac, observed, latest, lookup{Complete: complete, Messages: history, Pending: pending})
	if got.Action != want {
		s.t.Fatalf("%s: got %+v, want %s", mac, got, want)
	}
	return got
}

func (s *scenario) deliver(d decision) message {
	s.t.Helper()
	switch d.Action {
	case create:
		return exchange[message](s.t, s.discord, "POST", "/messages", d.creation())
	case edit:
		return exchange[message](s.t, s.discord, "PATCH", "/messages/"+d.ID, d.Mark)
	default:
		s.t.Fatalf("unexpected write %+v", d)
		return message{}
	}
}

func TestSimultaneousCreate(t *testing.T) {
	for _, order := range [][2]string{{"a", "b"}, {"b", "a"}} {
		s := newScenario(t)
		first, second := order[0], order[1]
		x := s.check(first, 1, false, create)
		y := s.check(second, 1, false, create)
		p, q := s.deliver(x), s.deliver(y)
		if p != q || len(s.posts) != 1 {
			t.Fatalf("posts: %+v", s.posts)
		}
		// POST 成功だけでは自分が担当とは限らない。
		response := lookup{KnownID: q.ID, Messages: []message{q}}
		if got := target.decide(second, 1, s.run, response); got.Action != skip {
			t.Fatalf("loser: %+v", got)
		}
		s.check(first, 1, false, edit)
		s.check(second, 1, false, skip)
	}
}

func TestLostResponseAndHookReplay(t *testing.T) {
	s := newScenario(t)
	s.canRead = false
	s.check("a", 1, false, hold)
	s.canRead = true
	s.deliver(s.check("a", 1, false, create)) // 保存前に応答を失う
	s.now = s.now.Add(time.Hour)              // 再起動。nonce の期限も切れている
	s.canRead = false
	s.check("a", 1, true, hold)
	s.canRead = true
	s.check("b", 1, false, skip)
	s.deliver(s.check("a", 1, true, edit))
	if len(s.posts) != 1 {
		t.Fatalf("posts: %+v", s.posts)
	}
}

func TestDelayedEditAcrossAttempts(t *testing.T) {
	s := newScenario(t)
	p := s.deliver(s.check("a", 1, false, create))
	old := s.check("a", 1, false, edit)
	s.run = attempt{Run: target.Run, Number: 2, Candidates: []candidate{{ID: 2, Started: s.now, Machine: "b"}}}
	s.check("a", 1, false, skip)
	s.deliver(s.check("b", 2, false, edit))
	// GitHub の応答だけが古い場合も、投稿が新しければ止まる。
	s.run.Number = 1
	s.check("a", 1, false, skip)
	s.run.Number = 2
	// 直前確認を済ませた PATCH は止められず、ここで次の確認を打ち切ると古いまま残る。
	if stale := s.deliver(old); stale.Mark.Attempt != 1 {
		t.Fatal("failed to reproduce stale write")
	}
	s.check("a", 1, false, skip)
	fixed := s.deliver(s.check("b", 2, false, edit))
	if len(s.posts) != 1 || fixed.ID != p.ID || fixed.Mark != (marker{target.Run, 2, "b"}) {
		t.Fatalf("not repaired: %+v", s.posts)
	}
}

func TestRerunWithDifferentViews(t *testing.T) {
	s := newScenario(t)
	s.deliver(s.check("a", 1, false, create))
	a := candidate{ID: 3, Started: s.now, Machine: "a"}
	b := candidate{ID: 2, Started: s.now, Machine: "b"}
	// どちらも自分のジョブしか見えていない。同じ投稿を両者が編集できてしまう。
	s.run = attempt{Run: target.Run, Number: 2, Candidates: []candidate{a}}
	x := s.check("a", 2, false, edit)
	s.run.Candidates = []candidate{b}
	y := s.check("b", 2, false, edit)
	s.deliver(y)
	s.deliver(x)
	// 同じ一覧を読めるようになれば、投稿に残った担当にかかわらず b に揃う。
	s.run.Candidates = []candidate{a, b}
	s.check("a", 2, false, skip)
	s.deliver(s.check("b", 2, false, edit))
	if len(s.posts) != 1 || s.posts[0].Mark.Owner != "b" {
		t.Fatalf("posts: %+v", s.posts)
	}
}

// 作成前に両者が読んでいても、期限をまたいで POST が届けば 2 件になる。
// 履歴で両方を見つけた場合に、勝手に片方を選んだり 3 件目を作ったりしない。
func TestCreateOutsideNonceWindow(t *testing.T) {
	s := newScenario(t)
	x := s.check("a", 1, false, create)
	y := s.check("b", 1, false, create)
	s.deliver(x)
	s.now = s.now.Add(time.Hour)
	s.deliver(y)
	if len(s.posts) != 2 {
		t.Fatal("failed to reproduce duplicate")
	}
	s.check("a", 1, false, hold)
	s.check("b", 1, false, hold)
}

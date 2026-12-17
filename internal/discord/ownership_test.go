package discord

import (
	"testing"
	"time"
)

var target = destination{Bot: "10", Thread: "20", Run: runKey{Repo: 30, ID: 40}}

func TestNonce(t *testing.T) {
	n := target.Run.nonce()
	if len(n) == 0 || len(n) > 25 || n != target.Run.nonce() {
		t.Fatalf("invalid or unstable nonce %q", n)
	}
	for _, other := range []runKey{{31, 40}, {30, 41}, {3, 40}, {304, 1}} {
		if n == other.nonce() {
			t.Fatalf("nonce reused for %+v", other)
		}
	}
}

func TestLookup(t *testing.T) {
	post := message{ID: "50", Author: "10", Thread: "20", Mark: marker{target.Run, 1, "a"}}
	otherBot, otherThread, otherRepo, otherRun, duplicate, broken := post, post, post, post, post, post
	otherBot.Author = "11"
	otherThread.Thread = "21"
	otherRepo.Mark.Run.Repo++
	otherRun.Mark.Run.ID++
	duplicate.ID = "51"
	broken.Mark.Owner = ""
	for _, tc := range []struct {
		name   string
		lookup lookup
		want   action
	}{
		{"unreadable", lookup{}, hold},
		{"limit", lookup{Messages: []message{post}}, hold},
		{"duplicate", lookup{Complete: true, Messages: []message{post, duplicate}}, hold},
		{"malformed", lookup{Complete: true, Messages: []message{broken}}, hold},
		{"known deleted", lookup{KnownID: "50", Complete: true}, hold},
		{"known wrong id", lookup{KnownID: "50", Messages: []message{duplicate}}, hold},
		{"other author", lookup{KnownID: "50", Messages: []message{otherBot}}, hold},
		{"other thread", lookup{KnownID: "50", Messages: []message{otherThread}}, hold},
		{"other repo", lookup{KnownID: "50", Messages: []message{otherRepo}}, hold},
		{"other run", lookup{KnownID: "50", Messages: []message{otherRun}}, hold},
		{"unconfirmed", lookup{Complete: true, Pending: true}, hold},
		{"confirmed", lookup{Pending: true, Complete: true, Messages: []message{post}}, edit},
		{"by id", lookup{KnownID: "50", Messages: []message{post}}, edit},
		{"history", lookup{Complete: true, Messages: []message{otherBot, otherRun, otherRepo, post}}, edit},
		{"new", lookup{Complete: true, Messages: []message{otherRun}}, create},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := target.decide("a", 1, attempt{Run: target.Run, Number: 1}, tc.lookup)
			if got.Action != tc.want || (got.Action == edit && got.ID != post.ID) {
				t.Fatalf("got %+v, want %v", got, tc.want)
			}
		})
	}
}

func TestRerun(t *testing.T) {
	start := time.Unix(10, 0)
	a := candidate{ID: 12, Started: start, Machine: "a"}
	b := candidate{ID: 11, Started: start, Machine: "b"}
	later := candidate{ID: 1, Started: start.Add(time.Second), Machine: "c"}
	prior := message{ID: "50", Author: "10", Thread: "20", Mark: marker{target.Run, 1, "a"}}
	for _, jobs := range [][]candidate{{a, b, later}, {later, b, a}} {
		run := attempt{Run: target.Run, Number: 2, Candidates: jobs}
		for _, owner := range []string{"a", "b", "c"} {
			existing := lookup{KnownID: prior.ID, Messages: []message{prior}}
			got := target.decide(owner, 2, run, existing)
			if owner == "b" {
				if got.Action != edit || got.ID != prior.ID || got.Mark != (marker{target.Run, 2, "b"}) {
					t.Fatalf("winner: %+v", got)
				}
			} else if got.Action != skip {
				t.Fatalf("other %s: %+v", owner, got)
			}
		}
	}
	for _, jobs := range [][]candidate{nil, {a, {ID: 13, Machine: "b"}}} {
		if got := target.decide("a", 2, attempt{Run: target.Run, Number: 2, Candidates: jobs}, lookup{Complete: true}); got.Action != hold {
			t.Fatalf("uncertain candidate: %+v", got)
		}
	}
}

func TestUnverifiedRun(t *testing.T) {
	for _, tc := range []struct {
		self     string
		observed int
		latest   attempt
	}{
		{"", 1, attempt{Run: target.Run, Number: 1}},
		{"a", 0, attempt{Run: target.Run, Number: 1}},
		{"a", 1, attempt{Run: runKey{Repo: 30, ID: 41}, Number: 1}},
		{"a", 2, attempt{Run: target.Run, Number: 1}},
	} {
		if got := target.decide(tc.self, tc.observed, tc.latest, lookup{Complete: true}); got.Action != hold {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
}

// 再実行も同じ Mac が担当する場合、担当名を比べるだけでは旧試行を止められない。
func TestNewerPostBySameMachine(t *testing.T) {
	post := message{ID: "50", Author: "10", Thread: "20", Mark: marker{target.Run, 2, "a"}}
	known := lookup{KnownID: post.ID, Messages: []message{post}}
	stale := attempt{Run: target.Run, Number: 1}
	if got := target.decide("a", 1, stale, known); got.Action != skip {
		t.Fatalf("old attempt can overwrite new post: %+v", got)
	}
}

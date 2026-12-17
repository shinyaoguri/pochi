package jobinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/jobhook"
)

// testToken は明らかなダミー。
const testToken = "dummy-installation-token"

// fakeJob は workflow jobs API の 1 件。実際の応答 (2026-12-04 に公開リポジトリで確かめた形) のうち、
// 読む項目と、読まないことを確かめたい項目 (steps) を持つ。
type fakeJob struct {
	ID          int64    `json:"id"`
	RunID       int64    `json:"run_id"`
	RunAttempt  int      `json:"run_attempt,omitempty"`
	Name        string   `json:"name"`
	HTMLURL     string   `json:"html_url"`
	Status      string   `json:"status"`
	Conclusion  *string  `json:"conclusion"`
	StartedAt   string   `json:"started_at"`
	CompletedAt *string  `json:"completed_at"`
	RunnerName  *string  `json:"runner_name"`
	Steps       []string `json:"steps"`
}

// fakeRunner は self-hosted runners API の 1 件。
type fakeRunner struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Status string `json:"status"`
	Busy   bool   `json:"busy"`
}

// t0 はテストの時計の始まり。
var t0 = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

// at は t0 から sec 秒後の時刻。
func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func stamp(tm time.Time) string { return tm.UTC().Format(time.RFC3339) }

// running は、runner で実行中のジョブを作る。
func running(id int64, name, runner string, started time.Time) fakeJob {
	return fakeJob{
		ID: id, Name: name, Status: "in_progress", RunnerName: &runner, StartedAt: stamp(started),
		HTMLURL: fmt.Sprintf("https://github.example/mylab/paper/actions/runs/1/job/%d", id),
	}
}

// finished は、runner で終わったジョブを作る。
func finished(id int64, name, runner string, started, completed time.Time, conclusion string) fakeJob {
	j := running(id, name, runner, started)
	end := stamp(completed)
	j.Status, j.Conclusion, j.CompletedAt = "completed", &conclusion, &end
	return j
}

// queued は、まだランナーに割り当てられていないジョブを作る。
func queued(id int64, name string, created time.Time) fakeJob {
	return fakeJob{ID: id, Name: name, Status: "queued", StartedAt: stamp(created)}
}

// request は fakeGitHub が受けた 1 つのリクエスト。
type request struct {
	path        string
	query       string
	ifNoneMatch string
	status      int
}

// fakeGitHub は GitHub API の代わり。
type fakeGitHub struct {
	srv *httptest.Server

	mu sync.Mutex
	// jobs は "owner/repo/runID/attempt" → その試行のジョブ。キーが無ければ 404 を返す
	jobs    map[string][]fakeJob
	runners []fakeRunner
	// jobsReply と runnersReply は、nil でなければ通常の応答の代わりに呼ばれる
	runReply     http.HandlerFunc
	jobsReply    http.HandlerFunc
	runnersReply http.HandlerFunc
	// headers は、nil でなければすべての応答の前に呼ばれる (レート制限のヘッダーを付けるのに使う)
	headers  func(h http.Header)
	requests []request
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{jobs: make(map[string][]fakeJob)}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/runs/{run}", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		reply := g.runReply
		g.mu.Unlock()
		if reply == nil {
			notFound(w)
			return
		}
		reply(w, r)
	})
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/runs/{run}/attempts/{attempt}/jobs", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("owner") + "/" + r.PathValue("repo") + "/" + r.PathValue("run") + "/" + r.PathValue("attempt")
		g.mu.Lock()
		jobs, ok := g.jobs[key]
		reply := g.jobsReply
		g.mu.Unlock()
		switch {
		case reply != nil:
			reply(w, r)
		case !ok:
			notFound(w)
		default:
			page(w, r, "jobs", jobs)
		}
	})
	mux.HandleFunc("GET /orgs/mylab/actions/runners", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		runners, reply := g.runners, g.runnersReply
		g.mu.Unlock()
		if reply != nil {
			reply(w, r)
			return
		}
		page(w, r, "runners", runners)
	})

	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		g.mu.Lock()
		headers := g.headers
		g.mu.Unlock()
		if headers != nil {
			headers(w.Header())
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(rec, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		} else {
			mux.ServeHTTP(rec, r)
		}
		g.mu.Lock()
		g.requests = append(g.requests, request{
			path: r.URL.Path, query: r.URL.RawQuery, ifNoneMatch: r.Header.Get("If-None-Match"), status: rec.status,
		})
		g.mu.Unlock()
	}))
	t.Cleanup(g.srv.Close)
	return g
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// notFound は GitHub の 404 と同じ本文を返す。App が入っていないリポジトリも、無い run も、この形になる。
func notFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"message":"Not Found","documentation_url":"https://docs.github.example/rest","status":"404"}`))
}

// page は items を per_page と page で切り出し、total_count を添えて返す。ETag が合えば 304 にする。
func page[T any](w http.ResponseWriter, r *http.Request, field string, items []T) {
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if perPage <= 0 {
		perPage = 30
	}
	pageNo, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if pageNo <= 0 {
		pageNo = 1
	}
	lo := min((pageNo-1)*perPage, len(items))
	hi := min(lo+perPage, len(items))
	slice := items[lo:hi]
	if slice == nil {
		slice = []T{}
	}
	body, _ := json.Marshal(map[string]any{"total_count": len(items), field: slice})
	sum := sha256.Sum256(body)
	etag := `W/"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(body)
}

// setJobs は、試行 key ("owner/repo/runID/attempt") のジョブを差し替える。
func (g *fakeGitHub) setJobs(key string, jobs ...fakeJob) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.jobs[key] = jobs
}

func (g *fakeGitHub) setRunners(runners ...fakeRunner) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.runners = runners
}

func (g *fakeGitHub) setRunReply(h http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.runReply = h
}

func (g *fakeGitHub) setJobsReply(h http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.jobsReply = h
}

func (g *fakeGitHub) setRunnersReply(h http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.runnersReply = h
}

func (g *fakeGitHub) setHeaders(f func(h http.Header)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.headers = f
}

// jobRequests は、ジョブの一覧へのリクエストを受けた順に返す。
func (g *fakeGitHub) jobRequests() []request {
	return g.requestsWhere(func(r request) bool { return r.path != "/orgs/mylab/actions/runners" })
}

// runnerRequests は、ランナーの一覧へのリクエストを受けた順に返す。
func (g *fakeGitHub) runnerRequests() []request {
	return g.requestsWhere(func(r request) bool { return r.path == "/orgs/mylab/actions/runners" })
}

func (g *fakeGitHub) requestsWhere(keep func(request) bool) []request {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []request
	for _, r := range g.requests {
		if keep(r) {
			out = append(out, r)
		}
	}
	return out
}

// fakeClock は手で進める時計。
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: t0} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// harness は、fakeGitHub と fakeClock を相手にする Tracker。
type harness struct {
	t     *testing.T
	gh    *fakeGitHub
	clock *fakeClock
	tr    *Tracker
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	g := newFakeGitHub(t)
	clock := newFakeClock()
	tr, err := New(Options{
		Org:       "mylab",
		MachineID: "mac-mini-1",
		Tokens:    ghauth.StaticToken(testToken),
		BaseURL:   g.srv.URL,
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &harness{t: t, gh: g, clock: clock, tr: tr}
}

// step は Poll を 1 回呼び、返ってきた時間だけ時計を進める (Run が待つ代わり)。
func (h *harness) step() time.Duration {
	h.t.Helper()
	d := h.tr.Poll(context.Background())
	if d < minDelay {
		h.t.Fatalf("Poll が %v を返した (下限は %v)", d, minDelay)
	}
	h.clock.Advance(d)
	return d
}

// stepUntil は、done が true を返すまで step を繰り返す。limit 回で済まなければ失敗にする。
func (h *harness) stepUntil(limit int, done func() bool) {
	h.t.Helper()
	for range limit {
		if done() {
			return
		}
		h.step()
	}
	if !done() {
		h.t.Fatalf("%d 回の Poll で条件を満たさなかった", limit)
	}
}

// find は ev のジョブの補完の結果を返す。覚えていなければ失敗にする。
func (h *harness) find(ev jobhook.Event) Job {
	h.t.Helper()
	job, ok := h.tr.Find(ev)
	if !ok {
		h.t.Fatalf("Find(%s %s %v): 覚えていない", ev.Kind, ev.Runner, ev.At)
	}
	return job
}

// started と completed は、mylab/paper の run 1 (試行 1) の hook のイベントを作る。
func started(runner string, when time.Time) jobhook.Event {
	return jobhook.Event{
		Kind: jobhook.Started, At: when, Runner: runner,
		Repo: "mylab/paper", Workflow: "build", RunID: 1, RunAttempt: 1, JobKey: "latex",
		Actor: "alice", EventName: "push", Ref: "main",
	}
}

func completed(runner string, when time.Time) jobhook.Event {
	ev := started(runner, when)
	ev.Kind = jobhook.Completed
	return ev
}

// inRepo は ev を別のリポジトリ・run のイベントに書き換える。
func inRepo(ev jobhook.Event, repo string, runID int64) jobhook.Event {
	ev.Repo, ev.RunID = repo, runID
	return ev
}

const paperRun1 = "mylab/paper/1/1"

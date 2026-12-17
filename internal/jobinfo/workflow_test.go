package jobinfo

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobhook"
)

func paperTarget() RunTarget {
	return RunTarget{Repo: "mylab/paper", RepoID: 90, Machines: []string{"mac-mini-1", "mac-b"}}
}

func (g *fakeGitHub) setRun(body string) {
	g.setRunReply(func(w http.ResponseWriter, r *http.Request) {
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(body)))
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		fmt.Fprint(w, body)
	})
}

const activeRun = `{"id":1,"repository":{"id":90,"full_name":"mylab/paper"},"run_attempt":1,"name":"CI","run_number":125,"status":"in_progress","conclusion":null}`

func runJob(j fakeJob) fakeJob {
	j.RunID = 1
	return j
}

func follow(t *testing.T, reader *RunReader, ev jobhook.Event) *RunWatch {
	t.Helper()
	w, err := reader.Track(paperTarget(), ev)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func pollRun(t *testing.T, w *RunWatch) WorkflowRun {
	t.Helper()
	got, err := w.Poll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func requireNoRun(t *testing.T, w *RunWatch, want error) {
	t.Helper()
	got, err := w.Poll(t.Context())
	if !errors.Is(err, want) || !reflect.DeepEqual(got, WorkflowRun{}) {
		t.Fatalf("got %+v, %v; want no run, %v", got, err, want)
	}
}

// 自機は先に完了。別の Mac、ホストランナー、後続ジョブは hook がなくても追い続ける。
func TestWorkflowFollowsRun(t *testing.T) {
	h := newHarness(t)
	h.gh.setRun(activeRun)
	local := runJob(finished(11, "test", "mac-mini-1-1", at(0), at(3), "success"))
	other := runJob(running(12, "lint", "mac-b-1", at(1)))
	hosted := runJob(running(13, "build", "GitHub Actions 1", at(0)))
	waiting := runJob(queued(14, "deploy", at(1)))
	h.gh.setJobs(paperRun1, local, other, hosted, waiting)
	w := follow(t, h.tr.NewRunReader(), started("mac-mini-1-1", at(0)))
	h.clock.Advance(5 * time.Second)
	r := pollRun(t, w)
	if r.Done() || r.RepoID != 90 || r.ID != 1 || r.Attempt != 1 || r.Number != 125 || r.Name != "CI" ||
		r.URL != "https://github.com/mylab/paper/actions/runs/1" || len(r.Jobs) != 4 || len(r.Candidates) != 2 ||
		r.Jobs[0].Conclusion != "success" || r.Jobs[2].Name != "build" || r.Jobs[3].Status != "queued" {
		t.Fatalf("first poll: %+v", r)
	}
	r.Jobs[0].Name = "changed"
	r.Candidates[0].Machine = "changed"
	h.clock.Advance(time.Minute)
	r = pollRun(t, w)
	if r.Jobs[0].Name != "test" || r.Candidates[0].Machine == "changed" || !r.CheckedAt.Equal(h.clock.Now()) {
		t.Fatalf("cache: %+v", r)
	}
	if got := h.gh.requestsWhere(func(r request) bool { return r.status == 304 }); len(got) != 2 {
		t.Fatalf("304: %+v", got)
	}
	// run 自体が 304 でもジョブの進みは見る。
	h.gh.setJobs(paperRun1, local, other, hosted, runJob(running(14, "deploy", "mac-b-2", at(50))))
	if got := pollRun(t, w); got.Jobs[3].Status != "in_progress" || len(got.Candidates) != 3 {
		t.Fatalf("late job: %+v", got)
	}
	done := strings.Replace(activeRun, "in_progress", "completed", 1)
	h.gh.setRun(done)
	if got := pollRun(t, w); got.Done() || got.Conclusion != "" {
		t.Fatalf("unknown result: %+v", got)
	}
	for _, result := range []string{"success", "failure", "cancelled"} {
		h.gh.setRun(strings.Replace(done, "null", strconv.Quote(result), 1))
		if got := pollRun(t, w); !got.Done() || got.Conclusion != result {
			t.Fatalf("final: %+v", got)
		}
	}
	if len(h.tr.Jobs()) != 0 {
		t.Fatal("workflow reader changed Tracker")
	}
}

func TestWorkflowSameCandidatesAcrossMachines(t *testing.T) {
	h := newHarness(t)
	h.gh.setRun(strings.Replace(activeRun, `"run_attempt":1`, `"run_attempt":2`, 1))
	jobs := []fakeJob{
		runJob(running(45, "a", "mac-mini-1-2", at(0))),
		runJob(running(22, "b", "mac-b-1", at(0))),
		runJob(running(1, "other", "mac-mini-1-2-1", at(0))),
		runJob(running(2, "other", "mac-b-0", at(0))),
		runJob(running(3, "other", "mac-b-01", at(0))),
		runJob(running(4, "other", "mac-b-1000", at(0))),
	}
	var first []RunCandidate
	for _, mac := range []struct{ machine, runner string }{{"mac-mini-1", "mac-mini-1-2"}, {"mac-b", "mac-b-1"}} {
		opts := h.tr.opts
		opts.MachineID = mac.machine
		tr, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		h.gh.setJobs("mylab/paper/1/2", jobs...)
		ev := started(mac.runner, at(0))
		ev.RunAttempt = 2
		got := pollRun(t, follow(t, tr.NewRunReader(), ev))
		if got.Attempt != 2 || len(got.Jobs) != len(jobs) || len(got.Candidates) != 2 ||
			got.Candidates[0].ID != 22 || got.Candidates[0].Machine != "mac-b" || got.Candidates[1].Machine != "mac-mini-1" ||
			(first != nil && !slices.Equal(first, got.Candidates)) {
			t.Fatalf("%s: %+v", mac.machine, got)
		}
		first = got.Candidates
		slices.Reverse(jobs)
	}
}

func TestWorkflowRejectsUntrustedHook(t *testing.T) {
	h := newHarness(t)
	reader := h.tr.NewRunReader()
	ev := started("mac-mini-1-1", at(0))
	noAttempt := ev
	noAttempt.RunAttempt = 0
	for _, bad := range []jobhook.Event{
		started(ev.Runner, at(-1)), started(ev.Runner, at(61)), completed(ev.Runner, at(0)),
		started("mac-b-1", at(0)), started("mac-mini-1-1-1", at(0)), noAttempt,
		inRepo(ev, "mylab/other", 1), inRepo(ev, "mylab/paper", 0),
	} {
		if _, err := reader.Track(paperTarget(), bad); !errors.Is(err, ErrRunRejected) {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for _, bad := range []RunTarget{
		{Repo: "other/paper", RepoID: 90, Machines: []string{"mac-mini-1"}},
		{Repo: "mylab/..", RepoID: 90, Machines: []string{"mac-mini-1"}},
		{Repo: ev.Repo, RepoID: 90, Machines: []string{"mac-b"}},
		{Repo: ev.Repo, Machines: []string{"mac-mini-1"}},
	} {
		if _, err := reader.Track(bad, inRepo(ev, bad.Repo, 1)); !errors.Is(err, ErrRunRejected) {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if got := h.gh.jobRequests(); len(got) != 0 {
		t.Fatalf("queried before validation: %+v", got)
	}
}

func TestWorkflowChecksIdentityAndAttempt(t *testing.T) {
	h := newHarness(t)
	w := follow(t, h.tr.NewRunReader(), started("mac-mini-1-1", at(0)))
	h.gh.setRun(activeRun)
	local := runJob(running(11, "local", "mac-mini-1-1", at(0)))
	other := runJob(running(12, "other", "mac-b-1", at(0)))
	h.gh.setJobs(paperRun1, other)
	requireNoRun(t, w, ErrRunUnconfirmed)
	wrongRun, wrongAttempt, incomplete, notStarted := local, local, local, local
	wrongRun.RunID = 3
	wrongAttempt.RunAttempt = 2
	incomplete.StartedAt = "0001-01-01T00:00:00Z"
	notStarted.Status = "queued"
	for _, j := range []fakeJob{wrongRun, wrongAttempt, incomplete, notStarted,
		runJob(finished(13, "old", "mac-mini-1-1", at(-300), at(-200), "success")),
		runJob(running(14, "future", "mac-mini-1-1", at(300))),
	} {
		h.gh.setJobs(paperRun1, j)
		requireNoRun(t, w, ErrRunUnconfirmed)
	}
	h.gh.setJobs(paperRun1, local, other)
	pollRun(t, w)
	for _, replacement := range [][2]string{{"mylab/paper", "mylab/else"}, {"90", "91"}, {`"id":1`, `"id":3`}} {
		h.gh.setRun(strings.Replace(activeRun, replacement[0], replacement[1], 1))
		requireNoRun(t, w, ErrRunRejected)
	}
	h.gh.setRun(strings.Replace(activeRun, `"run_attempt":1`, `"run_attempt":2`, 1))
	requireNoRun(t, w, ErrRunSuperseded)
	ev := started("mac-mini-1-1", at(0))
	ev.RunAttempt = 2
	h.gh.setJobs("mylab/paper/1/2", local)
	h.gh.setRun(activeRun)
	requireNoRun(t, follow(t, h.tr.NewRunReader(), ev), ErrRunUnconfirmed)
}

func TestWorkflowIncompletePages(t *testing.T) {
	h := newHarness(t)
	h.gh.setRun(activeRun)
	w := follow(t, h.tr.NewRunReader(), started("mac-mini-1-1", at(0)))
	jobs := []fakeJob{runJob(running(1, "local", "mac-mini-1-1", at(0)))}
	for i := 2; i <= perPage; i++ {
		jobs = append(jobs, runJob(queued(int64(i), "wait", at(0))))
	}
	jobs = append(jobs, runJob(running(101, "remote", "mac-b-1", at(0))))
	h.gh.setJobs(paperRun1, jobs...)
	if got := pollRun(t, w); len(got.Jobs) != 101 || len(got.Candidates) != 2 {
		t.Fatalf("lost second page: %+v", got)
	}
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"failure", 500, `{"message":"private data"}`},
		{"empty", 200, `{"total_count":101,"jobs":[]}`},
		{"count changed", 200, `{"total_count":102,"jobs":[{"id":101,"run_id":1},{"id":102,"run_id":1}]}`},
		{"duplicate", 200, `{"total_count":101,"jobs":[{"id":1,"run_id":1}]}`},
		{"unconditional 304", 304, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.gh.setJobsReply(func(rw http.ResponseWriter, r *http.Request) {
				if r.Header.Get("If-None-Match") != "" {
					t.Error("conditional request for multiple pages")
				}
				if r.URL.Query().Get("page") == "1" {
					page(rw, r, "jobs", jobs)
					return
				}
				rw.WriteHeader(tc.code)
				fmt.Fprint(rw, tc.body)
			})
			requireNoRun(t, w, ErrRunUnconfirmed)
		})
	}
	h.gh.setJobsReply(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			h.gh.setRun(strings.Replace(activeRun, `"run_attempt":1`, `"run_attempt":2`, 1))
		}
		page(rw, r, "jobs", jobs)
	})
	requireNoRun(t, w, ErrRunSuperseded)
	h.gh.setRun(activeRun)
	h.gh.setJobsReply(func(rw http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(rw, `{"total_count":1001,"jobs":[{"id":%s,"run_id":1,"runner_name":"mac-mini-1-1","started_at":%q,"status":"in_progress"}]}`, r.URL.Query().Get("page"), stamp(at(0)))
	})
	requireNoRun(t, w, ErrRunUnconfirmed)
}

func TestWorkflowPauseBeforeNextPage(t *testing.T) {
	h := newHarness(t)
	reader := h.tr.NewRunReader()
	ev := started("mac-mini-1-1", at(0))
	w := follow(t, reader, ev)
	h.gh.setRun(activeRun)
	h.gh.setJobsReply(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("X-RateLimit-Limit", "5000")
		rw.Header().Set("X-RateLimit-Remaining", "500")
		rw.Header().Set("X-RateLimit-Reset", strconv.FormatInt(at(120).Unix(), 10))
		fmt.Fprint(rw, `{"total_count":2,"jobs":[{"id":1}]}`)
	})
	requireNoRun(t, w, ErrRunPaused)
	requireNoRun(t, follow(t, reader, inRepo(ev, ev.Repo, 2)), ErrRunPaused)
	if len(h.gh.jobRequests()) != 1 || !reader.RetryAt().Equal(at(120)) {
		t.Fatal("did not reserve API capacity")
	}
	h.gh.setJobsReply(nil)
	h.gh.setJobs(paperRun1, runJob(running(1, "test", ev.Runner, at(0))))
	h.tr.Observe(ev)
	h.clock.Advance(settleDelay)
	h.tr.Poll(t.Context())
	if h.find(ev).Name != "test" {
		t.Fatal("notification pause blocked Tracker")
	}
	h.clock.Advance(120 * time.Second)
	pollRun(t, w)
	h.gh.setRunReply(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Retry-After", "10")
		rw.WriteHeader(429)
	})
	requireNoRun(t, w, ErrRunPaused)
	if !reader.RetryAt().Equal(h.clock.Now().Add(10 * time.Second)) {
		t.Fatalf("retry at %v", reader.RetryAt())
	}
	h.clock.Advance(10 * time.Second)
	h.gh.setRun(activeRun)
	pollRun(t, w)
}

func TestWorkflowFailures(t *testing.T) {
	h := newHarness(t)
	w := follow(t, h.tr.NewRunReader(), started("mac-mini-1-1", at(0)))
	h.gh.setJobs(paperRun1, runJob(running(1, "test", "mac-mini-1-1", at(0))))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.Poll(ctx); !errors.Is(err, context.Canceled) || len(h.gh.jobRequests()) != 0 {
		t.Fatalf("cancellation: %v", err)
	}
	for _, tc := range []struct {
		code int
		body string
		want error
	}{
		{304, "", ErrRunUnconfirmed},
		{403, `{"message":"private data"}`, ErrRunRejected},
		{404, `{"message":"private data"}`, ErrRunRejected},
		{500, `{"message":"private data"}`, ErrRunUnconfirmed},
		{200, "{", ErrRunUnconfirmed},
		{200, "{}", ErrRunUnconfirmed},
	} {
		h.gh.setRunReply(func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(tc.code)
			fmt.Fprint(rw, tc.body)
		})
		requireNoRun(t, w, tc.want)
	}
	h.gh.setRun(activeRun)
	pollRun(t, w)
}

// 通知用の HTTP 要求が戻らない間も、同じ認証元を使う自機の補完は進む。
func TestWorkflowDoesNotBlockTracker(t *testing.T) {
	h := newHarness(t)
	ev := started("mac-mini-1-1", at(0))
	w := follow(t, h.tr.NewRunReader(), ev)
	h.gh.setJobs(paperRun1, runJob(running(1, "test", ev.Runner, at(0))))
	startedRead := make(chan struct{})
	h.gh.setRunReply(func(rw http.ResponseWriter, r *http.Request) {
		close(startedRead)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := w.Poll(ctx); done <- err }()
	select {
	case <-startedRead:
	case err := <-done:
		t.Fatalf("early return: %v", err)
	}
	h.tr.Observe(ev)
	h.clock.Advance(settleDelay)
	h.tr.Poll(ctx)
	if h.find(ev).Name != "test" || ctx.Err() != nil {
		t.Fatal("blocked Tracker")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

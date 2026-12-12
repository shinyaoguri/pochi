package jobinfo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/jobhook"
)

// started の hook から completed の結果までを、API の側が遅れて追い付く流れで確かめる。
func TestEnrichFromStartedToConclusion(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))

	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	if job := h.find(start); job.State != StatePending || job.ID != 0 || job.Name != "" {
		t.Fatalf("問い合わせる前の結果 = %+v", job)
	}
	// hook の直後は API に反映されていないことがあるので、すぐには問い合わせない
	h.tr.Poll(context.Background())
	if n := len(h.gh.jobRequests()); n != 0 {
		t.Fatalf("settleDelay の前に %d 回問い合わせた", n)
	}

	h.clock.Advance(settleDelay)
	h.step()
	job := h.find(start)
	if job.State != StatePending || job.ID != 11 || job.Name != "latex" || job.Status != "in_progress" || job.Conclusion != "" {
		t.Fatalf("実行中の結果 = %+v", job)
	}
	if want := "https://github.example/mylab/paper/actions/runs/1/job/11"; job.URL != want {
		t.Errorf("URL = %q、want %q", job.URL, want)
	}
	if !job.StartedAt.Equal(at(0)) || !job.CompletedAt.IsZero() {
		t.Errorf("StartedAt = %v、CompletedAt = %v", job.StartedAt, job.CompletedAt)
	}
	if n := len(h.gh.jobRequests()); n != 1 {
		t.Fatalf("ジョブ名を取るまでに %d 回問い合わせた (want 1)", n)
	}

	// completed の hook の直後は、API がまだ in_progress を返す
	end := completed("mac-mini-1-1", at(60))
	h.tr.Observe(end)
	for range 3 {
		h.step()
	}
	job = h.find(end)
	if job.State != StatePending || job.Conclusion != "" || !job.HookCompletedAt.Equal(at(60)) {
		t.Fatalf("結果を待っている間 = %+v", job)
	}
	// 変わっていない間は 304 で済む (レート制限を消費しない)
	reqs := h.gh.jobRequests()
	if last := reqs[len(reqs)-1]; last.status != http.StatusNotModified || last.ifNoneMatch == "" {
		t.Errorf("待っている間の問い合わせ = %+v、want 304", last)
	}

	h.gh.setJobs(paperRun1, finished(11, "latex", "mac-mini-1-1", at(0), at(61), "failure"))
	h.step()
	job = h.find(end)
	if job.State != StateDone || job.Status != "completed" || job.Conclusion != "failure" || !job.CompletedAt.Equal(at(61)) {
		t.Fatalf("終わったあとの結果 = %+v", job)
	}
	if got, ok := h.tr.Find(start); !ok || got != job {
		t.Errorf("started で引いた結果 = %+v、completed で引いた結果 = %+v", got, job)
	}

	// 結果が出たら、もう問い合わせない
	n := len(h.gh.jobRequests())
	for range 5 {
		h.step()
	}
	if got := len(h.gh.jobRequests()); got != n {
		t.Errorf("結果が出たあとに %d 回問い合わせた", got-n)
	}
}

// matrix のジョブは hook の JobKey が同じなので、ランナーと時刻で突き合わせる。
func TestMatrixJobsAreMatchedByRunnerAndTime(t *testing.T) {
	h := newHarness(t)
	// 3 つの組み合わせを 2 つのランナーで走らせる。mac-mini-1-1 は linux のあとに windows を続けて走らせる
	h.gh.setJobs(paperRun1,
		running(21, "test (linux)", "mac-mini-1-1", at(0)),
		running(22, "test (macos)", "mac-mini-1-2", at(0)),
		queued(23, "test (windows)", at(0)),
	)
	linux, macos := started("mac-mini-1-1", at(2)), started("mac-mini-1-2", at(3))
	h.tr.Observe(linux, macos)
	h.clock.Advance(settleDelay)
	h.step()
	if got := h.find(linux).Name; got != "test (linux)" {
		t.Errorf("mac-mini-1-1 のジョブ名 = %q", got)
	}
	if got := h.find(macos).Name; got != "test (macos)" {
		t.Errorf("mac-mini-1-2 のジョブ名 = %q", got)
	}
	// 同じ試行のジョブは 1 回の問い合わせで済ませる
	if n := len(h.gh.jobRequests()); n != 1 {
		t.Errorf("2 つのジョブに %d 回問い合わせた (want 1)", n)
	}

	// linux が終わり、同じランナーがすぐに windows を受け取る。API はまだ windows の割り当てを映していない
	linuxEnd, windows := completed("mac-mini-1-1", at(100)), started("mac-mini-1-1", at(103))
	h.gh.setJobs(paperRun1,
		finished(21, "test (linux)", "mac-mini-1-1", at(0), at(101), "success"),
		running(22, "test (macos)", "mac-mini-1-2", at(0)),
		queued(23, "test (windows)", at(0)),
	)
	h.tr.Observe(linuxEnd, windows)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(linuxEnd); job.State != StateDone || job.Conclusion != "success" || job.ID != 21 {
		t.Errorf("linux の結果 = %+v", job)
	}
	// 直前に同じランナーで終わった linux を、windows の相手にしない
	if job := h.find(windows); job.ID != 0 || job.State != StatePending {
		t.Fatalf("API が追い付く前の windows = %+v", job)
	}

	h.gh.setJobs(paperRun1,
		finished(21, "test (linux)", "mac-mini-1-1", at(0), at(101), "success"),
		running(22, "test (macos)", "mac-mini-1-2", at(0)),
		running(23, "test (windows)", "mac-mini-1-1", at(102)),
	)
	h.step()
	if job := h.find(windows); job.ID != 23 || job.Name != "test (windows)" {
		t.Errorf("API が追い付いたあとの windows = %+v", job)
	}
}

// 再起動後の読み直しでは、同じランナーが続けて走らせたジョブがまとめて届く。開始の順に当てる。
func TestReplayedJobsOnOneRunnerKeepTheirOrder(t *testing.T) {
	h := newHarness(t)
	// 2 つのジョブの間が時計のずれの見込みより短い
	h.gh.setJobs(paperRun1,
		finished(32, "test (b)", "mac-mini-1-1", at(22), at(40), "failure"),
		finished(31, "test (a)", "mac-mini-1-1", at(0), at(20), "success"),
	)
	a, aEnd := started("mac-mini-1-1", at(1)), completed("mac-mini-1-1", at(19))
	b, bEnd := started("mac-mini-1-1", at(23)), completed("mac-mini-1-1", at(39))
	h.tr.Observe(a, aEnd, b, bEnd)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(aEnd); job.Name != "test (a)" || job.Conclusion != "success" || job.State != StateDone {
		t.Errorf("a = %+v", job)
	}
	if job := h.find(bEnd); job.Name != "test (b)" || job.Conclusion != "failure" || job.State != StateDone {
		t.Errorf("b = %+v", job)
	}

	// 同じイベントをもう 1 度渡しても、結果も問い合わせの数も変わらない
	n, jobs := len(h.gh.jobRequests()), h.tr.Jobs()
	h.tr.Observe(a, aEnd, b, bEnd)
	h.clock.Advance(settleDelay)
	h.step()
	if got := h.tr.Jobs(); !slices.Equal(got, jobs) {
		t.Errorf("読み直しで結果が変わった: %+v", got)
	}
	if got := len(h.gh.jobRequests()); got != n {
		t.Errorf("読み直しで %d 回問い合わせた", got-n)
	}
}

// イベントが開始の順に届かなくても、開始の早いジョブから当てる。
func TestOutOfOrderEventsAreAssignedByStartTime(t *testing.T) {
	h := newHarness(t)
	// API はまだ a しか映していない。b を先に受けても、a を b の相手にしない
	h.gh.setJobs(paperRun1, finished(31, "test (a)", "mac-mini-1-1", at(0), at(20), "success"))
	a, b := started("mac-mini-1-1", at(1)), started("mac-mini-1-1", at(23))
	h.tr.Observe(b, a)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(a); job.Name != "test (a)" || job.State != StateDone {
		t.Errorf("a = %+v", job)
	}
	if job := h.find(b); job.ID != 0 || job.State != StatePending {
		t.Errorf("b = %+v", job)
	}
}

// 1 ページに収まらない試行 (matrix は最大 256 件) は、ページをたどって探す。
func TestJobsArePaged(t *testing.T) {
	h := newHarness(t)
	var jobs []fakeJob
	for i := range 250 {
		jobs = append(jobs, running(int64(1000+i), "test ("+strconv.Itoa(i)+")", "other-"+strconv.Itoa(i), at(0)))
	}
	jobs[249] = running(1249, "test (249)", "mac-mini-1-1", at(0))
	h.gh.setJobs(paperRun1, jobs...)

	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(start); job.ID != 1249 || job.Name != "test (249)" {
		t.Fatalf("3 ページ目のジョブ = %+v", job)
	}
	var queries []string
	for _, r := range h.gh.jobRequests() {
		queries = append(queries, r.query)
	}
	want := []string{"per_page=100&page=1", "per_page=100&page=2", "per_page=100&page=3"}
	if !slices.Equal(queries, want) {
		t.Errorf("問い合わせ = %v、want %v", queries, want)
	}

	// 2 ページ目以降の変化は 1 ページ目の ETag では分からないので、条件つきにしない
	end := completed("mac-mini-1-1", at(50))
	jobs[249] = finished(1249, "test (249)", "mac-mini-1-1", at(0), at(51), "success")
	h.gh.setJobs(paperRun1, jobs...)
	h.tr.Observe(end)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(end); job.Conclusion != "success" {
		t.Errorf("3 ページ目のジョブの結果 = %+v", job)
	}
	for _, r := range h.gh.jobRequests() {
		if r.ifNoneMatch != "" {
			t.Errorf("複数ページの一覧に If-None-Match を付けた: %+v", r)
		}
	}
}

// App が入っていないリポジトリは 404 になる。hook の値だけで表示が続くように、諦めたことだけを返し、
// 同じリポジトリへは繰り返し問い合わせない。
func TestRepositoryWithoutAppIsNegativelyCached(t *testing.T) {
	h := newHarness(t)
	first := inRepo(started("mac-mini-1-1", at(1)), "mylab/secret", 7)
	h.tr.Observe(first)
	h.clock.Advance(settleDelay)
	h.step()
	job := h.find(first)
	if job.State != StateUnavailable || job.Reason != ReasonNoAccess || job.ID != 0 {
		t.Fatalf("読めないリポジトリのジョブ = %+v", job)
	}
	// hook の値は残る
	if job.Repo != "mylab/secret" || job.Runner != "mac-mini-1-1" || !job.HookStartedAt.Equal(at(1)) {
		t.Errorf("hook の値が残っていない: %+v", job)
	}
	if n := len(h.gh.jobRequests()); n != 1 {
		t.Fatalf("%d 回問い合わせた (want 1)", n)
	}

	// 同じリポジトリの次のジョブは、問い合わせずに諦める
	firstEnd := inRepo(completed("mac-mini-1-1", at(30)), "mylab/secret", 7)
	second := inRepo(started("mac-mini-1-1", at(40)), "mylab/secret", 8)
	h.tr.Observe(firstEnd, second)
	if job := h.find(second); job.State != StateUnavailable || job.Reason != ReasonNoAccess {
		t.Errorf("同じリポジトリの次のジョブ = %+v", job)
	}
	for range 5 {
		h.step()
	}
	if n := len(h.gh.jobRequests()); n != 1 {
		t.Errorf("負のキャッシュの間に %d 回問い合わせた (want 1)", n)
	}

	// ほかのリポジトリのジョブは変わらず補完する
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-2", at(50)))
	other := started("mac-mini-1-2", at(51))
	h.tr.Observe(other)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(other); job.Name != "latex" {
		t.Errorf("ほかのリポジトリのジョブ = %+v", job)
	}

	// 期限が切れたら (App を入れたかもしれないので) 確かめ直す
	h.clock.Advance(negativeTTL)
	h.gh.setJobs("mylab/secret/9/1", running(91, "deploy", "mac-mini-1-1", h.clock.Now()))
	third := inRepo(started("mac-mini-1-1", h.clock.Now()), "mylab/secret", 9)
	h.tr.Observe(third)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(third); job.Name != "deploy" || job.State != StatePending {
		t.Errorf("期限が切れたあとのジョブ = %+v", job)
	}
}

// App は入っているが Actions を読む権限が無いと 403 になる。レート制限とは区別して、リポジトリごと諦める。
func TestForbiddenRepositoryIsNegativelyCached(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobsReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4990")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(at(3600).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
	})
	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(start); job.State != StateUnavailable || job.Reason != ReasonNoAccess {
		t.Fatalf("権限の無いリポジトリのジョブ = %+v", job)
	}
	h.tr.Observe(completed("mac-mini-1-1", at(20)), inRepo(started("mac-mini-1-1", at(30)), "mylab/paper", 2))
	for range 5 {
		h.step()
	}
	if n := len(h.gh.jobRequests()); n != 1 {
		t.Errorf("%d 回問い合わせた (want 1)", n)
	}
	// 権限不足はレート制限ではないので、ランナーの一覧は止めない
	if n := len(h.gh.runnerRequests()); n < 2 {
		t.Errorf("ランナーの一覧を %d 回しか確かめていない", n)
	}
}

// 読めていたリポジトリで run だけが見つからないときは、その試行だけを諦める。
func TestMissingRunOnReadableRepository(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	ok := started("mac-mini-1-1", at(1))
	h.tr.Observe(ok)
	h.clock.Advance(settleDelay)
	h.step()

	gone := inRepo(started("mac-mini-1-2", at(10)), "mylab/paper", 2)
	h.tr.Observe(gone)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(gone); job.State != StateUnavailable || job.Reason != ReasonNotFound {
		t.Fatalf("消えた run のジョブ = %+v", job)
	}
	if job := h.find(ok); job.State != StatePending || job.Name != "latex" {
		t.Errorf("同じリポジトリのほかのジョブ = %+v", job)
	}

	// 続けて見つからなければ、App が外されたとみてリポジトリごと止める
	again := inRepo(started("mac-mini-1-2", at(20)), "mylab/paper", 3)
	h.tr.Observe(again)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(again); job.State != StateUnavailable || job.Reason != ReasonNoAccess {
		t.Errorf("2 回続けて見つからなかったジョブ = %+v", job)
	}
	if job := h.find(ok); job.State != StateUnavailable || job.Reason != ReasonNoAccess || job.Name != "latex" {
		t.Errorf("リポジトリを止めたあとの実行中のジョブ = %+v", job)
	}
}

// completed のあと、いつまでも結果が出なければ諦める。それまでに分かったジョブ名は残す。
func TestGiveUpWhenConclusionNeverArrives(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	start, end := started("mac-mini-1-1", at(1)), completed("mac-mini-1-1", at(60))
	h.tr.Observe(start, end)

	began := h.clock.Now()
	h.stepUntil(40, func() bool { return h.find(end).State != StatePending })
	job := h.find(end)
	if job.State != StateUnavailable || job.Reason != ReasonTimeout || job.Name != "latex" || job.Conclusion != "" {
		t.Fatalf("諦めたあとの結果 = %+v", job)
	}
	if waited := h.clock.Now().Sub(began); waited < giveUpAfter || waited > giveUpAfter+2*maxRetryDelay {
		t.Errorf("%v で諦めた (want %v 前後)", waited, giveUpAfter)
	}
	// 間隔を空けながら待つので、問い合わせは数えるほどで、最初の 1 回のほかは 304
	reqs := h.gh.jobRequests()
	if len(reqs) < 5 || len(reqs) > 20 {
		t.Errorf("諦めるまでに %d 回問い合わせた", len(reqs))
	}
	for _, r := range reqs[1:] {
		if r.status != http.StatusNotModified {
			t.Errorf("変わっていないのに %d が返った: %+v", r.status, r)
		}
	}
	n := len(reqs)
	for range 5 {
		h.step()
	}
	if got := len(h.gh.jobRequests()); got != n {
		t.Errorf("諦めたあとに %d 回問い合わせた", got-n)
	}
}

// API のジョブと突き合わせられないまま走り続けるジョブは、間隔を空けて確かめ続ける (諦めるのは completed のあと)。
func TestUnmatchedRunningJobFallsBackToSlowRecheck(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, queued(11, "latex", at(0)))
	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	h.clock.Advance(giveUpAfter + time.Minute)
	h.step()
	n := len(h.gh.jobRequests())
	h.clock.Advance(recheckInterval - 2*time.Minute)
	h.tr.Poll(context.Background())
	if got := len(h.gh.jobRequests()); got != n {
		t.Fatalf("確かめ直す間隔の前に %d 回問い合わせた", got-n)
	}
	if job := h.find(start); job.State != StatePending || job.ID != 0 {
		t.Errorf("突き合わせられない実行中のジョブ = %+v", job)
	}

	// completed の hook が届かないまま API の側で終わっていれば、確かめ直しで結果を拾う
	h.gh.setJobs(paperRun1, finished(11, "latex", "mac-mini-1-1", at(0), at(500), "cancelled"))
	h.clock.Advance(2 * time.Minute)
	h.step()
	if job := h.find(start); job.State != StateDone || job.Conclusion != "cancelled" || job.Name != "latex" {
		t.Errorf("確かめ直しで拾った結果 = %+v", job)
	}
}

// いつまでも終わらないジョブは、セルフホストランナーのジョブの最長 (5 日) を過ぎたら追うのをやめる。
func TestRunningJobIsDroppedAfterMaxAge(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	h.clock.Advance(maxJobAge - time.Hour)
	h.step()
	if job := h.find(start); job.State != StatePending || job.Name != "latex" {
		t.Fatalf("上限の前 = %+v", job)
	}
	h.clock.Advance(time.Hour)
	h.step()
	if job := h.find(start); job.State != StateUnavailable || job.Reason != ReasonTimeout || job.Name != "latex" {
		t.Errorf("上限のあと = %+v", job)
	}
}

// total_count がおかしくても、ページを際限なくたどらない。
func TestPagingIsBounded(t *testing.T) {
	h := newHarness(t)
	h.gh.setRunnersReply(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"total_count":1000000,"runners":[{"id":%s,"name":"other","status":"online","busy":false}]}`,
			r.URL.Query().Get("page"))
	})
	h.tr.Poll(context.Background())
	if n := len(h.gh.runnerRequests()); n != maxPages {
		t.Errorf("%d ページ読んだ (want %d)", n, maxPages)
	}
}

// 最後まで読めた一覧だけが Listed に載る。打ち切った一覧は、表示 (Runners) には使うが、
// 「一覧に無い」根拠 (Listed) にはしない (docs/decisions/0035)。
func TestListedUsesOnlyCompleteLists(t *testing.T) {
	h := newHarness(t)
	if names, checkedAt := h.tr.Listed(); names != nil || !checkedAt.IsZero() {
		t.Fatalf("確かめる前 = %v、%v", names, checkedAt)
	}
	h.gh.setRunners(
		fakeRunner{ID: 2, Name: "mac-mini-1-2", Status: "offline"},
		fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online"},
		fakeRunner{ID: 7, Name: "other-1", Status: "online"},
	)
	h.step()
	names, checkedAt := h.tr.Listed()
	if want := []string{"mac-mini-1-1", "mac-mini-1-2"}; !slices.Equal(names, want) || !checkedAt.Equal(t0) {
		t.Fatalf("Listed = %v、%v (want %v、%v)", names, checkedAt, want, t0)
	}
	// 変わっていなければ 304。前の一覧は最後まで読めたものなので、時刻を進める (step が時計を進めてある)
	h.step()
	if names, checkedAt := h.tr.Listed(); len(names) != 2 || !checkedAt.Equal(t0.Add(runnersInterval)) {
		t.Fatalf("304 のあとの Listed = %v、%v", names, checkedAt)
	}

	// ページの上限で打ち切った一覧 (mac-mini-1-2 は読めなかった先にいるかもしれない)
	h.gh.setRunnersReply(func(w http.ResponseWriter, r *http.Request) {
		name := "other"
		if r.URL.Query().Get("page") == "1" {
			name = "mac-mini-1-1"
		}
		_, _ = fmt.Fprintf(w, `{"total_count":1000000,"runners":[{"id":1,"name":%q,"status":"online","busy":false}]}`, name)
	})
	h.step()
	if runners, at := h.tr.Runners(); len(runners) != 1 || !at.Equal(t0.Add(2*runnersInterval)) {
		t.Errorf("打ち切った一覧の Runners = %+v、%v", runners, at)
	}
	if names, at := h.tr.Listed(); len(names) != 2 || !at.Equal(t0.Add(runnersInterval)) {
		t.Errorf("打ち切った一覧の Listed = %v、%v (前の最後まで読めた一覧のまま)", names, at)
	}
}

// 覚えておくリポジトリの数には上限がある。
func TestRememberedRepositoriesAreBounded(t *testing.T) {
	h := newHarness(t)
	for i := range maxRepos + 50 {
		h.tr.repo("mylab/r"+strconv.Itoa(i), at(i))
	}
	if n := len(h.tr.repos); n != maxRepos {
		t.Errorf("%d 個覚えている (want %d)", n, maxRepos)
	}
	if h.tr.repos["mylab/r0"] != nil || h.tr.repos["mylab/r"+strconv.Itoa(maxRepos+49)] == nil {
		t.Error("古いものから忘れていない")
	}
}

// 5xx やネットワークの失敗は、間隔を空けてやり直す。
func TestTemporaryFailureIsRetried(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	h.gh.setJobsReply(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Server Error"}`, http.StatusBadGateway)
	})
	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	h.clock.Advance(settleDelay)
	h.step()
	h.step()
	if job := h.find(start); job.State != StatePending || job.ID != 0 {
		t.Fatalf("失敗している間 = %+v", job)
	}
	if n := len(h.gh.jobRequests()); n != 2 {
		t.Errorf("%d 回問い合わせた (want 2)", n)
	}
	h.gh.setJobsReply(nil)
	h.step()
	if job := h.find(start); job.Name != "latex" {
		t.Errorf("直ったあと = %+v", job)
	}
}

// レート制限を受けたら、応答が示す時刻までどの問い合わせもしない。
func TestRateLimitPausesEverything(t *testing.T) {
	limited := func(set func(h http.Header), status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			set(w.Header())
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		}
	}
	tests := []struct {
		name   string
		status int
		set    func(h http.Header)
		want   time.Duration
	}{
		{"secondary は Retry-After", http.StatusForbidden, func(h http.Header) { h.Set("Retry-After", "120") }, 2 * time.Minute},
		{"primary は X-RateLimit-Reset", http.StatusForbidden, func(h http.Header) {
			h.Set("X-RateLimit-Limit", "5000")
			h.Set("X-RateLimit-Remaining", "0")
			h.Set("X-RateLimit-Reset", strconv.FormatInt(t0.Add(settleDelay+10*time.Minute).Unix(), 10))
		}, 10 * time.Minute},
		{"429", http.StatusTooManyRequests, func(h http.Header) { h.Set("Retry-After", "90") }, 90 * time.Second},
		{"戻る時刻が分からなければ 1 分", http.StatusTooManyRequests, func(http.Header) {}, rateLimitPause},
		{"おかしな値でも 1 時間まで", http.StatusForbidden, func(h http.Header) { h.Set("Retry-After", "999999") }, maxPause},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
			h.tr.Poll(context.Background()) // ランナーの一覧の 1 回目
			h.gh.setJobsReply(limited(tt.set, tt.status))
			start := started("mac-mini-1-1", at(1))
			h.tr.Observe(start)
			h.clock.Advance(settleDelay)

			if d := h.tr.Poll(context.Background()); d != tt.want {
				t.Fatalf("Poll = %v、want %v", d, tt.want)
			}
			if job := h.find(start); job.State != StatePending {
				t.Errorf("レート制限でジョブを諦めた: %+v", job)
			}
			h.gh.setJobsReply(nil)
			jobs, runners := len(h.gh.jobRequests()), len(h.gh.runnerRequests())
			h.clock.Advance(tt.want - time.Second)
			h.tr.Poll(context.Background())
			if got := len(h.gh.jobRequests()) - jobs; got != 0 {
				t.Errorf("止めている間にジョブを %d 回問い合わせた", got)
			}
			if got := len(h.gh.runnerRequests()) - runners; got != 0 {
				t.Errorf("止めている間にランナーを %d 回問い合わせた", got)
			}

			h.clock.Advance(time.Second)
			h.tr.Poll(context.Background())
			if job := h.find(start); job.Name != "latex" {
				t.Errorf("戻ったあと = %+v", job)
			}
			if got := len(h.gh.runnerRequests()) - runners; got != 1 {
				t.Errorf("戻ったあとにランナーを %d 回問い合わせた (want 1)", got)
			}
		})
	}
}

// 戻る時刻の分からないレート制限が続いたら、止める長さを倍にしていく。
func TestRateLimitWithoutHintBacksOffExponentially(t *testing.T) {
	h := newHarness(t)
	h.gh.setRunnersReply(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	var got []time.Duration
	for range 8 {
		got = append(got, h.step())
	}
	want := []time.Duration{
		time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
		16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour,
	}
	if !slices.Equal(got, want) {
		t.Errorf("止めた長さ = %v、want %v", got, want)
	}
	// 1 度通れば、次はまた 1 分から
	h.gh.setRunnersReply(nil)
	h.step()
	h.gh.setRunnersReply(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	if d := h.step(); d != time.Minute {
		t.Errorf("通ったあとの最初の制限で %v 止めた (want 1 分)", d)
	}
}

// トークンはランナーの登録・設定の pull と共有するので、残りが少なくなったら自分から止める。
func TestLowRemainingQuotaPausesBeforeTheLimit(t *testing.T) {
	h := newHarness(t)
	reset := t0.Add(20 * time.Minute)
	remaining := "500"
	h.gh.setHeaders(func(hd http.Header) {
		hd.Set("X-RateLimit-Limit", "5000")
		hd.Set("X-RateLimit-Remaining", remaining)
		hd.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	})
	if d := h.tr.Poll(context.Background()); d != 20*time.Minute {
		t.Fatalf("残り 10%% で Poll = %v、want 20 分", d)
	}
	h.clock.Advance(20 * time.Minute)
	h.gh.setHeaders(func(hd http.Header) {
		hd.Set("X-RateLimit-Limit", "5000")
		hd.Set("X-RateLimit-Remaining", "501")
		hd.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Add(time.Hour).Unix(), 10))
	})
	if d := h.tr.Poll(context.Background()); d != runnersInterval {
		t.Errorf("残りが足りているのに Poll = %v", d)
	}
}

// 401 はリポジトリの側の問題ではないので、ジョブを諦めず、少し止めてやり直す。
func TestUnauthorizedPausesWithoutGivingUp(t *testing.T) {
	g := newFakeGitHub(t)
	clock := newFakeClock()
	token := "expired"
	tr, err := New(Options{
		Org: "mylab", MachineID: "mac-mini-1", BaseURL: g.srv.URL, Now: clock.Now,
		Tokens: tokenFunc(func() (string, error) { return token, nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, gh: g, clock: clock, tr: tr}
	g.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	start := started("mac-mini-1-1", at(1))
	tr.Observe(start)
	clock.Advance(settleDelay)
	if d := tr.Poll(context.Background()); d != authPause {
		t.Fatalf("401 で Poll = %v、want %v", d, authPause)
	}
	if job := h.find(start); job.State != StatePending {
		t.Errorf("401 でジョブを諦めた: %+v", job)
	}
	if n := len(g.requestsWhere(func(request) bool { return true })); n != 1 {
		t.Errorf("401 のあとも %d 回問い合わせた (want 1)", n)
	}
	token = testToken
	clock.Advance(authPause)
	h.step()
	if job := h.find(start); job.Name != "latex" {
		t.Errorf("トークンが直ったあと = %+v", job)
	}
}

// tokenFunc は関数を TokenSource にする。
type tokenFunc func() (string, error)

func (f tokenFunc) Token(context.Context) (string, error) { return f() }

// トークンを取れないときは一時的な失敗として扱い、GitHub へは何も送らない。
func TestTokenFailureIsTemporary(t *testing.T) {
	g := newFakeGitHub(t)
	clock := newFakeClock()
	tr, err := New(Options{
		Org: "mylab", MachineID: "mac-mini-1", BaseURL: g.srv.URL, Now: clock.Now,
		Tokens: tokenFunc(func() (string, error) { return "", errors.New("鍵が無い") }),
	})
	if err != nil {
		t.Fatal(err)
	}
	start := started("mac-mini-1-1", at(1))
	tr.Observe(start)
	clock.Advance(settleDelay)
	tr.Poll(context.Background())
	if job, _ := tr.Find(start); job.State != StatePending {
		t.Errorf("トークンを取れないだけでジョブを諦めた: %+v", job)
	}
	if n := len(g.requestsWhere(func(request) bool { return true })); n != 0 {
		t.Errorf("トークンなしで %d 回問い合わせた", n)
	}
}

// リダイレクトはたどらない (たどった先へトークンを送らない)。
func TestRedirectIsNotFollowed(t *testing.T) {
	h := newHarness(t)
	elsewhere := 0
	other := newFakeGitHub(t)
	other.setHeaders(func(http.Header) { elsewhere++ })
	h.gh.setJobsReply(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL+"/repos/mylab/paper/actions/runs/1/attempts/1/jobs", http.StatusMovedPermanently)
	})
	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	h.clock.Advance(settleDelay)
	h.step()
	if elsewhere != 0 {
		t.Errorf("リダイレクト先へ %d 回問い合わせた", elsewhere)
	}
	if job := h.find(start); job.State != StateUnavailable {
		t.Errorf("リダイレクトされたジョブ = %+v", job)
	}
}

// hook の値は信用できない入力なので、問い合わせに使えないイベントは無視する。
func TestObserveIgnoresUnusableEvents(t *testing.T) {
	h := newHarness(t)
	good := started("mac-mini-1-1", at(1))
	bad := []jobhook.Event{
		inRepo(good, "", 1),
		inRepo(good, "mylab", 1),
		inRepo(good, "mylab/paper/../../orgs/mylab", 1),
		inRepo(good, "mylab/..", 1),
		inRepo(good, "mylab/paper?x=1", 1),
		inRepo(good, "mylab/paper", 0),
		{Kind: jobhook.Started, At: at(1), Repo: "mylab/paper", RunID: 1},              // ランナー名が無い
		{Kind: jobhook.Started, Runner: "mac-mini-1-1", Repo: "mylab/paper", RunID: 1}, // 時刻が無い
		{Kind: "queued", At: at(1), Runner: "mac-mini-1-1", Repo: "mylab/paper", RunID: 1},
		started("mac-mini-1-1", t0.Add(-maxJobAge-time.Hour)), // 読み直しで出てきた、古すぎる開始
	}
	h.tr.Observe(bad...)
	if jobs := h.tr.Jobs(); len(jobs) != 0 {
		t.Fatalf("使えないイベントを覚えた: %+v", jobs)
	}
	h.clock.Advance(settleDelay)
	h.step()
	if n := len(h.gh.jobRequests()); n != 0 {
		t.Errorf("使えないイベントで %d 回問い合わせた", n)
	}
	if _, ok := h.tr.Find(bad[0]); ok {
		t.Error("使えないイベントを Find で引けた")
	}
}

// RunAttempt が取れなかったイベントは、試行を指定しない API (最新の試行) で引く。
func TestMissingAttemptUsesRunJobs(t *testing.T) {
	h := newHarness(t)
	start := started("mac-mini-1-1", at(1))
	start.RunAttempt = 0
	h.tr.Observe(start)
	h.clock.Advance(settleDelay)
	h.step()
	reqs := h.gh.jobRequests()
	if len(reqs) != 1 || reqs[0].path != "/repos/mylab/paper/actions/runs/1/jobs" {
		t.Errorf("問い合わせ = %+v", reqs)
	}
}

// completed の hook を取りこぼしても、同じランナーの次の started で前のジョブを終わったものとして扱う。
func TestNextStartOnSameRunnerFinishesThePreviousJob(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	first := started("mac-mini-1-1", at(1))
	h.tr.Observe(first)
	h.clock.Advance(settleDelay)
	h.step()

	h.gh.setJobs(paperRun1, finished(11, "latex", "mac-mini-1-1", at(0), at(90), "success"))
	h.gh.setJobs("mylab/paper/2/1", running(12, "latex", "mac-mini-1-1", at(100)))
	second := inRepo(started("mac-mini-1-1", at(101)), "mylab/paper", 2)
	h.tr.Observe(second)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(first); job.State != StateDone || job.Conclusion != "success" || !job.HookCompletedAt.IsZero() {
		t.Errorf("前のジョブ = %+v", job)
	}
	if job := h.find(second); job.State != StatePending || job.ID != 12 {
		t.Errorf("次のジョブ = %+v", job)
	}
}

// started を受けていないジョブも、completed だけで結果を引く。
func TestCompletedWithoutStarted(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1,
		finished(11, "test (a)", "mac-mini-1-1", at(0), at(30), "success"),
		finished(12, "test (b)", "mac-mini-1-1", at(200), at(260), "failure"),
	)
	end := completed("mac-mini-1-1", at(259))
	h.tr.Observe(end)
	h.clock.Advance(settleDelay)
	h.step()
	job := h.find(end)
	if job.State != StateDone || job.Name != "test (b)" || job.Conclusion != "failure" || !job.HookStartedAt.IsZero() {
		t.Errorf("completed だけのジョブ = %+v", job)
	}
}

// 覚えておくジョブには上限があり、古いものから忘れる。受け口が偽のイベントで埋まっても育ち続けない。
func TestOldJobsAreForgotten(t *testing.T) {
	h := newHarness(t)
	var events []jobhook.Event
	for i := range maxJobs + 10 {
		events = append(events, inRepo(started("mac-mini-1-"+strconv.Itoa(i), at(i)), "mylab/paper", int64(100+i)))
		h.gh.setJobs("mylab/paper/" + strconv.Itoa(100+i) + "/1")
	}
	h.tr.Observe(events...)
	jobs := h.tr.Jobs()
	if len(jobs) != maxJobs {
		t.Fatalf("%d 件覚えている (want %d)", len(jobs), maxJobs)
	}
	if jobs[0].RunID != 110 || jobs[len(jobs)-1].RunID != int64(100+maxJobs+9) {
		t.Errorf("残ったのは run %d 〜 %d", jobs[0].RunID, jobs[len(jobs)-1].RunID)
	}
	if _, ok := h.tr.Find(events[0]); ok {
		t.Error("忘れたはずのジョブを引けた")
	}
	// 忘れたジョブは問い合わせない
	h.clock.Advance(settleDelay)
	h.step()
	for _, r := range h.gh.jobRequests() {
		if r.path == "/repos/mylab/paper/actions/runs/100/attempts/1/jobs" {
			t.Errorf("忘れたジョブを問い合わせた: %+v", r)
		}
	}
	if n := len(h.gh.jobRequests()); n != maxJobs {
		t.Errorf("%d 回問い合わせた (want %d)", n, maxJobs)
	}
}

// 結果の出たジョブを、まだ待っているジョブより先に忘れる。
func TestFinishedJobsAreForgottenFirst(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
	waiting := started("mac-mini-1-1", at(1))
	h.tr.Observe(waiting)
	var events []jobhook.Event
	for i := range maxJobs {
		events = append(events, inRepo(started("other-"+strconv.Itoa(i), at(i)), "mylab/secret", int64(100+i)))
	}
	h.tr.Observe(events[0])
	h.clock.Advance(settleDelay)
	h.step() // mylab/secret は読めないので、以後のジョブはすぐに諦める
	h.tr.Observe(events[1:]...)
	if _, ok := h.tr.Find(waiting); !ok {
		t.Error("待っているジョブを、諦めたジョブより先に忘れた")
	}
}

func TestRunnersAreFilteredAndMapped(t *testing.T) {
	h := newHarness(t)
	h.gh.setRunners(
		fakeRunner{ID: 5, Name: "mac-mini-1-10", Status: "online"},
		fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online", Busy: true},
		fakeRunner{ID: 2, Name: "mac-mini-1-2", Status: "offline"},
		fakeRunner{ID: 3, Name: "mac-mini-1-3", Status: "offline", Busy: true},
		// ほかのマシンと、pochi が付けたのではない名前
		fakeRunner{ID: 7, Name: "mac-mini-10-1", Status: "online", Busy: true},
		fakeRunner{ID: 8, Name: "mac-mini-1", Status: "online"},
		fakeRunner{ID: 9, Name: "mac-mini-1-a", Status: "online"},
		fakeRunner{ID: 10, Name: "xmac-mini-1-1", Status: "online"},
	)
	if runners, checkedAt := h.tr.Runners(); runners != nil || !checkedAt.IsZero() {
		t.Fatalf("確かめる前 = %+v、%v", runners, checkedAt)
	}
	h.tr.Poll(context.Background())
	runners, checkedAt := h.tr.Runners()
	want := []Runner{
		{ID: 1, Name: "mac-mini-1-1", State: RunnerBusy},
		{ID: 2, Name: "mac-mini-1-2", State: RunnerOffline},
		{ID: 3, Name: "mac-mini-1-3", State: RunnerOffline},
		{ID: 5, Name: "mac-mini-1-10", State: RunnerIdle},
	}
	if !slices.Equal(runners, want) {
		t.Errorf("Runners = %+v、want %+v", runners, want)
	}
	if !checkedAt.Equal(t0) {
		t.Errorf("checkedAt = %v、want %v", checkedAt, t0)
	}
}

// マシン ID に正規表現の記号が入っていても、文字どおりに比べる。
func TestRunnerNameIsMatchedLiterally(t *testing.T) {
	g := newFakeGitHub(t)
	g.setRunners(
		fakeRunner{ID: 1, Name: "lab.mac-1", Status: "online"},
		fakeRunner{ID: 2, Name: "labxmac-1", Status: "online"},
	)
	tr, err := New(Options{Org: "mylab", MachineID: "lab.mac", Tokens: ghauth.StaticToken(testToken), BaseURL: g.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	tr.Poll(context.Background())
	if runners, _ := tr.Runners(); len(runners) != 1 || runners[0].ID != 1 {
		t.Errorf("Runners = %+v", runners)
	}
}

func TestRunnersArePaged(t *testing.T) {
	h := newHarness(t)
	var runners []fakeRunner
	for i := range 230 {
		runners = append(runners, fakeRunner{ID: int64(i), Name: "other-" + strconv.Itoa(i), Status: "online"})
	}
	runners[229] = fakeRunner{ID: 229, Name: "mac-mini-1-1", Status: "online"}
	h.gh.setRunners(runners...)
	h.tr.Poll(context.Background())
	if got, _ := h.tr.Runners(); len(got) != 1 || got[0].ID != 229 {
		t.Errorf("Runners = %+v", got)
	}
	if n := len(h.gh.runnerRequests()); n != 3 {
		t.Errorf("%d ページ読んだ (want 3)", n)
	}
}

// hook が届いていないのに busy のランナーがある間だけ、間隔を詰める。
func TestRunnersPollInterval(t *testing.T) {
	h := newHarness(t)
	h.gh.setRunners(fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online"})
	if d := h.step(); d != runnersInterval {
		t.Errorf("idle のときの間隔 = %v、want %v", d, runnersInterval)
	}
	// 変わっていなければ 304 で済ませ、確かめた時刻だけ進める
	if d := h.step(); d != runnersInterval {
		t.Errorf("304 のあとの間隔 = %v", d)
	}
	reqs := h.gh.runnerRequests()
	if len(reqs) != 2 || reqs[1].status != http.StatusNotModified {
		t.Fatalf("ランナーの問い合わせ = %+v", reqs)
	}
	if _, checkedAt := h.tr.Runners(); !checkedAt.Equal(t0.Add(runnersInterval)) {
		t.Errorf("304 のあとの checkedAt = %v", checkedAt)
	}

	// hook の started が無いまま busy になった: hook が届いていないとみる
	h.gh.setRunners(fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online", Busy: true})
	if d := h.step(); d != runnersBusyInterval {
		t.Errorf("hook なしで busy のときの間隔 = %v、want %v", d, runnersBusyInterval)
	}
	if runners, _ := h.tr.Runners(); len(runners) != 1 || runners[0].State != RunnerBusy {
		t.Errorf("Runners = %+v", runners)
	}

	// hook で開始を拾えていれば、詰めない
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", h.clock.Now()))
	h.tr.Observe(started("mac-mini-1-1", h.clock.Now()))
	if d := h.step(); d != settleDelay { // ランナーの問い合わせ。次の用事はジョブの問い合わせ
		t.Fatalf("started を受けた直後の Poll = %v、want %v", d, settleDelay)
	}
	if d := h.step(); d != runnersInterval-settleDelay { // ジョブの問い合わせ。次の用事はランナーの問い合わせ
		t.Errorf("hook で拾えているときの間隔 = %v、want %v", d+settleDelay, runnersInterval)
	}
}

// 時刻の来た問い合わせがいくつもあるときは、新しく受けたジョブを先にする。
func TestNewestJobIsQueriedFirst(t *testing.T) {
	h := newHarness(t)
	h.gh.setJobs("mylab/paper/100/1")
	h.gh.setJobs("mylab/paper/200/1")
	h.tr.Observe(
		inRepo(started("mac-mini-1-1", at(1)), "mylab/paper", 100),
		inRepo(started("mac-mini-1-2", at(2)), "mylab/paper", 200),
	)
	h.clock.Advance(settleDelay)
	h.step()
	var paths []string
	for _, r := range h.gh.jobRequests() {
		paths = append(paths, r.path)
	}
	want := []string{
		"/repos/mylab/paper/actions/runs/200/attempts/1/jobs",
		"/repos/mylab/paper/actions/runs/100/attempts/1/jobs",
	}
	if !slices.Equal(paths, want) {
		t.Errorf("問い合わせた順 = %v、want %v", paths, want)
	}
}

// hook の時刻から外れたジョブは、同じランナーのものでも相手にしない。
func TestJobsOutsideTheHookTimeAreNotCandidates(t *testing.T) {
	h := newHarness(t)
	// 同じランナーがこの試行で前に走らせたジョブ (その hook は受けていない) だけが、API に映っている
	h.gh.setJobs(paperRun1, finished(11, "test (a)", "mac-mini-1-1", at(0), at(30), "success"))
	late := started("mac-mini-1-1", at(200))
	h.tr.Observe(late)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(late); job.ID != 0 || job.State != StatePending {
		t.Errorf("hook より前に終わったジョブを相手にした: %+v", job)
	}

	// hook よりずっと後に始まったジョブも相手にしない
	h.gh.setJobs("mylab/paper/2/1", running(21, "test (b)", "mac-mini-1-2", at(300)))
	early := inRepo(started("mac-mini-1-2", at(1)), "mylab/paper", 2)
	h.tr.Observe(early)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(early); job.ID != 0 || job.State != StatePending {
		t.Errorf("hook より後に始まったジョブを相手にした: %+v", job)
	}

	// 時計のずれの見込みの中なら相手にする
	h.gh.setJobs("mylab/paper/3/1", running(31, "test (c)", "mac-mini-1-3", at(400).Add(clockSlack)))
	skewed := inRepo(started("mac-mini-1-3", at(400)), "mylab/paper", 3)
	h.tr.Observe(skewed)
	h.clock.Advance(settleDelay)
	h.step()
	if job := h.find(skewed); job.ID != 31 {
		t.Errorf("時計のずれの見込みの中のジョブを相手にしなかった: %+v", job)
	}
}

// ランナーの一覧を読めない間は、最後に読めた内容のまま、確かめた時刻が進まなくなる。
func TestRunnersDeniedKeepsLastKnownList(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			h := newHarness(t)
			h.gh.setRunners(fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online"})
			h.step()
			h.gh.setRunnersReply(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
			})
			if d := h.step(); d != runnersDeniedInterval {
				t.Errorf("読めなかったあとの間隔 = %v、want %v", d, runnersDeniedInterval)
			}
			runners, checkedAt := h.tr.Runners()
			if len(runners) != 1 || !checkedAt.Equal(t0) {
				t.Errorf("Runners = %+v、checkedAt = %v", runners, checkedAt)
			}
			// ランナーの一覧を読めなくても、ジョブの補完は続ける
			h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))
			start := started("mac-mini-1-1", at(1))
			h.tr.Observe(start)
			h.clock.Advance(settleDelay)
			h.step()
			if job := h.find(start); job.Name != "latex" {
				t.Errorf("ジョブ = %+v", job)
			}
		})
	}
}

func TestSubscribeNotifiesOnChange(t *testing.T) {
	h := newHarness(t)
	changed, cancel := h.tr.Subscribe()
	notified := func() bool {
		select {
		case <-changed:
			return true
		default:
			return false
		}
	}
	h.gh.setRunners(fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online"})
	h.gh.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))

	h.step()
	if !notified() {
		t.Error("ランナーの一覧が入ったのに通知が無い")
	}
	runners, checkedAt := h.tr.Runners()
	// 一覧の中身が同じでも、確かめた時刻が進んだら知らせる (#62)
	h.tr.Poll(context.Background())
	if got, at := h.tr.Runners(); !slices.Equal(got, runners) || !at.After(checkedAt) {
		t.Fatalf("一覧 = %v (確かめた時刻 %v)。中身は同じで時刻だけ進むはず", got, at)
	}
	if !notified() {
		t.Error("確かめた時刻が進んだのに通知が無い")
	}
	// 時刻の来ていない Poll は何も問い合わせないので、知らせない
	h.tr.Poll(context.Background())
	if notified() {
		t.Error("何も変わっていないのに通知が来た")
	}
	// ほかのマシンのランナーが変わっても、このマシンの分の一覧は変わらない
	h.clock.Advance(runnersInterval)
	runners, _ = h.tr.Runners()
	h.gh.setRunners(
		fakeRunner{ID: 1, Name: "mac-mini-1-1", Status: "online"},
		fakeRunner{ID: 7, Name: "mac-mini-2-1", Status: "online", Busy: true},
	)
	h.tr.Poll(context.Background())
	if reqs := h.gh.runnerRequests(); reqs[len(reqs)-1].status != http.StatusOK {
		t.Fatalf("一覧が変わったのに %d が返った", reqs[len(reqs)-1].status)
	}
	if got, _ := h.tr.Runners(); !slices.Equal(got, runners) {
		t.Errorf("ほかのマシンのランナーで一覧が変わった: %v", got)
	}
	notified()
	start := started("mac-mini-1-1", at(1))
	h.tr.Observe(start)
	if !notified() {
		t.Error("ジョブを覚えたのに通知が無い")
	}
	h.tr.Observe(start)
	if notified() {
		t.Error("同じイベントで通知が来た")
	}
	h.clock.Advance(settleDelay)
	h.tr.Poll(context.Background())
	if !notified() {
		t.Error("ジョブ名が入ったのに通知が無い")
	}
	cancel()
	h.tr.Observe(completed("mac-mini-1-1", at(30)))
	if notified() {
		t.Error("cancel のあとに通知が来た")
	}
}

// Run は After で待ち、Observe で待ちを切り上げる。実時間は待たない。
func TestRunWaitsAndWakesOnObserve(t *testing.T) {
	g := newFakeGitHub(t)
	clock := newFakeClock()
	asked := make(chan time.Duration)
	fire := make(chan time.Time)
	tr, err := New(Options{
		Org: "mylab", MachineID: "mac-mini-1", Tokens: ghauth.StaticToken(testToken), BaseURL: g.srv.URL, Now: clock.Now,
		After: func(d time.Duration) <-chan time.Time {
			asked <- d
			return fire
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	g.setJobs(paperRun1, running(11, "latex", "mac-mini-1-1", at(0)))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- tr.Run(ctx) }()

	if d := <-asked; d != runnersInterval {
		t.Errorf("最初の待ち = %v、want %v", d, runnersInterval)
	}
	// イベントが入ると、待ちを切り上げて次の用事までの時間を数え直す
	start := started("mac-mini-1-1", at(1))
	tr.Observe(start)
	if d := <-asked; d != settleDelay {
		t.Errorf("Observe のあとの待ち = %v、want %v", d, settleDelay)
	}
	clock.Advance(settleDelay)
	fire <- clock.Now()
	<-asked
	if job, _ := tr.Find(start); job.Name != "latex" {
		t.Errorf("Run が補完した結果 = %+v", job)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v、want context.Canceled", err)
	}
}

func TestNewRejectsBadOptions(t *testing.T) {
	good := Options{Org: "mylab", MachineID: "mac-mini-1", Tokens: ghauth.StaticToken(testToken)}
	if _, err := New(good); err != nil {
		t.Fatalf("New(正しい設定): %v", err)
	}
	for name, edit := range map[string]func(*Options){
		"トークンの取得元が無い":      func(o *Options) { o.Tokens = nil },
		"organization が空":  func(o *Options) { o.Org = "" },
		"organization にパス": func(o *Options) { o.Org = "mylab/../x" },
		"マシン ID が無い":       func(o *Options) { o.MachineID = "" },
	} {
		opts := good
		edit(&opts)
		if _, err := New(opts); err == nil {
			t.Errorf("%s: エラーにならない", name)
		}
	}
}

// 送るヘッダーが GitHub の求める形になっていること。
func TestRequestHeaders(t *testing.T) {
	h := newHarness(t)
	var got http.Header
	h.gh.setRunnersReply(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = fmt.Fprint(w, `{"total_count":0,"runners":[]}`)
	})
	h.tr.Poll(context.Background())
	for key, want := range map[string]string{
		"Authorization":        "Bearer " + testToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           "pochi",
	} {
		if got.Get(key) != want {
			t.Errorf("%s = %q、want %q", key, got.Get(key), want)
		}
	}
}

package jobinfo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobhook"
)

var (
	// ErrRunRejected は対象外の hook、または許可先と異なる実行。追跡を始めない。
	ErrRunRejected = errors.New("jobinfo: 対象外のワークフロー実行")
	// ErrRunSuperseded は GitHub で次の試行が始まった。古い試行は更新をやめる。
	ErrRunSuperseded = errors.New("jobinfo: 後の試行が始まった")
	// ErrRunUnconfirmed は一覧の欠けや割り当ての反映待ち。前回の結果で代用しない。
	ErrRunUnconfirmed = errors.New("jobinfo: 実行全体をまだ確認できない")
	// ErrRunPaused は認証または API の残量による休止。RunReader.RetryAt まで待つ。
	ErrRunPaused = errors.New("jobinfo: 実行の問い合わせを休止中")
)

// RunTarget は管理者が許可したリポジトリと、同じ投稿先を使うマシン ID の集合。
// hook の値からは作らない。名前の再利用を見分けるため GitHub の数値 ID も照合する。
type RunTarget struct {
	Repo     string
	RepoID   int64
	Machines []string
}

// WorkflowRun は 1 試行を確認した結果。Jobs はホストランナーや後続ジョブも含む。
// Candidates だけを担当の判断に渡す。未確定の結果は空文字列。
type WorkflowRun struct {
	RepoID, ID, Number            int64
	Attempt                       int
	Name, URL, Status, Conclusion string
	CheckedAt                     time.Time
	Jobs                          []RunJob
	Candidates                    []RunCandidate
}

// Done は run 全体の結果が確定したか。個々のジョブの終了からは推測しない。
func (r WorkflowRun) Done() bool { return r.Status == "completed" && r.Conclusion != "" }

// RunJob は試行中の 1 ジョブ。未割り当ての Runner は空。時刻不明はゼロ値。
type RunJob struct {
	ID                               int64
	Name, Runner, Status, Conclusion string
	StartedAt, CompletedAt           time.Time
}

// RunCandidate は連携対象のマシンに割り当てられたジョブ。
type RunCandidate struct {
	ID        int64
	Machine   string
	StartedAt time.Time
}

// RunReader は同じマシンの全 RunWatch の HTTP 要求を直列化する。
// Tracker の Poll とは別に動き、認証元だけを共有する。
type RunReader struct {
	client    *client
	org, self string
	since     time.Time
	mu        sync.Mutex
}

// NewRunReader は通知を始める時点で 1 回呼ぶ。hook の受け口の古い行を新規扱いしない。
func (t *Tracker) NewRunReader() *RunReader {
	c := newClient(t.opts)
	c.budget = &apiPause{}
	return &RunReader{client: c, org: t.opts.Org, self: t.opts.MachineID, since: c.now().Truncate(time.Second)}
}

// RetryAt は制限による休止の期限。ゼロまたは過去の時刻なら再開できる。
func (r *RunReader) RetryAt() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.client.budget.pauseUntil
}

// RunWatch は開始 hook で知った 1 試行の読み手。ETag は試行間で共有しない。
type RunWatch struct {
	reader *RunReader
	target RunTarget
	key    attemptKey
	runner string
	start  time.Time
	run    apiRun
	tag    string
	jobs   attempt
}

// 末尾の連番まで照合する。例えば mac-1-2 は mac のランナーではない。
var numberedRunner = regexp.MustCompile(`^([a-z0-9](?:[a-z0-9-]{0,22}[a-z0-9])?)-[1-9][0-9]{0,2}$`)

func (t RunTarget) machine(runner string) string {
	if m := numberedRunner.FindStringSubmatch(runner); m != nil && slices.Contains(t.Machines, m[1]) {
		return m[1]
	}
	return ""
}

// Track は新着の開始だけを受け付ける。ネットワークには触れない。
func (r *RunReader) Track(target RunTarget, start jobhook.Event) (*RunWatch, error) {
	org, _, _ := strings.Cut(target.Repo, "/")
	if target.RepoID <= 0 || !validRepo(target.Repo) || !strings.EqualFold(org, r.org) ||
		!strings.EqualFold(target.Repo, start.Repo) || target.machine(start.Runner) != r.self ||
		start.Kind != jobhook.Started || start.RunID <= 0 || start.RunAttempt <= 0 ||
		start.At.Before(r.since) || start.At.After(r.client.now().Add(clockSlack)) {
		return nil, ErrRunRejected
	}
	target.Machines = slices.Clone(target.Machines)
	return &RunWatch{
		reader: r, target: target, key: attemptKey{target.Repo, start.RunID, start.RunAttempt},
		runner: start.Runner, start: start.At,
	}, nil
}

type apiRun struct {
	ID         int64  `json:"id"`
	Attempt    int    `json:"run_attempt"`
	Number     int64  `json:"run_number"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Repository struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// Poll は呼び出すたびに全体を照合する。完了後の最終確認にも使える。
// 途中のページや古い試行を呼び出し側に渡さない。
func (w *RunWatch) Poll(ctx context.Context) (WorkflowRun, error) {
	r := w.reader
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return WorkflowRun{}, err
	}
	run, err := w.read(ctx)
	if ctx.Err() != nil {
		return WorkflowRun{}, ctx.Err()
	}
	if errors.Is(err, ErrRunPaused) {
		return WorkflowRun{}, ErrRunPaused
	}
	// 応答本文・トークン取得元のエラーを通知側に渡さない。
	var ae *apiError
	if errors.As(err, &ae) {
		switch ae.kind {
		case errRateLimit, errAuth:
			return WorkflowRun{}, ErrRunPaused
		case errNoAccess, errNotFound:
			return WorkflowRun{}, ErrRunRejected
		default:
			return WorkflowRun{}, ErrRunUnconfirmed
		}
	}
	return run, err
}

func (w *RunWatch) read(ctx context.Context) (WorkflowRun, error) {
	c := w.reader.client
	// 試行を固定して全ページを読み、最後に run を確かめる。途中で再実行された場合もここで止める。
	page, err := c.listJobs(ctx, w.key, w.jobs.etag)
	if err != nil {
		return WorkflowRun{}, err
	}
	if page.truncated || page.incomplete {
		return WorkflowRun{}, ErrRunUnconfirmed
	}
	if !page.notModified {
		w.jobs = attempt{etag: page.etag, jobs: page.items}
	}
	path := "/" + w.key.repo + "/actions/runs/" + strconv.FormatInt(w.key.runID, 10)
	resp, err := c.get(ctx, "/repos"+path, w.tag)
	if err != nil {
		return WorkflowRun{}, err
	}
	if !resp.notModified {
		var latest apiRun
		if json.Unmarshal(resp.body, &latest) != nil {
			return WorkflowRun{}, ErrRunUnconfirmed
		}
		w.run, w.tag = latest, resp.etag
	} else if w.tag == "" {
		return WorkflowRun{}, ErrRunUnconfirmed
	}
	run := w.run
	if run.ID <= 0 || run.Repository.ID <= 0 || run.Repository.FullName == "" {
		return WorkflowRun{}, ErrRunUnconfirmed
	}
	if run.ID != w.key.runID || run.Repository.ID != w.target.RepoID || !strings.EqualFold(run.Repository.FullName, w.key.repo) {
		return WorkflowRun{}, ErrRunRejected
	}
	if run.Attempt > w.key.attempt {
		return WorkflowRun{}, ErrRunSuperseded
	}
	if run.Attempt < w.key.attempt || run.Status == "" {
		return WorkflowRun{}, ErrRunUnconfirmed
	}
	out := WorkflowRun{
		RepoID: run.Repository.ID, ID: run.ID, Attempt: run.Attempt, Number: run.Number,
		Name: run.Name, URL: "https://github.com" + path,
		Status: run.Status, Conclusion: run.Conclusion, CheckedAt: c.now(),
	}
	if !w.collect(&out) {
		return WorkflowRun{}, ErrRunUnconfirmed
	}
	return out, nil
}

func (w *RunWatch) collect(out *WorkflowRun) bool {
	seen := make(map[int64]bool, len(w.jobs.jobs))
	local := false
	for _, j := range w.jobs.jobs {
		if j.ID <= 0 || seen[j.ID] || j.RunID != w.key.runID || (j.RunAttempt != 0 && j.RunAttempt != w.key.attempt) {
			return false
		}
		seen[j.ID] = true
		out.Jobs = append(out.Jobs, RunJob{ID: j.ID, Name: j.Name, Runner: j.RunnerName, Status: j.Status,
			Conclusion: j.Conclusion, StartedAt: j.StartedAt, CompletedAt: j.CompletedAt})
		machine := w.target.machine(j.RunnerName)
		if machine == "" {
			continue
		}
		// queued でも started_at が入ることがある。表示には残すが、開始の裏付けには使わない。
		if j.Status != "in_progress" && j.Status != "completed" {
			continue
		}
		if j.StartedAt.IsZero() {
			return false
		}
		out.Candidates = append(out.Candidates, RunCandidate{ID: j.ID, Machine: machine, StartedAt: j.StartedAt})
		if j.RunnerName == w.runner && !w.start.Before(j.StartedAt.Add(-clockSlack)) &&
			(j.CompletedAt.IsZero() || !w.start.After(j.CompletedAt.Add(clockSlack))) {
			local = true
		}
	}
	slices.SortFunc(out.Candidates, func(a, b RunCandidate) int { return cmp.Compare(a.ID, b.ID) })
	return local
}

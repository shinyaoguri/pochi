package jobinfo

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// QueueReader は監視の補完と別の時計・予算で動く。1台分の busy は待ち件数に換算しない。
type QueueReader struct {
	c         *client
	org, self string
	runs      map[string]listResult[queueRun]
}

type queueRun struct {
	ID    int64 `json:"id"`
	Actor struct {
		Login string `json:"login"`
	} `json:"actor"`
	Trigger struct {
		Login string `json:"login"`
	} `json:"triggering_actor"`
}

func (t *Tracker) NewQueueReader() *QueueReader {
	c := newClient(t.opts)
	c.budget = &apiPause{}
	return &QueueReader{c: c, org: t.opts.Org, self: t.opts.MachineID, runs: make(map[string]listResult[queueRun])}
}

var errIncompleteQueue = errors.New("待ち候補の全件を確認できない")

func complete[T any](r listResult[T], err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	if r.incomplete || r.truncated || r.notModified || r.items == nil {
		return nil, errIncompleteQueue
	}
	return r.items, nil
}

// 実行中の run にも、まだ割り当てられていない別の job がある。
func (q *QueueReader) active(ctx context.Context, path string) ([]queueRun, error) {
	prev := q.runs[path]
	res, err := list(ctx, q.c, path, "実行", prev.etag, func(p struct {
		Total int        `json:"total_count"`
		Runs  []queueRun `json:"workflow_runs"`
	}) (int, []queueRun) {
		if p.Runs == nil {
			return -1, nil
		}
		return p.Total, p.Runs
	})
	if res.notModified && prev.etag != "" {
		return prev.items, nil
	}
	if err != nil {
		return nil, err
	}
	if res.incomplete || res.truncated {
		return nil, errIncompleteQueue
	}
	q.runs[path] = res
	return res.items, nil
}

func (q *QueueReader) Read(ctx context.Context, peers []string) ([]string, error) {
	runners, err := complete(q.c.listRunners(ctx, q.org, ""))
	if err != nil {
		return nil, err
	}
	var pool []apiRunner
	for _, r := range runners {
		i := strings.LastIndexByte(r.Name, '-')
		if i < 1 || i == len(r.Name)-1 || !orgRE.MatchString(r.Name) || strings.Trim(r.Name[i+1:], "0123456789") != "" {
			continue
		}
		if r.Name[:i] == q.self || slices.Contains(peers, r.Name[:i]) {
			if r.Labels == nil {
				return nil, errIncompleteQueue
			}
			pool = append(pool, r)
		}
	}
	if len(pool) == 0 {
		return nil, errIncompleteQueue
	}
	type repo struct {
		Name     string `json:"full_name"`
		Archived bool   `json:"archived"`
		Disabled bool   `json:"disabled"`
	}
	repos, err := complete(list(ctx, q.c, "/installation/repositories", "対象", "", func(p struct {
		Total int    `json:"total_count"`
		Repos []repo `json:"repositories"`
	}) (int, []repo) {
		return p.Total, p.Repos
	}))
	if err != nil {
		return nil, err
	}
	waiting := map[int64]string{}
	activePaths := map[string]bool{}
	for _, r := range repos {
		if r.Archived || r.Disabled || !validRepo(r.Name) || !strings.EqualFold(strings.SplitN(r.Name, "/", 2)[0], q.org) {
			continue
		}
		seen := map[int64]bool{}
		for _, status := range []string{"queued", "in_progress"} {
			path := "/repos/" + r.Name + "/actions/runs?status=" + status
			activePaths[path] = true
			runs, err := q.active(ctx, path)
			if err != nil {
				return nil, err
			}
			for _, run := range runs {
				if run.ID <= 0 {
					return nil, errIncompleteQueue
				}
				if seen[run.ID] {
					continue
				}
				seen[run.ID] = true
				jobs, err := q.c.listJobs(ctx, attemptKey{repo: r.Name, runID: run.ID}, "")
				if err != nil {
					return nil, err
				}
				if jobs.incomplete || jobs.truncated || jobs.notModified {
					return nil, errIncompleteQueue
				}
				for _, j := range jobs.items {
					if j.ID <= 0 || j.Status != "queued" || j.RunnerName != "" || j.RunnerID != 0 || !matchesPool(pool, j.Labels) {
						continue
					}
					name := run.Trigger.Login
					if name == "" {
						name = run.Actor.Login
					}
					waiting[j.ID] = name
				}
			}
		}
	}
	for path := range q.runs {
		if !activePaths[path] {
			delete(q.runs, path)
		}
	}
	ids := make([]int64, 0, len(waiting))
	for id := range waiting {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, waiting[id])
	}
	return out, nil
}

func matchesPool(pool []apiRunner, labels []string) bool {
	if len(labels) == 0 {
		return false
	}
next:
	for _, r := range pool {
		for _, want := range labels {
			found := false
			for _, l := range r.Labels {
				if strings.EqualFold(l.Name, want) {
					found = true
					break
				}
			}
			if !found {
				continue next
			}
		}
		return true
	}
	return false
}

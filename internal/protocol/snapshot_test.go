package protocol_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
)

func ptr[T any](v T) *T { return &v }

// fullSnapshot は、null になりうるフィールドをすべて埋めた snapshot。
func fullSnapshot() protocol.Snapshot {
	s := protocol.NewSnapshot()
	s.Machine = protocol.Machine{ID: "mac-mini-1", DisplayName: "ぽち 1 号"}
	s.State = protocol.Working
	s.Runners = []protocol.Runner{{
		Name: "mac-mini-1-1", Scope: "org:mylab", Status: protocol.RunnerBusy,
		Job: &protocol.Job{
			Repo: "mylab/paper", Workflow: "build", Job: ptr("latex"),
			Actor: "alice", Event: "pull_request", Ref: "feat/login",
			StartedAt: time.Date(2026, 12, 2, 12, 34, 56, 0, time.UTC),
			URL:       ptr("https://github.com/mylab/paper/actions/runs/1/job/2"),
		},
	}}
	s.Recent = []protocol.RecentJob{{
		Repo: "mylab/paper", Workflow: "build", Actor: "dependabot[bot]", Event: "push", Ref: "main",
		Conclusion: ptr(protocol.ConclusionSuccess),
		FinishedAt: time.Date(2026, 12, 2, 12, 30, 0, 0, time.UTC),
	}}
	s.Host = &protocol.Host{CPU: 0.82, Mem: 0.61, Thermal: protocol.ThermalNominal}
	s.Sync = protocol.Sync{
		Status: protocol.SyncOK, Revision: ptr("9b8e7d6"),
		CheckedAt: ptr(time.Date(2026, 12, 2, 12, 35, 0, 0, time.UTC)),
	}
	return s
}

func TestSnapshotMatchesSchema(t *testing.T) {
	schema := schematest.LoadSnapshot(t)
	empty := protocol.NewSnapshot()
	nullable := fullSnapshot()
	nullable.Runners[0].Job.Job = nil
	nullable.Runners[0].Job.URL = nil
	nullable.Recent[0].Conclusion = nil
	idle := fullSnapshot()
	idle.Runners[0].Job = nil
	for name, snap := range map[string]protocol.Snapshot{
		"空": empty, "全部入り": fullSnapshot(), "補完前": nullable, "ジョブなし": idle,
	} {
		data, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if problems := schema.ValidateStrict(data); len(problems) > 0 {
			t.Errorf("%s: スキーマに合わない: %s\n  %s", name, data, strings.Join(problems, "\n  "))
		}
	}
}

// 語彙のすべての値がスキーマの enum に入っていること (Go の側にだけ値を足すと赤くなる)。
func TestVocabularyMatchesSchema(t *testing.T) {
	schema := schematest.LoadSnapshot(t)
	check := func(name string, snap protocol.Snapshot) {
		t.Helper()
		data, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if problems := schema.ValidateStrict(data); len(problems) > 0 {
			t.Errorf("%s: %v", name, problems)
		}
	}
	for _, v := range protocol.MachineStates() {
		s := fullSnapshot()
		s.State = v
		check("state "+string(v), s)
	}
	for _, v := range protocol.RunnerStatuses() {
		s := fullSnapshot()
		s.Runners[0].Status = v
		check("runners[].status "+string(v), s)
	}
	// conclusion は GitHub API の値のままなので、語彙を閉じていない
	for _, v := range []protocol.Conclusion{protocol.ConclusionSuccess, protocol.ConclusionTimedOut, protocol.ConclusionSkipped, "neutral", "これから足される値"} {
		s := fullSnapshot()
		s.Recent[0].Conclusion = ptr(v)
		check("recent[].conclusion "+string(v), s)
	}
	for _, v := range protocol.Thermals() {
		s := fullSnapshot()
		s.Host.Thermal = v
		check("host.thermal "+string(v), s)
	}
	for _, v := range protocol.SyncStatuses() {
		s := fullSnapshot()
		s.Sync.Status = v
		check("sync.status "+string(v), s)
	}
}

// 例 (表示側の fixture) を Go の型で読んで書き戻すと、同じ JSON になること。
// スキーマにあって Go の型に無いキーがあると、書き戻したときに消えて赤くなる。
func TestExamplesRoundTrip(t *testing.T) {
	dir := filepath.Join(schematest.RepoRoot(t), filepath.FromSlash(schematest.ExamplesDir))
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("例が無い: %v", err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var snap protocol.Snapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
			continue
		}
		back, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if err := json.Unmarshal(data, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(back, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s: 書き戻すと変わる:\n  例:   %s\n  結果: %s", filepath.Base(path), compact(t, data), back)
		}
	}
}

func compact(t *testing.T, data []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestConclusionState(t *testing.T) {
	tests := []struct {
		conclusion protocol.Conclusion
		want       protocol.MachineState
		ok         bool
	}{
		{protocol.ConclusionSuccess, protocol.Success, true},
		{protocol.ConclusionFailure, protocol.Failure, true},
		{protocol.ConclusionTimedOut, protocol.Failure, true},
		{protocol.ConclusionCancelled, protocol.Cancelled, true},
		{protocol.ConclusionSkipped, "", false},
		{"neutral", "", false},
		{"action_required", "", false},
		{"", "", false},
		{"Success", "", false},
	}
	for _, tt := range tests {
		got, ok := tt.conclusion.State()
		if got != tt.want || ok != tt.ok {
			t.Errorf("%q.State() = %q, %v; want %q, %v", tt.conclusion, got, ok, tt.want, tt.ok)
		}
	}
}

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
	s.Doctor = &protocol.Doctor{Warnings: []string{"filevault", "firewall"}}
	s.Agent = &protocol.Agent{
		Version: "0.3.0", StartedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
		Update: &protocol.Update{
			Mode: protocol.UpdatePinned, Target: ptr("0.3.1"), Status: protocol.UpdateHeld,
			Last: &protocol.UpdateResult{Target: "0.3.1", Outcome: "failed", Reason: ptr("broken"), At: time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)},
		},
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
	clean := fullSnapshot()
	clean.Doctor.Warnings = []string{}
	for name, snap := range map[string]protocol.Snapshot{
		"空": empty, "全部入り": fullSnapshot(), "補完前": nullable, "ジョブなし": idle, "警告なし": clean,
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

// doctor は v1 にあとから足したので、載せないエージェントの snapshot も v1 のままスキーマに合う。
// 載せるなら、形は決まっている。
func TestDoctorIsOptionalInSchema(t *testing.T) {
	schema := schematest.LoadSnapshot(t)
	with := func(change func(snap map[string]any)) []byte { return changedSnapshot(t, change) }
	old := with(func(snap map[string]any) { delete(snap, "doctor") })
	if problems := schema.ValidateStrict(old); len(problems) > 0 {
		t.Errorf("doctor の無い古い snapshot が弾かれた: %v", problems)
	}
	for name, doctor := range map[string]any{
		"件数だけ":            2,
		"warnings が無い":    map[string]any{},
		"warnings が null": map[string]any{"warnings": nil},
		"id が文字列でない":      map[string]any{"warnings": []any{1}},
	} {
		if problems := schema.ValidateStrict(with(func(snap map[string]any) { snap["doctor"] = doctor })); len(problems) == 0 {
			t.Errorf("%s: 通ってしまった", name)
		}
	}
}

// changedSnapshot は、fullSnapshot の JSON を change で書き換えたものを返す。
func changedSnapshot(t *testing.T, change func(snap map[string]any)) []byte {
	t.Helper()
	data, err := json.Marshal(fullSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	var snap map[string]any
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	change(snap)
	if data, err = json.Marshal(snap); err != nil {
		t.Fatal(err)
	}
	return data
}

// agent も v1 にあとから足したので、載せない古いエージェントの snapshot も、null もスキーマに合う。載せるなら、形は決まっている。
func TestAgentIsOptionalInSchema(t *testing.T) {
	schema := schematest.LoadSnapshot(t)
	for name, change := range map[string]func(map[string]any){
		"古いエージェント (agent が無い)": func(snap map[string]any) { delete(snap, "agent") },
		"null": func(snap map[string]any) { snap["agent"] = nil },
	} {
		if problems := schema.ValidateStrict(changedSnapshot(t, change)); len(problems) > 0 {
			t.Errorf("%s: 弾かれた: %v", name, problems)
		}
	}
	for name, agent := range map[string]any{
		"版だけ":       map[string]any{"version": "0.3.0"},
		"時刻が時刻でない":  map[string]any{"version": "0.3.0", "startedAt": "きのう"},
		"版が文字列でない":  map[string]any{"version": 3, "startedAt": "2026-12-02T09:00:00Z"},
		"オブジェクトでない": "0.3.0",
	} {
		if problems := schema.ValidateStrict(changedSnapshot(t, func(snap map[string]any) { snap["agent"] = agent })); len(problems) == 0 {
			t.Errorf("%s: 通ってしまった", name)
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
	for _, v := range protocol.UpdateModes() {
		s := fullSnapshot()
		s.Agent.Update.Mode = v
		check("agent.update.mode "+string(v), s)
	}
	for _, v := range protocol.UpdateStatuses() {
		s := fullSnapshot()
		s.Agent.Update.Status = v
		check("agent.update.status "+string(v), s)
	}
}

// agent.update も v1 にあとから足したので、無くても null でもスキーマに合う。載せるなら、キーは省かない。
func TestAgentUpdateInSchema(t *testing.T) {
	schema := schematest.LoadSnapshot(t)
	update := func(change func(u map[string]any)) func(snap map[string]any) {
		return func(snap map[string]any) { change(snap["agent"].(map[string]any)["update"].(map[string]any)) }
	}
	for name, change := range map[string]func(map[string]any){
		"古いエージェント (update が無い)": func(snap map[string]any) { delete(snap["agent"].(map[string]any), "update") },
		"null": func(snap map[string]any) { snap["agent"].(map[string]any)["update"] = nil },
		"手動":   update(func(u map[string]any) { u["mode"], u["target"], u["status"], u["last"] = "manual", nil, "idle", nil }),
		"適用済み": update(func(u map[string]any) {
			u["last"] = map[string]any{"target": "0.3.1", "outcome": "applied", "reason": nil, "at": "2026-12-02T08:00:00Z"}
		}),
		"知らない理由": update(func(u map[string]any) { u["last"].(map[string]any)["reason"] = "これから足される理由" }),
	} {
		if problems := schema.ValidateStrict(changedSnapshot(t, change)); len(problems) > 0 {
			t.Errorf("%s: 弾かれた: %v", name, problems)
		}
	}
	for name, change := range map[string]func(map[string]any){
		"target を省いた":  update(func(u map[string]any) { delete(u, "target") }),
		"知らない status":  update(func(u map[string]any) { u["status"] = "done" }),
		"知らない mode":    update(func(u map[string]any) { u["mode"] = "v0.3.1" }),
		"知らない outcome": update(func(u map[string]any) { u["last"].(map[string]any)["outcome"] = "ok" }),
		"時刻が無い":        update(func(u map[string]any) { delete(u["last"].(map[string]any), "at") }),
		"説明を載せた":       update(func(u map[string]any) { u["detail"] = "署名が合わない" }),
	} {
		if problems := schema.ValidateStrict(changedSnapshot(t, change)); len(problems) == 0 {
			t.Errorf("%s: 通ってしまった", name)
		}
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

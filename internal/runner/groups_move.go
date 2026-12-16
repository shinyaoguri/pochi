package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// 保守のための休止 (docs/decisions/0060) で使う、runner group への書き込み。
// App の権限は、登録と同じ Organization の Self-hosted runners: write で足りる。

// CreateEmptyGroup は、どのリポジトリからも使えない runner group name を org に作る
// (`POST /orgs/{org}/actions/runner-groups`。選んだリポジトリだけに許し、1 件も選ばない。公開リポジトリも許さない)。
// 返す Group の Repositories は -1 (作ったあとの件数は読んでいない)。空であることは、使う前に GroupRepositoryCount で確かめる。
func (m *Manager) CreateEmptyGroup(ctx context.Context, org, name string) (Group, error) {
	fail := func(err error) (Group, error) {
		return Group{}, fmt.Errorf("runner: %s に runner group %s を作れない: %w", org, name, err)
	}
	payload, err := json.Marshal(map[string]any{
		"name":                       name,
		"visibility":                 VisibilitySelected,
		"selected_repository_ids":    []int64{},
		"allows_public_repositories": false,
	})
	if err != nil {
		return fail(err)
	}
	body, err := m.api(ctx, http.MethodPost, m.apiURL("/orgs/%s/actions/runner-groups", org), payload, http.StatusCreated)
	if err != nil {
		return fail(err)
	}
	var out struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		Visibility string `json:"visibility"`
		Public     bool   `json:"allows_public_repositories"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fail(errors.New("応答を解釈できない"))
	}
	if out.ID <= 0 {
		return fail(errors.New("応答に id が無い"))
	}
	return Group{ID: out.ID, Name: out.Name, Visibility: out.Visibility, AllowsPublicRepositories: out.Public, Repositories: -1}, nil
}

// GroupRunners は、org の runner group id に入っているランナーをすべて返す
// (`GET /orgs/{org}/actions/runner-groups/{id}/runners`。ほかの Mac のものも含む)。
func (m *Manager) GroupRunners(ctx context.Context, org string, id int64) ([]Registration, error) {
	if m.Tokens == nil {
		return nil, fmt.Errorf("runner: %s のランナーの一覧を取得できない: %w", org, errors.New("トークンの取得元が無い"))
	}
	return m.runnersAt(ctx, org, m.apiURL("/orgs/%s/actions/runner-groups", org)+fmt.Sprintf("/%d/runners", id))
}

// MoveToGroup は、ランナー runnerID を runner group groupID へ移す
// (`PUT /orgs/{org}/actions/runner-groups/{group}/runners/{runner}`)。ランナーはいつも 1 つの group だけに入っているので、
// 前の group からは外れる。実行中のジョブはそのまま続く (docs/decisions/0060)。
func (m *Manager) MoveToGroup(ctx context.Context, org string, groupID, runnerID int64) error {
	if groupID <= 0 || runnerID <= 0 {
		return fmt.Errorf("runner: runner group %d とランナー %d の番号が正しくない", groupID, runnerID)
	}
	endpoint := m.apiURL("/orgs/%s/actions/runner-groups", org) + fmt.Sprintf("/%d/runners/%d", groupID, runnerID)
	if _, err := m.api(ctx, http.MethodPut, endpoint, nil, http.StatusNoContent); err != nil {
		return fmt.Errorf("runner: ランナー (id %d) を runner group (id %d) へ移せない: %w", runnerID, groupID, err)
	}
	return nil
}

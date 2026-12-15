package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

const (
	// runnersPerPage は、ランナーの一覧の 1 ページの件数 (API の上限)。
	runnersPerPage = 100
	// maxRunnerPages は、ランナーの一覧をたどるページ数の上限。超えたら、見落としたまま進めずに誤りにする。
	maxRunnerPages = 100
)

// RegisteredNames は、org に登録されているセルフホストランナーの名前をすべて返す
// (`GET /orgs/{org}/actions/runners`。pochi が作ったものに限らない)。
//
// `pochi init` が、マシン ID がほかのマシンのランナー名 (`<マシン ID>-<連番>`) と重ならないことを確かめるのに使う
// (docs/decisions/0011・0025)。Add は同じ名前の登録を `--replace` で置き換えるので、重なったまま進めると
// ほかのマシンの登録を奪う。
func (m *Manager) RegisteredNames(ctx context.Context, org string) ([]string, error) {
	list, err := m.Registered(ctx, org)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list))
	for _, r := range list {
		names = append(names, r.Name)
	}
	return names, nil
}

// Registration は、GitHub に登録されているランナー 1 つの名前と状態。
type Registration struct {
	Name string
	// Status は GitHub の status (online / offline)。
	Status string
	// Busy はジョブを実行中か。
	Busy bool
	// GroupID は、ランナーが入っている runner group の id (runner_group_id)。応答に無ければ 0 (docs/decisions/0050)。
	GroupID int64
}

// Online は、GitHub に接続しているか (ジョブ中でもよい)。
func (r Registration) Online() bool { return r.Status == "online" }

// Registered は、org に登録されているセルフホストランナーを、GitHub での状態と一緒にすべて返す
// (`GET /orgs/{org}/actions/runners`)。`pochi setup` が、登録したランナーが接続したかを確かめるのにも使う (docs/decisions/0039)。
func (m *Manager) Registered(ctx context.Context, org string) ([]Registration, error) {
	fail := func(err error) ([]Registration, error) {
		return nil, fmt.Errorf("runner: %s のランナーの一覧を取得できない: %w", org, err)
	}
	if m.Tokens == nil {
		return fail(errors.New("トークンの取得元が無い"))
	}
	base := m.APIBaseURL
	if base == "" {
		base = ghauth.DefaultBaseURL
	}
	endpoint := fmt.Sprintf("%s/orgs/%s/actions/runners", strings.TrimRight(base, "/"), url.PathEscape(org))

	var list []Registration
	for page := 1; page <= maxRunnerPages; page++ {
		total, got, err := m.runnersPage(ctx, org, fmt.Sprintf("%s?per_page=%d&page=%d", endpoint, runnersPerPage, page))
		if err != nil {
			return nil, err
		}
		list = append(list, got...)
		// total_count は途中で変わりうるので、短いページでも終わりとみなす
		if len(got) < runnersPerPage || len(list) >= total {
			return list, nil
		}
	}
	return fail(fmt.Errorf("%d 件を超えている", maxRunnerPages*runnersPerPage))
}

// runnersPage は、ランナーの一覧の 1 ページを取る。
func (m *Manager) runnersPage(ctx context.Context, org, pageURL string) (total int, list []Registration, err error) {
	fail := func(err error) (int, []Registration, error) {
		return 0, nil, fmt.Errorf("runner: %s のランナーの一覧を取得できない: %w", org, err)
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	auth, err := m.Tokens.Token(ctx)
	if err != nil {
		return fail(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Authorization", "Bearer "+auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	ghauth.RejectUnauthorized(m.Tokens, resp)
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return fail(err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusNotFound:
		return 0, nil, fmt.Errorf("%w: %s のランナーの一覧: %s %s (GitHub App に Organization の Self-hosted runners: write があり、"+
			"organization にインストールされているか確かめる)", ErrForbidden, org, resp.Status, apiMessage(body))
	default:
		return fail(fmt.Errorf("%s %s", resp.Status, apiMessage(body)))
	}
	var out struct {
		TotalCount int `json:"total_count"`
		Runners    []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Busy   bool   `json:"busy"`
			// 文書では省略しうる値。無ければ 0 のまま
			GroupID int64 `json:"runner_group_id"`
		} `json:"runners"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fail(errors.New("応答を解釈できない"))
	}
	// runners の無い応答 (別の形の JSON) を「1 台も無い」と読まない
	if out.Runners == nil {
		return fail(errors.New("応答に runners が無い"))
	}
	for _, r := range out.Runners {
		list = append(list, Registration{Name: r.Name, Status: r.Status, Busy: r.Busy, GroupID: r.GroupID})
	}
	return out.TotalCount, list, nil
}

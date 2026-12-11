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
	fail := func(err error) ([]string, error) {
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

	var names []string
	for page := 1; page <= maxRunnerPages; page++ {
		total, got, err := m.runnersPage(ctx, org, fmt.Sprintf("%s?per_page=%d&page=%d", endpoint, runnersPerPage, page))
		if err != nil {
			return nil, err
		}
		names = append(names, got...)
		// total_count は途中で変わりうるので、短いページでも終わりとみなす
		if len(got) < runnersPerPage || len(names) >= total {
			return names, nil
		}
	}
	return fail(fmt.Errorf("%d 件を超えている", maxRunnerPages*runnersPerPage))
}

// runnersPage は、ランナーの一覧の 1 ページを取る。
func (m *Manager) runnersPage(ctx context.Context, org, pageURL string) (total int, names []string, err error) {
	fail := func(err error) (int, []string, error) {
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
			Name string `json:"name"`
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
		names = append(names, r.Name)
	}
	return out.TotalCount, names, nil
}

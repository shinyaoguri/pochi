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

// DefaultWebURL は GitHub の Web のベース URL。ランナーの登録先 (`<ここ>/<org>`) に使う。
const DefaultWebURL = "https://github.com"

// ランナーの登録・登録解除に使う、1 時間で失効するトークンの種類 (API のパスの末尾)。
const (
	registrationToken = "registration-token"
	removeToken       = "remove-token"
)

// ErrForbidden は、ランナーのトークンを発行する権限が無いときに返す。
var ErrForbidden = errors.New("runner: ランナーを登録・削除する権限が無い")

// runnerToken は org のランナーを登録 (registration-token)・登録解除 (remove-token) するためのトークンを発行させる。
// `POST /orgs/{org}/actions/runners/<kind>` を、m.Tokens のトークンで呼ぶ。
func (m *Manager) runnerToken(ctx context.Context, org, kind string) (string, error) {
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("runner: %s の %s を取得できない: %w", org, kind, err)
	}
	if m.Tokens == nil {
		return fail(errors.New("トークンの取得元が無い"))
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	auth, err := m.Tokens.Token(ctx)
	if err != nil {
		return fail(err)
	}
	base := m.APIBaseURL
	if base == "" {
		base = ghauth.DefaultBaseURL
	}
	endpoint := fmt.Sprintf("%s/orgs/%s/actions/runners/%s", strings.TrimRight(base, "/"), url.PathEscape(org), kind)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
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
	// 401 なら、App を外した・入れ直したなどでトークンが失効している。期限を待たずに取り直させる
	ghauth.RejectUnauthorized(m.Tokens, resp)
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return fail(err)
	}
	switch resp.StatusCode {
	case http.StatusCreated:
	case http.StatusForbidden, http.StatusNotFound:
		// 権限が足りないと 403、App が organization を見られないと 404 になる
		return "", fmt.Errorf("%w: %s の %s: %s %s (GitHub App に Organization の Self-hosted runners: write があり、"+
			"organization にインストールされているか確かめる)", ErrForbidden, org, kind, resp.Status, apiMessage(body))
	default:
		return fail(fmt.Errorf("%s %s", resp.Status, apiMessage(body)))
	}
	var out struct {
		Token string `json:"token"`
	}
	// 本文にはトークンが入り得るので、エラーに載せない
	if err := json.Unmarshal(body, &out); err != nil {
		return fail(errors.New("応答を解釈できない"))
	}
	if out.Token == "" {
		return fail(errors.New("応答に token が無い"))
	}
	return out.Token, nil
}

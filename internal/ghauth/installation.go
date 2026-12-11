package ghauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// ErrNotInstalled は、App が organization にインストールされていないときに OrgInstallationID が返す。
var ErrNotInstalled = errors.New("ghauth: App が organization にインストールされていない")

// OrgInstallationID は、cfg の App を org にインストールしたときの ID を GitHub に問い合わせて返す。
// App の JWT で `GET /orgs/{org}/installation` を呼ぶので、返る値は GitHub が確かめたものになる
// (`pochi app create` がリダイレクトで受け取る値は確かめていない。docs/decisions/0016)。
// インストール ID はどこにも保存せず、要るたびにこれで引く (docs/decisions/0020)。
// cfg の InstallationID は見ない。返った値を入れて NewAppTokenSource に渡す。
func OrgInstallationID(ctx context.Context, cfg AppConfig, org string) (int64, error) {
	if cfg.AppID <= 0 {
		return 0, errors.New("ghauth: App ID が無い")
	}
	if cfg.Key == nil {
		return 0, errors.New("ghauth: 秘密鍵が無い")
	}
	if org == "" {
		return 0, errors.New("ghauth: organization が無い")
	}
	cfg = withDefaults(cfg)

	jwt, err := signJWT(cfg.Key, cfg.AppID, cfg.Now())
	if err != nil {
		return 0, err
	}
	endpoint := fmt.Sprintf("%s/orgs/%s/installation", cfg.BaseURL, url.PathEscape(org))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, fmt.Errorf("ghauth: インストール ID を取得できない: %w", err)
	}
	setAppHeaders(req, jwt)

	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("ghauth: インストール ID を取得できない: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return 0, fmt.Errorf("ghauth: インストール ID を取得できない: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return 0, fmt.Errorf("%w: %s (App ID %d)", ErrNotInstalled, org, cfg.AppID)
	default:
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &e)
		if resp.StatusCode == http.StatusUnauthorized {
			return 0, fmt.Errorf("%w: インストール ID を取得できない: %s %s", ErrUnauthorized, resp.Status, e.Message)
		}
		return 0, fmt.Errorf("ghauth: インストール ID を取得できない: %s %s", resp.Status, e.Message)
	}
	var out struct {
		ID    int64 `json:"id"`
		AppID int64 `json:"app_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return 0, errors.New("ghauth: インストールの応答を解釈できない")
	}
	if out.ID <= 0 {
		return 0, errors.New("ghauth: インストールの応答に id が無い")
	}
	// JWT の App のインストールしか返らないはずだが、別の App の ID でトークンを取りに行かないよう確かめる
	if out.AppID != cfg.AppID {
		return 0, fmt.Errorf("ghauth: インストールの応答の App ID が %d (想定は %d)", out.AppID, cfg.AppID)
	}
	return out.ID, nil
}

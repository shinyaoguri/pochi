package ghauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TokenSource は GitHub API に渡すトークンの取得元。API を呼ぶ側 (ランナーの登録・設定の pull・ジョブ情報の補完) は
// これだけに依存し、リクエストのたびに Token を呼ぶ。返った文字列は `Authorization: Bearer <トークン>` に載せる。
// 実装は並行に呼ばれてもよく、期限の管理は実装の中で済ませる (呼ぶ側はトークンを持ち回らない)。
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Rejecter は、GitHub が受け付けなかったトークンを捨てられる TokenSource。
// インストールトークンは期限より前にも失効する (App を外した・入れ直した) ので、API が 401 で断ったら、
// 期限を待たずに取り直させる。
type Rejecter interface {
	// Reject は token を手元から捨てる。いま持っているトークンが token でなければ何もしない
	// (並行した呼び出しが、もう取り直している)。
	Reject(token string)
}

// RejectUnauthorized は、API の応答 resp が 401 なら、そのリクエストに載せたトークンを src に捨てさせる。
// src が Rejecter でなければ何もしない。API を呼ぶ側は、成功でない応答を受けたらこれを呼ぶ。
func RejectUnauthorized(src TokenSource, resp *http.Response) {
	if resp == nil || resp.StatusCode != http.StatusUnauthorized || resp.Request == nil {
		return
	}
	r, ok := src.(Rejecter)
	if !ok {
		return
	}
	if token, ok := strings.CutPrefix(resp.Request.Header.Get("Authorization"), "Bearer "); ok && token != "" {
		r.Reject(token)
	}
}

// StaticToken は決まった文字列を返す TokenSource。テストで取得元を差し替えるのに使う。
type StaticToken string

// Token は s をそのまま返す。
func (s StaticToken) Token(context.Context) (string, error) {
	return string(s), nil
}

// ErrInstallationNotFound は、インストールトークンを取ろうとしたインストール ID が GitHub に無いとき (404) に返る。
// App を organization から外したか、入れ直してインストール ID が替わった。インストール ID を引き直せば直ることがある
// (OrgInstallationID。入っていなければ ErrNotInstalled になる)。
var ErrInstallationNotFound = errors.New("ghauth: インストール ID のインストールが無い")

// ErrUnauthorized は、App の JWT を GitHub が受け付けないとき (401) に返る。
// 秘密鍵がその App のものでない・App ID の誤り・マシンの時計のずれのどれかで、人が直すまで続く。
var ErrUnauthorized = errors.New("ghauth: GitHub が App の JWT を受け付けない (秘密鍵・App ID・時計を確かめる)")

// DefaultBaseURL は GitHub API の既定のベース URL。
const DefaultBaseURL = "https://api.github.com"

const (
	// refreshMargin は、インストールトークンの期限のどれだけ前から取り直すか。
	// 設定の tarball の取得のように、受け取ったトークンで始めた処理が期限をまたがない長さにする。
	refreshMargin = 5 * time.Minute
	// jwtBackdate は JWT の iat を過去へずらす幅。マシンの時計が GitHub より進んでいても通るようにする (GitHub の推奨)。
	jwtBackdate = 60 * time.Second
	// jwtLifetime は JWT の有効期間。GitHub の上限は 10 分で、使うのはトークンを取る 1 回だけ。
	jwtLifetime = 9 * time.Minute
	// maxResponseSize は読み込むレスポンスの上限。
	maxResponseSize = 1 << 20
)

// AppConfig は AppTokenSource の設定。
type AppConfig struct {
	// AppID はそのマシンの GitHub App の ID (設定リポジトリの github.app_id)。
	AppID int64
	// InstallationID は App を organization にインストールしたときの ID。
	InstallationID int64
	// Key は App の秘密鍵 (LoadPrivateKey で読む)。
	Key *rsa.PrivateKey
	// BaseURL は GitHub API のベース URL。空なら DefaultBaseURL。
	BaseURL string
	// HTTPClient はリクエストに使うクライアント。nil なら 30 秒で打ち切るクライアント。
	HTTPClient *http.Client
	// Now は現在時刻を返す。nil なら time.Now。
	Now func() time.Time
}

// AppTokenSource は GitHub App のインストールトークンを返す TokenSource。
// トークンは 1 時間で失効するので、手元に持っておき、期限の 5 分前を過ぎたら取り直す。
type AppTokenSource struct {
	cfg AppConfig

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewAppTokenSource は AppTokenSource を作る。GitHub へはまだ問い合わせない (最初の Token で取りに行く)。
func NewAppTokenSource(cfg AppConfig) (*AppTokenSource, error) {
	if cfg.AppID <= 0 {
		return nil, errors.New("ghauth: App ID が無い")
	}
	if cfg.InstallationID <= 0 {
		return nil, errors.New("ghauth: インストール ID が無い")
	}
	if cfg.Key == nil {
		return nil, errors.New("ghauth: 秘密鍵が無い")
	}
	return &AppTokenSource{cfg: withDefaults(cfg)}, nil
}

// withDefaults は、省かれた BaseURL・HTTPClient・Now に既定値を入れた cfg を返す。
func withDefaults(cfg AppConfig) AppConfig {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return cfg
}

// setAppHeaders は、App の JWT で呼ぶリクエストに共通のヘッダーを付ける。
func setAppHeaders(req *http.Request, jwt string) {
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "pochi")
}

// Token は有効なインストールトークンを返す。手元のトークンの期限が近ければ取り直す。
// 取り直しに失敗しても、手元のトークンがまだ期限内ならそれを返す (GitHub の一時的な不調で止まらないようにする)。
// ただし ErrInstallationNotFound と ErrUnauthorized では手元のトークンも捨てて誤りを返す。インストールが消えれば
// そのトークンは失効しているし、鍵の誤りは待っても直らないので、期限まで隠さずに知らせる。
func (s *AppTokenSource) Token(ctx context.Context) (string, error) {
	// 取得の間もロックを持ち、並行に呼ばれても取りに行くのは 1 回にする
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.cfg.Now()
	if s.token != "" && now.Before(s.expiresAt.Add(-refreshMargin)) {
		return s.token, nil
	}
	token, expiresAt, err := s.fetch(ctx, now)
	if err != nil {
		if errors.Is(err, ErrInstallationNotFound) || errors.Is(err, ErrUnauthorized) {
			s.token, s.expiresAt = "", time.Time{}
			return "", err
		}
		if s.token != "" && now.Before(s.expiresAt) {
			return s.token, nil
		}
		return "", err
	}
	s.token, s.expiresAt = token, expiresAt
	return token, nil
}

// Reject は Rejecter の実装。手元のトークンが token なら捨て、次の Token で取り直す。
func (s *AppTokenSource) Reject(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == token {
		s.token, s.expiresAt = "", time.Time{}
	}
}

// fetch はインストールトークンを 1 つ発行させる。
func (s *AppTokenSource) fetch(ctx context.Context, now time.Time) (string, time.Time, error) {
	jwt, err := signJWT(s.cfg.Key, s.cfg.AppID, now)
	if err != nil {
		return "", time.Time{}, err
	}
	url := fmt.Sprintf("%s/app/installations/%d/access_tokens", s.cfg.BaseURL, s.cfg.InstallationID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("ghauth: インストールトークンを取得できない: %w", err)
	}
	setAppHeaders(req, jwt)

	resp, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("ghauth: インストールトークンを取得できない: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("ghauth: インストールトークンを取得できない: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		// GitHub のエラーは {"message": "..."}。読めなければ状態だけを伝える
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &e)
		switch resp.StatusCode {
		case http.StatusNotFound:
			return "", time.Time{}, fmt.Errorf("%w: インストール ID %d (%s %s)", ErrInstallationNotFound, s.cfg.InstallationID, resp.Status, e.Message)
		case http.StatusUnauthorized:
			return "", time.Time{}, fmt.Errorf("%w: インストールトークンを取得できない: %s %s", ErrUnauthorized, resp.Status, e.Message)
		}
		return "", time.Time{}, fmt.Errorf("ghauth: インストールトークンを取得できない: %s %s", resp.Status, e.Message)
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		// 本文にはトークンが入り得るので、エラーに載せない
		return "", time.Time{}, errors.New("ghauth: インストールトークンの応答を解釈できない")
	}
	if out.Token == "" || out.ExpiresAt.IsZero() {
		return "", time.Time{}, errors.New("ghauth: インストールトークンの応答に token か expires_at が無い")
	}
	return out.Token, out.ExpiresAt, nil
}

// signJWT は GitHub App として名乗るための JWT (RS256) を作る。
func signJWT(key *rsa.PrivateKey, appID int64, now time.Time) (string, error) {
	header := `{"alg":"RS256","typ":"JWT"}`
	claims, err := json.Marshal(struct {
		IssuedAt  int64 `json:"iat"`
		ExpiresAt int64 `json:"exp"`
		Issuer    int64 `json:"iss"`
	}{
		IssuedAt:  now.Add(-jwtBackdate).Unix(),
		ExpiresAt: now.Add(jwtLifetime).Unix(),
		Issuer:    appID,
	})
	if err != nil {
		return "", fmt.Errorf("ghauth: JWT を作れない: %w", err)
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("ghauth: JWT に署名できない: %w", err)
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

package ghauth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testAppID          = 123456
	testInstallationID = 987654
)

// fakeClock は手で進める時計。
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeGitHub は POST /app/installations/{id}/access_tokens だけに答える GitHub API の代わり。
// 発行のたびに連番のトークンを返し、期限は時計の 1 時間後にする。
type fakeGitHub struct {
	t     *testing.T
	clock *fakeClock

	mu     sync.Mutex
	issued int
	// fail が 0 でなければ、その状態コードで失敗させる。
	fail int
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()

	wantPath := fmt.Sprintf("/app/installations/%d/access_tokens", testInstallationID)
	if r.Method != http.MethodPost || r.URL.Path != wantPath {
		g.t.Errorf("リクエストが %s %s。POST %s のはず", r.Method, r.URL.Path, wantPath)
	}
	if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
		g.t.Errorf("Accept が %q", got)
	}
	jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		g.t.Errorf("Authorization が Bearer でない")
	}
	verifyJWT(g.t, jwt, g.clock.Now())

	if g.fail != 0 {
		w.WriteHeader(g.fail)
		fmt.Fprint(w, `{"message":"Bad credentials"}`)
		return
	}
	g.issued++
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{
		"token":      fmt.Sprintf("token-%d", g.issued),
		"expires_at": g.clock.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
}

func (g *fakeGitHub) Issued() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.issued
}

func (g *fakeGitHub) SetFail(status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = status
}

// verifyJWT は JWT が testKey の署名で、GitHub が求めるクレームを持つことを確かめる。
func verifyJWT(t *testing.T, jwt string, now time.Time) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Errorf("JWT が 3 つの部分に分かれていない: %d", len(parts))
		return
	}
	enc := base64.RawURLEncoding
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		t.Errorf("署名を base64url として読めない: %v", err)
		return
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&testKey().PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Errorf("JWT の署名が合わない: %v", err)
	}

	var header struct{ Alg, Typ string }
	decodeJWTPart(t, parts[0], &header)
	if header.Alg != "RS256" || header.Typ != "JWT" {
		t.Errorf("JWT のヘッダーが %+v", header)
	}
	var claims struct {
		Iat, Exp int64
		Iss      any
	}
	decodeJWTPart(t, parts[1], &claims)
	if claims.Iss != float64(testAppID) {
		t.Errorf("iss が %v (%T)。App ID の数値 %d のはず", claims.Iss, claims.Iss, testAppID)
	}
	// iat は時計のずれに備えて過去に、exp は GitHub の上限 (10 分) 以内に
	if claims.Iat > now.Unix() {
		t.Errorf("iat が未来: %d > %d", claims.Iat, now.Unix())
	}
	if claims.Exp <= now.Unix() || claims.Exp > now.Add(10*time.Minute).Unix() {
		t.Errorf("exp が今から 10 分以内に無い: exp=%d now=%d", claims.Exp, now.Unix())
	}
}

func decodeJWTPart(t *testing.T, part string, v any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Errorf("JWT を base64url として読めない: %v", err)
		return
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Errorf("JWT を JSON として読めない: %v", err)
	}
}

// newTestSource は fakeGitHub につないだ AppTokenSource を返す。
func newTestSource(t *testing.T) (*AppTokenSource, *fakeGitHub, *fakeClock) {
	t.Helper()
	clock := &fakeClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
	gh := &fakeGitHub{t: t, clock: clock}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	src, err := NewAppTokenSource(AppConfig{
		AppID:          testAppID,
		InstallationID: testInstallationID,
		Key:            testKey(),
		// 末尾の / は取り除かれる
		BaseURL:    srv.URL + "/",
		HTTPClient: srv.Client(),
		Now:        clock.Now,
	})
	if err != nil {
		t.Fatalf("NewAppTokenSource: %v", err)
	}
	return src, gh, clock
}

func mustToken(t *testing.T, src TokenSource) string {
	t.Helper()
	token, err := src.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	return token
}

func TestAppTokenSourceFetchesAndCaches(t *testing.T) {
	src, gh, clock := newTestSource(t)

	if got := mustToken(t, src); got != "token-1" {
		t.Errorf("Token = %q, want token-1", got)
	}
	// 期限まで余裕がある間は、取りに行かず手元のトークンを返す
	clock.Advance(30 * time.Minute)
	if got := mustToken(t, src); got != "token-1" {
		t.Errorf("Token = %q, want token-1", got)
	}
	if n := gh.Issued(); n != 1 {
		t.Errorf("発行が %d 回。1 回のはず", n)
	}
}

func TestAppTokenSourceRefreshesBeforeExpiry(t *testing.T) {
	src, gh, clock := newTestSource(t)
	mustToken(t, src) // 期限は 1 時間後

	// 期限の 5 分前より 1 秒手前。まだ取り直さない
	clock.Advance(55*time.Minute - time.Second)
	if got := mustToken(t, src); got != "token-1" {
		t.Errorf("期限の 5 分前より手前で Token = %q, want token-1", got)
	}
	// ちょうど 5 分前。期限は切れていないが取り直す
	clock.Advance(time.Second)
	if got := mustToken(t, src); got != "token-2" {
		t.Errorf("期限の 5 分前で Token = %q, want token-2", got)
	}
	// 取り直したトークンの期限 (さらに 1 時間後) で数え直す
	clock.Advance(54 * time.Minute)
	if got := mustToken(t, src); got != "token-2" {
		t.Errorf("取り直した直後の期限内で Token = %q, want token-2", got)
	}
	if n := gh.Issued(); n != 2 {
		t.Errorf("発行が %d 回。2 回のはず", n)
	}
}

func TestAppTokenSourceFetchError(t *testing.T) {
	src, gh, _ := newTestSource(t)
	gh.SetFail(http.StatusUnauthorized)

	token, err := src.Token(context.Background())
	if err == nil {
		t.Fatalf("Token がエラーにならず %q を返した", token)
	}
	// 何が起きたか分かるよう、状態と GitHub のメッセージを載せる
	for _, want := range []string{"401", "Bad credentials"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("エラー %q に %q が無い", err, want)
		}
	}
	// 失敗は覚えず、次の呼び出しで取り直す
	gh.SetFail(0)
	if got := mustToken(t, src); got != "token-1" {
		t.Errorf("Token = %q, want token-1", got)
	}
}

func TestAppTokenSourceRefreshFailure(t *testing.T) {
	src, gh, clock := newTestSource(t)
	mustToken(t, src)
	gh.SetFail(http.StatusServiceUnavailable)

	// 取り直しに失敗しても、期限内なら手元のトークンで続ける
	clock.Advance(59 * time.Minute)
	if got := mustToken(t, src); got != "token-1" {
		t.Errorf("Token = %q, want token-1", got)
	}
	// 期限ちょうどからは、失効したトークンを返さずエラーにする
	clock.Advance(time.Minute)
	token, err := src.Token(context.Background())
	if err == nil {
		t.Fatalf("期限が切れたのに Token がエラーにならず %q を返した", token)
	}
	// 5xx は待てば直るもので、インストールや鍵の問題とは見分ける
	if errors.Is(err, ErrInstallationNotFound) || errors.Is(err, ErrUnauthorized) {
		t.Errorf("5xx のエラー %q に種類が付いている", err)
	}
}

// 404 (インストールが無い) と 401 (JWT が通らない) は種類で見分けられ、期限内の手元のトークンも返さない。
// 待っても直らないか、手元のトークンがもう使えないので、期限まで隠さずに知らせる
func TestAppTokenSourcePermanentFailures(t *testing.T) {
	tests := []struct {
		name   string
		status int
		wantIs error
	}{
		{"インストールが無い", http.StatusNotFound, ErrInstallationNotFound},
		{"JWT が通らない", http.StatusUnauthorized, ErrUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, gh, clock := newTestSource(t)
			mustToken(t, src)
			gh.SetFail(tt.status)

			// 取り直しの時刻 (期限の 5 分前) を過ぎたが、まだ期限内
			clock.Advance(56 * time.Minute)
			token, err := src.Token(context.Background())
			if err == nil {
				t.Fatalf("Token がエラーにならず %q を返した", token)
			}
			if !errors.Is(err, tt.wantIs) {
				t.Errorf("エラー %q が %v でない", err, tt.wantIs)
			}
			// 直れば取り直す (捨てたトークンには戻らない)
			gh.SetFail(0)
			if got := mustToken(t, src); got != "token-2" {
				t.Errorf("直ったあとの Token = %q, want token-2", got)
			}
		})
	}
}

// API が 401 で断ったトークンは、期限を待たずに捨てて取り直す (App を外した・入れ直したとき。#62)
func TestRejectUnauthorized(t *testing.T) {
	src, gh, _ := newTestSource(t)
	response := func(status int, token string) *http.Response {
		req := httptest.NewRequest(http.MethodGet, "/orgs/mylab/actions/runners", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return &http.Response{StatusCode: status, Request: req}
	}
	mustToken(t, src)

	// 401 でない応答・別のトークン・トークンの無いリクエストでは捨てない
	RejectUnauthorized(src, response(http.StatusForbidden, "token-1"))
	RejectUnauthorized(src, response(http.StatusUnauthorized, "token-0"))
	RejectUnauthorized(src, response(http.StatusUnauthorized, ""))
	RejectUnauthorized(src, nil)
	if got := mustToken(t, src); got != "token-1" || gh.Issued() != 1 {
		t.Fatalf("Token = %q (発行 %d 回), want token-1", got, gh.Issued())
	}
	// 手元のトークンが断られたら、次の Token で取り直す
	RejectUnauthorized(src, response(http.StatusUnauthorized, "token-1"))
	if got := mustToken(t, src); got != "token-2" {
		t.Errorf("断られたあとの Token = %q, want token-2", got)
	}
	// Rejecter でない取得元には何もしない
	RejectUnauthorized(StaticToken("x"), response(http.StatusUnauthorized, "x"))
}

func TestAppTokenSourceBrokenResponse(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"JSON でない", "<html>"},
		{"token が無い", `{"expires_at":"2026-12-04T10:00:00Z"}`},
		{"expires_at が無い", `{"token":"secret-value"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()
			src, err := NewAppTokenSource(AppConfig{
				AppID: testAppID, InstallationID: testInstallationID, Key: testKey(),
				BaseURL: srv.URL, HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatal(err)
			}
			token, err := src.Token(context.Background())
			if err == nil {
				t.Fatalf("Token がエラーにならず %q を返した", token)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Errorf("エラー %q に応答の中身が載っている", err)
			}
		})
	}
}

func TestAppTokenSourceCanceledContext(t *testing.T) {
	src, gh, _ := newTestSource(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if token, err := src.Token(ctx); err == nil {
		t.Errorf("取り消し済みの context で Token がエラーにならず %q を返した", token)
	}
	if n := gh.Issued(); n != 0 {
		t.Errorf("発行が %d 回。0 回のはず", n)
	}
}

func TestAppTokenSourceConcurrent(t *testing.T) {
	src, gh, _ := newTestSource(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := src.Token(context.Background()); err != nil {
				t.Errorf("Token: %v", err)
			}
		})
	}
	wg.Wait()
	// 並行に呼ばれても、取りに行くのは 1 回
	if n := gh.Issued(); n != 1 {
		t.Errorf("発行が %d 回。1 回のはず", n)
	}
}

func TestNewAppTokenSourceRejectsIncompleteConfig(t *testing.T) {
	valid := AppConfig{AppID: testAppID, InstallationID: testInstallationID, Key: testKey()}
	if _, err := NewAppTokenSource(valid); err != nil {
		t.Fatalf("NewAppTokenSource: %v", err)
	}
	tests := []struct {
		name string
		edit func(*AppConfig)
	}{
		{"App ID が無い", func(c *AppConfig) { c.AppID = 0 }},
		{"インストール ID が無い", func(c *AppConfig) { c.InstallationID = 0 }},
		{"秘密鍵が無い", func(c *AppConfig) { c.Key = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.edit(&cfg)
			if _, err := NewAppTokenSource(cfg); err == nil {
				t.Error("NewAppTokenSource がエラーにならなかった")
			}
		})
	}
}

func TestStaticToken(t *testing.T) {
	var src TokenSource = StaticToken("fixed")
	if got := mustToken(t, src); got != "fixed" {
		t.Errorf("Token = %q, want fixed", got)
	}
}

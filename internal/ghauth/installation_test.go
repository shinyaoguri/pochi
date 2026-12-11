package ghauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// installationServer は GET /orgs/{org}/installation に status と body で答える GitHub API の代わり。
func installationServer(t *testing.T, now time.Time, status int, body string) AppConfig {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/orgs/mylab/installation" {
			t.Errorf("リクエストが %s %s。GET /orgs/mylab/installation のはず", r.Method, r.URL.Path)
		}
		jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			t.Errorf("Authorization が Bearer でない")
		}
		verifyJWT(t, jwt, now)
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return AppConfig{
		AppID:      testAppID,
		Key:        testKey(),
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return now },
	}
}

func TestOrgInstallationID(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	cfg := installationServer(t, now, http.StatusOK, fmt.Sprintf(`{"id":%d,"app_id":%d}`, testInstallationID, testAppID))
	id, err := OrgInstallationID(context.Background(), cfg, "mylab")
	if err != nil {
		t.Fatalf("OrgInstallationID: %v", err)
	}
	if id != testInstallationID {
		t.Errorf("インストール ID = %d, want %d", id, testInstallationID)
	}
}

func TestOrgInstallationIDErrors(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		status int
		body   string
		want   string
		wantIs error
	}{
		{"インストールされていない", http.StatusNotFound, `{"message":"Not Found"}`, "mylab", ErrNotInstalled},
		{"鍵が合わない", http.StatusUnauthorized, `{"message":"Bad credentials"}`, "Bad credentials", ErrUnauthorized},
		{"GitHub の不調", http.StatusBadGateway, `{"message":"Bad Gateway"}`, "502", nil},
		{"JSON でない", http.StatusOK, `<html>`, "解釈できない", nil},
		{"id が無い", http.StatusOK, `{"app_id":123456}`, "id が無い", nil},
		{"別の App のインストール", http.StatusOK, `{"id":1,"app_id":999}`, "App ID が 999", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := installationServer(t, now, tt.status, tt.body)
			id, err := OrgInstallationID(context.Background(), cfg, "mylab")
			if err == nil {
				t.Fatalf("エラーにならない (id = %d)", id)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("エラー %q が %q を含まない", err, tt.want)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("エラー %q が %v でない", err, tt.wantIs)
			}
			if tt.wantIs == nil && (errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrUnauthorized)) {
				t.Errorf("エラー %q に、待っても直らない種類が付いている", err)
			}
		})
	}
}

func TestOrgInstallationIDRejectsIncompleteConfig(t *testing.T) {
	full := AppConfig{AppID: testAppID, Key: testKey()}
	noID, noKey := full, full
	noID.AppID = 0
	noKey.Key = nil
	for name, tt := range map[string]struct {
		cfg AppConfig
		org string
	}{
		"App ID が無い":       {noID, "mylab"},
		"秘密鍵が無い":           {noKey, "mylab"},
		"organization が無い": {full, ""},
	} {
		t.Run(name, func(t *testing.T) {
			// GitHub へ問い合わせる前に弾く (BaseURL が既定のままなので、問い合わせれば外へ出てしまう)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := OrgInstallationID(ctx, tt.cfg, tt.org)
			if err == nil || errors.Is(err, context.Canceled) {
				t.Errorf("設定の不足として弾かれない: %v", err)
			}
		})
	}
}

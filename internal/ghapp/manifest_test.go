package ghapp

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// manifest が求める権限は 3 つだけ (docs/decisions/0010)。増やすときはこのテストと ADR を一緒に直す。
func TestManifestPermissions(t *testing.T) {
	m := NewManifest("pochi-mylab-mac-mini-1", "http://127.0.0.1:1/callback", "http://127.0.0.1:1/setup")
	want := map[string]string{
		"contents":                         "read",
		"actions":                          "read",
		"organization_self_hosted_runners": "write",
	}
	if !reflect.DeepEqual(m.Permissions, want) {
		t.Errorf("権限 = %v, want %v", m.Permissions, want)
	}
}

// GitHub に渡る JSON の形を確かめる (キーの名前を間違えると、GitHub は黙って無視する)。
func TestManifestJSON(t *testing.T) {
	m := NewManifest("pochi-mylab-mac-mini-1", "http://127.0.0.1:1/callback", "http://127.0.0.1:1/setup")
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"name":         "pochi-mylab-mac-mini-1",
		"url":          HomepageURL,
		"description":  m.Description,
		"public":       false,
		"redirect_url": "http://127.0.0.1:1/callback",
		"setup_url":    "http://127.0.0.1:1/setup",
		"hook_attributes": map[string]any{
			"url":    HomepageURL,
			"active": false,
		},
		"default_permissions": map[string]any{
			"contents":                         "read",
			"actions":                          "read",
			"organization_self_hosted_runners": "write",
		},
		"default_events": []any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("manifest の JSON = %s\nwant %v", b, want)
	}
}

func TestAppName(t *testing.T) {
	tests := []struct {
		name                 string
		org, machineID, flag string
		want                 string
		wantErr              string // 空ならエラーなし。エラーの文面に含まれるべき文字列
	}{
		{"既定は org とマシン ID を入れる", "mylab", "mac-mini-1", "", "pochi-mylab-mac-mini-1", ""},
		{"ちょうど 34 文字は通る", "mylab", strings.Repeat("a", 22), "", "pochi-mylab-" + strings.Repeat("a", 22), ""},
		{"35 文字は弾く", "mylab", strings.Repeat("a", 23), "", "", "34 文字を超える"},
		{"名前を指定できる", "a-very-long-organization-name", "mac-mini-1", "pochi mac-mini-1", "pochi mac-mini-1", ""},
		{"指定した名前にもマシン ID が要る", "mylab", "mac-mini-1", "pochi-runner", "", "マシン ID"},
		{"指定した名前も 34 文字まで", "mylab", "m1", strings.Repeat("x", 33) + "m1", "", "34 文字を超える"},
		{"指定した名前に使えない文字", "mylab", "m1", "pochi/m1", "", "App 名"},
		{"org が空", "", "mac-mini-1", "", "", "organization 名"},
		{"org にパスの区切り", "my/lab", "mac-mini-1", "", "", "organization 名"},
		{"マシン ID が空", "mylab", "", "", "", "マシン ID"},
		{"マシン ID に大文字", "mylab", "Mac-Mini", "", "", "マシン ID"},
		{"マシン ID がハイフンで終わる", "mylab", "mac-", "", "", "マシン ID"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AppName(tt.org, tt.machineID, tt.flag)
			if tt.wantErr != "" {
				if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, ErrInvalidInput で %q を含むはず", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("AppName = %q, want %q", got, tt.want)
			}
		})
	}
}

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// moveServer は、1 回の呼び出しに status と body で答え、受け取ったメソッド・パス・本文を覚える GitHub の代わり。
func moveServer(t *testing.T, status int, body string) (m *Manager, method, path, sent *string) {
	t.Helper()
	method, path, sent = new(string), new(string), new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAuth {
			t.Errorf("Authorization が %q", got)
		}
		data, _ := io.ReadAll(r.Body)
		*method, *path, *sent = r.Method, r.URL.Path, string(data)
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return &Manager{Tokens: ghauth.StaticToken(testAuth), APIBaseURL: srv.URL}, method, path, sent
}

func TestCreateEmptyGroup(t *testing.T) {
	m, method, path, sent := moveServer(t, http.StatusCreated,
		`{"id":7,"name":"pochi-maintenance","visibility":"selected","allows_public_repositories":false}`)
	g, err := m.CreateEmptyGroup(context.Background(), "mylab", "pochi-maintenance")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Group{ID: 7, Name: "pochi-maintenance", Visibility: VisibilitySelected, Repositories: -1}); g != want {
		t.Errorf("group が %+v。want %+v", g, want)
	}
	if *method != http.MethodPost || *path != "/orgs/mylab/actions/runner-groups" {
		t.Errorf("%s %s", *method, *path)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(*sent), &got); err != nil {
		t.Fatal(err)
	}
	// visibility を省くと既定の all になり、どのリポジトリからも使えてしまう
	want := map[string]any{"name": "pochi-maintenance", "visibility": "selected",
		"selected_repository_ids": []any{}, "allows_public_repositories": false}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("本文が %v。want %v", got, want)
	}
}

func TestCreateEmptyGroupFailures(t *testing.T) {
	for _, tt := range []struct {
		name      string
		status    int
		body      string
		forbidden bool
	}{
		{"権限が無い", http.StatusForbidden, `{"message":"Resource not accessible by integration"}`, true},
		{"同じ名前がある", http.StatusConflict, `{"message":"exists"}`, false},
		{"id が無い", http.StatusCreated, `{}`, false},
		{"JSON でない", http.StatusCreated, `<html>`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, _, _, _ := moveServer(t, tt.status, tt.body)
			_, err := m.CreateEmptyGroup(context.Background(), "mylab", "x")
			if err == nil || errors.Is(err, ErrGroupsForbidden) != tt.forbidden {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestMoveToGroup(t *testing.T) {
	m, method, path, _ := moveServer(t, http.StatusNoContent, "")
	if err := m.MoveToGroup(context.Background(), "mylab", 7, 42); err != nil {
		t.Fatal(err)
	}
	if *method != http.MethodPut || *path != "/orgs/mylab/actions/runner-groups/7/runners/42" {
		t.Errorf("%s %s", *method, *path)
	}
	// 204 でない応答を、移せたことにしない
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusInternalServerError} {
		m, _, _, _ := moveServer(t, status, `{}`)
		if err := m.MoveToGroup(context.Background(), "mylab", 7, 42); err == nil {
			t.Errorf("%d で誤りにならない", status)
		}
	}
	// 一覧に id が無かったランナー (0) では、呼ばずに断る
	if err := m.MoveToGroup(context.Background(), "mylab", 7, 0); err == nil {
		t.Error("ランナーの番号 0 を断らない")
	}
}

func TestGroupRunnersReturnsIDs(t *testing.T) {
	m, _, path, _ := moveServer(t, http.StatusOK,
		`{"total_count":1,"runners":[{"id":42,"name":"mac-1","status":"online","busy":true}]}`)
	got, err := m.GroupRunners(context.Background(), "mylab", 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Registration{{ID: 42, Name: "mac-1", Status: "online", Busy: true}}; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v。want %+v", got, want)
	}
	if *path != "/orgs/mylab/actions/runner-groups/7/runners" {
		t.Errorf("path が %s", *path)
	}
}

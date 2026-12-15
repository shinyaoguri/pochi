package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// runnersServer は、names を 100 件ずつのページで返す GitHub の代わり。reply が nil でなければ、それに任せる。
func runnersServer(t *testing.T, names []string, reply http.HandlerFunc) (*Manager, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if r.Method != http.MethodGet || r.URL.Path != "/orgs/mylab/actions/runners" {
			t.Errorf("想定していないリクエスト: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAuth {
			t.Errorf("Authorization が %q", got)
		}
		if reply != nil {
			reply(w, r)
			return
		}
		var page int
		fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
		if r.URL.Query().Get("per_page") != "100" || page < 1 {
			t.Errorf("クエリが %q", r.URL.RawQuery)
		}
		start := min((page-1)*100, len(names))
		end := min(start+100, len(names))
		items := make([]string, 0, end-start)
		for _, name := range names[start:end] {
			items = append(items, fmt.Sprintf(`{"id":1,"name":%q,"status":"online","busy":false}`, name))
		}
		fmt.Fprintf(w, `{"total_count":%d,"runners":[%s]}`, len(names), strings.Join(items, ","))
	}))
	t.Cleanup(srv.Close)
	return &Manager{Tokens: ghauth.StaticToken(testAuth), HTTPClient: srv.Client(), APIBaseURL: srv.URL}, &queries
}

func TestRegisteredNames(t *testing.T) {
	many := make([]string, 250)
	for i := range many {
		many[i] = fmt.Sprintf("runner-%d", i)
	}
	tests := []struct {
		name  string
		names []string
		pages int
	}{
		{"1 台も無い", nil, 1},
		{"1 ページに収まる", []string{"mac-mini-1-1", "manual"}, 1},
		{"ちょうど 1 ページ", many[:100], 1},
		{"複数のページ", many, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, queries := runnersServer(t, tt.names, nil)
			got, err := m.RegisteredNames(context.Background(), "mylab")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.names) {
				t.Errorf("%d 件。want %d 件", len(got), len(tt.names))
			}
			if len(*queries) != tt.pages {
				t.Errorf("リクエストが %d 回 (%v)。want %d 回", len(*queries), *queries, tt.pages)
			}
		})
	}
}

func TestRegisteredNamesErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		want      string
		forbidden bool
	}{
		{"権限が無い", http.StatusForbidden, `{"message":"Resource not accessible by integration"}`, "Self-hosted runners", true},
		{"organization を見られない", http.StatusNotFound, `{"message":"Not Found"}`, "404", true},
		{"サーバーの不調", http.StatusBadGateway, ``, "502", false},
		{"JSON でない", http.StatusOK, `<html>`, "応答を解釈できない", false},
		// 別の形の応答を「1 台も無い」と読むと、重なりの確認を素通りさせてしまう
		{"runners が無い", http.StatusOK, `{"message":"ok"}`, "runners が無い", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := runnersServer(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			})
			names, err := m.RegisteredNames(context.Background(), "mylab")
			mustContain(t, err, tt.want)
			if names != nil {
				t.Errorf("失敗したのに名前を返した: %v", names)
			}
			if errors.Is(err, ErrForbidden) != tt.forbidden {
				t.Errorf("ErrForbidden かどうかが違う: %v", err)
			}
		})
	}
	if _, err := (&Manager{}).RegisteredNames(context.Background(), "mylab"); err == nil {
		t.Error("トークンの取得元が無いのに進んだ")
	}
}

// 終わらない一覧は、上限で打ち切って誤りにする (見落としたまま進めない)。
func TestRegisteredNamesPageLimit(t *testing.T) {
	full := make([]string, 100)
	for i := range full {
		full[i] = fmt.Sprintf(`{"name":"r-%d"}`, i)
	}
	m, queries := runnersServer(t, nil, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"total_count":1000000,"runners":[%s]}`, strings.Join(full, ","))
	})
	_, err := m.RegisteredNames(context.Background(), "mylab")
	mustContain(t, err, "超えている")
	if len(*queries) != maxRunnerPages {
		t.Errorf("リクエストが %d 回", len(*queries))
	}
}

// Registered は、名前と一緒に GitHub での状態 (status・busy) を返す。
func TestRegistered(t *testing.T) {
	m, _ := runnersServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_count":3,"runners":[`+
			`{"id":1,"name":"mac-1","status":"online","busy":false,"runner_group_id":1},`+
			`{"id":2,"name":"mac-2","status":"online","busy":true,"runner_group_id":7},`+
			// runner_group_id は省略されうる
			`{"id":3,"name":"mac-3","status":"offline","busy":false}]}`)
	})
	got, err := m.Registered(context.Background(), "mylab")
	if err != nil {
		t.Fatal(err)
	}
	want := []Registration{
		{Name: "mac-1", Status: "online", GroupID: 1},
		{Name: "mac-2", Status: "online", Busy: true, GroupID: 7},
		{Name: "mac-3", Status: "offline"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	for i, wantOnline := range []bool{true, true, false} {
		if got[i].Online() != wantOnline {
			t.Errorf("%s の Online() = %v。want %v", got[i].Name, got[i].Online(), wantOnline)
		}
	}
}

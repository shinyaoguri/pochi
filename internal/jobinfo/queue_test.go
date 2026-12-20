package jobinfo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

func TestLabQueue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/installation/repositories":
			fmt.Fprint(w, `{"total_count":1,"repositories":[{"full_name":"lab/app"}]}`)
		case "/orgs/lab/actions/runners":
			fmt.Fprint(w, `{"total_count":3,"runners":[{"name":"mini-1","labels":[{"name":"self-hosted"}]},{"name":"mac-1","labels":[{"name":"self-hosted"},{"name":"ARM64"}]},{"name":"other-1","labels":[{"name":"windows"}]}]}`)
		case "/repos/lab/app/actions/runs":
			if r.URL.Query().Get("status") == "queued" {
				fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
				return
			}
			fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"id":42,"triggering_actor":{"login":"sora"}}]}`)
		case "/repos/lab/app/actions/runs/42/jobs":
			fmt.Fprint(w, `{"total_count":6,"jobs":[{"id":1,"status":"queued","labels":["self-hosted"]},{"id":2,"status":"queued","labels":["self-hosted","arm64"]},{"id":3,"status":"in_progress","labels":["self-hosted"]},{"id":4,"status":"queued","labels":["windows"]},{"id":5,"status":"queued","labels":["self-hosted"],"runner_name":"mini-1"},{"id":6,"status":"queued","labels":[]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	tr, err := New(Options{Org: "lab", MachineID: "mini", Tokens: ghauth.StaticToken("test"), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	q := tr.NewQueueReader()
	got, err := q.Read(context.Background(), []string{"mac"})
	if err != nil || !slices.Equal(got, []string{"sora", "sora"}) {
		t.Fatalf("共通の候補 %v %v", got, err)
	}
	got, err = q.Read(context.Background(), nil)
	if err != nil || !slices.Equal(got, []string{"sora"}) {
		t.Fatalf("単独 %v %v", got, err)
	}
	srv.Close()
	if got, err = q.Read(context.Background(), nil); err == nil || got != nil {
		t.Fatal("通信失敗を空にしない")
	}
}

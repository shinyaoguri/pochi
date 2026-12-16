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

func TestGroupAccess(t *testing.T) {
	tests := []struct {
		name  string
		group Group
		want  Access
	}{
		{"限定", Group{Visibility: "selected", Repositories: 3}, AccessSelected},
		{"対象なし", Group{Visibility: "selected", Repositories: 0}, AccessNone},
		// 選んだリポジトリが 0 件なら、公開を許していてもジョブは来ない
		{"対象なしで公開も許す", Group{Visibility: "selected", Repositories: 0, AllowsPublicRepositories: true}, AccessNone},
		{"件数を読んでいない", Group{Visibility: "selected", Repositories: -1}, AccessUnknown},
		{"全 private (all)", Group{Visibility: "all", Repositories: -1}, AccessPrivate},
		{"全 private (private)", Group{Visibility: "private", Repositories: -1}, AccessPrivate},
		{"公開許可 (all)", Group{Visibility: "all", AllowsPublicRepositories: true, Repositories: -1}, AccessPublic},
		{"公開許可 (selected)", Group{Visibility: "selected", AllowsPublicRepositories: true, Repositories: 2}, AccessPublic},
		// 範囲を読めなくても、公開を許していることは知らせる
		{"公開許可で知らない visibility", Group{Visibility: "internal", AllowsPublicRepositories: true}, AccessPublic},
		{"知らない visibility", Group{Visibility: "internal", Repositories: -1}, AccessUnknown},
		{"visibility が無い", Group{Repositories: -1}, AccessUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.group.Access(); got != tt.want {
				t.Errorf("Access() = %d。want %d", got, tt.want)
			}
		})
	}
}

func TestGroupSummary(t *testing.T) {
	tests := []struct {
		group Group
		want  string
	}{
		{Group{Name: "Default", Visibility: "all", Repositories: -1},
			"Default: すべてのリポジトリ・公開リポジトリを許さない・ワークフローの制限なし"},
		{Group{Name: "lab", Visibility: "selected", Repositories: 2, RestrictedToWorkflows: true, SelectedWorkflows: 1},
			"lab: 選んだリポジトリ 2 件・公開リポジトリを許さない・ワークフローを 1 件に限る"},
		{Group{Name: "open", Visibility: "private", AllowsPublicRepositories: true, Inherited: true, Repositories: -1},
			"open (enterprise から継承): 公開でないリポジトリすべて・公開リポジトリも許す・ワークフローの制限なし"},
		{Group{Name: "x", Visibility: "selected", Repositories: -1},
			"x: 選んだリポジトリ (件数は読んでいない)・公開リポジトリを許さない・ワークフローの制限なし"},
		{Group{Name: "y", Visibility: "internal", Repositories: -1},
			`y: 知らない範囲 (visibility: "internal")・公開リポジトリを許さない・ワークフローの制限なし`},
	}
	for _, tt := range tests {
		if got := tt.group.Summary(); got != tt.want {
			t.Errorf("Summary() = %q\nwant %q", got, tt.want)
		}
	}
}

func TestGroupSettingsURL(t *testing.T) {
	if got, want := GroupSettingsURL("", "mylab", 4), "https://github.com/organizations/mylab/settings/actions/runner-groups/4"; got != want {
		t.Errorf("got %q。want %q", got, want)
	}
	if got, want := GroupSettingsURL("https://example.test/", "mylab", 0), "https://example.test/organizations/mylab/settings/actions/runner-groups"; got != want {
		t.Errorf("got %q。want %q", got, want)
	}
}

// groupsServer は、runner group の一覧とリポジトリの件数に答える GitHub の代わり。
// groups は一覧の runner_groups の要素 (JSON) で、100 件ずつのページで返す。counts は group の id ごとのリポジトリの件数。
// reply が nil でなければ、それに任せる。
func groupsServer(t *testing.T, groups []string, counts map[int64]int, reply http.HandlerFunc) (*Manager, *[]string) {
	t.Helper()
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		if r.Method != http.MethodGet {
			t.Errorf("GET のはず: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAuth {
			t.Errorf("Authorization が %q", got)
		}
		if reply != nil {
			reply(w, r)
			return
		}
		if r.URL.Path == "/orgs/mylab/actions/runner-groups" {
			var page int
			fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
			if r.URL.Query().Get("per_page") != "100" || page < 1 {
				t.Errorf("クエリが %q", r.URL.RawQuery)
			}
			start := min((page-1)*100, len(groups))
			end := min(start+100, len(groups))
			fmt.Fprintf(w, `{"total_count":%d,"runner_groups":[%s]}`, len(groups), strings.Join(groups[start:end], ","))
			return
		}
		var id int64
		if _, err := fmt.Sscanf(r.URL.Path, "/orgs/mylab/actions/runner-groups/%d/repositories", &id); err != nil {
			t.Errorf("想定していないリクエスト: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		// 件数だけ読めばよいので、1 件だけを頼む
		if r.URL.Query().Get("per_page") != "1" {
			t.Errorf("リポジトリの件数のクエリが %q", r.URL.RawQuery)
		}
		repos := ""
		if counts[id] > 0 {
			repos = `{"id":10,"name":"secret-repo","full_name":"mylab/secret-repo","private":true}`
		}
		fmt.Fprintf(w, `{"total_count":%d,"repositories":[%s]}`, counts[id], repos)
	}))
	t.Cleanup(srv.Close)
	return &Manager{Tokens: ghauth.StaticToken(testAuth), HTTPClient: srv.Client(), APIBaseURL: srv.URL}, &requests
}

func group(id int64, name, visibility string, extra string) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"visibility":%q,"default":%t,"runners_url":"x","inherited":false%s}`,
		id, name, visibility, id == 1, extra)
}

func TestUsedGroups(t *testing.T) {
	groups := []string{
		group(1, "Default", "all", `,"allows_public_repositories":false,"restricted_to_workflows":false,"selected_workflows":[]`),
		group(2, "lab", "selected", `,"allows_public_repositories":false,"restricted_to_workflows":true,`+
			`"selected_workflows":["mylab/a/.github/workflows/ci.yml@refs/heads/main","mylab/b/.github/workflows/ci.yml@refs/heads/main"]`),
		group(3, "empty", "selected", `,"allows_public_repositories":true`),
		// 使わない selected の group は、件数を読まない
		group(4, "unused", "selected", ``),
		group(5, "Inherited", "private", `,"inherited":true`),
	}
	m, requests := groupsServer(t, groups, map[int64]int{2: 3, 3: 0, 4: 9}, nil)
	refs := []GroupRef{
		{ID: 2},
		{Name: "DEFAULT"}, // 名前は大文字と小文字を区別しない
		{Name: "lab"},     // id 2 と同じ group はまとめる
		{Name: "empty"},
		{Name: "nowhere"},
		{Name: "Nowhere"},
		{ID: 99},
		{ID: 5},
	}
	got, err := m.UsedGroups(context.Background(), "mylab", refs)
	if err != nil {
		t.Fatal(err)
	}
	want := []GroupUse{
		{Ref: GroupRef{ID: 2}, Found: true, Group: Group{ID: 2, Name: "lab", Visibility: "selected",
			RestrictedToWorkflows: true, SelectedWorkflows: 2, Repositories: 3}},
		{Ref: GroupRef{Name: "DEFAULT"}, Found: true, Group: Group{ID: 1, Name: "Default", Default: true, Visibility: "all", Repositories: -1}},
		{Ref: GroupRef{Name: "empty"}, Found: true, Group: Group{ID: 3, Name: "empty", Visibility: "selected",
			AllowsPublicRepositories: true, Repositories: 0}},
		{Ref: GroupRef{Name: "nowhere"}},
		{Ref: GroupRef{ID: 99}},
		{Ref: GroupRef{ID: 5}, Found: true, Group: Group{ID: 5, Name: "Inherited", Visibility: "private", Inherited: true, Repositories: -1}},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	wantRequests := []string{
		"/orgs/mylab/actions/runner-groups?per_page=100&page=1",
		"/orgs/mylab/actions/runner-groups/2/repositories?per_page=1",
		"/orgs/mylab/actions/runner-groups/3/repositories?per_page=1",
	}
	if !slices.Equal(*requests, wantRequests) {
		t.Errorf("リクエストが\n%v\nwant\n%v", *requests, wantRequests)
	}
}

// 一覧は 100 件ずつのページをたどる。
func TestGroupsPages(t *testing.T) {
	var groups []string
	for i := range 150 {
		groups = append(groups, group(int64(i+1), fmt.Sprintf("g-%d", i+1), "all", ""))
	}
	m, requests := groupsServer(t, groups, nil, nil)
	got, err := m.Groups(context.Background(), "mylab")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 150 || got[149].Name != "g-150" || got[149].Repositories != -1 {
		t.Errorf("%d 件 (最後は %+v)", len(got), got[len(got)-1])
	}
	if len(*requests) != 2 {
		t.Errorf("リクエストが %v", *requests)
	}
}

// 終わらない一覧は、上限で打ち切って誤りにする (見落としたまま進めない)。
func TestGroupsPageLimit(t *testing.T) {
	full := make([]string, 100)
	for i := range full {
		full[i] = group(int64(i+1), fmt.Sprintf("g-%d", i), "all", "")
	}
	m, requests := groupsServer(t, nil, nil, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"total_count":1000000,"runner_groups":[%s]}`, strings.Join(full, ","))
	})
	_, err := m.Groups(context.Background(), "mylab")
	mustContain(t, err, "超えている")
	if len(*requests) != maxGroupPages {
		t.Errorf("リクエストが %d 回", len(*requests))
	}
}

func TestUsedGroupsErrors(t *testing.T) {
	selected := group(2, "lab", "selected", "")
	tests := []struct {
		name      string
		reply     http.HandlerFunc
		want      string
		forbidden bool
	}{
		{"権限が無い", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
		}, "Resource not accessible by integration", true},
		{"organization を見られない", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		}, "404", true},
		{"サーバーの不調", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}, "502", false},
		{"JSON でない", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `<html>`)
		}, "応答を解釈できない", false},
		// 別の形の応答を「group が無い」と読まない
		{"runner_groups が無い", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"message":"ok"}`)
		}, "runner_groups が無い", false},
		{"件数を読む権限が無い", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/repositories") {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
				return
			}
			fmt.Fprintf(w, `{"total_count":1,"runner_groups":[%s]}`, selected)
		}, "リポジトリの件数", true},
		// 件数の無い応答を「0 件」と読むと、対象なしの警告を誤って出す
		{"件数が無い", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/repositories") {
				fmt.Fprint(w, `{"repositories":[]}`)
				return
			}
			fmt.Fprintf(w, `{"total_count":1,"runner_groups":[%s]}`, selected)
		}, "total_count が無い", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := groupsServer(t, nil, nil, tt.reply)
			uses, err := m.UsedGroups(context.Background(), "mylab", []GroupRef{{Name: "lab"}})
			mustContain(t, err, tt.want)
			if uses != nil {
				t.Errorf("失敗したのに結果を返した: %+v", uses)
			}
			if errors.Is(err, ErrGroupsForbidden) != tt.forbidden {
				t.Errorf("ErrGroupsForbidden かどうかが違う: %v", err)
			}
		})
	}
	if _, err := (&Manager{}).UsedGroups(context.Background(), "mylab", nil); err == nil {
		t.Error("トークンの取得元が無いのに進んだ")
	}
}

// ランナーがいま入っている group を、group ごとの一覧から引き当てる。全部見つかったら、残りの group は読まない。
func TestGroupsOfRunners(t *testing.T) {
	groups := []string{
		group(1, "Default", "all", ""),
		group(2, "lab", "selected", ""),
		group(3, "broken", "all", ""),
		group(4, "other", "all", ""),
	}
	const base = "/orgs/mylab/actions/runner-groups"
	// 100 件を超える group は、ページをたどる
	crowd := make([]string, 101)
	for i := range crowd {
		crowd[i] = fmt.Sprintf(`{"name":"crowd-%d"}`, i)
	}
	crowd[100] = `{"name":"LATE-1"}`
	members := map[string][]string{
		base + "/1/runners": crowd,
		base + "/2/runners": {`{"name":"MAC-1"}`, `{"name":"mac-2"}`, `{"name":"someone-else"}`},
		base + "/4/runners": {`{"name":"mac-4"}`},
	}
	tests := []struct {
		name     string
		names    []string
		groups   []int64
		missing  []string
		wantErr  bool
		requests []string
	}{
		{"同じ group の 2 台", []string{"mac-1", "mac-2"}, []int64{2}, nil, false,
			[]string{base, base + "/1/runners", base + "/1/runners", base + "/2/runners", base + "/2/repositories"}},
		{"別々の group", []string{"mac-1", "late-1"}, []int64{1, 2}, nil, false,
			[]string{base, base + "/1/runners", base + "/1/runners", base + "/2/runners", base + "/2/repositories"}},
		{"読めない group があっても、ほかで見つかれば答える", []string{"mac-4"}, []int64{4}, nil, false, nil},
		// 読めなかった group に入っているかもしれないので、「見つからない」とは言わない
		{"読めない group があり、見つからない", []string{"mac-1", "nowhere"}, nil, nil, true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, requests := groupsServer(t, nil, nil, func(w http.ResponseWriter, r *http.Request) {
				list, ok := members[r.URL.Path]
				switch {
				case r.URL.Path == base:
					fmt.Fprintf(w, `{"total_count":%d,"runner_groups":[%s]}`, len(groups), strings.Join(groups, ","))
				case r.URL.Path == base+"/2/repositories":
					fmt.Fprint(w, `{"total_count":3,"repositories":[]}`)
				case ok:
					var page int
					fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
					start := min((page-1)*100, len(list))
					fmt.Fprintf(w, `{"total_count":%d,"runners":[%s]}`, len(list), strings.Join(list[start:min(start+100, len(list))], ","))
				default:
					w.WriteHeader(http.StatusBadGateway)
				}
			})
			uses, missing, err := m.GroupsOfRunners(context.Background(), "mylab", tt.names)
			if (err != nil) != tt.wantErr {
				t.Fatalf("誤り = %v", err)
			}
			var ids []int64
			for _, u := range uses {
				ids = append(ids, u.Group.ID)
				if u.Group.ID == 2 && u.Group.Repositories != 3 {
					t.Errorf("lab の件数 = %d", u.Group.Repositories)
				}
			}
			if !slices.Equal(ids, tt.groups) || !slices.Equal(missing, tt.missing) {
				t.Errorf("group = %v, 見つからない = %q", ids, missing)
			}
			var paths []string
			for _, r := range *requests {
				path, _, _ := strings.Cut(r, "?")
				paths = append(paths, path)
			}
			if tt.requests != nil && !slices.Equal(paths, tt.requests) {
				t.Errorf("リクエスト = %q\nwant %q", paths, tt.requests)
			}
		})
	}
}

// すべての group を読めて、どこにも居なければ、その名前を返す。
func TestGroupsOfRunnersMissing(t *testing.T) {
	m, _ := groupsServer(t, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/runner-groups") {
			fmt.Fprintf(w, `{"total_count":1,"runner_groups":[%s]}`, group(1, "Default", "all", ""))
			return
		}
		fmt.Fprint(w, `{"total_count":1,"runners":[{"name":"mac-1"}]}`)
	})
	uses, missing, err := m.GroupsOfRunners(context.Background(), "mylab", []string{"mac-1", "Gone-1"})
	if err != nil || len(uses) != 1 || !slices.Equal(missing, []string{"Gone-1"}) {
		t.Errorf("uses = %+v, missing = %q, err = %v", uses, missing, err)
	}
}

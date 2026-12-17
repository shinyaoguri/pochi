package configrepo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

const testToken = "gho_admintoken123"

// fakeGitHub は、管理者の認証で触る API の偽物。ルートごとの応答を持ち、受けたリクエストを記録する。
type fakeGitHub struct {
	t    *testing.T
	mu   sync.Mutex
	reqs []string
	// bodies は、記録したリクエストの本文 (JSON)。
	bodies []map[string]any
	// routes は "METHOD path" → (状態, 本文)。呼ばれるたびに先頭を使い、最後の 1 つは使い続ける。
	routes map[string][]reply
}

type reply struct {
	status int
	body   string
}

func newFake(t *testing.T) (*fakeGitHub, *Client) {
	t.Helper()
	f := &fakeGitHub{t: t, routes: map[string][]reply{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	c := &Client{
		Tokens: ghauth.StaticToken(testToken), BaseURL: srv.URL, HTTPClient: srv.Client(),
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
	return f, c
}

func (f *fakeGitHub) on(route string, replies ...reply) { f.routes[route] = replies }

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
		f.t.Errorf("Authorization = %q", got)
	}
	route := r.Method + " " + r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		route += "?" + r.URL.RawQuery
	}
	f.reqs = append(f.reqs, route)
	var body map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			f.t.Errorf("%s: 本文が JSON でない: %v", route, err)
		}
	}
	f.bodies = append(f.bodies, body)
	replies, ok := f.routes[route]
	if !ok || len(replies) == 0 {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"message":"Not Found"}`)
		return
	}
	rep := replies[0]
	if len(replies) > 1 {
		f.routes[route] = replies[1:]
	}
	w.WriteHeader(rep.status)
	io.WriteString(w, rep.body)
}

func (f *fakeGitHub) count(route string) int {
	n := 0
	for _, r := range f.reqs {
		if r == route {
			n++
		}
	}
	return n
}

func TestRepo(t *testing.T) {
	f, c := newFake(t)
	f.on("GET /repos/mylab/pochi-config-mac", reply{200, `{"id":42,"private":true}`})
	repo, err := c.Repo(context.Background(), "mylab", "pochi-config-mac")
	if err != nil || repo != (Repo{ID: 42, Private: true}) {
		t.Fatalf("Repo = %+v, %v", repo, err)
	}
	if _, err := c.Repo(context.Background(), "mylab", "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("無いリポジトリ: %v, want ErrNotFound", err)
	}
	f.on("GET /repos/mylab/forbidden", reply{403, `{"message":"Resource not accessible"}`})
	if _, err := c.Repo(context.Background(), "mylab", "forbidden"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("403: %v, want ErrNotFound 以外の誤り", err)
	}
}

func TestCreateFromTemplate(t *testing.T) {
	f, c := newFake(t)
	f.on("POST /repos/shinyaoguri/pochi-config-template/generate", reply{201, `{"id":7,"private":true}`})
	repo, err := c.Create(context.Background(), "mylab", "pochi-config-mac", "shinyaoguri/pochi-config-template")
	if err != nil || repo.ID != 7 {
		t.Fatalf("Create = %+v, %v", repo, err)
	}
	body := f.bodies[0]
	if body["owner"] != "mylab" || body["name"] != "pochi-config-mac" || body["private"] != true {
		t.Errorf("本文 = %v", body)
	}
}

func TestCreateEmpty(t *testing.T) {
	f, c := newFake(t)
	f.on("POST /orgs/mylab/repos", reply{201, `{"id":8,"private":true}`})
	if _, err := c.Create(context.Background(), "mylab", "pochi-config-mac", ""); err != nil {
		t.Fatalf("Create: %v", err)
	}
	body := f.bodies[0]
	if body["name"] != "pochi-config-mac" || body["private"] != true || body["auto_init"] != true {
		t.Errorf("本文 = %v", body)
	}
}

func TestCreateErrors(t *testing.T) {
	f, c := newFake(t)
	f.on("POST /orgs/mylab/repos", reply{422, `{"message":"Repository creation failed.","errors":[{"message":"name already exists on this account"}]}`})
	if _, err := c.Create(context.Background(), "mylab", "taken", ""); !errors.Is(err, ErrExists) {
		t.Errorf("名前が重なる: %v, want ErrExists", err)
	}
	f.on("POST /orgs/mylab/repos", reply{422, `{"message":"Validation Failed","errors":[{"message":"name is too long"}]}`})
	if _, err := c.Create(context.Background(), "mylab", "x", ""); err == nil || errors.Is(err, ErrExists) {
		t.Errorf("ほかの 422: %v, want ErrExists 以外の誤り", err)
	}
	f.on("POST /orgs/mylab/repos", reply{403, `{"message":"You need admin access to the organization"}`})
	_, err := c.Create(context.Background(), "mylab", "x", "")
	if err == nil || !strings.Contains(err.Error(), "admin access") {
		t.Errorf("403: %v, want GitHub の message を含む誤り", err)
	}
	// 呼ぶ側が状態で見分けられる (init が、決めつけずに原因の候補を並べるのに使う)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 403 || apiErr.Op != "リポジトリを作る" || !strings.Contains(apiErr.Message, "admin access") {
		t.Errorf("403 の誤り = %#v", err)
	}
	f.on("POST /orgs/mylab/repos", reply{201, `{"id":9,"private":false}`})
	if _, err := c.Create(context.Background(), "mylab", "x", ""); err == nil {
		t.Error("private でないリポジトリを受け入れた")
	}
}

func TestWaitBranch(t *testing.T) {
	f, c := newFake(t)
	f.on("GET /repos/mylab/r/branches/main", reply{404, `{}`}, reply{404, `{}`}, reply{200, `{"name":"main"}`})
	if err := c.WaitBranch(context.Background(), "mylab", "r", "main"); err != nil {
		t.Fatalf("WaitBranch: %v", err)
	}
	if n := f.count("GET /repos/mylab/r/branches/main"); n != 3 {
		t.Errorf("ブランチを %d 回読んだ, want 3", n)
	}

	c.BranchWait = 3 * time.Second
	f.on("GET /repos/mylab/r/branches/main", reply{404, `{}`})
	if err := c.WaitBranch(context.Background(), "mylab", "r", "main"); !errors.Is(err, ErrNoBranch) {
		t.Errorf("できないまま: %v, want ErrNoBranch", err)
	}
}

func TestEmpty(t *testing.T) {
	const route = "GET /repos/mylab/r/branches?per_page=1"
	f, c := newFake(t)
	f.on(route, reply{200, `[]`})
	if empty, err := c.Empty(context.Background(), "mylab", "r"); err != nil || !empty {
		t.Errorf("ブランチが 1 つも無い: %v, %v, want true", empty, err)
	}
	f.on(route, reply{200, `[{"name":"dev"}]`})
	if empty, err := c.Empty(context.Background(), "mylab", "r"); err != nil || empty {
		t.Errorf("ブランチがある: %v, %v, want false", empty, err)
	}
	// 読めないことを「空」と見なさない
	for _, rep := range []reply{{404, `{"message":"Not Found"}`}, {500, `{}`}, {200, `null`}, {200, `{`}} {
		f.on(route, rep)
		if empty, err := c.Empty(context.Background(), "mylab", "r"); err == nil || empty {
			t.Errorf("%d %s: %v, %v, want 誤り", rep.status, rep.body, empty, err)
		}
	}
}

func TestFile(t *testing.T) {
	f, c := newFake(t)
	content := base64.StdEncoding.EncodeToString([]byte("version: 1\nid: my-mac\n"))
	// GitHub は base64 を 60 文字ごとに改行して返す
	wrapped := content[:10] + `\n` + content[10:]
	f.on("GET /repos/mylab/r/contents/pochi.yaml?ref=main", reply{200, `{"type":"file","encoding":"base64","content":"` + wrapped + `","sha":"abc"}`})
	file, err := c.File(context.Background(), "mylab", "r", "main", "pochi.yaml")
	if err != nil || string(file.Content) != "version: 1\nid: my-mac\n" || file.SHA != "abc" {
		t.Fatalf("File = %q %q, %v", file.Content, file.SHA, err)
	}

	// ファイルが無い (ブランチはある)
	f.on("GET /repos/mylab/r/branches/dev", reply{200, `{}`})
	if _, err := c.File(context.Background(), "mylab", "r", "dev", "pochi.yaml"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ファイルが無い: %v, want ErrNotFound", err)
	}
	// ブランチが無い
	if _, err := c.File(context.Background(), "mylab", "r", "gone", "pochi.yaml"); !errors.Is(err, ErrNoBranch) {
		t.Errorf("ブランチが無い: %v, want ErrNoBranch", err)
	}
	// ディレクトリ
	f.on("GET /repos/mylab/r/contents/pochi.yaml?ref=dir", reply{200, `[{"type":"file"}]`})
	if _, err := c.File(context.Background(), "mylab", "r", "dir", "pochi.yaml"); err == nil {
		t.Error("ディレクトリをファイルとして受け入れた")
	}
}

func TestPutFile(t *testing.T) {
	f, c := newFake(t)
	f.on("PUT /repos/mylab/r/contents/pochi.yaml", reply{201, `{}`}, reply{200, `{}`}, reply{409, `{"message":"is at 123 but expected abc"}`})
	if err := c.PutFile(context.Background(), "mylab", "r", "main", "pochi.yaml", []byte("x"), "", "msg"); err != nil {
		t.Fatalf("新しく置く: %v", err)
	}
	if _, ok := f.bodies[0]["sha"]; ok {
		t.Errorf("新しく置くのに sha を付けた: %v", f.bodies[0])
	}
	if err := c.PutFile(context.Background(), "mylab", "r", "main", "pochi.yaml", []byte("y"), "abc", "msg"); err != nil {
		t.Fatalf("書き換える: %v", err)
	}
	b := f.bodies[1]
	if b["sha"] != "abc" || b["branch"] != "main" || b["message"] != "msg" || b["content"] != base64.StdEncoding.EncodeToString([]byte("y")) {
		t.Errorf("本文 = %v", b)
	}
	if err := c.PutFile(context.Background(), "mylab", "r", "main", "pochi.yaml", []byte("z"), "abc", "msg"); err == nil {
		t.Error("sha が合わない書き込みを成功にした")
	}
}

func TestAddToInstallation(t *testing.T) {
	f, c := newFake(t)
	f.on("PUT /user/installations/5/repositories/42", reply{204, ``})
	if err := c.AddToInstallation(context.Background(), 5, 42); err != nil {
		t.Fatalf("AddToInstallation: %v", err)
	}
	f.on("PUT /user/installations/5/repositories/42", reply{403, `{"message":"forbidden"}`})
	if err := c.AddToInstallation(context.Background(), 5, 42); err == nil {
		t.Error("403 を成功にした")
	}
}

func TestInstallation(t *testing.T) {
	f, c := newFake(t)
	var page1 strings.Builder
	page1.WriteString(`{"installations":[`)
	for i := range 100 {
		if i > 0 {
			page1.WriteString(",")
		}
		page1.WriteString(`{"id":` + itoa(1000+i) + `,"app_id":` + itoa(2000+i) + `,"repository_selection":"all"}`)
	}
	page1.WriteString(`]}`)
	f.on("GET /orgs/mylab/installations?per_page=100&page=1", reply{200, page1.String()})
	f.on("GET /orgs/mylab/installations?per_page=100&page=2", reply{200, `{"installations":[{"id":5,"app_id":77,"repository_selection":"selected"}]}`})
	inst, err := c.Installation(context.Background(), "mylab", 77)
	if err != nil || inst != (Installation{ID: 5}) {
		t.Fatalf("2 ページ目: %+v, %v", inst, err)
	}
	inst, err = c.Installation(context.Background(), "mylab", 2003)
	if err != nil || inst != (Installation{ID: 1003, AllRepositories: true}) {
		t.Fatalf("1 ページ目: %+v, %v", inst, err)
	}
	if _, err := c.Installation(context.Background(), "mylab", 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("無い App: %v, want ErrNotFound", err)
	}
	f.on("GET /orgs/other/installations?per_page=100&page=1", reply{403, `{"message":"Must be an organization owner"}`})
	if _, err := c.Installation(context.Background(), "other", 77); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("403: %v, want ErrNotFound 以外の誤り", err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestErrorsDoNotLeakToken(t *testing.T) {
	f, c := newFake(t)
	// GitHub の message にトークンが入ることはないが、応答の本文を丸ごと文面に載せていないことを確かめる
	f.on("GET /repos/mylab/r", reply{500, `{"message":"boom","echo":"` + testToken + `"}`})
	_, err := c.Repo(context.Background(), "mylab", "r")
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("誤り = %v (トークンを含んではいけない)", err)
	}
	// 届かないときの誤りにも、URL のクエリを載せない
	c.BaseURL = "http://127.0.0.1:1"
	_, err = c.File(context.Background(), "mylab", "r", "secret-branch", "pochi.yaml")
	if err == nil || strings.Contains(err.Error(), "secret-branch") || strings.Contains(err.Error(), testToken) {
		t.Errorf("届かないときの誤り = %v", err)
	}
}

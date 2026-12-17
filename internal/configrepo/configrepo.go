// Package configrepo は、`pochi init` が管理者本人の GitHub の認証で、設定リポジトリを用意するところ
// (docs/decisions/0038)。リポジトリを作り、pochi.yaml を書き、App のインストール先に足す。
//
// 使うのは init の間だけで、常駐のエージェントは使わない (エージェントは App のトークンで読むだけ)。
// トークンは TokenSource から要るたびに取り、誤りの文面にも載せない。
package configrepo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

const (
	defaultBaseURL = "https://api.github.com"
	// maxResponse は読み込む応答の上限。contents API は 1MB までのファイルの中身を base64 で返す。
	maxResponse = 2 << 20
	// defaultBranchWait は、作ったリポジトリにブランチができるまで待つ長さ。template からの作成は非同期で終わる。
	defaultBranchWait  = 30 * time.Second
	branchPollInterval = time.Second
)

var (
	// ErrNotFound は、リポジトリかファイルが無い (か、この認証では見えない) ときに返る。
	ErrNotFound = errors.New("configrepo: 見つからない")
	// ErrExists は、作ろうとした名前のリポジトリが既にあるときに返る。Repo が ErrNotFound を返したあとなら、
	// あるのにこの認証では読めない。
	ErrExists = errors.New("configrepo: 同じ名前のリポジトリが既にある")
	// ErrNoBranch は、リポジトリはあるのに、指したブランチが無いときに返る (空のリポジトリなど)。
	ErrNoBranch = errors.New("configrepo: ブランチが無い")
)

// Client は、管理者の認証で GitHub API を呼ぶ。
type Client struct {
	Tokens ghauth.TokenSource
	// BaseURL は API の根。空なら GitHub。
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
	// BranchWait は WaitBranch が待つ長さ。0 なら 30 秒。
	BranchWait time.Duration
	// Sleep は d だけ待つ。nil なら時計で待つ。
	Sleep func(ctx context.Context, d time.Duration) error
}

// Repo は、リポジトリについて init が使う値。
type Repo struct {
	ID      int64
	Private bool
}

// File は、リポジトリのファイルの中身と、書き換えに要る sha。
type File struct {
	Content []byte
	SHA     string
}

// Repo は owner/name のリポジトリを返す。無いか見えなければ ErrNotFound。
func (c *Client) Repo(ctx context.Context, owner, name string) (Repo, error) {
	var out struct {
		ID      int64 `json:"id"`
		Private bool  `json:"private"`
	}
	status, err := c.call(ctx, "リポジトリを読む", http.MethodGet, repoPath(owner, name), nil, &out, http.StatusOK)
	if status == http.StatusNotFound {
		return Repo{}, fmt.Errorf("%w: %s/%s", ErrNotFound, owner, name)
	}
	if err != nil {
		return Repo{}, err
	}
	return Repo{ID: out.ID, Private: out.Private}, nil
}

// Create は organization owner に private なリポジトリ name を作る。template が "<owner>/<repo>" なら
// そこから作り、空なら README だけのリポジトリを作る。同じ名前が既にあれば ErrExists。
func (c *Client) Create(ctx context.Context, owner, name, template string) (Repo, error) {
	var path string
	var body any
	if tOwner, tName, ok := strings.Cut(template, "/"); ok {
		path = repoPath(tOwner, tName) + "/generate"
		body = map[string]any{"owner": owner, "name": name, "private": true, "include_all_branches": false}
	} else {
		path = "/orgs/" + url.PathEscape(owner) + "/repos"
		body = map[string]any{"name": name, "private": true, "auto_init": true}
	}
	var out struct {
		ID      int64 `json:"id"`
		Private bool  `json:"private"`
	}
	status, err := c.call(ctx, "リポジトリを作る", http.MethodPost, path, body, &out, http.StatusCreated)
	var apiErr *APIError
	if status == http.StatusUnprocessableEntity && errors.As(err, &apiErr) && strings.Contains(strings.ToLower(apiErr.body), "already exists") {
		return Repo{}, fmt.Errorf("%w: %s/%s", ErrExists, owner, name)
	}
	if err != nil {
		return Repo{}, err
	}
	if !out.Private {
		// private を求めて作ったので起きないはず。公開のまま設定を書かない
		return Repo{}, fmt.Errorf("configrepo: 作った %s/%s が private になっていない", owner, name)
	}
	return Repo{ID: out.ID, Private: out.Private}, nil
}

// WaitBranch は、owner/name に branch ができるまで待つ。BranchWait を過ぎたら ErrNoBranch。
func (c *Client) WaitBranch(ctx context.Context, owner, name, branch string) error {
	wait := c.BranchWait
	if wait <= 0 {
		wait = defaultBranchWait
	}
	for waited := time.Duration(0); ; waited += branchPollInterval {
		ok, err := c.branchExists(ctx, owner, name, branch)
		if err != nil || ok {
			return err
		}
		if waited >= wait {
			return fmt.Errorf("%w: %s/%s の %s (%s 待った)", ErrNoBranch, owner, name, branch, wait)
		}
		if err := c.sleep(ctx, branchPollInterval); err != nil {
			return err
		}
	}
}

// Empty は、owner/name が空 (ブランチが 1 つも無い) かを返す。template の複製に失敗すると、GitHub はリポジトリだけを空で残す (#295)。
// 確かめられなければ誤りを返す (読めないことを「空」と見なさない)。
func (c *Client) Empty(ctx context.Context, owner, name string) (bool, error) {
	var out []struct {
		Name string `json:"name"`
	}
	if _, err := c.call(ctx, "ブランチの一覧を読む", http.MethodGet, repoPath(owner, name)+"/branches?per_page=1", nil, &out, http.StatusOK); err != nil {
		return false, err
	}
	if out == nil {
		return false, fmt.Errorf("configrepo: %s/%s のブランチの一覧が列でない", owner, name)
	}
	return len(out) == 0, nil
}

// File は owner/name の branch にある path を返す。ファイルが無ければ ErrNotFound、ブランチが無ければ ErrNoBranch。
func (c *Client) File(ctx context.Context, owner, name, branch, path string) (File, error) {
	var out struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		SHA      string `json:"sha"`
	}
	status, err := c.call(ctx, "ファイルを読む", http.MethodGet, contentsPath(owner, name, path)+"?ref="+url.QueryEscape(branch), nil, &out, http.StatusOK)
	if status == http.StatusNotFound {
		// contents API は、ファイルが無いときもブランチが無いときも 404 を返す。ブランチを見て分ける
		ok, berr := c.branchExists(ctx, owner, name, branch)
		switch {
		case berr != nil:
			return File{}, berr
		case !ok:
			return File{}, fmt.Errorf("%w: %s/%s の %s", ErrNoBranch, owner, name, branch)
		}
		return File{}, fmt.Errorf("%w: %s/%s の %s:%s", ErrNotFound, owner, name, branch, path)
	}
	if err != nil {
		return File{}, err
	}
	if out.Type != "file" || out.Encoding != "base64" || out.SHA == "" {
		return File{}, fmt.Errorf("configrepo: %s/%s の %s が通常のファイルでない", owner, name, path)
	}
	content, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
	if err != nil {
		return File{}, fmt.Errorf("configrepo: %s/%s の %s の中身を読めない", owner, name, path)
	}
	return File{Content: content, SHA: out.SHA}, nil
}

// PutFile は owner/name の branch に path を書く。sha が空なら新しく置き、あれば (そのファイルを) 書き換える。
// 空のリポジトリにも書ける (branch ができ、最初のコミットになる)。
func (c *Client) PutFile(ctx context.Context, owner, name, branch, path string, content []byte, sha, message string) error {
	body := map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"branch":  branch,
	}
	if sha != "" {
		body["sha"] = sha
	}
	_, err := c.call(ctx, "ファイルを書く", http.MethodPut, contentsPath(owner, name, path), body, nil, http.StatusCreated, http.StatusOK)
	return err
}

// Installation は、App を organization にインストールしたときの内容。
type Installation struct {
	ID int64
	// AllRepositories は、インストール先が "All repositories" か ("Only select repositories" なら false)。
	AllRepositories bool
}

// maxInstallationPages は、organization のインストールの一覧を読むページ数の上限 (1 ページ 100 件)。
const maxInstallationPages = 10

// Installation は、organization org にある App appID のインストールを返す。無ければ ErrNotFound。
// 秘密鍵は root からは読めない (所有者の検査がある) ので、App の JWT でなく管理者の認証で引く。
func (c *Client) Installation(ctx context.Context, org string, appID int64) (Installation, error) {
	for page := 1; page <= maxInstallationPages; page++ {
		var out struct {
			Installations []struct {
				ID                  int64  `json:"id"`
				AppID               int64  `json:"app_id"`
				RepositorySelection string `json:"repository_selection"`
			} `json:"installations"`
		}
		path := fmt.Sprintf("/orgs/%s/installations?per_page=100&page=%d", url.PathEscape(org), page)
		if _, err := c.call(ctx, "App のインストールを読む", http.MethodGet, path, nil, &out, http.StatusOK); err != nil {
			return Installation{}, err
		}
		for _, inst := range out.Installations {
			if inst.AppID == appID {
				return Installation{ID: inst.ID, AllRepositories: inst.RepositorySelection == "all"}, nil
			}
		}
		if len(out.Installations) < 100 {
			break
		}
	}
	return Installation{}, fmt.Errorf("%w: %s に App ID %d のインストール", ErrNotFound, org, appID)
}

// AddToInstallation は、App のインストール installationID のインストール先に、リポジトリ repoID を足す。
// 既に入っていても成功する。
func (c *Client) AddToInstallation(ctx context.Context, installationID, repoID int64) error {
	path := fmt.Sprintf("/user/installations/%d/repositories/%d", installationID, repoID)
	_, err := c.call(ctx, "App のインストール先に足す", http.MethodPut, path, nil, nil, http.StatusNoContent)
	return err
}

func (c *Client) branchExists(ctx context.Context, owner, name, branch string) (bool, error) {
	segments := strings.Split(branch, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	status, err := c.call(ctx, "ブランチを読む", http.MethodGet, repoPath(owner, name)+"/branches/"+strings.Join(segments, "/"), nil, nil, http.StatusOK)
	if status == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func repoPath(owner, name string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

func contentsPath(owner, name, path string) string {
	return repoPath(owner, name) + "/contents/" + url.PathEscape(path)
}

// APIError は、GitHub が成功を返さなかったこと。文面には操作・状態・GitHub の message だけを載せる。
// 呼ぶ側は StatusCode で見分けられるが、同じ状態 (403 など) でも原因は 1 つに決まらない
// (権限・トークンの scope・organization の SSO や設定) ので、決めつけない。
type APIError struct {
	// Op は行おうとした操作 ("リポジトリを作る" など)、Status は HTTP の状態行、StatusCode はその番号。
	Op, Status string
	StatusCode int
	// Message は GitHub が返した message。
	Message string
	body    string
}

func (e *APIError) Error() string {
	return strings.TrimSpace(fmt.Sprintf("configrepo: %s: %s %s", e.Op, e.Status, e.Message))
}

// call は API を 1 回呼ぶ。返す status は応答が届いたときの状態 (届かなければ 0)。ok に無い状態は誤りにする。
func (c *Client) call(ctx context.Context, what, method, path string, in, out any, ok ...int) (int, error) {
	token, err := c.Tokens.Token(ctx)
	if err != nil {
		return 0, fmt.Errorf("configrepo: %s: トークンを取得できない: %w", what, err)
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, fmt.Errorf("configrepo: %s: %w", what, err)
		}
		body = bytes.NewReader(b)
	}
	base := c.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return 0, fmt.Errorf("configrepo: %s: リクエストを作れない", what)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	ua := c.UserAgent
	if ua == "" {
		ua = "pochi"
	}
	req.Header.Set("User-Agent", ua)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		// *url.Error は URL を含む。URL にトークンは載せていないが、クエリ (ref) も出さないよう、原因だけを残す
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return 0, fmt.Errorf("configrepo: %s: GitHub に届かない: %w", what, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("configrepo: %s: 応答を読めない: %w", what, err)
	}
	for _, code := range ok {
		if resp.StatusCode != code {
			continue
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				return resp.StatusCode, fmt.Errorf("configrepo: %s: 応答を解釈できない", what)
			}
		}
		return resp.StatusCode, nil
	}
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	return resp.StatusCode, &APIError{Op: what, Status: resp.Status, StatusCode: resp.StatusCode, Message: e.Message, body: string(raw)}
}

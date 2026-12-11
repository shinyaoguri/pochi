package configsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

const (
	// maxSmallResponse は、SHA やエラーの本文として読む上限。
	maxSmallResponse = 64 << 10
	// maxRedirects は tarball の取得でたどるリダイレクトの上限 (GitHub は 1 回で codeload へ渡す)。
	maxRedirects = 3
)

var (
	ownerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	repoRE  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	// branchRE は URL のパスにそのまま載せてよいブランチ名。git が許す名前より狭い
	branchRE = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	// shaRE はコミットの SHA (SHA-1 は 40 桁、SHA-256 のリポジトリは 64 桁)。
	// ディレクトリ名と URL に使うので、16 進の小文字以外を通さない
	shaRE = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// CheckTarget は、見に行くリポジトリとブランチの名前が URL に載せてよい形かを確かめる。
// マシン側の設定 (internal/machine) も、保存する前と読んだあとに同じ規則で確かめる。
func CheckTarget(owner, repo, branch string) error {
	if !ownerRE.MatchString(owner) {
		return fmt.Errorf("configsync: owner %q が正しくない", owner)
	}
	if !repoRE.MatchString(repo) || repo == "." || repo == ".." {
		return fmt.Errorf("configsync: リポジトリ名 %q が正しくない", repo)
	}
	if !branchRE.MatchString(branch) || strings.Contains(branch, "..") || len(branch) > 255 {
		return fmt.Errorf("configsync: ブランチ名 %q は使えない (英数字と . _ - / だけ)", branch)
	}
	return nil
}

// client は、設定の取得に要る GitHub API の 2 つの呼び出しを持つ。
type client struct {
	tokens ghauth.TokenSource
	// http はリダイレクトを自分でたどらない。たどる先へトークンを送らないことを、こちらの手で決めるため
	http    *http.Client
	now     func() time.Time
	headURL string
	tarURL  string // 末尾にコミットの SHA を足す
}

func newClient(opts Options) *client {
	// 渡されたクライアントは書き換えず、写しの CheckRedirect だけを差し替える
	hc := *opts.HTTPClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	repo := strings.TrimRight(opts.BaseURL, "/") + "/repos/" + opts.Owner + "/" + opts.Repo
	return &client{
		tokens: opts.Tokens,
		http:   &hc,
		now:    opts.Now,
		// heads/ を付けて、同じ名前のタグではなくブランチを指す
		headURL: repo + "/commits/heads/" + opts.Branch,
		tarURL:  repo + "/tarball/",
	}
}

// headResult は先頭のコミットの確認の結果。
type headResult struct {
	// notModified は 304 だった (etag を付けて尋ねたコミットのまま)。
	notModified bool
	sha         string
	etag        string
}

// head はブランチの先頭のコミットを確かめる。etag が空でなければ If-None-Match に載せ、
// 変わっていなければ 304 で済ませる (304 はレート制限を消費しない)。
func (c *client) head(ctx context.Context, etag string) (headResult, error) {
	req, err := c.apiRequest(ctx, c.headURL)
	if err != nil {
		return headResult{}, err
	}
	// 本文を SHA だけにする。コミットの中身は要らない
	req.Header.Set("Accept", "application/vnd.github.sha")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return headResult{}, fmt.Errorf("先頭のコミットを確かめられない: %w", scrub(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return headResult{notModified: true}, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSmallResponse))
	if err != nil {
		return headResult{}, fmt.Errorf("先頭のコミットを確かめられない: %w", scrub(err))
	}
	if resp.StatusCode != http.StatusOK {
		return headResult{}, c.classify("先頭のコミットを確かめられない", resp, body)
	}
	sha := strings.TrimSpace(string(body))
	if !shaRE.MatchString(sha) {
		return headResult{}, errors.New("先頭のコミットの応答が SHA の形でない")
	}
	return headResult{sha: sha, etag: resp.Header.Get("ETag")}, nil
}

// tarball はコミット sha の tarball (gzip) の本文を返す。閉じるのは呼ぶ側。
//
// GitHub は API のホストで認証を確かめたあと、期限つきの URL へリダイレクトする。
// その先へは Authorization を送らない (行き先は API とは別のホストで、URL 自体が取得の権利を持つ)。
func (c *client) tarball(ctx context.Context, sha string) (io.ReadCloser, error) {
	const what = "tarball を取得できない"
	req, err := c.apiRequest(ctx, c.tarURL+sha)
	if err != nil {
		return nil, err
	}
	for hop := 0; ; hop++ {
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, scrub(err))
		}
		switch resp.StatusCode {
		case http.StatusOK:
			return resp.Body, nil
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
			http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			location, lerr := resp.Location()
			from := resp.Request.URL
			resp.Body.Close()
			if hop >= maxRedirects {
				return nil, errors.New(what + ": リダイレクトが多すぎる")
			}
			// 行き先の URL は期限つきの認証情報を含むことがあるので、エラーに載せない
			if lerr != nil || (location.Scheme != "https" && location.Scheme != from.Scheme) {
				return nil, errors.New(what + ": リダイレクト先が正しくない")
			}
			req, err = http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
			if err != nil {
				return nil, errors.New(what + ": リダイレクト先が正しくない")
			}
			req.Header.Set("User-Agent", "pochi")
		default:
			body, _ := io.ReadAll(io.LimitReader(resp.Body, maxSmallResponse))
			resp.Body.Close()
			return nil, c.classify(what, resp, body)
		}
	}
}

// apiRequest は、トークンを載せた GitHub API への GET を作る。
func (c *client) apiRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		// 秘密鍵が無いのか GitHub に届かないのかは、ここからは見分けられない。一時的な失敗として扱う
		return nil, fmt.Errorf("トークンを取得できない: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("リクエストを作れない: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "pochi")
	return req, nil
}

// classify は、成功でない応答を失敗の種類に分ける。
func (c *client) classify(what string, resp *http.Response, body []byte) error {
	// 401 なら、App を外した・入れ直したなどでトークンが失効している。期限を待たずに取り直させる
	ghauth.RejectUnauthorized(c.tokens, resp)
	// GitHub のエラーは {"message": "..."}。読めなければ状態だけを伝える
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	message := strings.TrimSpace(fmt.Sprintf("%s: %s %s", what, resp.Status, e.Message))

	code := resp.StatusCode
	switch {
	case code == http.StatusTooManyRequests, code == http.StatusForbidden && rateLimited(resp):
		// 403 は権限不足でも返るので、レート制限のヘッダーがあるときだけ「待てば直る」とみなす
		return &syncError{kind: FailureTemporary, message: message + " (レート制限)", retryAt: retryAt(resp, c.now())}
	case code >= 500:
		return &syncError{kind: FailureTemporary, message: message}
	case code >= 400:
		// 401 (トークンが通らない)・403 (権限不足)・404 (リポジトリが無いか、App が入っていない)・
		// 409 (空のリポジトリ)・422 (ブランチが無い)。待っても直らない
		return &syncError{kind: FailureAccess, message: message}
	default:
		return &syncError{kind: FailureTemporary, message: message}
	}
}

// rateLimited は、応答がレート制限によるものかを返す (primary は残りが 0、secondary は Retry-After が付く)。
func rateLimited(resp *http.Response) bool {
	return resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0"
}

// retryAt は、レート制限が戻る時刻を応答から読む。分からなければゼロ値。
func retryAt(resp *http.Response, now time.Time) time.Time {
	if sec, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && sec > 0 {
		return now.Add(time.Duration(sec) * time.Second)
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if unix, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && unix > 0 {
			return time.Unix(unix, 0)
		}
	}
	return time.Time{}
}

// scrub は、http.Client の error から URL を落とす。tarball のリダイレクト先は期限つきの認証情報を含むことがある。
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

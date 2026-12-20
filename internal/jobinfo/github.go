package jobinfo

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
	// perPage は 1 ページの件数。GitHub の上限。
	perPage = 100
	// maxPages は 1 回の一覧でたどるページの上限。1 つの run のジョブは matrix で最大 256 件なので 3 ページに収まる。
	// organization のランナーが 1,000 を超えるときは、先頭の 1,000 だけを見る。
	maxPages = 10
	// maxResponseSize は 1 ページとして読む上限。ジョブはステップの一覧を含むので、100 件で数百 KiB になりうる。
	maxResponseSize = 8 << 20
)

// repoRE は URL のパスにそのまま載せてよい owner/repo。hook の値は信用できない入力 (docs/decisions/0018) なので、
// この形でないリポジトリのジョブは問い合わせない。
var repoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// orgRE は URL のパスにそのまま載せてよい organization の名前。
var orgRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)

// validRepo は repo が owner/repo の形かを返す。
func validRepo(repo string) bool {
	return repoRE.MatchString(repo) && !strings.HasSuffix(repo, "/.") && !strings.HasSuffix(repo, "/..")
}

// errKind は API の失敗の種類。次にどうするか (待つ・諦める・覚えておく) を分ける。
type errKind int

const (
	// errTemporary はネットワークの失敗・5xx・解釈できない応答。間隔を空けてやり直す。
	errTemporary errKind = iota
	// errRateLimit はレート制限。retryAt まで、どの問い合わせもしない。
	errRateLimit
	// errAuth は 401 (トークンが通らない)。リポジトリの側の問題ではないので、少し待ってやり直す。
	errAuth
	// errNoAccess は 403 (レート制限でないもの)。App にその資源を読む権限が無い。
	errNoAccess
	// errNotFound は 404 と、やり直しても通らないそのほかの応答。
	// App が入っていないリポジトリも 404 になる (GitHub は読めない資源を 404 で返す)。
	errNotFound
)

// apiError は成功でない応答。
type apiError struct {
	kind    errKind
	message string
	// retryAt は errRateLimit のとき、応答が示した「これより前には問い合わせない」時刻。分からなければゼロ値。
	retryAt time.Time
}

func (e *apiError) Error() string { return "jobinfo: " + e.message }

// rateInfo は応答の X-RateLimit-* の値。
type rateInfo struct {
	// ok は 3 つのヘッダーがそろって読めたときに true。
	ok        bool
	limit     int
	remaining int
	reset     time.Time
}

// apiJob は workflow jobs API の 1 件のうち、使う項目だけ。
type apiJob struct {
	Labels     []string `json:"labels"`
	RunnerID   int64    `json:"runner_id"`
	RunID      int64    `json:"run_id"`
	RunAttempt int      `json:"run_attempt"` // 応答に無いことがある
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	HTMLURL    string   `json:"html_url"`
	Status     string   `json:"status"`
	Conclusion string   `json:"conclusion"` // 終わるまで null
	// StartedAt と CompletedAt は null のときゼロ値のまま残る。
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	RunnerName  string    `json:"runner_name"` // ランナーに割り当てられるまで null
}

// apiRunner は self-hosted runners API の 1 件のうち、使う項目だけ。
type apiRunner struct {
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // "online" / "offline"
	Busy   bool   `json:"busy"`
}

// listResult は一覧の取得の結果。
type listResult[T any] struct {
	// notModified は 304 だった (etag を付けて尋ねたときのまま)。items は空。
	notModified bool
	// etag は次の If-None-Match に載せる値。一覧が 1 ページに収まらなかったときは空
	// (2 ページ目以降が変わったことを 1 ページ目の ETag では見分けられないため)。
	etag  string
	items []T
	// truncated は、ページの上限 (maxPages) で打ち切り、total_count まで読めなかった。items は途中まで。
	truncated bool
	// incomplete はページ間の件数の変化・途中の空ページなど。全件を必要とする RunReader が見る。
	incomplete bool
}

// client は Tracker と RunReader がそれぞれ 1 つずつ持ち、並行には呼ばない。
type client struct {
	tokens ghauth.TokenSource
	// http はリダイレクトをたどらない。たどった先へトークンを送らないため
	http *http.Client
	now  func() time.Time
	base string
	// rate は、最後に受けた応答のレート制限の値。
	rate rateInfo
	// budget は RunReader だけが使う。ページの途中でも制限に達したら次を読まない。
	budget *apiPause
}

func newClient(opts Options) *client {
	// 渡されたクライアントは書き換えず、写しの CheckRedirect だけを差し替える
	hc := *opts.HTTPClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client{
		tokens: opts.Tokens,
		http:   &hc,
		now:    opts.Now,
		base:   strings.TrimRight(opts.BaseURL, "/"),
	}
}

// listJobs は run の 1 回の試行のジョブをすべて返す。attempt が 0 (hook が取れなかった) なら最新の試行を見る。
func (c *client) listJobs(ctx context.Context, key attemptKey, etag string) (listResult[apiJob], error) {
	path := "/repos/" + key.repo + "/actions/runs/" + strconv.FormatInt(key.runID, 10)
	if key.attempt > 0 {
		path += "/attempts/" + strconv.Itoa(key.attempt)
	}
	return list(ctx, c, path+"/jobs", "jobs", etag, func(page struct {
		TotalCount int      `json:"total_count"`
		Jobs       []apiJob `json:"jobs"`
	}) (int, []apiJob) {
		if page.Jobs == nil {
			return -1, nil
		}
		return page.TotalCount, page.Jobs
	})
}

// listRunners は organization のセルフホストランナーをすべて返す。
func (c *client) listRunners(ctx context.Context, org, etag string) (listResult[apiRunner], error) {
	return list(ctx, c, "/orgs/"+org+"/actions/runners", "ランナー", etag, func(page struct {
		TotalCount int         `json:"total_count"`
		Runners    []apiRunner `json:"runners"`
	}) (int, []apiRunner) {
		return page.TotalCount, page.Runners
	})
}

// list は total_count つきの一覧を、ページをたどって集める。
// ページの番号は自分で数える (応答の Link ヘッダーの URL へはトークンを送らない)。
func list[P, T any](ctx context.Context, c *client, path, what, etag string, unpack func(P) (int, []T)) (listResult[T], error) {
	var out listResult[T]
	var expected int
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page := 1; page <= maxPages; page++ {
		// 2 ページ目以降は無条件に取る。1 ページ目が変わっていれば、続きも取り直す
		pageETag := ""
		if page == 1 {
			pageETag = etag
		}
		resp, err := c.get(ctx, path+sep+"per_page="+strconv.Itoa(perPage)+"&page="+strconv.Itoa(page), pageETag)
		if err != nil {
			return listResult[T]{}, fmt.Errorf("%sの一覧を取得できない: %w", what, err)
		}
		if resp.notModified {
			return listResult[T]{notModified: true, incomplete: pageETag == ""}, nil
		}
		var body P
		if err := json.Unmarshal(resp.body, &body); err != nil {
			return listResult[T]{}, &apiError{kind: errTemporary, message: what + "の一覧の応答を解釈できない"}
		}
		total, items := unpack(body)
		if page == 1 {
			expected = total
		} else if total != expected {
			out.incomplete = true
		}
		out.items = append(out.items, items...)
		if page == 1 {
			out.etag = resp.etag
		}
		if len(items) == 0 || len(out.items) >= total {
			out.incomplete = out.incomplete || len(out.items) != total
			return out, nil
		}
		// 1 ページに収まらなかった。次からは条件つきにしない
		out.etag = ""
	}
	out.truncated = true
	return out, nil
}

// response は 1 回の GET の結果。
type response struct {
	notModified bool
	etag        string
	body        []byte
}

// get はトークンを載せて GET する。etag が空でなければ If-None-Match に載せる
// (304 は primary のレート制限を消費しない — docs/decisions/0022)。
func (c *client) get(ctx context.Context, pathAndQuery, etag string) (response, error) {
	if c.budget == nil {
		return c.request(ctx, pathAndQuery, etag)
	}
	if c.now().Before(c.budget.pauseUntil) {
		return response{}, ErrRunPaused
	}
	resp, err := c.request(ctx, pathAndQuery, etag)
	if err != nil {
		c.budget.failed(err, c.now())
	} else {
		c.budget.succeeded(c.now(), c.rate)
	}
	return resp, err
}

func (c *client) request(ctx context.Context, pathAndQuery, etag string) (response, error) {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		// 秘密鍵が無いのか GitHub に届かないのかは、ここからは見分けられない。一時的な失敗として扱う
		return response{}, &apiError{kind: errTemporary, message: "トークンを取得できない: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+pathAndQuery, nil)
	if err != nil {
		return response{}, &apiError{kind: errNotFound, message: "リクエストを作れない"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "pochi")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return response{}, &apiError{kind: errTemporary, message: err.Error()}
	}
	defer resp.Body.Close()
	c.rate = readRate(resp.Header)
	if resp.StatusCode == http.StatusNotModified {
		return response{notModified: true}, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return response{}, &apiError{kind: errTemporary, message: err.Error()}
	}
	if resp.StatusCode != http.StatusOK {
		return response{}, c.classify(resp, body)
	}
	if len(body) > maxResponseSize {
		return response{}, &apiError{kind: errNotFound, message: "応答が大きすぎる"}
	}
	return response{etag: resp.Header.Get("ETag"), body: body}, nil
}

// classify は、成功でない応答を失敗の種類に分ける。
func (c *client) classify(resp *http.Response, body []byte) *apiError {
	// 401 なら、App を外した・入れ直したなどでトークンが失効している。期限を待たずに取り直させる
	ghauth.RejectUnauthorized(c.tokens, resp)
	// GitHub のエラーは {"message": "..."}。読めなければ状態だけを伝える
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	message := strings.TrimSpace(resp.Status + " " + e.Message)

	code := resp.StatusCode
	switch {
	case code == http.StatusTooManyRequests, code == http.StatusForbidden && rateLimited(resp.Header):
		// 403 は権限不足でも返るので、レート制限のヘッダーがあるときだけ「待てば直る」とみなす
		return &apiError{kind: errRateLimit, message: message + " (レート制限)", retryAt: retryAt(resp.Header, c.now())}
	case code >= 500:
		return &apiError{kind: errTemporary, message: message}
	case code == http.StatusUnauthorized:
		return &apiError{kind: errAuth, message: message}
	case code == http.StatusForbidden:
		return &apiError{kind: errNoAccess, message: message}
	default:
		// 404 のほか、リダイレクト (リポジトリの改名) や 4xx。同じ問い合わせをやり直しても通らない
		return &apiError{kind: errNotFound, message: message}
	}
}

// rateLimited は、応答がレート制限によるものかを返す (primary は残りが 0、secondary は Retry-After が付く)。
func rateLimited(h http.Header) bool {
	return h.Get("Retry-After") != "" || h.Get("X-RateLimit-Remaining") == "0"
}

// retryAt は、レート制限が戻る時刻を応答から読む。分からなければゼロ値。
func retryAt(h http.Header, now time.Time) time.Time {
	if sec, err := strconv.Atoi(h.Get("Retry-After")); err == nil && sec > 0 {
		return now.Add(time.Duration(sec) * time.Second)
	}
	if h.Get("X-RateLimit-Remaining") == "0" {
		if unix, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && unix > 0 {
			return time.Unix(unix, 0)
		}
	}
	return time.Time{}
}

// readRate は X-RateLimit-* を読む。1 つでも読めなければ ok が false になる。
func readRate(h http.Header) rateInfo {
	limit, err1 := strconv.Atoi(h.Get("X-RateLimit-Limit"))
	remaining, err2 := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	reset, err3 := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || limit <= 0 || reset <= 0 {
		return rateInfo{}
	}
	return rateInfo{ok: true, limit: limit, remaining: remaining, reset: time.Unix(reset, 0)}
}

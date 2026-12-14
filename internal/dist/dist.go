// Package dist は、pochi 自身の配布物 (GitHub Releases) を調べ、取得して確かめる (docs/decisions/0039)。
//
// 配布物は scripts/build-release.sh が作る `pochi-macos-arm64.tar.gz` で、確かめるのは同じリリースの `SHA256SUMS` と、
// それに付けた署名 `SHA256SUMS.sig` (scripts/sign-release.sh。docs/decisions/0045)。署名は、pochi に埋め込んだ公開鍵
// (allowed_signers) で確かめるので、リリースそのものを差し替えられても、鍵を持たない人の配布物は置かない。
//
// 表示アプリの配布物 `pochi-app-macos-arm64.zip` も、同じ SHA256SUMS で照合してから取り出す (FetchApp。docs/decisions/0047)。
//
// 公開リポジトリの情報なので認証は付けない。GitHub の外へは何も送らない。
package dist

import (
	"context"
	"crypto/ed25519"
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
)

const (
	// DefaultAPIBaseURL は GitHub API のベース URL。
	DefaultAPIBaseURL = "https://api.github.com"
	// Repo は pochi のリリースを出すリポジトリ。
	Repo = "shinyaoguri/pochi"
	// ArchiveName は、pochi のバイナリが入った配布物の名前 (scripts/build-release.sh)。
	ArchiveName = "pochi-macos-arm64.tar.gz"
	// SumsName は、配布物の SHA-256 を並べたファイルの名前 (scripts/build-release.sh)。
	SumsName = "SHA256SUMS"
	// SigName は、SumsName に付けた署名の名前 (scripts/sign-release.sh)。
	SigName = "SHA256SUMS.sig"
	// BinaryName は、配布物の中の pochi のバイナリの名前。
	BinaryName = "pochi"
	// AppArchiveName は、表示アプリの配布物の名前 (scripts/build-release.sh)。docs/decisions/0047
	AppArchiveName = "pochi-app-macos-arm64.zip"
	// AppBundleName は、AppArchiveName の中の表示アプリのバンドルの名前。
	AppBundleName = "pochi.app"
)

const (
	// apiTimeout は GitHub API の 1 リクエストを打ち切る時間。配布物の取得には掛けない。
	apiTimeout = 30 * time.Second
	// maxResponseSize は読み込む API のレスポンスの上限。リリースの情報は本文 (リリースノート) 込みで数十 KB。
	maxResponseSize = 4 << 20
	// maxSumsSize は SHA256SUMS の上限。配布物 2 つ分で 200 バイトほど。
	maxSumsSize = 64 << 10
	// maxSigSize は SHA256SUMS.sig の上限。ed25519 の署名で 300 バイトほど。
	maxSigSize = 16 << 10
	// maxArchiveSize は配布物と、中の pochi の上限。いまはどちらも 10 MB ほど。
	maxArchiveSize = 256 << 20
	// maxAppSize は表示アプリの配布物と、展開したあとの中身の合計の上限。いまは zip で数 MB ほど。
	maxAppSize = 256 << 20
	// maxAppEntries は表示アプリの配布物に入っていてよい項目の数の上限。いまは renderer を含めて 200 ほど。
	maxAppEntries = 10000
	userAgent     = "pochi"
)

var (
	// ErrUnavailable は、GitHub に届かないか、GitHub が一時的に応答しない (5xx・回数制限) こと。時間をおけば通りうる。
	ErrUnavailable = errors.New("GitHub に届かないか、一時的に応答しない")
	// ErrNotFound は、求めた版のリリースか、リリースの中の配布物が無いこと。
	ErrNotFound = errors.New("リリースか配布物が無い")
	// ErrBroken は、取得した配布物が SHA256SUMS・リリースの情報と合わないか、中身が期待した形でないこと。
	// SHA256SUMS の署名を確かめられない (無い・知らない鍵・中身と合わない) ことも含む。
	ErrBroken = errors.New("配布物が壊れているか、取り違えている")
)

var versionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// ParseVersion は、`v1.2.3` か `1.2.3` を、先頭の v を外した版にする。
func ParseVersion(s string) (string, error) {
	v := strings.TrimPrefix(s, "v")
	if !versionRE.MatchString(v) {
		return "", fmt.Errorf("%q を版として読めない (vX.Y.Z の形で書く)", s)
	}
	return v, nil
}

// IsRelease は、v がリリースの版 (`X.Y.Z`。`0.0.0` を除く) かを返す。
// 手元でのビルドは `0.0.0` か、Go がコミットから作る版 (`0.2.2-0.2026...-abcdef` など) を名乗る (cmd/pochi の resolveVersion)。
func IsRelease(v string) bool {
	return versionRE.MatchString(v) && v != "0.0.0"
}

// Older は、版 a が b より古いかを返す。どちらかが `X.Y.Z` の形でなければ誤り。
func Older(a, b string) (bool, error) {
	va, err := split(a)
	if err != nil {
		return false, err
	}
	vb, err := split(b)
	if err != nil {
		return false, err
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] < vb[i], nil
		}
	}
	return false, nil
}

func split(s string) (v [3]int, err error) {
	if !versionRE.MatchString(s) {
		return v, fmt.Errorf("%q を版として読めない", s)
	}
	for i, part := range strings.Split(s, ".") {
		if v[i], err = strconv.Atoi(part); err != nil {
			return v, fmt.Errorf("%q を版として読めない", s)
		}
	}
	return v, nil
}

// Release は、取得するリリース 1 つ。
type Release struct {
	// Version は版 (先頭の v は付けない)。
	Version string
	// ArchiveURL と ArchiveSize は、配布物 (ArchiveName) の取得元と大きさ。
	ArchiveURL  string
	ArchiveSize int64
	// SumsURL は SHA256SUMS の取得元。
	SumsURL string
	// SigURL は SHA256SUMS.sig の取得元。
	SigURL string
	// AppURL と AppSize は、表示アプリの配布物 (AppArchiveName) の取得元と大きさ。
	AppURL  string
	AppSize int64
}

// Client は GitHub Releases から pochi の配布物を取る。ゼロ値で使える。
type Client struct {
	// APIBaseURL は GitHub API のベース URL。空なら DefaultAPIBaseURL (テストで差し替える)。
	APIBaseURL string
	// HTTP は使う HTTP クライアント。nil なら http.DefaultClient。
	HTTP *http.Client
	// Keys は、SHA256SUMS の署名を確かめる公開鍵。nil なら pochi に埋め込んだもの (TrustedKeys。テストで差し替える)。
	Keys []ed25519.PublicKey
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// Latest は、最新のリリース (下書きとプレリリースを除く) を調べる。
func (c *Client) Latest(ctx context.Context) (Release, error) {
	return c.release(ctx, "releases/latest", "")
}

// Tag は、版 version (先頭の v は付けない) のリリースを調べる。
func (c *Client) Tag(ctx context.Context, version string) (Release, error) {
	if !versionRE.MatchString(version) {
		return Release{}, fmt.Errorf("dist: %q を版として読めない", version)
	}
	return c.release(ctx, "releases/tags/"+url.PathEscape("v"+version), version)
}

// release は、リリースの情報 (path は /repos/<Repo>/ の下) を読む。want が空でなければ、その版であることを確かめる。
func (c *Client) release(ctx context.Context, path, want string) (Release, error) {
	base := c.APIBaseURL
	if base == "" {
		base = DefaultAPIBaseURL
	}
	endpoint := strings.TrimRight(base, "/") + "/repos/" + Repo + "/" + path
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, fmt.Errorf("dist: リリースの情報を取得できない: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("dist: リリースの情報を取得できない: %w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return Release{}, fmt.Errorf("dist: リリースの情報を取得できない: %w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		what := "最新のリリース"
		if want != "" {
			what = "v" + want + " のリリース"
		}
		return Release{}, fmt.Errorf("dist: %s を取得できない: %w (%s %s)", what, statusError(resp.StatusCode), resp.Status, apiMessage(body))
	}
	rel, err := parseRelease(body)
	if err != nil {
		return Release{}, err
	}
	if want != "" && rel.Version != want {
		return Release{}, fmt.Errorf("dist: v%s を求めたが、リリースの版が v%s", want, rel.Version)
	}
	return rel, nil
}

// statusError は、成功でない HTTP の状態を、見分ける誤りにする。
// 認証なしの API は 1 時間に 60 回までで、超えると 403 か 429 が返る (公開リポジトリなので、それ以外の 403 は考えにくい)。
func statusError(code int) error {
	switch {
	case code == http.StatusNotFound:
		return ErrNotFound
	case code == http.StatusForbidden, code == http.StatusTooManyRequests, code >= 500:
		return ErrUnavailable
	default:
		return errors.New("GitHub が想定外の応答を返した")
	}
}

// parseRelease は Releases API の応答から、配布物と SHA256SUMS の取得元を読む。
func parseRelease(body []byte) (Release, error) {
	var out struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Release{}, errors.New("dist: リリースの情報を解釈できない")
	}
	version, ok := strings.CutPrefix(out.TagName, "v")
	if !ok || !versionRE.MatchString(version) {
		return Release{}, fmt.Errorf("dist: リリースのタグ %q を版として読めない", out.TagName)
	}
	rel := Release{Version: version}
	for _, a := range out.Assets {
		switch a.Name {
		case ArchiveName:
			rel.ArchiveURL, rel.ArchiveSize = a.URL, a.Size
		case SumsName:
			rel.SumsURL = a.URL
		case SigName:
			rel.SigURL = a.URL
		case AppArchiveName:
			rel.AppURL, rel.AppSize = a.URL, a.Size
		}
	}
	return rel, nil
}

// Check は、取得に要るもの (配布物・SHA256SUMS・その署名) がリリースにそろっているかを確かめる。Fetch も最初に確かめる。
// 署名が無いだけのリリースは ErrBroken にする (配布物はあるが、確かめられないので置かない。待っても直らない)。
// 版を比べる前に誤りにしないよう、Latest・Tag はこれを確かめずに返す
// (配布物の名前が arm64 になる前の古いリリースにも、版を比べて止まる・止まらないを先に伝えるため)。
func (r Release) Check() error {
	switch {
	case r.ArchiveURL == "" || r.SumsURL == "":
		return fmt.Errorf("dist: リリース v%s に %s か %s が無い: %w", r.Version, ArchiveName, SumsName, ErrNotFound)
	case r.SigURL == "":
		return fmt.Errorf("dist: リリース v%s に %s の署名 (%s) が無い: %w", r.Version, SumsName, SigName, ErrBroken)
	case r.ArchiveSize <= 0 || r.ArchiveSize > maxArchiveSize:
		return fmt.Errorf("dist: リリース v%s の %s の大きさ (%d バイト) が扱えない: %w", r.Version, ArchiveName, r.ArchiveSize, ErrBroken)
	}
	return nil
}

// CheckApp は、表示アプリの取得に要るもの (表示アプリの配布物・SHA256SUMS・その署名) がリリースにそろっているかを確かめる。FetchApp も最初に確かめる。
func (r Release) CheckApp() error {
	switch {
	case r.AppURL == "" || r.SumsURL == "":
		return fmt.Errorf("dist: リリース v%s に %s か %s が無い: %w", r.Version, AppArchiveName, SumsName, ErrNotFound)
	case r.SigURL == "":
		return fmt.Errorf("dist: リリース v%s に %s の署名 (%s) が無い: %w", r.Version, SumsName, SigName, ErrBroken)
	case r.AppSize <= 0 || r.AppSize > maxAppSize:
		return fmt.Errorf("dist: リリース v%s の %s の大きさ (%d バイト) が扱えない: %w", r.Version, AppArchiveName, r.AppSize, ErrBroken)
	}
	return nil
}

// apiMessage は GitHub のエラー ({"message": "..."}) から message を取り出す。読めなければ空。
func apiMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Message
}

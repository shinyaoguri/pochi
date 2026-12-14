package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// DefaultReleaseURL は actions/runner の最新リリースの情報の取得元 (GitHub Releases API)。
const DefaultReleaseURL = "https://api.github.com/repos/actions/runner/releases/latest"

const (
	// apiTimeout は GitHub API の 1 リクエストを打ち切る時間。配布物の取得には掛けない
	// (配布物は大きく、遅い回線では長く掛かるので、全体ではなく無通信の長さ Manager.DownloadIdleTimeout で打ち切る)。
	apiTimeout = 30 * time.Second
	// maxResponseSize は読み込む API のレスポンスの上限。リリースの情報は本文 (リリースノート) 込みで数十 KB。
	maxResponseSize = 4 << 20
	userAgent       = "pochi"
)

// Release は取得する配布物 1 つ (ある版の、あるプラットフォーム向けの tar.gz)。
type Release struct {
	// Version は版 (例: 2.338.2)。
	Version string
	// AssetName は配布物のファイル名 (例: actions-runner-osx-arm64-2.338.2.tar.gz)。
	AssetName string
	// URL は配布物の取得元。
	URL string
	// SHA256 は配布物の SHA-256 (16 進の小文字 64 文字)。
	SHA256 string
	// Size は配布物のバイト数。
	Size int64
	// PublishedAt は公開された時刻 (UTC)。応答から読めなければゼロ値 (導入には使わないので、誤りにしない)。
	PublishedAt time.Time
}

var (
	versionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	sha256RE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// DefaultPlatform は、このマシン向けの配布物の名前に入るプラットフォーム (osx-arm64) を返す。
// pochi の対象は Apple シリコンの Mac だけ (docs/decisions/0037) なので、それ以外では誤りにする。
func DefaultPlatform() (string, error) {
	return platformFor(runtime.GOOS, runtime.GOARCH)
}

func platformFor(goos, goarch string) (string, error) {
	if goos == "darwin" && goarch == "arm64" {
		return "osx-arm64", nil
	}
	return "", fmt.Errorf("runner: %s/%s 向けのランナーは扱わない (Apple シリコンの Mac の osx-arm64 だけ)", goos, goarch)
}

// LatestRelease は actions/runner の最新版の、このマシン向けの配布物を調べる。
//
// 取得元は GitHub Releases API で、チェックサムは各 asset の `digest` (`sha256:<16 進>`) から取る。
// 公開リポジトリの情報なので認証は付けない (インストールトークンを要らない相手へ送らない)。
func (m *Manager) LatestRelease(ctx context.Context) (Release, error) {
	platform := m.Platform
	if platform == "" {
		var err error
		if platform, err = DefaultPlatform(); err != nil {
			return Release{}, err
		}
	}
	url := m.ReleaseURL
	if url == "" {
		url = DefaultReleaseURL
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, fmt.Errorf("runner: リリースの情報を取得できない: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("runner: リリースの情報を取得できない: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return Release{}, fmt.Errorf("runner: リリースの情報を取得できない: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// 認証なしの API は 1 時間に 60 回まで。超えると 403 か 429 が返る
		return Release{}, fmt.Errorf("runner: リリースの情報を取得できない: %s %s", resp.Status, apiMessage(body))
	}
	return parseRelease(body, platform)
}

// parseRelease は Releases API の応答から、platform 向けの配布物を選ぶ。
func parseRelease(body []byte, platform string) (Release, error) {
	var out struct {
		TagName     string `json:"tag_name"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Release{}, errors.New("runner: リリースの情報を解釈できない")
	}
	version := strings.TrimPrefix(out.TagName, "v")
	// 版はファイル名に入るので、数字と . だけであることを確かめる
	if !versionRE.MatchString(version) {
		return Release{}, fmt.Errorf("runner: リリースのタグ %q を版として読めない", out.TagName)
	}
	name := fmt.Sprintf("actions-runner-%s-%s.tar.gz", platform, version)
	for _, asset := range out.Assets {
		if asset.Name != name {
			continue
		}
		sum, ok := strings.CutPrefix(asset.Digest, "sha256:")
		if !ok || !sha256RE.MatchString(sum) {
			// チェックサムを確かめられない配布物は使わない
			return Release{}, fmt.Errorf("runner: %s の SHA-256 がリリースの情報に無い (digest = %q)", name, asset.Digest)
		}
		if asset.URL == "" || asset.Size <= 0 {
			return Release{}, fmt.Errorf("runner: %s の取得元か大きさがリリースの情報に無い", name)
		}
		publishedAt, err := time.Parse(time.RFC3339, out.PublishedAt)
		if err != nil {
			publishedAt = time.Time{}
		}
		return Release{
			Version: version, AssetName: name, URL: asset.URL, SHA256: sum, Size: asset.Size, PublishedAt: publishedAt.UTC(),
		}, nil
	}
	return Release{}, fmt.Errorf("runner: リリース %s に %s が無い", out.TagName, name)
}

// apiMessage は GitHub のエラー ({"message": "..."}) から message を取り出す。読めなければ空。
func apiMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Message
}

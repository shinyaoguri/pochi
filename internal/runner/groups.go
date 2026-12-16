package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// runner group の利用範囲を読む (docs/decisions/0050)。
//
// GitHub App のインストール先と、この Mac にジョブを送れるリポジトリは別の設定で、後者は runner group の
// Repository access で決まる。ここでは group の設定を読むだけで、変えない (保守の休止のために空の group を作ってランナーを
// 移すのは groups_move.go)。リポジトリの名前は読まず、件数だけを持つ (端末にもログにも、リポジトリの一覧を出さないため)。

const (
	// groupsPerPage は、runner group の一覧の 1 ページの件数 (API の上限)。
	groupsPerPage = 100
	// maxGroupPages は、runner group の一覧をたどるページ数の上限。超えたら、見落としたまま進めずに誤りにする。
	maxGroupPages = 10
)

// ErrGroupsForbidden は、runner group を読めない・変えられない (403・404) ときに返す。
var ErrGroupsForbidden = errors.New("runner: runner group を扱う権限が無い")

// runner group の visibility (GitHub API の値)。
const (
	// VisibilityAll は、organization のすべてのリポジトリ (公開リポジトリは AllowsPublicRepositories のときだけ)。
	VisibilityAll = "all"
	// VisibilityPrivate は、organization の公開でないリポジトリすべて。
	VisibilityPrivate = "private"
	// VisibilitySelected は、選んだリポジトリだけ。
	VisibilitySelected = "selected"
)

// Group は organization の runner group 1 つの、利用範囲に関わる設定。
type Group struct {
	ID   int64
	Name string
	// Default は、organization が最初から持っている group か。
	Default bool
	// Inherited は、enterprise から継承した group か。
	Inherited bool
	// Visibility は all・private・selected のどれか (知らない値もそのまま持つ)。
	Visibility string
	// AllowsPublicRepositories は、公開リポジトリのジョブも受け取るか。
	AllowsPublicRepositories bool
	// RestrictedToWorkflows は、ジョブを送れるワークフローを限っているか。
	RestrictedToWorkflows bool
	// SelectedWorkflows は、限ったワークフローの件数 (中身は持たない)。
	SelectedWorkflows int
	// Repositories は、visibility が selected のときに選んだリポジトリの件数。読んでいなければ -1。
	Repositories int
}

// Access は、runner group の利用範囲の分類。setup の表示と doctor の判定で同じものを使う。
type Access int

const (
	// AccessUnknown は、範囲を読めない (知らない visibility か、選んだリポジトリの件数を読んでいない)。
	AccessUnknown Access = iota
	// AccessPublic は、公開リポジトリのジョブも受け取る (外の人が fork から出した PR が、この Mac で動きうる)。
	AccessPublic
	// AccessSelected は、選んだリポジトリ (1 件以上) だけ。
	AccessSelected
	// AccessNone は、選んだリポジトリが 0 件で、ジョブが来ない。
	AccessNone
	// AccessPrivate は、organization の公開でないリポジトリすべて (all・private)。
	AccessPrivate
)

// Access は g の利用範囲を分類する。
//
// 選んだリポジトリが 0 件なら、公開リポジトリを許していてもジョブは来ないので AccessNone にする。
// 公開リポジトリを許していれば、範囲を読めなくても AccessPublic にする (見えた範囲の問題を先に知らせる)。
func (g Group) Access() Access {
	if g.Visibility == VisibilitySelected && g.Repositories == 0 {
		return AccessNone
	}
	if g.AllowsPublicRepositories {
		return AccessPublic
	}
	switch g.Visibility {
	case VisibilityAll, VisibilityPrivate:
		return AccessPrivate
	case VisibilitySelected:
		if g.Repositories > 0 {
			return AccessSelected
		}
	}
	return AccessUnknown
}

// Summary は g の利用範囲を 1 行で表す (`Default: すべてのリポジトリ・公開リポジトリを許さない・ワークフローの制限なし`)。
func (g Group) Summary() string {
	var scope string
	switch g.Visibility {
	case VisibilityAll:
		scope = "すべてのリポジトリ"
	case VisibilityPrivate:
		scope = "公開でないリポジトリすべて"
	case VisibilitySelected:
		if g.Repositories < 0 {
			scope = "選んだリポジトリ (件数は読んでいない)"
		} else {
			scope = fmt.Sprintf("選んだリポジトリ %d 件", g.Repositories)
		}
	default:
		scope = fmt.Sprintf("知らない範囲 (visibility: %q)", g.Visibility)
	}
	public := "公開リポジトリを許さない"
	if g.AllowsPublicRepositories {
		public = "公開リポジトリも許す"
	}
	workflows := "ワークフローの制限なし"
	if g.RestrictedToWorkflows {
		workflows = fmt.Sprintf("ワークフローを %d 件に限る", g.SelectedWorkflows)
	}
	name := g.Name
	if g.Inherited {
		name += " (enterprise から継承)"
	}
	return fmt.Sprintf("%s: %s・%s・%s", name, scope, public, workflows)
}

// GroupSettingsURL は、org の runner group id の設定画面の URL。id が 0 なら group の一覧の画面。
// webURL は空なら DefaultWebURL。
func GroupSettingsURL(webURL, org string, id int64) string {
	if webURL == "" {
		webURL = DefaultWebURL
	}
	u := fmt.Sprintf("%s/organizations/%s/settings/actions/runner-groups", strings.TrimRight(webURL, "/"), url.PathEscape(org))
	if id != 0 {
		u += fmt.Sprintf("/%d", id)
	}
	return u
}

// GroupRef は、引き当てる runner group。ID が 0 でなければ ID で、0 なら名前で引く。
//
// 登録済みのランナーは、実際に入っている group の id で引く (GroupsOfRunners。名前の Default だけで範囲を決めつけない)。
// これから登録するランナーは、設定 (pochi.yaml の group) の名前で引く。
type GroupRef struct {
	ID   int64
	Name string
}

func (r GroupRef) String() string {
	if r.ID != 0 {
		return fmt.Sprintf("id %d", r.ID)
	}
	return r.Name
}

// GroupUse は、GroupRef を引き当てた結果。
type GroupUse struct {
	Ref GroupRef
	// Found は、org に該当する group があったか。無ければ Group はゼロ値。
	Found bool
	Group Group
}

// UsedGroups は、refs の runner group を org の一覧から引き当て、visibility が selected のものは選んだリポジトリの件数も読む。
// 同じ group を指す refs は 1 つにまとめ、refs の順に返す。どれかを読めなければ誤り。
func (m *Manager) UsedGroups(ctx context.Context, org string, refs []GroupRef) ([]GroupUse, error) {
	groups, err := m.Groups(ctx, org)
	if err != nil {
		return nil, err
	}
	return m.usedGroups(ctx, org, groups, refs)
}

// GroupsOfRunners は、org のランナー names が、いま実際に入っている runner group と、どの group にも見つからなかった名前を返す。
//
// GitHub が返すランナーには、入っている group の id (runner_group_id) が付かない (#291)。group ごとの一覧
// (`GET /orgs/{org}/actions/runner-groups/{id}/runners`) を、names がすべて見つかるまで読んで引き当てる。
// 読めない group があっても、names がほかの group ですべて見つかれば誤りにしない。見つからない名前が残れば誤り
// (読めなかった group に入っているかもしれないのに「見つからない」と言わない)。
func (m *Manager) GroupsOfRunners(ctx context.Context, org string, names []string) (uses []GroupUse, missing []string, err error) {
	groups, err := m.Groups(ctx, org)
	if err != nil {
		return nil, nil, err
	}
	left := map[string]bool{}
	for _, name := range names {
		left[strings.ToLower(name)] = true // GitHub はランナー名の大文字と小文字を区別しない
	}
	var refs []GroupRef
	var readErr error
	for _, g := range groups {
		if len(left) == 0 {
			break
		}
		list, err := m.GroupRunners(ctx, org, g.ID)
		if err != nil {
			readErr = errors.Join(readErr, err)
			continue
		}
		used := false
		for _, r := range list {
			if key := strings.ToLower(r.Name); left[key] {
				delete(left, key)
				used = true
			}
		}
		if used {
			refs = append(refs, GroupRef{ID: g.ID})
		}
	}
	if len(left) > 0 && readErr != nil {
		return nil, nil, readErr
	}
	for _, name := range names {
		if left[strings.ToLower(name)] {
			missing = append(missing, name)
		}
	}
	uses, err = m.usedGroups(ctx, org, groups, refs)
	return uses, missing, err
}

// usedGroups は、org の一覧 groups から refs を引き当てる (UsedGroups の本体)。
func (m *Manager) usedGroups(ctx context.Context, org string, groups []Group, refs []GroupRef) ([]GroupUse, error) {
	var uses []GroupUse
	seen := map[int64]bool{}
	missing := map[string]bool{}
	for _, ref := range refs {
		i := findGroup(groups, ref)
		if i < 0 {
			if key := strings.ToLower(ref.String()); !missing[key] {
				missing[key] = true
				uses = append(uses, GroupUse{Ref: ref})
			}
			continue
		}
		g := groups[i]
		if seen[g.ID] {
			continue
		}
		seen[g.ID] = true
		if g.Visibility == VisibilitySelected {
			n, err := m.GroupRepositoryCount(ctx, org, g.ID)
			if err != nil {
				return nil, err
			}
			g.Repositories = n
		}
		uses = append(uses, GroupUse{Ref: ref, Found: true, Group: g})
	}
	return uses, nil
}

// findGroup は、groups から ref の group を探し、添字を返す。無ければ -1。
// 名前は GitHub と同じく大文字と小文字を区別しない。
func findGroup(groups []Group, ref GroupRef) int {
	for i, g := range groups {
		if (ref.ID != 0 && g.ID == ref.ID) || (ref.ID == 0 && strings.EqualFold(g.Name, ref.Name)) {
			return i
		}
	}
	return -1
}

// Groups は org の runner group をすべて返す (`GET /orgs/{org}/actions/runner-groups`)。
// 選んだリポジトリの件数は読まない (Repositories は -1)。
func (m *Manager) Groups(ctx context.Context, org string) ([]Group, error) {
	fail := func(err error) ([]Group, error) {
		return nil, fmt.Errorf("runner: %s の runner group の一覧を取得できない: %w", org, err)
	}
	endpoint := m.apiURL("/orgs/%s/actions/runner-groups", org)
	var list []Group
	for page := 1; page <= maxGroupPages; page++ {
		body, err := m.apiGet(ctx, fmt.Sprintf("%s?per_page=%d&page=%d", endpoint, groupsPerPage, page))
		if err != nil {
			return fail(err)
		}
		var out struct {
			TotalCount   int `json:"total_count"`
			RunnerGroups []struct {
				ID                       int64  `json:"id"`
				Name                     string `json:"name"`
				Visibility               string `json:"visibility"`
				Default                  bool   `json:"default"`
				Inherited                bool   `json:"inherited"`
				AllowsPublicRepositories bool   `json:"allows_public_repositories"`
				RestrictedToWorkflows    bool   `json:"restricted_to_workflows"`
				// 中身 (ワークフローのパス) は持たず、件数だけを数える
				SelectedWorkflows []json.RawMessage `json:"selected_workflows"`
			} `json:"runner_groups"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return fail(errors.New("応答を解釈できない"))
		}
		// runner_groups の無い応答 (別の形の JSON) を「group が無い」と読まない
		if out.RunnerGroups == nil {
			return fail(errors.New("応答に runner_groups が無い"))
		}
		for _, g := range out.RunnerGroups {
			list = append(list, Group{
				ID: g.ID, Name: g.Name, Default: g.Default, Inherited: g.Inherited, Visibility: g.Visibility,
				AllowsPublicRepositories: g.AllowsPublicRepositories, RestrictedToWorkflows: g.RestrictedToWorkflows,
				SelectedWorkflows: len(g.SelectedWorkflows), Repositories: -1,
			})
		}
		if len(out.RunnerGroups) < groupsPerPage || len(list) >= out.TotalCount {
			return list, nil
		}
	}
	return fail(fmt.Errorf("%d 件を超えている", maxGroupPages*groupsPerPage))
}

// GroupRepositoryCount は、org の runner group id に選んだリポジトリの件数を返す
// (`GET /orgs/{org}/actions/runner-groups/{id}/repositories` の total_count。リポジトリの中身は読まずに捨てる)。
func (m *Manager) GroupRepositoryCount(ctx context.Context, org string, id int64) (int, error) {
	fail := func(err error) (int, error) {
		return 0, fmt.Errorf("runner: %s の runner group (id %d) のリポジトリの件数を取得できない: %w", org, id, err)
	}
	body, err := m.apiGet(ctx, m.apiURL("/orgs/%s/actions/runner-groups", org)+fmt.Sprintf("/%d/repositories?per_page=1", id))
	if err != nil {
		return fail(err)
	}
	var out struct {
		TotalCount *int `json:"total_count"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fail(errors.New("応答を解釈できない"))
	}
	// 件数の無い応答を「0 件」と読むと、ありもしない警告を出す
	if out.TotalCount == nil || *out.TotalCount < 0 {
		return fail(errors.New("応答に total_count が無い"))
	}
	return *out.TotalCount, nil
}

// apiURL は、GitHub API のパス (format の %s に org を入れる) の URL を返す。
func (m *Manager) apiURL(format, org string) string {
	base := m.APIBaseURL
	if base == "" {
		base = ghauth.DefaultBaseURL
	}
	return strings.TrimRight(base, "/") + fmt.Sprintf(format, url.PathEscape(org))
}

// apiGet は endpoint を m.Tokens のトークンで GET し、200 なら本文を返す。403・404 は ErrGroupsForbidden を包む。
func (m *Manager) apiGet(ctx context.Context, endpoint string) ([]byte, error) {
	return m.api(ctx, http.MethodGet, endpoint, nil, http.StatusOK)
}

// api は endpoint を m.Tokens のトークンで呼び、応答が want なら本文を返す。payload は nil でなければ JSON の本文。
// 403・404 は ErrGroupsForbidden を包む。
func (m *Manager) api(ctx context.Context, method, endpoint string, payload []byte, want int) ([]byte, error) {
	if m.Tokens == nil {
		return nil, errors.New("トークンの取得元が無い")
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	auth, err := m.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	ghauth.RejectUnauthorized(m.Tokens, resp)
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case want:
		return body, nil
	case http.StatusForbidden, http.StatusNotFound:
		// 権限が足りないと 403、App が organization を見られないと 404 になる
		return nil, fmt.Errorf("%w: %s %s", ErrGroupsForbidden, resp.Status, apiMessage(body))
	}
	return nil, fmt.Errorf("%s %s", resp.Status, apiMessage(body))
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configrepo"
	"github.com/shinyaoguri/pochi/internal/configsync"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
)

// adminRepos は、管理者本人の GitHub の認証で設定リポジトリに触る口 (configrepo.Client)。テストで差し替える。
type adminRepos interface {
	Repo(ctx context.Context, owner, name string) (configrepo.Repo, error)
	Create(ctx context.Context, owner, name, template string) (configrepo.Repo, error)
	WaitBranch(ctx context.Context, owner, name, branch string) error
	Empty(ctx context.Context, owner, name string) (bool, error)
	File(ctx context.Context, owner, name, branch, path string) (configrepo.File, error)
	PutFile(ctx context.Context, owner, name, branch, path string, content []byte, sha, message string) error
	Installation(ctx context.Context, org string, appID int64) (configrepo.Installation, error)
	AddToInstallation(ctx context.Context, installationID, repoID int64) error
}

// openAdminRepos は、管理者のトークンから adminRepos を作る関数を返す。apiBaseURL は空なら GitHub。
func openAdminRepos(apiBaseURL string) func(token string) adminRepos {
	return func(token string) adminRepos {
		return &configrepo.Client{Tokens: ghauth.StaticToken(token), BaseURL: apiBaseURL, UserAgent: "pochi/" + version}
	}
}

// adminStage は、2 の段のうち、管理者の認証で行うこと (docs/decisions/0038)。
// トークンはこの値 (の repos) の中にだけあり、隠しユーザーの段にもログにも渡さない。
type adminStage struct {
	c     *initCmd
	repos adminRepos
	// repo は用意できた設定リポジトリ。ready が false の間は分からない。
	repo  configrepo.Repo
	ready bool
}

// prepareConfigRepo は、App を作る前に、設定リポジトリを用意する (無ければ作る)。App のインストール画面で、最初から選べるようにするため。
// 管理者の認証を使えないときと、用意できなかったときは、理由を表示して nil を返す (4 の段が作り方を表示して待つ)。
// 同じ名前のリポジトリがあるのに読めないときだけは、止まる (読めないことを「無い」と見なさない)。
// 既に App から読めている (configRepoReadable) なら、管理者の認証を求めない (#226)。
func (c *initCmd) prepareConfigRepo(ctx context.Context) (a *adminStage, code int, ok bool) {
	repo := c.want.ConfigRepo
	if c.deps.adminToken == nil {
		return nil, exitOK, true
	}
	if c.configRepoReadable() {
		fmt.Fprintf(c.stdout, "設定リポジトリ %s は App から読めていて、このマシンの pochi.yaml があります (エージェントが取り込み済み)。管理者の gh の認証は使いません\n",
			repoString(repo))
		return nil, exitOK, true
	}
	token, err := c.deps.adminToken(ctx)
	if err != nil {
		fmt.Fprintf(c.stdout, `設定リポジトリは用意しません (%v)。
  sudo した管理者として gh auth login でログインしてから同じコマンドをやり直すと、pochi が作ります。
  このまま進むと、4 の段で、作り方と、作れる人に頼む内容を表示して待ちます
`, err)
		return nil, exitOK, true
	}
	a = &adminStage{c: c, repos: c.deps.adminRepos(token)}

	got, err := a.repos.Repo(ctx, repo.Owner, repo.Name)
	switch {
	case err == nil:
		fmt.Fprintf(c.stdout, "設定リポジトリ %s/%s はあります\n", repo.Owner, repo.Name)
	case errors.Is(err, configrepo.ErrNotFound):
		got, err = a.repos.Create(ctx, repo.Owner, repo.Name, c.o.template)
		if errors.Is(err, configrepo.ErrExists) {
			fmt.Fprintf(c.stderr, `pochi init: %s に %s というリポジトリがありますが、あなたの GitHub の認証では読めません。
  - 設定リポジトリに使うなら: そのリポジトリへのアクセス権を確かめてから、同じコマンドをやり直す
  - 別のリポジトリなら: --config-repo <名前> で別の名前を指してやり直す
`, repo.Owner, repo.Name)
			return nil, exitError, false
		}
		if err != nil {
			return a.giveUp("設定リポジトリを作れませんでした", err), exitOK, true
		}
		from := "空のリポジトリとして"
		if c.o.template != "" {
			from = c.o.template + " から"
		}
		fmt.Fprintf(c.stdout, "設定リポジトリ %s/%s (private) を、%s作りました\n", repo.Owner, repo.Name, from)
		// template からの作成は非同期で終わり、複製に失敗しても作成の応答は成功のまま、空のリポジトリが残る (#295)。
		// App のインストール先には空でも選べるので、止めずに進む。空のままなら、App ID が決まったあとで writeConfig が書く
		if err := a.repos.WaitBranch(ctx, repo.Owner, repo.Name, repo.Branch); err != nil {
			fmt.Fprintf(c.stdout, `ブランチ %s ができたことを確かめられません (%v)。
  中身の複製が終わっていないか、失敗しています。リポジトリは消さずに進んでください。空のままなら、App を用意したあとで pochi.yaml を書きます
`, repo.Branch, err)
		}
	default:
		return a.giveUp("設定リポジトリを確かめられませんでした", err), exitOK, true
	}
	a.repo, a.ready = got, true
	return a, exitOK, true
}

// configRepoReadable は、管理者の認証で行うこと (作る・pochi.yaml を書く・App のインストール先に足す) がどれも要らないか、
// つまり、エージェントが App の認証で設定リポジトリを取り込み、検査を通ったこのマシンの pochi.yaml を持っているかを返す (#226)。
// last-known-good の置き場を読むだけで、GitHub へは問い合わせない。マシン側の設定が無ければ (App も未作成) false。
// 置き場の last-known-good は、保存済みのマシン側の設定の設定リポジトリから取ったもの (エージェントはそこからしか同期せず、
// resolve が設定リポジトリの付け替えを止める)。取り込んだ後に App のインストール先から外された・pochi.yaml が変わった、という変化は、
// 4 の段 (App から読めるかの確認) が見つけて直し方を示す。
func (c *initCmd) configRepoReadable() bool {
	if !c.found {
		return false
	}
	rev, ok := configsync.LoadCurrent(c.layout.ConfigDir)
	return ok && c.saved.CheckConfig(rev.Config) == nil
}

// giveUp は、管理者の認証で行うことをやめた理由を表示する。返す nil は、以後の手順を飛ばすことを表す。
func (a *adminStage) giveUp(what string, err error) *adminStage {
	fmt.Fprintf(a.c.stdout, "%s (%v)。\n%s  4 の段で、作り方と、作れる人に頼む内容を表示して待ちます\n", what, err, adminFailureHint(err, a.c.o.template))
	return nil
}

// adminFailureHint は、管理者の認証で設定リポジトリを用意できなかった理由 err から、考えられることを返す (#182)。
// GitHub の状態だけでは原因が 1 つに決まらない (403 は、権限・トークンの scope・organization の SSO や設定のどれでも返る) ので、
// 候補を並べ、決めつけない。
func adminFailureHint(err error, template string) string {
	var apiErr *configrepo.APIError
	if !errors.As(err, &apiErr) {
		return "  GitHub に届かなかったか、一時的な失敗かもしれません。時間をおいて同じコマンドをやり直すと、作るところから進みます。\n"
	}
	switch apiErr.StatusCode {
	case http.StatusUnauthorized:
		return "  gh のログインが切れているかもしれません。sudo した管理者として gh auth status で確かめ、gh auth login でログインし直してからやり直してください。\n"
	case http.StatusForbidden, http.StatusNotFound:
		var b strings.Builder
		b.WriteString(`  考えられることは次のとおりです (GitHub の応答だけでは、どれかは決まりません):
    - あなたのアカウントに、organization にリポジトリを作る権限が無い (organization の設定で、owner だけに許されているなど)
    - gh のトークンに repo の scope が無い (gh auth status で確かめ、gh auth refresh -s repo で足せます)
    - organization が SAML SSO を使っていて、gh のトークンがまだ承認されていない
`)
		if template != "" {
			fmt.Fprintf(&b, "    - template %s を、あなたのアカウントで読めない (--template で別の template を指すか、--template= で使わない)\n", template)
		}
		b.WriteString("  直せるものがあれば、直してから同じコマンドをやり直してください。直せなければ、作れる人に頼めます。\n")
		return b.String()
	}
	return "  一時的な失敗かもしれません。時間をおいて同じコマンドをやり直すと、作るところから進みます。\n"
}

// finish は、App ID が決まった後に、pochi.yaml を書き、設定リポジトリを App のインストール先に足す。
// どちらも失敗したら理由を表示するだけで進む (4 の段が、App から読めるかを確かめて案内する)。
func (a *adminStage) finish(ctx context.Context) {
	if a == nil || !a.ready {
		return
	}
	a.writeConfig(ctx)
	a.addToInstallation(ctx)
}

// writeConfig は、このマシンの pochi.yaml を設定リポジトリに書く。既にこのマシンのものなら書かない (コミットを増やさない)。
// template の仮の値のままなら、その値だけを書き換える。別のマシンのもの・読めない中身なら、何も変えない。
// リポジトリが空なら (template の複製に失敗して残ったもの。#295)、最初のコミットとして置く。
func (a *adminStage) writeConfig(ctx context.Context) {
	c, m := a.c, a.c.saved
	repo := m.ConfigRepo
	file, err := a.repos.File(ctx, repo.Owner, repo.Name, repo.Branch, config.FileName)
	empty := false
	if err != nil && !errors.Is(err, configrepo.ErrNotFound) {
		// 空のリポジトリだと確かめられたときだけ書く。中身のあるリポジトリに、ブランチを増やすことはしない
		if ok, eerr := a.repos.Empty(ctx, repo.Owner, repo.Name); eerr == nil {
			empty = ok
		}
	}
	var content []byte
	var sha, done string
	switch {
	case empty || errors.Is(err, configrepo.ErrNotFound):
		if content, err = initialConfig(m); err != nil {
			fmt.Fprintf(c.stdout, "pochi.yaml の雛形を作れません (%v)\n", err)
			return
		}
		done = fmt.Sprintf("設定リポジトリに pochi.yaml を置きました (マシン ID %s・App ID %d・%s のランナー 1 つ)", m.ID, m.AppID, m.Org)
		if empty {
			done += "。\n  リポジトリが空だったので、README と、設定を検査する CI (pochi validate) は入っていません。" +
				"要るなら https://github.com/shinyaoguri/pochi/tree/main/templates/config から写してください"
		}
	case errors.Is(err, configrepo.ErrNoBranch):
		fmt.Fprintf(c.stdout, "設定リポジトリにブランチ %s が無いので、pochi.yaml を書きません。4 の段で、置く内容を表示します\n", repo.Branch)
		return
	case err != nil:
		fmt.Fprintf(c.stdout, "設定リポジトリの pochi.yaml を読めません (%v)。4 の段で、置く内容を表示します\n", err)
		return
	default:
		if cfg, problems := config.Parse(file.Content); problems == nil && m.CheckConfig(cfg) == nil {
			fmt.Fprintln(c.stdout, "設定リポジトリの pochi.yaml は、このマシンのものになっています")
			return
		}
		filled, ok := fillTemplate(file.Content, m)
		if !ok {
			fmt.Fprintln(c.stdout, "設定リポジトリの pochi.yaml は、template の仮の値のままでも、このマシンのものでもないので、書き換えません。4 の段で、直す内容を表示します")
			return
		}
		content, sha = filled, file.SHA
		done = fmt.Sprintf("設定リポジトリの pochi.yaml の、template の仮の値を、このマシンの値 (マシン ID %s・App ID %d) に書き換えました", m.ID, m.AppID)
	}
	message := fmt.Sprintf("chore: pochi init が %s の設定を書く", m.ID)
	if err := a.repos.PutFile(ctx, repo.Owner, repo.Name, repo.Branch, config.FileName, content, sha, message); err != nil {
		fmt.Fprintf(c.stdout, "設定リポジトリに pochi.yaml を書けませんでした (%v)。4 の段で、置く内容を表示します\n", err)
		return
	}
	fmt.Fprintln(c.stdout, done)
}

// addToInstallation は、App が "Only select repositories" でインストールされていれば、設定リポジトリをインストール先に足す。
func (a *adminStage) addToInstallation(ctx context.Context) {
	c, m := a.c, a.c.saved
	inst, err := a.repos.Installation(ctx, m.Org, m.AppID)
	if err != nil {
		fmt.Fprintf(c.stdout, "App のインストールを確かめられません (%v)\n", err)
		return
	}
	if inst.AllRepositories {
		fmt.Fprintln(c.stdout, "App は All repositories にインストールされているので、設定リポジトリも読めます")
		return
	}
	if err := a.repos.AddToInstallation(ctx, inst.ID, a.repo.ID); err != nil {
		fmt.Fprintf(c.stdout, "設定リポジトリを App のインストール先に足せませんでした (%v)\n", err)
		return
	}
	fmt.Fprintf(c.stdout, "設定リポジトリ %s/%s を、App のインストール先に入れました\n", m.ConfigRepo.Owner, m.ConfigRepo.Name)
}

// template (templates/config/pochi.yaml) の仮の値。template を変えたら合わせる (テストが確かめる)。
const (
	templateMachineID = "my-mac"
	templateAppID     = 1
)

var (
	templateIDLine      = regexp.MustCompile(`(?m)^id:[ \t]*` + templateMachineID + `[ \t]*$`)
	templateAppIDLine   = regexp.MustCompile(`(?m)^([ \t]+app_id:[ \t]*)` + strconv.Itoa(templateAppID) + `[ \t]*$`)
	templateRunnersLine = regexp.MustCompile(`(?m)^runners:[ \t]*\[\][ \t]*$`)
)

// fillTemplate は、template の仮の値 (id・github.app_id) のままの pochi.yaml を、このマシンの値に書き換えたものを返す。
// ランナーが空の列なら、initialConfig と同じランナー 1 つを入れる。ほかの行 (コメント・利用者が書き足したもの) は変えない。
// 仮の値のままでない・書き換えた結果がこのマシンの正しい設定にならないときは false。
func fillTemplate(content []byte, m machine.Machine) ([]byte, bool) {
	// 書き換えるのは仮の値の行だけ。それ以外の値を持つ設定は、書き換えた結果がこのマシンのものにならないので、最後の確認で弾く
	cfg, problems := config.Parse(content)
	if problems != nil {
		return nil, false
	}
	if len(templateIDLine.FindAll(content, -1)) != 1 || len(templateAppIDLine.FindAll(content, -1)) != 1 {
		return nil, false
	}
	out := templateIDLine.ReplaceAllLiteral(content, []byte("id: "+m.ID))
	out = templateAppIDLine.ReplaceAll(out, []byte("${1}"+strconv.FormatInt(m.AppID, 10)))
	if len(cfg.Runners) == 0 {
		if len(templateRunnersLine.FindAll(out, -1)) != 1 {
			return nil, false
		}
		runners, err := initialRunners(m)
		if err != nil {
			return nil, false
		}
		out = templateRunnersLine.ReplaceAllLiteral(out, bytes.TrimRight(runners, "\n"))
	}
	got, problems := config.Parse(out)
	if problems != nil || m.CheckConfig(got) != nil || len(got.CheckOrg(m.Org)) > 0 || len(got.Runners) == 0 {
		return nil, false
	}
	return out, true
}

// initialRunners は、initialConfig の `runners:` から終わりまで (organization にランナーを 1 つ置く) を返す。
// ランナーが空の pochi.yaml に、そのまま差し込める形 (末尾は改行)。
func initialRunners(m machine.Machine) ([]byte, error) {
	initial, err := initialConfig(m)
	if err != nil {
		return nil, err
	}
	i := bytes.Index(initial, []byte("\nrunners:\n"))
	if i < 0 {
		return nil, errors.New("pochi.yaml の雛形に runners が無い")
	}
	return initial[i+1:], nil
}

package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/runner"
)

// GitHub は、この Mac の GitHub App のトークンで organization のランナーと runner group を読む口。*runner.Manager が満たす。
type GitHub interface {
	Registered(ctx context.Context, org string) ([]runner.Registration, error)
	UsedGroups(ctx context.Context, org string, refs []runner.GroupRef) ([]runner.GroupUse, error)
}

// checkRunnerGroupAccess は、この Mac のランナーが入っている runner group の利用範囲を調べる (docs/decisions/0050)。
//
// group は、GitHub が返すランナーの runner_group_id で引く (無ければ、登録したときの group の名前で引く)。
// 公開リポジトリを許す group と、選んだリポジトリが 0 件の group は警告、選んだリポジトリだけと、公開でないリポジトリすべては
// 問題なし (研究室だけの organization では、すべての private リポジトリに使わせるのが意図どおりのことがある)。
// GitHub App の秘密鍵はエージェントのユーザーしか読めないので、ほかのユーザー (root も) では「調べられない」になる。
func (c *Checker) checkRunnerGroupAccess(ctx context.Context) finding {
	asAgent := fmt.Sprintf("sudo -u %s %s doctor で調べる (GitHub App の秘密鍵を読めるエージェントのユーザーでだけ問い合わせられる)",
		c.Layout.User, c.Layout.BinPath)
	m, err := machine.Load(c.Layout.MachineFile)
	switch {
	case errors.Is(err, machine.ErrNotInitialized):
		return unknown(hintInit, "この Mac はまだ初期設定されていない")
	case err != nil:
		return unknown("", "マシン側の設定を読めない: %s", message(err))
	}
	list, err := c.Runners.List()
	switch {
	case isDenied(err):
		return unknown(asAgent, "%s を読む権限が無い", c.Layout.RunnersDir)
	case err != nil:
		return unknown("", "%s", message(err))
	}
	var local []runner.Instance
	for _, inst := range list {
		if inst.Registered {
			local = append(local, inst)
		}
	}
	if len(local) == 0 {
		return unknown(hintInit, "導入済みのランナーが無い")
	}
	if c.OpenGitHub == nil {
		return unknown("", "GitHub に問い合わせる口が無い")
	}

	screen := "画面で確かめる: " + runner.GroupSettingsURL("", m.Org, 0)
	gh, err := c.OpenGitHub(ctx, m)
	switch {
	case err == nil:
	case errors.Is(err, ghauth.ErrInsecureKeyFile) || isDenied(err):
		// root は鍵を読めても、所有者でないので使わない (ghauth.LoadPrivateKey)
		return unknown(asAgent+"。"+screen, "このユーザーでは GitHub App の秘密鍵を使えない")
	case errors.Is(err, fs.ErrNotExist):
		return unknown(hintInit, "GitHub App の秘密鍵が無い")
	case errors.Is(err, ghauth.ErrNotInstalled):
		return unknown("GitHub App を organization にインストールする。"+screen, "%s", message(err))
	default:
		return unknown("ネットワークを確かめて、しばらくしてからやり直す。"+screen, "GitHub に問い合わせられない: %s", message(err))
	}
	regs, err := gh.Registered(ctx, m.Org)
	if err != nil {
		return githubUnknown(err, screen)
	}
	byName := map[string]runner.Registration{}
	for _, r := range regs {
		byName[strings.ToLower(r.Name)] = r // GitHub はランナー名の大文字と小文字を区別しない
	}
	refs := make([]runner.GroupRef, 0, len(local))
	for _, inst := range local {
		if r, ok := byName[strings.ToLower(inst.Name)]; ok && r.GroupID != 0 {
			refs = append(refs, runner.GroupRef{ID: r.GroupID})
			continue
		}
		name := inst.Group
		if name == "" {
			name = config.DefaultRunnerGroup
		}
		refs = append(refs, runner.GroupRef{Name: name})
	}
	uses, err := gh.UsedGroups(ctx, m.Org, refs)
	if err != nil {
		return githubUnknown(err, screen)
	}

	var warns, fixes, unknowns, oks []string
	for _, u := range uses {
		if !u.Found {
			unknowns = append(unknowns, fmt.Sprintf("runner group %s が %s に見つからない", u.Ref, m.Org))
			continue
		}
		g := u.Group
		url := runner.GroupSettingsURL("", m.Org, g.ID)
		switch g.Access() {
		case runner.AccessPublic:
			warns = append(warns, g.Summary()+" (公開リポジトリのジョブも受け取る。外の人が fork から出した PR がこの Mac で動きうる)")
			fixes = append(fixes, url+" で Allow public repositories をオフにする")
		case runner.AccessNone:
			warns = append(warns, g.Summary()+" (ジョブが来ない)")
			fixes = append(fixes, url+" の Repository access で使わせるリポジトリを選ぶ")
		case runner.AccessSelected, runner.AccessPrivate:
			oks = append(oks, g.Summary())
		default:
			unknowns = append(unknowns, g.Summary())
		}
	}
	switch {
	case len(warns) > 0:
		return warning(strings.Join(fixes, "。"), "%s", strings.Join(warns, "、"))
	case len(unknowns) > 0:
		return unknown(screen, "範囲を読めない: %s", strings.Join(unknowns, "、"))
	case len(oks) == 0:
		return unknown(screen, "runner group を引き当てられなかった")
	}
	return ok("%s", strings.Join(oks, "、"))
}

// githubUnknown は、GitHub に問い合わせて失敗したときの結果。
func githubUnknown(err error, screen string) finding {
	if errors.Is(err, runner.ErrGroupsForbidden) || errors.Is(err, runner.ErrForbidden) {
		return unknown("GitHub App に Organization の Self-hosted runners の権限があり、organization にインストールされているかを確かめる。"+screen,
			"GitHub に読ませてもらえない: %s", message(err))
	}
	return unknown("ネットワークを確かめて、しばらくしてからやり直す。"+screen, "GitHub に問い合わせられない: %s", message(err))
}

package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/maintenance"
	"github.com/shinyaoguri/pochi/internal/runner"
)

// GitHub は、この Mac の GitHub App のトークンで、organization のランナーが入っている runner group を読む口。*runner.Manager が満たす。
type GitHub interface {
	GroupsOfRunners(ctx context.Context, org string, names []string) (uses []runner.GroupUse, missing []string, err error)
}

// checkRunnerGroupAccess は、この Mac のランナーが入っている runner group の利用範囲を調べる (docs/decisions/0050)。
//
// group は、登録したときの名前ではなく、GitHub でいま実際に入っているもので見る (GitHub の画面で別の group に移せるため。#291)。
// どの group にも見つからないランナーは、範囲を決めつけずに「調べられない」にする。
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
	var names []string
	for _, inst := range list {
		if inst.Registered {
			names = append(names, inst.Name)
		}
	}
	if len(names) == 0 {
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
	uses, missing, err := gh.GroupsOfRunners(ctx, m.Org, names)
	if err != nil {
		return githubUnknown(err, screen)
	}

	// 保守のために休止している間と、setup が入れ直している間は、ランナーをわざと空の group に入れている。
	// 戻し忘れは maintenance と runner-reload の項目が知らせる
	resting := map[int64]string{}
	if rec, err := maintenance.Load(c.Layout.ReloadFile); err == nil {
		resting[rec.GroupID] = "入れ直しの途中で、ジョブを受け取らない"
	}
	if rec, err := maintenance.Load(c.Layout.MaintenanceFile); err == nil {
		resting[rec.GroupID] = "保守のための休止中で、ジョブを受け取らない"
	}

	var warns, fixes, unknowns, oks []string
	for _, u := range uses {
		g := u.Group
		url := runner.GroupSettingsURL("", m.Org, g.ID)
		switch g.Access() {
		case runner.AccessPublic:
			warns = append(warns, g.Summary()+" (公開リポジトリのジョブも受け取る。外の人が fork から出した PR がこの Mac で動きうる)")
			fixes = append(fixes, url+" で Allow public repositories をオフにする")
		case runner.AccessNone:
			if why, ok := resting[g.ID]; ok {
				oks = append(oks, g.Name+" ("+why+")")
				continue
			}
			warns = append(warns, g.Summary()+" (ジョブが来ない)")
			fixes = append(fixes, url+" の Repository access で使わせるリポジトリを選ぶ")
		case runner.AccessSelected, runner.AccessPrivate:
			oks = append(oks, g.Summary())
		default:
			unknowns = append(unknowns, g.Summary())
		}
	}
	for _, name := range missing {
		unknowns = append(unknowns, fmt.Sprintf("ランナー %s が %s のどの runner group にも見つからない", name, m.Org))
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

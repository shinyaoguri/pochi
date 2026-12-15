package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/runner"
)

// showRunnerGroups は、cfg のうちこの organization に登録するランナーの runner group ごとに、利用範囲を表示する (docs/decisions/0050)。
//
// GitHub App のインストール先と、この Mac にジョブを送れるリポジトリは別の設定なので、最初の登録の前に後者を見せる。
// 公開リポジトリを許す group は警告するが、登録は止めない (docs/decisions/0005)。確かめられないときも、理由と画面を示して進む。
// リポジトリの名前は読まないので出さない (件数と画面の URL だけ)。
func (c *initCmd) showRunnerGroups(ctx context.Context, gh initGitHub, m machine.Machine, cfg *config.Config) {
	var refs []runner.GroupRef
	seen := map[string]bool{}
	for _, r := range cfg.Runners {
		if org, _ := r.Scope.Org(); !strings.EqualFold(org, m.Org) {
			continue
		}
		name := r.Group
		if name == "" {
			name = config.DefaultRunnerGroup
		}
		if key := strings.ToLower(name); !seen[key] {
			seen[key] = true
			refs = append(refs, runner.GroupRef{Name: name})
		}
	}
	if len(refs) == 0 {
		return
	}
	w := c.stdout
	screen := runner.GroupSettingsURL("", m.Org, 0)
	fmt.Fprintln(w, "5. この Mac にジョブを送れるリポジトリの範囲 (runner group の Repository access) を確かめます")
	uses, err := gh.RunnerGroups(ctx, refs)
	if err != nil {
		fmt.Fprintf(w, "   確かめられません (%v)。\n   登録は続けます。次の画面で確かめてください: %s\n", err, screen)
	}
	for _, u := range uses {
		if !u.Found {
			fmt.Fprintf(w, "   runner group %s が %s に見つからないので、確かめられません。次の画面で確かめてください: %s\n", u.Ref, m.Org, screen)
			continue
		}
		g := u.Group
		fmt.Fprintf(w, "   %s\n     確かめる画面: %s\n", g.Summary(), runner.GroupSettingsURL("", m.Org, g.ID))
		switch g.Access() {
		case runner.AccessPublic:
			fmt.Fprintln(w, "     警告: 公開リポジトリのジョブも受け取ります。外の人が fork から出した PR が、この Mac でコードを動かせます。"+
				"上の画面で Allow public repositories をオフにしてください")
		case runner.AccessNone:
			fmt.Fprintln(w, "     警告: 選んだリポジトリが 0 件なので、ジョブが来ません。上の画面の Repository access で使わせるリポジトリを選んでください")
		case runner.AccessPrivate:
			fmt.Fprintln(w, "     organization の公開でないリポジトリなら、どれからでもジョブが来ます。ほかの人も使う organization なら、"+
				"使わせるリポジトリだけを選んだ group を作り、pochi.yaml の group に書いてください")
		case runner.AccessUnknown:
			fmt.Fprintln(w, "     範囲を読めません。上の画面で確かめてください")
		}
	}
	fmt.Fprintf(w, "   同じ Mac のランナーは、group が違っても同じユーザー (%s) でジョブを動かします。互いに信頼できるリポジトリのジョブだけを流してください\n",
		c.layout.RunnerUser)
}

package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/shinyaoguri/pochi/internal/ghapp"
)

// appPermissionLabels は、App に求める権限 (ghapp.Permissions) を、GitHub の画面の表記で見せるための表。
var appPermissionLabels = map[string]string{
	"organization_self_hosted_runners": "Self-hosted runners (organization)",
	"contents":                         "Contents",
	"actions":                          "Actions",
}

// appPermissionsText は、App に求める権限を、GitHub の画面の表記で並べる (organization の権限を先に)。
func appPermissionsText() string {
	perms := ghapp.Permissions()
	names := make([]string, 0, len(perms))
	for name := range perms {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		oi, oj := strings.HasPrefix(names[i], "organization_"), strings.HasPrefix(names[j], "organization_")
		if oi != oj {
			return oi
		}
		return names[i] < names[j]
	})
	parts := make([]string, 0, len(names))
	for _, name := range names {
		label, ok := appPermissionLabels[name]
		if !ok {
			label = name
		}
		access := map[string]string{"read": "Read-only", "write": "Read and write"}[perms[name]]
		if access == "" {
			access = perms[name]
		}
		parts = append(parts, label+": "+access)
	}
	return strings.Join(parts, "・")
}

// printAppBriefing は、ブラウザを開く前に、どの organization に・どのアカウントで・何を求めて App を作るかを見せる (#181)。
// 作成画面から戻れずに期限が切れたとき、何を確かめればよいかを先に知っておけるようにする。
func (c *initCmd) printAppBriefing() {
	org := c.want.Org
	fmt.Fprintf(c.stdout, `GitHub App を作る前に、次を確かめてください:
  - organization: %s (App はこの organization の持ち物になり、ここにインストールします)
  - ブラウザ: この Mac のブラウザで操作します (作成のあと、ブラウザがこの Mac の pochi に戻ってきます)
  - アカウント: ブラウザで GitHub にログインしているアカウントが、%s の owner (か、owner から GitHub App の管理を任された人) であること
  - App %q が求める権限: %s
  - 画面は 2 つ: "Create GitHub App" を押し、続く画面で %s にインストールします ("Only select repositories" で設定リポジトリを選ぶ)
  owner でなければ、作成画面が開かないか、インストールが owner の承認待ちになることがあります。
  そのときは owner に、この Mac のブラウザでログインして操作してもらってください (秘密鍵やトークンを受け渡す必要はありません)。
  待つのは最長 %s です (--timeout で変えられます)。

`, org, org, c.appName, appPermissionsText(), org, c.o.timeout)
}

// printAppNotCreated は、App の作成を見届ける前に待つのをやめたとき (ghapp.ErrNotCreated) の案内。
// 権限が足りないとは決めつけない。App が GitHub にできているかで、やり直し方が変わる。
func (c *initCmd) printAppNotCreated(err error) {
	org := c.want.Org
	what := fmt.Sprintf("%s 待っても見届けられませんでした", c.o.timeout)
	if !errors.Is(err, context.DeadlineExceeded) {
		what = "見届ける前に止めました"
	}
	fmt.Fprintf(c.stderr, `pochi init: %v

GitHub App %q の作成を、%s (権限が足りないとは限りません)。考えられること:
  - 作成画面で "Create GitHub App" を押していない・画面を閉じた
  - この Mac 以外 (別の端末・別のブラウザのプロファイル) で開いた。作成後に戻る先は、この Mac の pochi です
  - ブラウザでログインしているアカウントが違う・%s の owner でない (作成画面が開かない・404 になる)

次の画面で、同じ名前の App ができているかを確かめてください:
  https://github.com/organizations/%s/settings/apps
  - 無ければ: そのまま同じコマンドをやり直してください。済んだ段は飛ばし、App の作成から続けます
  - あれば (作成は済んだが、秘密鍵が pochi に届いていない): 次のどちらかを行ってください
      - App の設定画面で秘密鍵を発行し直し ("Generate a private key")、App を %s にインストールしてから、
        --app-id <App ID> --key <取得した PEM> を付けてやり直す (App ID は App の設定画面にあります)
      - App を削除して、同じコマンドをやり直す
`, err, c.appName, what, org, org, org)
}

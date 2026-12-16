# 0050. runner group の利用範囲を、登録の前に見せ、doctor で見張る

## 状態

採用 (2026-12-16)。#250。登録済みのランナーの group の引き方を、応答に `runner_group_id` が付かないと分かって直した (2026-12-17。#291)。
実機での確認 (下の「まだ確かめていないこと」) が残っている

## 文脈

この Mac にジョブを送れるリポジトリは、GitHub App のインストール先ではなく、ランナーが入る runner group の
Repository access で決まる。`pochi.yaml` の `runners[].group` を省くと `Default` に入り、その範囲は organization の設定しだいで、
名前からは分からない (Default でも、選んだリポジトリだけに絞れる。ほかの group が公開リポジトリを許していることもある)。

これまでの初期設定は、範囲を見せずに登録し、範囲を選ぶ案内 ([using-runners.md](../guide/using-runners.md)) はサービスが動き始めてから読む順になっていた。
研究室など、ほかの人も使う organization で、意図しない範囲 (特に公開リポジトリ。外の人が fork から出した PR がこの Mac でコードを動かせる) のまま
最初のジョブを受け取りうる。運用中に organization の管理者が group の設定を変えても、pochi からは気付けなかった。

決めることは次のとおり。

- App の権限 ([0004](0004-github-app-authentication.md): Organization の Self-hosted runners: write) を増やさずに読めるか
- 何を読み、何を出すか (リポジトリの一覧を端末・ログ・状態に出さない)
- 範囲をどう分類し、どれを警告にするか。止めるか
- 登録済みのランナーの group を、何で引くか

## 決定

### 読むもの

| API | 読むもの | 捨てるもの |
|---|---|---|
| `GET /orgs/{org}/actions/runner-groups` (ページをたどる) | `id`・`name`・`default`・`inherited`・`visibility`・`allows_public_repositories`・`restricted_to_workflows`・`selected_workflows` の件数 | `selected_workflows` の中身 (ワークフローのパス) |
| `GET /orgs/{org}/actions/runner-groups/{id}/repositories?per_page=1` (使う group のうち `visibility` が `selected` のものだけ) | `total_count` | リポジトリの中身 (1 件だけ頼み、読まずに捨てる) |
| `GET /orgs/{org}/actions/runner-groups/{id}/runners` (doctor だけ。この Mac のランナーがすべて見つかるまで、group の一覧の順に) | ランナーの `name` | ほかの Mac のランナー (名前を比べるだけで、出さない) |

- **App の権限は足さない。** 文書 ([permissions-required-for-github-apps](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps)) では、
  runner group の read API は Organization の Self-hosted runners の read で呼べる。write は read を含むので、いまの App で読める見込み。
  実機で 200 が返ることはまだ確かめていない。読めなければ「確かめられない」になるだけで、登録も doctor の警告も止めない
- **リポジトリの名前は読まない。** 範囲は件数と、確かめる画面の URL (`https://github.com/organizations/<org>/settings/actions/runner-groups/<id>`) で示す。
  pochi の出力 (端末・ログ・状態の配信) にリポジトリの一覧を出さないため
- organization の設定は変えない (変える権限も持たない)

### 分類

分類は `internal/runner` の純粋な関数 (`Group.Access`) で、setup の表示と doctor の判定で同じものを使う。

| 分類 | 条件 | setup | doctor |
|---|---|---|---|
| 対象なし | `visibility: selected` で `total_count` が 0 | 警告して進む | 警告 (ジョブが永久に来ない) |
| 公開許可 | `allows_public_repositories: true` (対象なしを除く。`visibility` を読めなくても) | 警告して進む | 警告 |
| 限定 | `visibility: selected` で 1 件以上 | 表示 | 問題なし |
| 全 private | `visibility` が `all` か `private` (公開は許さない) | 表示し、ほかの人も使う organization なら group を分けるよう添える | 問題なし |
| 不明 | 知らない `visibility`・件数を読めない | 画面を案内 | 調べられない |

ワークフローの制限 (`restricted_to_workflows`) は分類に入れず、「なし」か「N 件に限る」を添えるだけにする。

- **全 private は問題なしにする。** 研究室だけの organization では、すべての private リポジトリに使わせるのが意図どおりのことが多い。
  setup で範囲をはっきり見せ、ほかの人も使う organization なら group を分けるよう添える
- **公開許可は警告して、登録は止めない。** [0005](0005-security-baseline.md) の「警告だけで作業は止めない」と、[0032](0032-doctor.md) の結果の形に合わせる
- **対象なしは警告にする。** 登録は通るが、ジョブが永久に来ない。設定の抜けとして気付きたい

### setup は、登録の前に範囲を見せる

`pochi init` (setup の初期設定の段) の `_pochi` の段で、設定リポジトリを確かめたあと、ランナーを登録する前に、`pochi.yaml` のうちこの organization に登録する
`runners[]` の group ごとに、範囲・公開リポジトリの許可・ワークフローの制限・確かめる画面の URL を表示する。これから登録するランナーなので、group は名前で引く。

- 公開許可と対象なしは「警告:」として表示し、そのまま登録する
- 読めない (権限・ネットワーク・group が見つからない) ときは、理由と画面の URL を示して進む。group が見つからなければ、登録 (`config.sh`) がそのあとで失敗する
- 最後に「同じ Mac のランナーは、group が違っても同じユーザー (`_pochirunner`) でジョブを動かす。互いに信頼できるリポジトリのジョブだけを流す」を添える
  ([0036](0036-separate-runner-user.md) は全ランナーで 1 つのユーザーを共有する。group を分けても、ジョブどうしは隔てられない)

### doctor は、ランナーが実際に入っている group を見張る

`pochi doctor` の項目 `runner-group-access` (表は [0032](0032-doctor.md))。

- 導入済みのランナー (登録の済んだもの) が、いま入っている group を、group ごとのランナーの一覧から引き当てる。**登録したときの group の名前 (印) で範囲を決めつけない。**
  人が GitHub の画面でランナーを別の group に移すと、印の group と実際の範囲がずれるため
- どの group にも見つからないランナーがあれば「調べられない」。一覧を読めない group があっても、ランナーがほかの group ですべて見つかれば判断する
- 初めはランナーの一覧の `runner_group_id` で引き、無ければ印の名前で引いていた。実際の応答には、一覧にも単体の取得にも `runner_group_id` が付かず (#250)、
  いつも印の名前で引いて、移したあとの group を見落としていた (#291)
- 警告が 1 つでもあれば警告 (見えた問題を先に知らせる)。警告が無く、読めない group があれば「調べられない」
- トークンはエージェントと同じ `machineTokens` で作る。秘密鍵は所有者 (`_pochi`) しか使えない (`ghauth.LoadPrivateKey`) ので、
  管理者と root では「調べられない」になり、`sudo -u _pochi /usr/local/bin/pochi doctor` を案内する。エージェントは `_pochi` で動くので、1 日 1 回の検査で調べられる
- 保守のために休止している間は、休止用の group の「選んだリポジトリが 0 件」を警告にしない。ほかの group は、いつもどおり調べる ([0060](0060-maintenance-drain.md))
- 状態の配信に載るのは、これまでどおり警告の id (`runner-group-access`) だけ。group の名前も件数も載せない

## 検討した案

| 案 | 評価 |
|---|---|
| App に Administration: read を足して、organization の設定を広く読む | 不採用。runner group は Self-hosted runners の read で読める見込みで、要らない権限をマシンに置く鍵へ足さない ([0005](0005-security-baseline.md)・[0032](0032-doctor.md)) |
| 選んだリポジトリの一覧を読み、名前を表示する | 不採用。件数と画面の URL で足りる。名前を読むと、端末やログに出す経路が増える |
| 公開許可なら登録を止める | 不採用。0005 の「警告だけ」に反する。公開リポジトリで使う覚悟のある organization もありうる |
| 全 private (`Default` の既定) を警告にする | 不採用。研究室だけの organization では意図どおりで、警告が出続けると、ほかの警告まで読まれなくなる |
| group を名前で引く (`pochi.yaml` の `group`) | doctor では不採用。登録したときの名前も同じ。設定を変えた直後や、人が GitHub の画面でランナーを別の group に移したとき、実際の範囲とずれる。setup はまだ登録していないので名前で引く |

## まだ確かめていないこと

- write 権限のインストールトークンで、runner group の read API (一覧・リポジトリ・ランナー) が 200 を返すか (文書に、write が read を含むことの明記が無い)
- `total_count` が、App のインストール先のリポジトリに絞られずに数えられるか
- Free プランの organization の `Default` (Repository access を選べない) が、どの `visibility` で返るか
- enterprise から継承した group (`inherited`) の見え方
- 確かめる画面の URL (`/settings/actions/runner-groups/<id>`) が、その group の設定を開くか
- 運用中に `pochi.yaml` の `group` を変えたときは、エージェントのリコンサイルがランナーを作り直す。その前に範囲は表示しない (doctor が最長 1 日で気付く)

確かめる手順は [real-machine-check.md](../guide/real-machine-check.md) にある。

## 影響

- `pochi setup` (初期設定の段) が、登録の前に GitHub へ 1〜(使う selected の group の数 + 1) 回問い合わせる。読めなくても止まらない
- エージェントは 1 日 1 回と起動のたびに、App のトークンを取り直して、runner group の一覧と、group ごとのランナーの一覧を読む (導入済みのランナーがあるときだけ。多くて group の数だけ増える)
- `sudo pochi doctor` (root) では、この項目は「調べられない」になる。すべて調べるには、`sudo pochi doctor` と `sudo -u _pochi pochi doctor` の両方を打つ
- fork からの PR の承認設定 (`fork-pr-approval`) は、これまでどおり別に扱う

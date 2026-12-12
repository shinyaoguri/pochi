# 0034. JIT / ephemeral ランナーは見送る。入れるなら、先にジョブとエージェントのユーザーを分ける

## 状態

採用 (2026-12-12)。[0005](0005-security-baseline.md) が「Backlog の選択肢として残す」とした JIT / ephemeral ランナーの扱いを決める。経緯は #22。
先に要るとした「ジョブとエージェントのユーザーを分ける」は [0036](0036-separate-runner-user.md) で決めた

公式の文書と actions/runner v2.339.0 のソース、pochi の実装を読んで決めた。**実際の organization では試していない** (「確かめていないこと」)

## 文脈

ランナーをジョブごとに使い捨てれば、悪意のあるジョブがランナーの認証情報を持ち出すリスクを減らせる、というのが #22 の出発点だった。
いまの pochi は常駐のランナーを、エージェントと同じ `_pochi` ユーザーの LaunchDaemon で動かしている ([0005](0005-security-baseline.md)・[0017](0017-launchdaemon-service-layout.md))。

### `--ephemeral` と JIT config

| | `config.sh --ephemeral` | JIT config |
|---|---|---|
| 登録のしかた | 登録トークン (1 時間有効) を `config.sh` に渡す | API が返す設定 1 つを `run.sh --jitconfig` に渡す。登録トークンも `config.sh` も要らない |
| org 単位の API | `POST /orgs/{org}/actions/runners/registration-token` | `POST /orgs/{org}/actions/runners/generate-jitconfig` (`name`・`runner_group_id`・`labels` が必須) |
| 受けるジョブ | 1 つだけ。終わると GitHub が登録を外す | 同じ |
| マシンに渡る権限 | 登録トークン。期限までは、ほかのランナーの登録にも使える | そのランナー 1 つ分の認証情報だけ |

- **権限は足りている。** どちらの API も要るのは Organization の Self-hosted runners: write で、いまの App の 3 つの権限 ([0010](0010-org-runners-only-in-v1.md)) に入っている
- **レート制限も問題にならない。** 発行はジョブ 1 つにつき 1〜数回で、上限は 1 時間に 5,000 回 (インストールごと)。ランナーの登録の上限は organization で 5 分に 1,500 台
- **オフラインのランナーが自動で消えるまで**は、常駐が 14 日、ephemeral が 1 日。JIT は、ジョブを受けないままなら自動で消えるとだけ書かれている (期間の記載は無い)
- **自動更新は JIT でも動く。** 更新のあと `run.sh` が同じ引数で起こし直す。JIT の API に更新を止める指定は無い。
  毎回まっさらに展開するなら、配布物を新しく保たないと、起こすたびに更新が走る

## 使い捨てで守れるもの・守れないもの

ジョブは `_pochi` として動くので、`_pochi` が読み書きできるものはすべて読み書きできる。ファイルの権限 (600・700) は、同じユーザーのジョブには効かない。

| ジョブにできること | 常駐 (いま) | 同じユーザーのまま JIT | ユーザーを分けて JIT | ジョブごとの VM |
|---|---|---|---|---|
| ランナーの認証情報 (`.credentials`・`.credentials_rsaparams`) を盗み、あとのジョブを受ける | できる | 一部だけ (盗んだ分は 1 回で無効になるが、残したプロセスが次の分を盗める) | 掃除と合わせて防げる | 防げる |
| **App の秘密鍵 (`/var/pochi/secrets/app-private-key.pem`) を読む** | できる | **できる** | 防げる | 防げる |
| hook のスクリプト・ほかのランナーのディレクトリ・`machine.json` を書き換える | できる | できる | 置き方しだいで防げる | 防げる |
| プロセスやファイルを残し、次のジョブを覗く | できる | できる | ジョブごとの掃除しだい | 防げる |
| ほかのランナーの LaunchDaemon を登録・解除する ([0024](0024-reconcile.md) の sudoers) | できる | できる | 防げる | 防げる |

- **同じユーザーのままの JIT は、守りとしてほとんど意味が無い。** App の秘密鍵が残り、ランナーの認証情報より強い。この鍵があれば、マシンの外からでも
  - 好きなだけランナーを登録し、ほかのリポジトリのジョブを受け取れる。JIT config も自分で発行できる
  - runner group の公開範囲を変えられる (`PATCH /orgs/{org}/actions/runner-groups/{id}` も同じ権限)。
    [0005](0005-security-baseline.md) が抑えとしている「runner group で信頼できるリポジトリに絞る」を、ジョブの側から外せる
  - App をインストールしたすべてのリポジトリの中身を読める (Contents: read は設定リポジトリだけに限られない。ジョブ名を補うために App を入れたリポジトリ
    ([0022](0022-job-info-from-api.md)) も含む)
- ランナーがジョブのあとに片付けるのは、環境変数 `RUNNER_TRACKING_ID` で見分けた残りのプロセスだけで、外したプロセスは残る。
  加えて、ジョブは `/var/pochi/runners/<それらしい名前>/run.sh` を作り、許された `sudo -n pochi service install runner/<名前>` で LaunchDaemon にできる
  (root にはならないが、再起動しても残る)
- GitHub の文書も、ハードウェアを使い回す JIT ランナーは情報を漏らしうるとして、毎回きれいな環境を用意するよう求めている

### どこまで分ければ効くか

1. **ユーザーを分ける** (エージェントと秘密鍵は `_pochi`、ランナーとジョブは別のユーザー)。App の秘密鍵・sudoers・hook のスクリプトをジョブから離せる。
   **この効果は、ランナーが常駐のままでも得られる。** 要る変更は、ランナーの LaunchDaemon の `UserName`、ランナーのディレクトリの所有者、
   登録と削除を誰として行うか ([0020](0020-runner-install-and-registration.md))、受け口 ([0018](0018-job-hook-inbox.md)) へ別のユーザーが書く手当て
2. **1 に JIT とジョブごとの掃除を足す。** ランナーの認証情報と、次のジョブへの残り物を減らせる。掃除は別のユーザーの持ち物とプロセスを消すので、
   root に頼む操作が 1 つ増える。カーネル・`/tmp`・localhost は共有のまま
3. **ジョブごとに macOS の VM を作る。** 信頼できないコードを動かすなら、ここまで要る。ただし Virtualization framework が動かせる macOS の VM は、
   **1 台のホストで同時に 2 つまで** (`count` は 32 まで書ける)。使用許諾も追加のインスタンスを 2 つまでとし、用途を絞っている。
   専用の entitlement で署名した実行ファイルと、VM のイメージを作って更新し続ける仕組みも要る

## 発行の経路の比較

| 案 | 評価 |
|---|---|
| **今の常駐のまま** | 採用。ランナーはエージェントや GitHub の API が止まってもジョブを受け続ける。キャッシュも残る |
| エージェントが 1 ジョブごとに JIT config を発行し、起こし直す | 入れるならこれ。外から届く必要が無く、権限も足りる。ただし**エージェントか API が止まると、次のジョブを受けられなくなる** ([overview.md](../design/overview.md#設計の方針) の「ランナーはエージェントが止まってもジョブを続ける」を崩す) |
| エージェントが 1 ジョブごとに `config.sh --ephemeral` で登録し直す | 上と同じ弱点があり、登録トークンをジョブと同じユーザーへ渡し続ける。JIT に勝る点が無い |
| `workflow_job` の webhook を受けて、要るときに起こす | 不採用。GitHub から届く HTTPS の入口が要る。pochi の Mac は外から届かず、サーバーも localhost だけで待ち受ける。中継を置くと部品と信頼する相手が増える ([0007](0007-job-status-from-runner-hooks.md) の「webhook は使わない」のまま) |
| runner scale set (`actions/scaleset`) で、長いポーリングによりジョブを知る | 外から届く必要は無いが、Public Preview で、初めての外部依存になる。1 台で固定の数を動かす pochi に、台数を増減させる仕組みは要らない |

## 今の設計とのぶつかり

- **LaunchDaemon**: ephemeral のランナーは、ジョブが終わると手元の設定も消して終了コード 0 で終わる。`KeepAlive` が起こし直しても未設定なので、空回りする。
  plist は名前だけから決まり引数を渡せない ([0025](0025-init-and-machine-settings.md)) ので、ディレクトリに置いた JIT config を読んで `run.sh` を起こす入口が要る。
  起こし直しは 30 秒に 1 回まで (`ThrottleInterval`) なので、短いジョブが続くと待ちが出る
- **リコンサイル**: 印 (`.pochi-runner.json`) は「ディレクトリ = 登録」を前提にしている。JIT では、形 (scope・group・labels) で対応付ける「枠」と、
  ジョブごとに替わる「登録」を分けて持つことになる。group は名前でなく ID で渡すので、引く手間も増える。削除は `config.sh remove` でなく API で行う
- **ランナー名**: `<id>-<連番>` は枠の名前として使い続ける。毎回変えると、`runners[]`・受け口のファイル・sudoers の正規表現・ジョブ情報の突き合わせがすべて影響を受ける。
  JIT の API に `--replace` にあたる指定は無く、409 を返しうるので、残った登録を先に消す手順が要る
- **job hooks**: `.env` と hook はそのまま使える。ただし終了の hook は、ジョブが完了する前に走る。文書もここでマシンを片付けないよう書いているので、
  掃除と次の発行は、hook ではなくランナーの終了をきっかけにする
- **表示**: 発行してからつながるまで、API の一覧に `offline` と出る。一覧を読むのは 60 秒ごとなので、その隙間に当たると、`count: 1` のマシンでは
  **ジョブの合間にキャラクターが最長 1 分ほど `offline` になる** (登録が外れて一覧に無い間は、いまの規則で `idle`)。
  エージェントが「起こし直している途中」を知っているので、その間の `offline` を `idle` とみなせば、状態プロトコルは変えずに済む
- **キャッシュと作業ディレクトリ**: ランナーのディレクトリとホームを毎回消すと、チェックアウト・ツールキャッシュ・`~/Library` の下のビルドキャッシュを失い、
  ジョブごとに配布物 (100 MB 超) の展開も要る。手元にキャッシュが残る速さは、Mac を自前のランナーにする大きな理由の 1 つになる。
  消さなければ速いままだが、残り物から守る効果も消える

## 決定

- **JIT / ephemeral ランナーは入れない。ランナーは常駐のままにする。** [0005](0005-security-baseline.md) の「信頼できるリポジトリだけに使わせる・価値の高い secrets を渡さない」で抑え続ける
- **同じユーザーのままの JIT は、今後も選ばない。** 上の表のとおり App の秘密鍵が残るので、守られているように見えるだけになる
- 守りを 1 段上げるときは、JIT より先に**ジョブとエージェントのユーザーを分ける**。単独で効果があり、JIT の前提にもなる。採否と手順は別の Issue と ADR で決める
- JIT を入れるときの形は、ユーザーを分けたうえで、エージェントが 1 ジョブごとに発行する。webhook は使わない

### 見直す条件

次のどれかに当てはまったら、この ADR を見直す。

| 起きたこと | 検討するもの |
|---|---|
| 信頼できるリポジトリに限れなくなった (公開リポジトリや、fork からの PR を承認なしで動かしたい・organization の外の人がワークフローを起こせる) | ジョブごとの VM。ユーザーの分離と JIT だけでは受け入れない |
| 価値の高い secrets (署名証明書・配布や本番の認証情報) を使うジョブを、pochi のランナーで動かしたい | ユーザーの分離 + JIT + 掃除 |
| 互いに見せてはいけないリポジトリが、1 台を共有する | 同上。先に、マシンか runner group を分けて済むかを見る |
| ランナーの認証情報か App の秘密鍵が、ジョブから漏れた (疑いを含む) | App の鍵を失効させたうえで、ユーザーの分離をすぐに。JIT はそのあと |
| 前のジョブの残り物で失敗するジョブが、ワークフローの側の掃除では収まらない | 掃除だけを先に検討する (JIT は要らない) |
| GitHub が常駐のランナーを廃止する・制限すると告知した | エージェントが 1 ジョブごとに発行する形 |

## 確かめていないこと

- 終わったランナーと同じ名前で、すぐに JIT config を発行できるか (文書にあるのは 409 Conflict という応答だけで、条件の記載は無い)
- JIT config に有効期限があるか。発行したまま使わなかったランナーが、いつ消えるか
- JIT の `labels` に書かなかった既定のラベル (`self-hosted`・`macOS`・`ARM64`) が付くか。文書の例は明示して渡している
- 発行が、内容を作る要求の制限 (1 分に 80 回・1 時間に 500 回) に数えられるか。数えられても、1 台の規模では届かない
- 起動から接続までの秒数 (上の `offline` の見込みは、一覧の間隔からの計算)
- ログインしていない `_pochi` の LaunchDaemon から macOS の VM を起こせるか。VM の性能、Xcode や GPU を使うジョブへの影響
- いまの macOS の使用許諾の原文 (見たのは、Apple の開発者フォーラムに引用された文面)。VM を使うなら、用途の条件を原文で確かめる

## 影響

- **ジョブが App の秘密鍵を読める状態は続く。** App をインストールするリポジトリは、どのジョブから読まれてもよいものだけにする。
  ジョブが不審な動きをしたときは、ランナーの登録だけでなく App の鍵も失効させる
- コード・設定・状態プロトコルは変わらない

## 根拠

GitHub (2026-12-12 に確認)

- [Self-hosted runners reference](https://docs.github.com/en/actions/reference/runners/self-hosted-runners) — `--ephemeral`・自動更新・webhook・必要な権限
- [Secure use reference](https://docs.github.com/en/actions/reference/security/secure-use#hardening-for-self-hosted-runners) — 使い捨ての限界、JIT とハードウェアの使い回し
- [REST API: self-hosted runners](https://docs.github.com/en/rest/actions/self-hosted-runners#create-configuration-for-a-just-in-time-runner-for-an-organization)・[runner groups](https://docs.github.com/en/rest/actions/self-hosted-runner-groups)・[App の権限の一覧](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps)
- [Removing self-hosted runners](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/remove-runners) — 14 日・1 日・JIT の自動削除
- [Running scripts before or after a job](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/run-scripts) — 終了の hook の注意
- [Actions limits](https://docs.github.com/en/actions/reference/limits)・[REST API rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api)
- actions/runner v2.339.0: [`Runner.cs`](https://github.com/actions/runner/blob/v2.339.0/src/Runner.Listener/Runner.cs) (JIT config の展開・終了時の片付け)・[`run-helper.sh.template`](https://github.com/actions/runner/blob/v2.339.0/src/Misc/layoutroot/run-helper.sh.template) (終了コード)・[`JobExtension.cs`](https://github.com/actions/runner/blob/v2.339.0/src/Runner.Worker/JobExtension.cs) (残ったプロセスの片付け)
- [actions/scaleset](https://github.com/actions/scaleset)

Apple

- [`VZError.Code.virtualMachineLimitExceeded`](https://developer.apple.com/documentation/virtualization/vzerror/virtualmachinelimitexceeded)・[`com.apple.security.virtualization`](https://developer.apple.com/documentation/bundleresources/entitlements/com.apple.security.virtualization)
- [Developer Forums 845455](https://developer.apple.com/forums/thread/845455) — macOS の VM は 1 ホスト 2 つまでという Apple の技術者の回答と、使用許諾の引用

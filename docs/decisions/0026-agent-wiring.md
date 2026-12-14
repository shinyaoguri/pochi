# 0026. `pochi agent` は、マシン側の設定があるときに同期・補完・リコンサイルをつなぎ、合図を受けたら全部を読み直して写す

## 状態

採用 (2026-12-04)。設定の同期 ([0021](0021-config-sync-and-last-known-good.md))・API による補完 ([0022](0022-job-info-from-api.md))・
状態モデル ([0023](0023-state-server.md))・リコンサイル ([0024](0024-reconcile.md))・マシン側の設定 ([0025](0025-init-and-machine-settings.md)) が
それぞれ「つなぎ込みは別に行う」と残していた、`pochi agent` への配線を決める。経緯は #13・#11

テストは、一時ディレクトリ・httptest の GitHub・偽物のランナーと LaunchDaemon で行っている。
実機 (macOS・実際の organization) での確認は、この ADR を書いた時点では済んでおらず、#66 で確かめた (下の「実機で確かめたこと」)。

## 文脈

部品は揃っていて、つながっていなかった。つなぎ方の対応表は 0023 の「影響」と 0024 の「つなぎ方」にある。決まっていなかったのは次のとおり。

- マシン側の設定 (`machine.json`) が無いとき・壊れているとき・`--config-dir` と両方あるときに、どう動くか
- 秘密鍵を読めない・App が入っていない・GitHub に届かないときに、起動をどうするか (トークンの取得元 `machineTokens` は、作る時点で鍵と GitHub の両方が要る)
- 取り込んだ設定が別のマシンのものだったとき ([0025](0025-init-and-machine-settings.md) の `Machine.CheckConfig`) に、何を止めて、状態にどう出すか
- `runner.Manager` のトークンは organization 1 つ分なのに、設定の `runners[].scope` には別の organization を書けること
- 3 つの部品 (同期・リコンサイル・トークン) の様子を、1 つの `sync.status` にどうまとめるか
- 部品の合図はどれも「変わったかもしれない」の 1 種類で、まとめて届く。取りこぼしても状態が古いまま残らないようにするしかた

## 決定

実装は `cmd/pochi` の `agent.go` (入口)・`agent_wiring.go` (配線)・`agent_auth.go` (トークンの取得元)。部品のパッケージ (`internal/*`) は変えていない。

### マシン側の設定があるときだけつなぐ。`--config-dir` はそれより優先する

| 起動のしかた | 動き |
|---|---|
| `--config-dir <ディレクトリ>` を渡した | 手元のディレクトリを設定として読み、マシンの名前と `display/` に使う。**`machine.json` があっても読まず、GitHub とは同期せず、ランナーの構成にも触れない** |
| `machine.json` がある | 設定の同期・API の補完・リコンサイルをつなぐ |
| `machine.json` が無い (`machine.ErrNotInitialized`) | hook と負荷だけを配る (これまでの動き)。その旨を 1 行ログに出す |
| `machine.json` を読めない (壊れている・知らない版・権限)、または部品を作れない (設定の置き場を作れない など) | hook と負荷だけを配り、`sync.status` を `error` にする。理由はログに出す (同じ理由が続く間は 1 回だけ)。**30 秒ごとに読み直し、直ったら配線を 1 度だけ起こして同期を始める** (#148) |

- `--config-dir` を優先するのは、明示して渡すフラグで、開発と表示側の作業のための入口だから。LaunchDaemon の定義 (`pochi service install agent`) は引数を渡さないので、
  実機の常駐がこの経路に入ることは無い。両方を混ぜる (名前は手元から、構成は GitHub から) と、設定の正本が 2 つになる
- `machine.json` が無いときに終わらせないのは、`pochi init` の前でも、表示側の作業 (hook の受け口へ書いて表示を確かめる) に使えるようにするため
- `machine.json` を読めないときに終わらせないのは、終わっても launchd が起こし直し続けるだけで、表示側からは「つながらない」としか見えないため。
  動き続けて `error` を出したほうが、何が起きているかが伝わる
- 読めないときに読み直すのは、直した (`sudo pochi setup` をやり直した・権限を戻した) あとに、起こし直さなくても同期が始まるようにするため。
  間隔の 30 秒は、トークンの取得元を作り直す間隔 (下の節) に合わせた。読むのは手元のファイル 1 つで、GitHub への問い合わせは直るまで起きない。
  `machine.json` が無いとき (`pochi init` が後で起こし直す) と、`--config-dir` を渡したとき (開発用で、GitHub に接続しない) は読み直さない
- 別の端末に見せるための待ち受け (`machine.json` の `lan.port`) は、起動時にしか開かない。読み直して直ったときにポートが書かれていれば、
  起こし直すと有効になることを 1 行ログに出す

### 合図を受けたら全部を読み直して写す。周期ごとにも読み直す

配線は 1 つのゴルーチンが 5 つの合図 (設定の同期・API の補完・リコンサイル・状態モデル・トークンの取得元) を待ち、
届いたら `refresh` が**どの合図でも同じように**、部品のいまの値をすべて読み直して状態モデルへ写す。

| 読むもの | 写す先 |
|---|---|
| `configsync` の `Status()`・`Current()`、`reconcile` の `Status().State`、トークンの取得元の様子 | `SetSync`・`SetMachine` |
| `reconcile` の `Status().Runners` (`ObservedAt` がゼロ値の間は写さない) | `SetRunners` |
| `jobinfo` の `Jobs()` | `ApplyJobInfo` |
| `jobinfo` の `Runners()` (確かめた時刻がゼロ値の間は写さない) | `ApplyRunners` |

- 合図の中身を見ないので、合図がまとまっても、順序が入れ替わっても、写した結果は同じになる。読んでから写すまでは 1 つのロックで直列にし、古い値での上書きを防ぐ
- **hook の受け口を読む周期 (1 秒) でも `refresh` を呼ぶ。** 時刻だけが進む値がある:
  `sync.checkedAt` (304 のたびに進む) と、ランナーの一覧を確かめた時刻 (状態モデルは、10 分より古い一覧を使わなくなる — 0023)。
  どちらの部品も、時刻だけが進んだときにも合図を出す (`jobinfo` は #62 から)。周期ごとの読み直しは、合図を出さない値が混じったときと、
  合図を取りこぼしたときの保険
- 前に写した値と同じものは写さない (`SetSync`・`SetRunners`・`ApplyRunners` は呼ぶたびに合図を出すので、変わっていないのに SSE の購読者を起こさない)
- `display/` の置き場と、リコンサイルに渡す設定は、写さずに、要るたびに `configsync` の `Current()` から引く (リクエストごと・周期ごと)。古い値を持ち回らない
- `reconcile.Trigger()` は、設定の同期・API の補完・状態モデルの合図のたびに呼ぶ (0024 のとおり、選ばずにそのまま渡す)
- hook のイベントは、状態モデルへ反映したあとで `jobinfo` の `Observe` へ渡す (補完の結果は、状態モデルが覚えているジョブにだけ付けられる)
- ゴルーチンは、部品の `Run` が 3 つと、合図を待つものが 1 つ。どれも ctx の取り消しで戻り、`agentMain` はすべてを待ってから戻る

### トークンの取得元は、最初に要るときまで作らない

`machineTokens` は、秘密鍵を読み、App の JWT でインストール ID を引いてから取得元を返す。起動時に呼ぶと、鍵がまだ無い・ネットワークがまだ上がっていないだけで
起動に失敗する。そこで `ghauth.TokenSource` を満たす包み (`machineAuth`) を部品へ渡し、**`Token` が呼ばれたときに作る。**

- 作れなかったら誤りを返し、30 秒は作り直さずに同じ誤りを返す (設定の pull・API の補完・ランナーの登録が別々に呼ぶので、呼ばれるたびに GitHub へ問い合わせない)
- 作れたら、作り直すのは下の 2 つのときだけ (トークンの期限の管理は `ghauth.AppTokenSource` が持つ)
  - 取得元が `ghauth.ErrInstallationNotFound` を返した (インストール ID のインストールが無い = App を外したか、入れ直して ID が替わった):
    捨てて、**同じ呼び出しの中で 1 度だけ**作り直す (インストール ID を引き直す)。入っていなければ `ErrNotInstalled` になる。
    引き直しても無ければ、30 秒は作り直さない
  - 取得元が `ghauth.ErrUnauthorized` を返した (GitHub が App の JWT を受け付けない): 捨てて、30 秒ごとに作り直しを試みる
- API が 401 で断ったトークンは、期限を待たずに捨てさせる (`ghauth.RejectUnauthorized`。`configsync`・`jobinfo`・`runner` が応答を見て呼ぶ)。
  App を外す・入れ直すとトークンは期限より前に失効するので、捨てないと最長 55 分 (取り直しの時刻まで) 古いトークンを使い続ける。
  捨てたあとの取り直しが古いインストール ID で 404 になり、上の作り直しにつながる (#62)
- 失敗は 2 つに分ける

| 失敗 | 扱い |
|---|---|
| 秘密鍵を読めない (無い・権限が緩い・解釈できない)、GitHub が App の JWT を受け付けない (401 — `ghauth.ErrUnauthorized`。鍵が App のものでない・App ID の誤り・時計のずれ)、App が organization に入っていない (`ghauth.ErrNotInstalled`) | 待っても直らない。**`sync.status` を `error` にする** |
| それ以外 (GitHub に届かない・5xx など) | 待てば直るものとして扱う。`configsync` が「一時的な失敗」とする (0021) ので、`sync.status` は変わらず、`sync.checkedAt` が進まなくなる |

- 鍵の側の失敗かどうかは、作れなかったあとで鍵だけを読み直して見分ける (`machineTokens` の誤りからは、鍵と GitHub のどちらで止まったかが分からない)
- 失敗の理由はログに出す (同じ理由が続く間は 1 回だけ)。失敗のあとに直ったら、そのことも 1 行出す (ログだけを見る人に、壊れたままに見せない。#100)。誤りに入るのは鍵のパスと GitHub の応答の状態で、鍵の中身・JWT・トークンは入らない
- 鍵が置かれる (直る)・App が入れられる (入れ直される) と、次の機会 (30 秒以内) に作り直して先へ進む。エージェントを起こし直す必要は無い

### 別のマシンの設定は取り込まず、`error` にする

`configsync` が取り込む前に、`Machine.CheckConfig` (`id` と `github.app_id` がマシン側の設定と合うか) を通す (`configsync.Options.Accept`。#55)。
合わない設定は、書式の検査を通らない設定と同じに扱う: 保存せず、**直前の設定 (last-known-good) で動き続ける。**

| 項目 | 合わない設定が来たとき |
|---|---|
| リコンサイル | 直前の設定のまま。直前の設定が無ければ、設定なしで**何もしない** (いまあるランナーは、消しも足しもしない) |
| `machine`・`display/`・`sync.revision` | 直前の設定のもの。無ければマシン側の設定の ID・404・`null` |
| `sync.status` | `error` (`configsync` の `invalid`) |
| `sync.checkedAt` | `configsync` の値のまま進む (取りには行けている) |

設定リポジトリが、このマシンの設定に直る (`id`・`app_id` を直したコミットが入る) と、次の周期で取り込んで `ok` に戻る。

- 起動時に読む保存済みの last-known-good も `Accept` に通す。合わなければ使わず、設定なしで始める
- 「何もしない」にしたのは、別のマシンの構成を反映しないことと、いま動いているランナーを巻き込まないことの両方を満たすため。
  `runners: []` と同じ扱い (すべて外す) にはしない
- 初めは配線の側で、有効になったリビジョンを確かめて「無いもの」として扱っていた。その形では、別のマシンの設定が
  last-known-good を上書きしてしまい、直前の設定へ戻れなかった (#55)。確かめる場所を `configsync` の取り込みの前へ移した

### 設定の `scope` が別の organization を指す項目は反映せず、`error` にする

v1 は 1 台のマシンに 1 つの organization (`machine.json` の `org`)。App はその organization にだけ入っていて、`runner.Manager` のトークンもその 1 つ分。
一方 `pochi.yaml` の `runners[].scope` には、`org:<別の organization>` を書いても検査を通る。

- **マシン側の organization を指す項目だけをリコンサイルへ渡す** (名前の大文字と小文字は区別しない)。残りの項目は無いものとして扱う
- 除いた項目が 1 つでもある間、`sync.status` を `error` にし、どの項目か (`runners[1].scope (org:elsewhere)`) をログに出す
- `sync.revision`・`machine`・`display/` は、取り込んだリビジョンのまま (設定そのものは、このマシンのもの)
- リコンサイルは設定が替わったことをポインタで見分ける (0024) ので、項目を除いた設定はリビジョンにつき 1 度だけ作る

除かずに渡すと、リコンサイルは登録を試み、別の organization の登録トークンを取れずに失敗する。周期のたびに配布物の取得と展開が走り、
`error` になるのは失敗が 3 周期続いたあと (0024) になる。先に除けば、GitHub に問い合わせる前に分かり、反映できる分は揃い、
反映できない項目があることはすぐ `error` で伝わる。

### `sync.status` は、人が直すまで進まないものを先に見る

上から順に見て、最初に当てはまったものにする。

| 順 | 条件 | `sync.status` |
|---|---|---|
| 1 | 秘密鍵を読めない・App が organization に入っていない | `error` |
| 2 | `configsync` が `error` (設定が検査を通らない・設定リポジトリを読めない) | `error` |
| 3 | 取り込んだ設定が別のマシンのもの・別の organization を指す項目がある | `error` |
| 4 | `configsync` が `syncing` | `syncing` |
| 5 | どれでもない | リコンサイルの `State` (`ok` / `syncing` / `error`) |

2・4・5 は 0024 の「つなぎ方」のとおり。1 と 3 は、`configsync` からは見えない (1 は一時的な失敗に見え、3 は有効な設定に見える) ので、配線が足す。
3 を 4 より先に見るのは、使えない設定を抱えている間、新しいコミットを確かめるたびに `syncing` と行き来させないため。

### `machine.id` は、設定を取れる前からマシン側の設定の値を出す

マシン側の設定があれば、マシン ID は設定リポジトリを取れる前から分かる。`machine.id` と `machine.displayName` にその ID を入れ、
設定を取り込めたら `pochi.yaml` の `id`・`display_name` に替える (`id` は `CheckConfig` を通っているので、同じ値)。
`machine.json` が無いとき (と `--config-dir` も無いとき) は、これまでどおり空文字列。

### `runners[]` は、マシンに実際にあるランナーを並べる

`SetRunners` には、リコンサイルが読んだ実際のランナー (`Status().Runners`。設定の項目の順・その中は連番の順・これから消すものは最後) を渡す。
設定から決まるのは「いくつ置くか」までで、名前 (`<id>-<連番>`) は登録するまで決まらないため (0023 の「影響」)。

- リコンサイルが 1 度も読めていない間 (`ObservedAt` がゼロ値。有効な設定がまだ無い間も読まない) は渡さない。
  その間は、hook と API で見えたランナーを名前の順に出す (状態モデルの既定)。空の一覧を渡すと、hook で見えているランナーまで消えてしまう
- 登録の途中のランナー・これから消すランナーも、マシンにあれば並ぶ

### ジョブを実行中かどうか (`Activity`)

0024 の規則のとおり。

1. snapshot の `runners[].status` が `busy` なら `busy`
2. そうでなく、`jobinfo.Tracker.Runners` の確かめた時刻が **2 分以内**なら `idle`
3. それ以外 (1 度も確かめられていない・2 分より古い) は `unknown`

2 分は、ランナーの一覧を確かめる間隔 (60 秒 — 0022) の 2 回ぶん。状態モデルが表示に使う長さ (10 分) より短くしたのは、こちらが動いているランナーを止める根拠になるため。
一覧を読めない間 (403・404 のあとは 5 分おき) は `unknown` になり、LaunchDaemon が登録されたランナーの削除と作り直しは進まない (0024 の「影響」のとおり)。

### 実物の境界

| `reconcile.Options` | 渡すもの |
|---|---|
| `Runners` | `&runner.Manager{Layout, Tokens: <上の包み>, Cmd: runner.ExecCommander{}}` |
| `Services` | `&reconcile.SudoServices{Manager: &service.Manager{…}, Pochi: os.Executable()}` |

`Pochi` は `os.Executable()` の値をそのまま使う。`pochi init` と `pochi service install agent` が sudoers に書くパスも同じ決め方 (0025) で、
LaunchDaemon の定義が起こすバイナリもそのパスなので、文字どおり一致する。

last-known-good の置き場は `<データの根>/config` (`/var/pochi/config` — 0021)、秘密鍵は `<秘密の置き場>/app-private-key.pem` (0015)。

### テスト

配線は `agentMain` に渡す `agentDeps` で、外部を差し替えられる: 置き場 (`service.Layout`)・GitHub API のベース URL・時計・状態モデルの既定・
リコンサイルの `Runners` と `Services`。`agentDeps` の置き場がゼロ値のときは、マシン側の設定を読まない (テストが実機の `/var/pochi` を読まないようにするため。
実機の入口 `runAgent` は `service.DefaultLayout()` を渡す)。

通しのテストは、4 つの部品がそれぞれのゴルーチンで待つので、手で進める時計ではなく、**実時間の 200 倍で進む時計**を全部の部品に渡している
(60 秒の周期が 0.3 秒で回る)。送った snapshot は、これまでどおり `internal/protocol/schematest` でスキーマに照らす。

## 検討した案

- **`machine.json` が無ければ起動に失敗させる**: 実機では正しい (`pochi init` が先) が、開発と表示側の作業の入口が無くなる
- **起動時に `machineTokens` を呼び、失敗したら終わる (launchd に起こし直させる)**: 鍵が無い間、表示側には何も届かない。起こし直しのたびに受け口を先頭から読み直すことにもなる
- **トークンを取れない失敗が続いたら、回数で `error` にする** (リコンサイルと同じ考え): ネットワークが落ちているだけの間、`configsync` は `error` にしない (0021) のに、
  配線だけが `error` にすることになる。「待てば直るものは `error` にしない」を揃えた
- **別の organization を指す項目があったら、設定全体を使わない**: 1 つの書き間違いで、反映できる項目まで止まる
- **別の organization ごとにトークンの取得元を作り、scope で振り分ける** (0024 の「つなぎ方」が挙げていた包み): App は 1 つの organization にだけ入れる前提
  ([0010](0010-org-runners-only-in-v1.md)・0025) なので、振り分けても取得元を作れない。複数の organization に対応するときに入れる
- **合図ごとに、対応する値だけを写す**: 写す処理が合図の数だけ分かれ、合図がまとまったときの抜けを 1 つずつ考えることになる。全部を読み直しても、読むのはメモリの中の値だけで軽い

## 実機で確かめたこと

#66 の実機確認 (v0.2.1・Apple シリコンの Mac・本番の organization) で、次を確かめた。

- `_pochi` として LaunchDaemon から起こされたエージェントが、`/var/pochi/machine.json`・秘密鍵・`/var/pochi/config` を読み書きできる (`sync.status` が `ok`)
- 実際の GitHub (App の JWT → インストール ID → インストールトークン) で、設定の pull・ランナーの一覧・workflow jobs が通る
- `os.Executable()` の値が sudoers に書かれたパスと一致し、`sudo -n` が通る (count を増やしたときに LaunchDaemon を登録できた)
- 設定リポジトリへのマージだけで、count の増減・labels の変更が反映される (#11 の完了条件)
- `pochi.yaml` の `id` をこのマシンと違う値にすると、取り込まずに `error` にし、直前の設定 (`revision`) のまま動き続ける。戻すと次の同期で `ok` に戻る
- 起動直後 (ネットワークがまだ上がっていない) に失敗したあと、30 秒おきの作り直しで復帰する (`no such host` のあと、ログインなしで `ok`)
- 実際の GitHub で App を外すと、取り直しが 404 (`ErrInstallationNotFound`) になり `error` になる (#62 の前提)。
  入れ直すと、エージェントを起こし直さずに `ok` に戻る

## 後続へ持ち越すこと

- ~~別のマシンの設定を取り込んだときに、last-known-good へ戻れない~~ → #55 で `configsync.Options.Accept` を足して解いた (上の節)
- ~~App を入れ直すとインストール ID が変わるが、作ったトークンの取得元は古い ID を持ち続ける。401 (鍵が App のものでない) を `error` にできていない~~
  → #62 で `ghauth` の誤りに種類 (`ErrInstallationNotFound`・`ErrUnauthorized`) を付け、401 で断られたトークンを捨てさせて解いた (「トークンの取得元」の節)
- 設定に無い organization のランナーが置き場に残っているとき (手で `pochi runner add` した等)、リコンサイルは「設定に無い」として消そうとする。
  登録解除のトークンを取れずに失敗し続ける (`error`) はずだが、確かめていない。v1 の前提 (1 台に 1 つの organization) の外
- ~~`pochi validate` は、`scope` がマシン側の organization と合うかを見ていない~~ → #62 で `pochi validate --org` を足し、
  雛形の CI がリポジトリの owner (v1 では organization) を渡すようにした ([config-repo.md](../design/config-repo.md#pochi-validate))

## 影響

- `pochi init` を済ませたマシンでは、`pochi agent` が設定リポジトリを取り込み、設定どおりにランナーを登録・削除し、ジョブ名・URL・結果を補う。
  `recent[].conclusion` が入り、`success`・`failure`・`cancelled` が出るようになる (0023 の「影響」の 1 つ目・2 つ目が解ける)
- **sudoers の規則が置かれていないマシンでは、ランナーの数や形を変える設定を取り込むと `sync.status` が `error` になる** (0024 の「影響」のとおり)
- `pochi init` の前に `pochi agent` を動かすと、これまでどおり hook と負荷だけを配る。`machine.json` が置かれても、動いているエージェントは読み直さない
  (起こし直す。`pochi init` は、エージェントの LaunchDaemon を `machine.json` のあとで登録する)
- `machine.json` が壊れている・読めない (または部品を作れない) まま起動したエージェントは、`error` を出しながら 30 秒ごとに読み直し、直れば起こし直さずに同期を始める (#148)。
  読み直すゴルーチンは、配線を起こすと終わる。別の端末に見せる待ち受けだけは、起こし直すまで開かない
- `--config-dir` を付けたエージェントは、`pochi init` 済みのマシンでも GitHub に触れない
- 秘密鍵が無い・GitHub が鍵を受け付けない・App が入っていない間は `error`、GitHub に届かないだけの間は直前の状態のまま (1 度も取れていなければ `syncing`) で、どちらも落ちずに動き続ける
- 設定リポジトリに別の organization を指す項目を書くと、その項目は反映されず、直すまで `error` が続く
- エージェントは 1 秒ごとに、部品の値 (メモリの中) を読み直す。GitHub への問い合わせは増えない

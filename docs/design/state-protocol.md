# 状態プロトコル

監視側 (エージェント) が表示側 (renderer) へ状態を届ける形式です。監視側と表示側の境界で ([ADR-0012](../decisions/0012-split-monitor-and-display.md))、renderer (標準のもの、ユーザーが作り替えたもの、将来の別端末) にとって唯一の入口になるので、バージョンを付けて互換性を保ちます ([ADR-0008](../decisions/0008-replaceable-renderer.md))。

v1 として確定しています。実装は `internal/protocol` (型)・`internal/state` (状態の組み立て)・`internal/server` (配信) で、決めた根拠は [ADR-0023](../decisions/0023-state-server.md) にあります。
メッセージの形の正本は JSON Schema ([`schema/v1/snapshot.schema.json`](../../schema/v1/snapshot.schema.json)) で、この文書はその説明です。

## 接続

すべて普通の HTTP で、`127.0.0.1:27624` で待ち受けます (`pochi agent --listen` で、この Mac の中のほかのアドレスに変えられます)。
[別の端末に見せる](#別の端末からの閲覧)ときは、これとは別の待ち受けを開きます。

| パス | 内容 |
|---|---|
| `GET /v1/state` | 現在の `snapshot` を 1 回返す (JSON) |
| `GET /v1/events` | Server-Sent Events。接続直後に `snapshot` を 1 回送り、以降は変化があるたびに `snapshot` を送る |
| `GET /v1/display/...` | 設定リポジトリの `display/` 配下のファイル (エージェントは中身を解釈せずに配る。書式は [character-pack.md](character-pack.md)) |
| `GET /v1/agent/activity?runner=<名前>` | ランナーがジョブを実行中かのエージェントの判定 (下記)。renderer は使わない |
| `GET /v1/agent/stats?from=<時刻>&to=<時刻>` | ジョブの処理件数・実行時間・稼働率の期間ごとの集計 (`pochi stats` と標準 renderer の `stats` レイヤーが使う。[ADR-0052](../decisions/0052-job-stats.md))。この Mac の中の待ち受けだけで答え、別の端末向けの待ち受けでは `404`。形は `internal/jobstats` の `Summary` が正本 |
| `GET /v1/peers/events` | この Mac と、閲覧のトークンを共有する仲間の Mac の状態を 1 本で送る SSE (ローカル表示が仲間を並べるのに読む)。形は[別の端末からの閲覧](#別の端末からの閲覧)の表と同じで、**仲間の `snapshot` は[要約](#この-mac-の中に出す仲間の要約)したもの**。仲間がいなければこの Mac だけ ([ADR-0065](../decisions/0065-display-app-peers.md)) |
| `GET /peers/<マシン ID>/v1/display/<パス>` | 仲間の `display/` の中継。別の端末向けの待ち受けのものと同じ |

この Mac で `http://127.0.0.1:27624/` を開くと `/local/peers.html` に移ります。
`/local/` の下で配るのは Go に埋め込んだ renderer だけです。LAN 公開は不要です（#382）。
読み取り専用で、受け付けるメソッドは `GET`・`HEAD` (と CORS の preflight の `OPTIONS`) だけです。

- 差分は送らない。1 台分なら十分に小さく、取りこぼしても次の `snapshot` で必ず正しい状態に戻る
- `snapshot` は中身が変わったときだけ送る。負荷の値は 2 秒ごとに変わるので、何も起きていなくても 2 秒に 1 回ほど届く
- 一方向の配信なので WebSocket ではなく SSE を使う。ブラウザの `EventSource` が切断時に自動で再接続する
- 何も送らないまま 15 秒が過ぎたら、SSE のコメント行 (`: keep-alive`) を送る。`EventSource` は読み捨てる
- エージェントが終わるときは、SSE の接続を閉じる。renderer は、つながらない間も落ちずに `offline` を描き続ける
- 読むのが遅いクライアントは、ほかのクライアントへの配信を止めない。溜まった分は送らず、読めるようになったときの最新の `snapshot` だけを送る。
  書き込みが 10 秒詰まったままの接続は、エージェントの側から切る。SSE の接続は同時に 32 本まで

### ランナーの判定 (`/v1/agent/activity`)

`sudo pochi setup` が、LaunchDaemon の定義が変わったランナーを入れ直す前に読みます (入れ直すと実行中のジョブが止まるため。[ADR-0039](../decisions/0039-setup-as-single-entry.md))。
表示のための `snapshot` ではなく、設定の同期がランナーを外すときと同じ判定 ([ADR-0024](../decisions/0024-reconcile.md) の「ジョブを実行中かどうか」) を返します。
`snapshot` の `runners[].status` は、終了の hook の直後に GitHub が返した `busy` を表示のために隠し、接続を確かめていない枠を `unknown` にするなど、
見せ方のための値なので ([ランナーの status の決め方](#ランナーの-status-の決め方))、止めてよいかの根拠にはなりません (#248・#251)。

```json
{"runners":[{"name":"mac-mini-1-1","activity":"busy"},{"name":"mac-mini-1-2","activity":"idle"}]}
```

- `runner` は繰り返せる (64 個まで・1 つ 64 文字まで。外れたら `400`)。並べた順に返す
- `activity` は `busy` (実行中)・`idle` (実行していないと確かめた)・`unknown` (まだ確かめられていない。マシン側の設定が無い動かし方も)
- この Mac の中の待ち受けだけで答え、[別の端末向けの待ち受け](#別の端末からの閲覧)では `404`。判定を知らない古いエージェントも `404` を返す
- 状態プロトコル (`snapshot`) の一部ではないので、JSON Schema は持たない。形は `internal/server` の `ActivityResponse` が正本

### `display/` の配信

`GET /v1/display/<パス>` は、いま反映している設定リポジトリのリビジョン (`sync.revision`) の `display/<パス>` を返します。renderer は `sync.revision` が変わったら読み直します。

- 配るのは `display/` の下の通常のファイルだけ。次のものはどれも 404 にする
  - `display/` の外 (`..` を含むパス。正規化すれば中に収まるものも受け付けない)
  - ディレクトリ (一覧は出さない)
  - シンボリックリンク (リンク先が `display/` の中でも配らない。設定リポジトリの検査が弾くので、ふつうは置かれていない — [config-repo.md](config-repo.md#pochi-validate))
  - `.` で始まる名前のファイルと、`.` で始まる名前のディレクトリの下
  - 設定をまだ取れていないとき・取り込んだ設定が別のマシンのものだったとき・そのリビジョンに `display/` が無いとき
- `Content-Type` は拡張子から決める (`.json` は `application/json`、`.png` は `image/png`)
- `Cache-Control: no-cache` と `Last-Modified` を返す。毎回確かめ直させ、変わっていなければ 304 で済ませる
- 中身は宣言 (JSON と画像) だけのはずなので ([character-pack.md](character-pack.md#表現を広げたいとき))、HTML が置かれていてもスクリプトを動かさせない
  (`Content-Security-Policy: sandbox` と `X-Content-Type-Options: nosniff`)

### 誰が読めるか

状態には「誰が・どのリポジトリで・何を動かしているか」が載るので、同じ Mac で開いたほかのサイトから読ませません。次の 3 つで絞ります。

- **待ち受けるアドレス**: 既定は `127.0.0.1` だけ。この Mac の外からは届かない
- **`Host` ヘッダー**: 自分のアドレス宛て (`127.0.0.1:<port>`・`localhost:<port>`・`[::1]:<port>`) でないリクエストは 403 にする。
  別の名前をこのサーバーへ向けさせる攻撃 (DNS rebinding) は、向けさせられたページから見ると同じオリジンになり、CORS では防げないため。
  ほかの名前で読ませたいときは `pochi agent --allow-host <名前>` で足す
- **`Origin` ヘッダー (CORS)**: 許可したオリジンにだけ `Access-Control-Allow-Origin: <そのオリジン>` を返す。`*` は返さない。
  許可していないオリジンを名乗るリクエストは 403 にする

同一オリジンからの読み取りを許可します。ローカル画面の入口は `http://127.0.0.1:27624/` です。
ほかに読ませるオリジンは `pochi agent --allow-origin <オリジン>` で足します (繰り返し指定できる。例: 開発サーバーの `http://localhost:5173`)。

- `Origin` を送らないクライアント (`curl`、ブラウザのアドレスバーに直接打ったとき) は、オリジンの許可が無くても読める。
  この Mac の中のプロセスは、もともと同じ情報をほかの手段でも見られるので、ここでは絞らない
- `file://` で開いたページは `Origin: null` を名乗る。`--allow-origin null` で許可できるが、`null` はどのサイトの sandbox の iframe からでも名乗れるので、
  開発のときだけにする
- renderer が `display/` の画像を Canvas に描いて読み出すなら、`<img crossorigin="anonymous">` で読む (CORS のヘッダーが付く)。
  `crossorigin` を付けない `<img>` は `Origin` を送らないので、どのページからでも画像を表示はできる (中身は読めない)

上の 3 つは、この Mac の中への配信の話です。この待ち受けには認証が無いので、`--listen` にこの Mac の外から届くアドレスを渡すと、起動を断ります。

### この Mac の中に出す仲間の要約

この Mac の中の待ち受けには認証が無く、この Mac にログインできる人・ジョブ (`_pochirunner`) も読めます。
そこで仲間の `snapshot` は、次の項目だけを残した要約にして出します ([ADR-0065](../decisions/0065-display-app-peers.md))。この Mac の `snapshot` は `/v1/events` と同じものです。

| 残す | 落とす (要約での値) |
|---|---|
| `machine`・`state`・`runners[].name`・`runners[].status`・`host`・`sync`・`runnerList` | `runners[].job` (`null`)・`runners[].scope` (`""`)・`recent` (`[]`)・`doctor` (`null`)・`agent` (`null`) |

- 要約も `snapshot` として正しい形です (`job` が `null` の `busy` と、空の `recent`)。renderer はジョブのカードと、ジョブの名前を差し込む台詞を出しません
- 残す項目は許すものを並べた形で決めます。仲間が新しい版で項目を足しても、要約に足すまでは出ません。`state` は、この版の知らない値もそのまま通します
- [#29](https://github.com/shinyaoguri/pochi/issues/29) のキャラクター同士の連携 (`ctx.peers`) も、ローカル表示ではこの要約を元にします

### 別の端末からの閲覧

既定では見せません。`sudo pochi lan on` で見せることにすると ([手順](../guide/lan-view.md)・[ADR-0033](../decisions/0033-lan-view.md))、
エージェントは別の待ち受け (既定は `:27625`) を開き、同じ `/v1/` のパスに、標準 renderer の静的ファイルを足して配ります。

| パス | 認証 | 内容 |
|---|---|---|
| `GET /login` | 要らない | トークンを渡すページ。リンクは `http://<この Mac>:27625/login#<トークン>` |
| `POST /login` | 要らない | `{"token": "<トークン>"}` (`Content-Type: application/json`) を受け取り、合っていれば `204` と Cookie を返す。違えば `401` |
| `GET /v1/...` | Cookie | 上の表と同じ |
| `GET /v1/peers` | Cookie | 仲間 (閲覧のトークンを共有する pochi) の名簿。`{"peers": [{"id": "<マシン ID>", "url": "http://<アドレス>:<ポート>/", "connected": true}]}`。`connected` は、この Mac がいまその仲間を読めているか。仲間の名簿を持たない (マシン ID が分からない) ときは `404` ([ADR-0064](../decisions/0064-lan-peers.md)) |
| `GET /v1/peers/events` | Cookie | 一覧のページが読む SSE (仲間の `snapshot` は要約しない)。`event: peers` で並べるマシン (`{"machines": [{"id": "<マシン ID>", "self": true}]}`。この Mac を含めてマシン ID の順) を、`event: peer` で 1 台の状態 (`{"id", "self", "connected", "snapshot"}`。`snapshot` は `/v1/events` と同じ形で、1 度も読めていなければ `null`) を送る。最初に全部、以降は変わったものだけ。名簿を持たなければこの Mac だけ。ブラウザの 32 本で数える |
| `POST /v1/room/treat` | Cookie | 部屋におやつをあげる。`204`。部屋の誰かがあげてから 60 秒たっていなければ `429` と `Retry-After`。この Mac の中の待ち受けには無い ([ADR-0071](../decisions/0071-room-activities.md)) |
| `GET /peers/<マシン ID>/v1/display/<パス>` | Cookie | 名簿の仲間の `display/` の中継 (条件付き GET のヘッダーだけを渡す)。名簿に無い仲間は `404`、仲間が答えなければ `502`。ヘッダーは `/v1/display/` と同じ |
| `GET /`・そのほか | Cookie | 標準 renderer。`/` (と `?agent=` の無い `/index.html`) は一覧のページ `/peers.html` へ送る。認証が無ければ、`/` と `/peers.html` は `/login` へ送る |

- 認証が無い・切れた・トークンが作り直されたときは `401` を返す。`EventSource` は再接続をやめるので、renderer は `/v1/state` を確かめ、`401` なら `/login` へ移る。
  開いたままの SSE は、トークンが作り直されると、次に送るとき (長くて 15 秒後) に切れる
- `Host` は、接続が届いた IP アドレスか、この Mac の名前 (`<名前>.local`・ホスト名) だけを受ける
- `Origin` は同じオリジンだけを受け、CORS のヘッダーは返さない。`--allow-origin` と `--allow-host` は、こちらには効かない
- SSE の上限 (32 本) は、この Mac の中への配信とは別に数える
- 仲間の pochi は、`/v1/events` を読むときにヘッダー `Pochi-Peer-Id` (マシン ID) と `Pochi-Peer-Port` (待ち受けのポート) で名乗る。
  受けた側は接続元のアドレスとそのポートへつなぎ返し、同じトークンで入れて `machine.id` が合ったときだけ仲間にする。名乗った SSE は、ブラウザの 32 本とは別の 16 本で数える
- ランナーやジョブを操作する入口は無い。書き込めるのはおやつの時刻だけで、`POST /login` は Cookie を渡すだけ
- 平文の HTTP なので、同じネットワークで通信を見られる相手には、状態も Cookie も読まれうる

## メッセージ

SSE の `event: snapshot`、`data:` に次の JSON を 1 行で載せます (`GET /v1/state` の本文も同じ形)。

```json
{
  "type": "snapshot",
  "v": 1,
  "machine": {
    "id": "mac-mini-1",
    "displayName": "ぽち 1 号"
  },
  "state": "working",
  "runners": [
    {
      "name": "mac-mini-1-1",
      "scope": "org:mylab",
      "status": "busy",
      "job": {
        "repo": "mylab/paper",
        "workflow": "build",
        "job": "latex",
        "actor": "alice",
        "event": "pull_request",
        "ref": "feat/login",
        "startedAt": "2026-12-02T12:34:56Z",
        "url": "https://github.com/mylab/paper/actions/runs/1/job/2"
      }
    },
    { "name": "mac-mini-1-2", "scope": "org:mylab", "status": "idle", "job": null }
  ],
  "recent": [
    {
      "repo": "mylab/paper",
      "workflow": "build",
      "actor": "dependabot[bot]",
      "event": "push",
      "ref": "main",
      "conclusion": "success",
      "finishedAt": "2026-12-02T12:30:00Z",
      "concludedAt": "2026-12-02T12:30:08Z"
    }
  ],
  "host": {
    "cpu": 0.82, "mem": 0.61, "memTotalBytes": 17179869184, "thermal": "nominal",
    "swap": { "usedBytes": 1610612736, "inBytesPerSec": 0, "outBytesPerSec": 4194304 },
    "work": { "availBytes": 85899345920, "totalBytes": 494384795648 }
  },
  "sync": { "status": "ok", "revision": "9b8e7d6", "checkedAt": "2026-12-02T12:35:00Z" },
  "doctor": { "warnings": ["filevault", "firewall"] },
  "agent": {
    "version": "0.3.0",
    "startedAt": "2026-12-02T09:00:00Z",
    "update": {
      "mode": "pinned",
      "target": "0.3.0",
      "status": "idle",
      "last": { "target": "0.3.0", "outcome": "applied", "reason": null, "at": "2026-12-02T08:59:40Z" }
    }
  },
  "runnerList": { "checkedAt": "2026-12-02T12:34:40Z" }
}
```

省略できると明記したものを除き、どのキーも省きません。値が無いことは `null` で表し、`null` になりうるのは下に「`null`」と書いたものだけです。
配列 (`runners`・`recent`) は、中身が無いとき空の配列になります。時刻は RFC 3339 (UTC) です。

- `machine.id`・`machine.displayName` は `pochi.yaml` の `id`・`display_name` (`display_name` を省いた設定では `id` と同じ)。
  設定をまだ取れていない間は、どちらもマシン側の設定 (`pochi init` が書く) のマシン ID。それも無ければ、どちらも空文字列 ([ADR-0026](../decisions/0026-agent-wiring.md))
- `state` はマシン全体の状態で、[状態の語彙](#状態の語彙)のいずれか。ランナーが複数あるときの決め方は[マシン全体の state の決め方](#マシン全体の-state-の決め方)
- `runners[]` は、設定に従ってこのマシンに置かれたランナーを、設定の項目の順 (その中は連番の順) に並べたもの。これから消すランナーは最後に並ぶ。
  ランナーの置き場をまだ読めていない間 (設定を取れていない間も) は、job hooks と API で見えたランナーを名前の順に並べる
  - `runners[].scope` は登録先 (`org:<org>`)。設定に無いランナーでは空文字列
  - `runners[].status` はランナー 1 つずつの状態で、`idle` / `busy` / `offline` / `unknown` ([ランナーの status の決め方](#ランナーの-status-の決め方))。
    `unknown` は v1 にあとから足した値で、古いエージェントは出さない
  - `runners[].job` は実行中のジョブ。`busy` でないとき `null`。`busy` でも、job hooks が届かず API で busy と分かっただけのときは `null`
- `recent[]` は最近終わったジョブで、新しい順に 10 件まで
- `runners[].job` の `job` (ジョブ名)・`url` と `recent[]` の `conclusion` は、API の補完で埋まる ([ADR-0022](../decisions/0022-job-info-from-api.md))。
  値が無い間は `null` になる。renderer は `null` でも、ほかの項目 (リポジトリ・ワークフロー・誰のジョブか) で描き続ける
  - `job`・`url`: ジョブを受け取ってから数秒は `null`。補完できないジョブでは、最後まで `null` のまま
  - `conclusion`: job hooks からは結果が分からないので、終わってから数秒は `null`。補完できないジョブと、
    終わってから 5 分待っても結果が出なかったジョブでは、`null` のまま残る ([結果が分かるまで](#結果が分かるまで))
  - `concludedAt`: エージェントが結果を知って `recent` に載せた時刻 (`conclusion` が埋まった時刻)。`conclusion` が `null` の間は `null`。
    結果の訂正では変わらない。一瞬の状態を出し始める時刻と同じで、renderer はここからカードに結果を見せる ([結果が分かるまで](#結果が分かるまで))。
    v1 にあとから足したので、古いエージェントの `snapshot` には無い
  - 補完できないのは、GitHub App をインストールしていないリポジトリのジョブ ([ADR-0010](../decisions/0010-org-runners-only-in-v1.md))。
    App をあとから入れても、最長 1 時間は `null` のまま
  - `job` は API のジョブ名で、matrix のジョブでは `test (macos, 1.27)` のように組み合わせを含む
  - `conclusion` は API の値のまま (`success`・`failure`・`cancelled`・`skipped`・`timed_out`・`neutral`・`action_required`)。
    GitHub が値を足すことがあるので、renderer は知らない値を結果不明 (`null`) と同じに描く
- `queue` は研究室で待つ候補の依頼者を、同じ人からの複数件も含め 1 ジョブにつき 1 文字列で並べる。
  依頼者不明は空文字、確認済みの 0 件は空配列、未確認と旧版はキーなし。
  未割り当ての依頼者名は同じ研究室で共有される。リポジトリ名、ジョブ名、URL はこの一覧に入れない。
  [ADR-0370](../decisions/0370-lab.md) の対象範囲と制約を参照。
- `room.machines` は、研究室にこれまでいちばん多く集まった Mac の数 (自分を含む 1〜16)。仲間の値と大きいほうに揃え、仲間が減っても小さくならない。
  研究室の家具を増やすのに使う。覚えない動かし方と旧版ではキーなしで、renderer は 1 とみなす ([ADR-0071](../decisions/0071-room-activities.md))
- `room.treatAt` は、部屋の誰かが最後におやつをあげた時刻。仲間と新しいほうに揃える。まだ無ければキーなし
- `runners[].job` と `recent[]` の `actor`・`event`・`ref` は、誰が・何をきっかけに・どのブランチで起こしたジョブかを表す ([誰のジョブか](#誰のジョブか))。
  hook が値を取れなかったときは空文字列
- `host.cpu`・`host.mem` は 0〜1、`host.thermal` は macOS の `ProcessInfo.ThermalState` に合わせて `nominal` / `fair` / `serious` / `critical`
- `host.memTotalBytes` は物理メモリの総量 (バイト、正の整数)。総量が分からないときは省略する。使用中のバイト数は `host.mem * host.memTotalBytes` で求める
- `host.swap` はスワップ、`host.work` はジョブの作業先の空き ([ADR-0051](../decisions/0051-swap-and-work-volume.md))。どちらも省略できる。
  省略は「未確認」で、0 や余裕があるという意味ではない。renderer はキーが無ければその部分を出さない
  - `swap.usedBytes` はスワップの使用量、`swap.inBytesPerSec`・`swap.outBytesPerSec` は直前の計測からスワップへ読み込んだ・書き出した 1 秒あたりの平均 (バイト、0 以上の整数)。
    2 回目の計測から入る。OS を起こし直して累積が減った周期は省く
  - `work.availBytes` は root 以外が書けるバイト数 (`df` の Available)、`work.totalBytes` はそのボリュームの大きさ。
    作業先 (`/var/pochi/jobs` と `/var/pochi/runners`) が別々のボリュームにあれば、空きの少ない方の値
  - 取得の失敗はキーごとに数え、3 回 (6 秒) 続いたらそのキーだけを省く (`host` は `null` にしない)。それまでは直前の値を保つ
- `host` は値が無いとき `null` になる。renderer は `null` を 0 として描かず、負荷の表示を出さない
  - エージェントの起動直後: CPU の使用率は 2 回の計測の差なので、最初の計測から次の計測 (2 秒後) までは値が無い
  - 取得に失敗し続けているとき: 失敗した周期は直前の値を保ち、3 回 (6 秒) 続いたら `null` にする。取れるようになったら、起動直後と同じく 2 回目の計測から値が戻る
  - 負荷の取得に対応していない OS で動かしているとき (開発用。pochi の対象は macOS だけ)
  - `host` が `null` でなければ、`cpu`・`mem`・`thermal` は 3 つとも入っている
- `sync.status` は `ok` / `syncing` / `error` ([config-repo.md](config-repo.md#取得と反映))。設定を 1 度も取れていない間は `syncing`。
  設定の取得だけでなく、ランナーの構成を揃えている途中 (`syncing`)・揃えられずにいる (`error`) ことも映す ([ADR-0024](../decisions/0024-reconcile.md))。
  `error` になるのは、設定が検査を通らない・設定リポジトリを読めない・設定が別のマシンのもの・別の organization を指す項目がある・
  秘密鍵を読めない・App が organization に入っていない・構成を揃えられない、のどれか。GitHub に届かないだけでは `error` にせず、`checkedAt` が進まなくなる
  ([ADR-0026](../decisions/0026-agent-wiring.md))
- `sync.revision` は、いま有効な設定のコミット。renderer は中身を解釈せず、変わったことだけを見る (`display/` を読み直すきっかけ)。有効な設定がまだ無ければ `null`
  (取り込んだ設定が別のマシンのもので、使っていないときも)
- `sync.checkedAt` は、設定リポジトリの先頭を最後に確かめられた時刻。まだ確かめられていなければ `null`
- `doctor` は、設定の抜けの検査 ([`pochi doctor`](../guide/doctor.md)) の結果 ([ADR-0032](../decisions/0032-doctor.md#結果は警告の-id-だけを状態プロトコルに載せる))。エージェントが起動時と 1 日 1 回調べる
  - `doctor.warnings` は警告になった項目の id。件数はこの長さ。id は ADR-0032 の表の安定した名前で、項目は増えることがある (renderer は知らない id も 1 件と数える)
  - まだ調べていない間 (起動から最長 15 秒ほど) と、調べない動かし方 (`--config-dir`・`pochi init` の前・macOS 以外) では `null`。renderer は何も出さない
  - 調べられなかった項目は載せない。だから空の配列は「警告が無い」で、「すべて問題なし」とは限らない
  - 説明・パス・直し方は載せない。知りたい人がその Mac で `sudo pochi doctor` を打つ
  - `state` には影響しない
- `agent` は、この snapshot を配っているエージェントのプロセス。`version` は pochi の版 (`pochi --version` と同じで、先頭の v は付けない。
  版の分からないビルドは `0.0.0`)、`startedAt` はプロセスが動き始めた時刻。`pochi install` が、起こし直したあとに目的の版が動き始めたかを
  確かめるのに使う ([ADR-0028](../decisions/0028-distribution-and-uninstall.md))。renderer は使わなくてよい。エージェントは必ず埋め、`null` になるのはエージェントの外で組み立てた snapshot (テストの fixture など) だけ。v1 にあとから足したので、古いエージェントの snapshot には無い
- `agent.update` は、設定リポジトリの `update.version` による pochi 本体の更新の様子 ([ADR-0045](../decisions/0045-managed-update.md)・[設定リポジトリで更新する](../guide/update.md))。
  renderer は使わなくてよい。マシン側の設定が無い・`--config-dir`・macOS 以外など、更新を扱わない動かし方では `null`。v1 にあとから足したので、古いエージェントの snapshot には無い。`null` でなければ、下のキーはどれも省かない
  - `mode` は `manual` (`update` が無いか `manual`) / `pinned` (`vX.Y.Z`) / `latest`
  - `target` は適用する版 (先頭の v は付けない)。手動のときと、`latest` で最新の版をまだ調べられていないときは `null`
  - `status` はエージェントがいま更新をどう扱っているか: `idle` (することが無い: 手動・適用する版が動いている・最新がいまより古い) /
    `waiting` (ジョブを実行中のランナーが空くのか、やり直しの待ち時間が過ぎるのを待っている) / `applying` (要求した・更新ジョブが動いている) /
    `held` (この版では自動で要求しない: やり直さない失敗・適用したあと手で前の版に戻した・手元のビルド) / `unknown` (適用する版か前の結果がまだ分からない)
  - `last` は更新ジョブの最後の結果 (まだ 1 度も更新していなければ `null`)。`target` は要求された版、`outcome` は `running` / `applied` / `deferred` / `failed`、
    `reason` は `deferred`・`failed` の種類 (ADR-0045 の表。それ以外は `null`。種類は増えることがある)、`at` は終わった時刻 (`running` の間は始まった時刻)。
    エラーの文言は載せない (知りたい人がその Mac で `pochi update status` を打つ)
- `runnerList` は、organization のランナーの一覧を GitHub API で読んでいる様子 ([ADR-0022](../decisions/0022-job-info-from-api.md))。設定リポジトリの同期 (`sync`) とは別に数える。
  マシン側の設定が無く、API でランナーを見ない動かし方では `null`。v1 にあとから足したので、古いエージェントの snapshot には無い
  - `runnerList.checkedAt` は、一覧を最後に読めた時刻。まだ 1 度も読めていなければ `null`。読めない間は進まない
  - renderer は、`unknown` の枠があるとき、ここからの経過時間で「GitHub を n 分確認できていない」ことを示せる

### 誰のジョブか

`runners[].job` と `recent[]` には、ジョブを起こした人ときっかけを載せます。

| フィールド | 出どころ | 例 |
|---|---|---|
| `actor` | `GITHUB_TRIGGERING_ACTOR` (無ければ `GITHUB_ACTOR`) | `"alice"`・`"dependabot[bot]"` |
| `event` | `GITHUB_EVENT_NAME` | `"push"`・`"pull_request"`・`"workflow_dispatch"`・`"schedule"` |
| `ref` | PR のときは `GITHUB_HEAD_REF`、無ければ `GITHUB_REF_NAME` | `"feat/login"` |

- どれも job hooks の環境変数だけで取れ、API の補完を待たない ([ADR-0007](../decisions/0007-job-status-from-runner-hooks.md))
- `actor` は GitHub のログイン名のまま出す

次のものは入れません。

- アバター画像: renderer が GitHub から画像を読むことになり、[ADR-0008](../decisions/0008-replaceable-renderer.md) の「renderer が使ってよいのは状態プロトコルと `display/` のファイルだけ」という契約を広げる必要がある。まず名前だけで始める
- ログイン名から表示名への読み替え: 欲しくなったら設定リポジトリに足す
- ステップ単位の進捗: [ADR-0007](../decisions/0007-job-status-from-runner-hooks.md) のとおり出さない

### ランナーの status の決め方

ランナー 1 つの `status` は、job hooks と、GitHub API で見たランナーの online / busy から決めます。上から順に、最初に当てはまるものです。

1. job hooks で開始を受け取り、終了をまだ受け取っていない → `busy` (`job` が入る)
2. API が busy と言っている → `busy` (`job` は `null`)。ただし、そのランナーの最後の hook から 60 秒が過ぎるまでは、API の busy を使わない
3. API が未接続と言っている、または一覧から消えて (GitHub の側で登録が消えて) 10 分たった → `offline`
   (後者は、エージェントが作り直すまでの間。[ADR-0035](../decisions/0035-recreate-runners-missing-from-github.md))
4. API が接続していると言っている → `idle` (2 で busy を使わなかったときも)
5. それ以外 → `unknown`。初回の一覧の取得より前・一覧を読めないまま 10 分が過ぎた・一覧に載っていない (登録した直後) のどれか。
   マシン側の設定が無く API でランナーを見ない動かし方では、確かめようが無いので `idle` (`unknown` を足す前と同じ)

API の状態は、organization のランナーの一覧を 60 秒ごとに読んだもの ([ADR-0022](../decisions/0022-job-info-from-api.md))。
`offline` は、切れてから映るまでに最長 1 分ほど遅れる。一覧を読めないまま 10 分が過ぎたら、古い状態 (`offline` も) は使わず「まだ確かめていない」(`unknown`) に戻す。
`unknown` は、確かめた空き (`idle`) にも、未接続 (`offline`) にも数えない。マシン全体の `state` が `offline` になるのは、すべての枠が `offline` のときだけ。

hook はジョブの前後にその場で走るので、API より早く正確です。API の busy は遅れて変わる (終わった直後はまだ busy、受け取った直後はまだ idle) ので、
hook が届いた直後は hook だけを信じます。60 秒が過ぎても食い違っていれば、hook を取りこぼしたとみなして API に合わせます。

- 接続していて busy でないのに、実行中のジョブを覚えている → 終了の hook を取りこぼした。ジョブを片付けて `recent` へ移す (`conclusion` は補完されるまで `null`)
- 未接続と言われても、実行中のジョブは片付けない (接続が切れただけで、手元では走り続けていることがある)。`status` は `busy` のまま

同じランナーで、終了を受け取らないまま次の開始を受け取ったときは、前のジョブをその時刻に終わったものとして `recent` へ移します (ランナーは 1 度に 1 つのジョブしか動かさない)。

OS の起動より前に始まったジョブは、終了を受け取っていなくても、起動時刻に終わったものとして `recent` へ移します (`conclusion` は補完されるまで `null`)。
電源断や OS の再起動でジョブが途中で終わると、終了の hook が残らないためです。エージェントだけを起こし直したときや通信が切れたときは、
起動時刻が変わらないので、続いているジョブは終わらせません ([ADR-0023](../decisions/0023-state-server.md))。

## 状態の語彙

状態は pochi 本体が定義し、renderer はそれぞれに見た目を割り当てます。
ここでの状態はマシン全体の `state` の値で、ランナー 1 つずつの `runners[].status` とは別のものです。
割り当てが無い状態は、近い状態 (括弧内) にフォールバックさせることを推奨します。

| 状態 | 意味 |
|---|---|
| `idle` | ジョブ待ち |
| `picking_up` | ジョブを受け取った直後 (`working`) |
| `working` | ジョブ実行中 |
| `success` | ジョブが成功した直後 (`idle`) |
| `failure` | ジョブが失敗した直後 (`idle`) |
| `cancelled` | ジョブがキャンセルされた直後 (`failure`) |
| `offline` | すべてのランナーが GitHub に接続していない (`idle`) |
| `syncing` | 設定を反映中 (`idle`) |
| `error` | 設定の反映に失敗、last-known-good で動作中 (`offline`) |

### マシン全体の state の決め方

1 台にランナーが複数あっても、キャラクターは 1 体なので、`state` は次の規則で 1 つに決めます。

**続く状態**は、次の順で最初に当てはまるものにします。

1. `working` — `status` が `busy` のランナーが 1 つ以上ある
2. `error` — `sync.status` が `error`
3. `syncing` — `sync.status` が `syncing`
4. `offline` — ランナーが 1 つ以上あり、すべての `status` が `offline`
5. `idle` — それ以外 (ランナーが 1 つも無いときも含む)

一部のランナーだけが未接続のときは `state` を `offline` にせず、そのランナーの `runners[].status` が `offline` になるだけです。

**一瞬の状態**は、起きてから数秒だけ、続く状態より優先して出します。重なったら、あとから始まったほうを出します (それが先に終わり、前のものがまだ続いていれば、前のものへ戻ります)。

| 状態 | いつから | いつまで |
|---|---|---|
| `picking_up` | 開始の hook が走った時刻 | 5 秒後。そのジョブが先に終われば、そこまで |
| `success`・`failure`・`cancelled` | 結果が分かった時刻 (API の補完が届いたとき) | 5 秒後 |

結果 (`recent[].conclusion`) と一瞬の状態の対応は次のとおりです。

| `conclusion` | 一瞬の状態 |
|---|---|
| `success` | `success` |
| `failure`・`timed_out` | `failure` |
| `cancelled` | `cancelled` |
| `skipped`・`neutral`・`action_required`・知らない値 | 出さない (成功でも失敗でもない) |

- 例: 2 つ走っていて 1 つが成功した → 結果が分かってから 5 秒 `success` を出し、`working` に戻る
- 時間で終わる変化も、`snapshot` として配る (renderer が自分で秒数を数える必要は無い)
- エージェントが hook を読むのは 1 秒ごとで、hook の時刻は秒単位なので、`picking_up` が見えている長さは 3〜5 秒になる

### 結果が分かるまで

job hooks は「ジョブのステップがすべて終わった」ことは教えてくれますが、成功か失敗かは教えてくれません ([ADR-0007](../decisions/0007-job-status-from-runner-hooks.md))。
結果は API で補うので、終了から結果までに間が空きます (補完が最初に問い合わせるのは、終了の hook の 2 秒後 — [ADR-0022](../decisions/0022-job-info-from-api.md))。
その間と、補えなかったときの見せ方は次のとおりです。

- 終了の hook を受け取ったら、すぐにランナーを `idle` にし、ジョブを `recent` へ移す。`conclusion` は `null`
- 結果を待っている間、`state` は続く状態のまま (ほかのジョブが走っていれば `working`、無ければ `idle`)。分からない結果を先取りして `success` を出すことはしない
- 終了から **30 秒以内**に結果が分かったら、`recent[].conclusion` と `recent[].concludedAt` を埋め、一瞬の状態を 5 秒出す
- 30 秒を過ぎてから分かった結果は、`recent[].conclusion` には載せるが、一瞬の状態としては出さない (もう「直後」ではないため)。
  補完は 5 分まで結果を待つので、遅れて `recent` だけが埋まることがある。
  エージェントを起こし直して古いイベントを読み直したときも、同じ理由で出ない
- 最後まで分からなければ、`conclusion` は `null` のまま残る。renderer は `null` を成功とも失敗とも描かない
- renderer は、終わったジョブのカードを、結果を待つ間は終了から 5 秒、結果は `concludedAt` から 5 秒出す。
  `concludedAt` が終了から 30 秒を過ぎていれば出さない (一瞬の状態と同じ判定)。つなぎ直して受け取った過去の結果は、`concludedAt` から 5 秒を過ぎていれば出し直さない。
  `concludedAt` の無い古いエージェントの `snapshot` では、結果があっても終了から 5 秒だけ出す

## 互換性

- フィールドの追加は同じバージョンのまま行う。renderer は知らないフィールドを無視する (JSON Schema も、知らないキーを誤りにしない)
- v1 を確定させたあとに足したフィールド (`doctor`・`agent`・`agent.update`・`host.memTotalBytes`・`recent[].concludedAt`・`runnerList` など) は、JSON Schema の `required` に入れない。足す前のエージェントの `snapshot` も v1 のままだから。
  renderer はキーが無いときも描画を続ける。`host.memTotalBytes` が無いときはメモリを使用率で示す
  - `host.swap`・`host.work` ([ADR-0051](../decisions/0051-swap-and-work-volume.md)) もあとから足した。中のキー (`usedBytes` など) は、`swap`・`work` があれば必ず入る
- 語彙 (`state`・`status`・`thermal`) に値を足すのも同じバージョンのまま行う (`runners[].status` の `unknown` はあとから足した) (`conclusion` は GitHub の値のままなので、もともと閉じていない)。renderer は知らない値で落ちないようにする (知らない `state` は `idle` として描くことを推奨)
- フィールドの削除・意味の変更をするときは、パスを `/v2/` に上げ、しばらく `/v1/` も配信し続ける

### JSON Schema と例

監視側と表示側は言語が違うので、契約のずれを JSON Schema で防ぎます。どちらの側のものでもないので、リポジトリの直下に置きます ([ADR-0014](../decisions/0014-repository-layout.md))。

| 場所 | 中身 |
|---|---|
| [`schema/v1/snapshot.schema.json`](../../schema/v1/snapshot.schema.json) | `snapshot` の JSON Schema (draft 2020-12) |
| [`schema/v1/examples/`](../../schema/v1/examples/) | スキーマに合う `snapshot` の例。表示側のテストの fixture に使う |

- 監視側は、送るメッセージがスキーマに合うこと・例を Go の型で読み書きしても変わらないことを `go test` で確かめる
- 監視側は依存を持たないので、検証にはテスト用の小さな検証器 (`internal/protocol/schematest`) を使う。対応するキーワードは
  `internal/protocol/schematest` の先頭に並べたものだけで、
  **スキーマにそれ以外のキーワードを書くとテストが落ちる**。語彙を足すときは、検証器にも足す
- 表示側は、好きな検証器でスキーマを使ってよい (上の部分集合は、どの検証器でも同じ意味になる)

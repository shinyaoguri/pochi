# 状態プロトコル

監視側 (エージェント) が表示側 (renderer) へ状態を届ける形式です。監視側と表示側の境界で ([ADR-0012](../decisions/0012-split-monitor-and-display.md))、renderer (標準のもの、ユーザーが作り替えたもの、将来の別端末) にとって唯一の入口になるので、バージョンを付けて互換性を保ちます ([ADR-0008](../decisions/0008-replaceable-renderer.md))。
この文書は叩き台で、M3 の実装で v1 として確定させます。

## 接続

すべて普通の HTTP で、既定は `127.0.0.1:<port>` だけで待ち受けます。

| パス | 内容 |
|---|---|
| `GET /v1/state` | 現在の `snapshot` を 1 回返す (JSON) |
| `GET /v1/events` | Server-Sent Events。接続直後に `snapshot` を 1 回送り、以降は変化があるたびに `snapshot` を送る |
| `GET /v1/display/...` | 設定リポジトリの `display/` 配下のファイル (エージェントは中身を解釈せずに配る。書式は [character-pack.md](character-pack.md)) |

renderer は表示側が同梱するので、エージェントは配りません ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。

- 差分は送らない。1 台分なら十分に小さく、取りこぼしても次の `snapshot` で必ず正しい状態に戻る
- 負荷の値は 2 秒ごとに更新する
- 一方向の配信なので WebSocket ではなく SSE を使う。ブラウザの `EventSource` が切断時に自動で再接続する
- renderer は、つながらない間も落ちずに `offline` を描き続ける
- `GET /v1/display/...` は、いま反映している設定リポジトリのリビジョン (`sync.revision`) のファイルを返す。`display/` の外は配らない (`..` を含むパスは弾く)。renderer は `sync.revision` が変わったら読み直す
- 表示側は別のオリジンから読むので、CORS のヘッダーを返す。許可するオリジンは既定で表示アプリのものだけにし、`*` にはしない (同じ Mac で開いたほかのサイトから状態を読ませないため)。具体的なオリジンは M4 で表示アプリの殻を決めるときに決める
- 別端末からの閲覧 (Backlog) では、待ち受けを LAN に広げ、読み取り専用のトークンを必須にする。操作の入口は作らない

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
      "finishedAt": "2026-12-02T12:30:00Z"
    }
  ],
  "host": { "cpu": 0.82, "mem": 0.61, "thermal": "nominal" },
  "sync": { "status": "ok", "revision": "9b8e7d6", "checkedAt": "2026-12-02T12:35:00Z" }
}
```

- `state` はマシン全体の状態で、[状態の語彙](#状態の語彙)のいずれか。ランナーが複数あるときの決め方は[マシン全体の state の決め方](#マシン全体の-state-の決め方)
- `runners[].status` はランナー 1 つずつの状態で、`idle` / `busy` / `offline`
- `runners[].status` の `offline` は、organization のランナーの一覧 (60 秒ごと) から分かるので、切れてから映るまでに最長 1 分ほど遅れる
- `runners[].job` の `job`・`url` と `recent[]` の `conclusion` は、API の補完で埋まる ([ADR-0022](../decisions/0022-job-info-from-api.md))。
  値が無い間は `null` になる (キーは省かない)。renderer は `null` でも、ほかの項目 (リポジトリ・ワークフロー・誰のジョブか) で描き続ける
  - `job`・`url`: ジョブを受け取ってから数秒は `null`。補完できないジョブでは、最後まで `null` のまま
  - `conclusion`: 補完できないジョブと、終わってから 5 分待っても結果が出なかったジョブでは `null`
  - 補完できないのは、GitHub App をインストールしていないリポジトリのジョブ ([ADR-0010](../decisions/0010-org-runners-only-in-v1.md))。
    App をあとから入れても、最長 1 時間は `null` のまま
  - `job` は API のジョブ名で、matrix のジョブでは `test (macos, 1.27)` のように組み合わせを含む
  - `conclusion` は API の値のまま (`success`・`failure`・`cancelled`・`skipped`・`timed_out` など)
- `runners[].job` と `recent[]` の `actor`・`event`・`ref` は、誰が・何をきっかけに・どのブランチで起こしたジョブかを表す ([誰のジョブか](#誰のジョブか))
- `host.cpu`・`host.mem` は 0〜1、`host.thermal` は macOS の `ProcessInfo.ThermalState` に合わせて `nominal` / `fair` / `serious` / `critical`
- `host` は値が無いとき `null` になる (キーは省かない)。renderer は `null` を 0 として描かず、負荷の表示を出さない
  - エージェントの起動直後: CPU の使用率は 2 回の計測の差なので、最初の計測から次の計測 (2 秒後) までは値が無い
  - 取得に失敗し続けているとき: 失敗した周期は直前の値を保ち、3 回 (6 秒) 続いたら `null` にする。取れるようになったら、起動直後と同じく 2 回目の計測から値が戻る
  - 負荷の取得に対応していない OS で動かしているとき (開発用。pochi の対象は macOS だけ)
  - `host` が `null` でなければ、`cpu`・`mem`・`thermal` は 3 つとも入っている
- `sync.status` は `ok` / `syncing` / `error`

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

1 台にランナーが複数あっても、キャラクターは 1 体なので、`state` は次の規則で 1 つに決めます (叩き台で、M3 の実装で確定させます)。

- **続く状態**は、次の順で最初に当てはまるものにする:
  `working` (busy のランナーが 1 つ以上) → `error` → `syncing` → `offline` (すべてのランナーが未接続) → `idle`
- **一瞬の状態** (`picking_up`・`success`・`failure`・`cancelled`) は、起きてから数秒だけ、続く状態より優先して出す。重なったら新しい方を出す
  - 例: 2 つ走っていて 1 つが成功した → 数秒 `success` を出してから `working` に戻る

一部のランナーだけが未接続のときは `state` を `offline` にせず、そのランナーの `runners[].status` が `offline` になるだけです。

## 互換性

- フィールドの追加は同じバージョンのまま行う。renderer は知らないフィールドを無視する
- フィールドの削除・意味の変更をするときは、パスを `/v2/` に上げ、しばらく `/v1/` も配信し続ける
- `snapshot` の JSON Schema をリポジトリに置き、監視側の出力のテストと renderer のテストの両方で使う。監視側と表示側は言語が違うので、契約のずれをこれで防ぐ。v1 を確定させるとき (#15) に置く。表示側の作業を先に始めるときは、その時点で先に置く

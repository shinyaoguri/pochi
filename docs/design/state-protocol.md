# 状態プロトコル

エージェントが描画側 (renderer) へ状態を届ける形式です。renderer (標準のもの、ユーザーが作り替えたもの、将来の別端末) にとって唯一の入口になるので、バージョンを付けて互換性を保ちます ([ADR-0008](../decisions/0008-replaceable-renderer.md))。
この文書は叩き台で、M3 の実装で v1 として確定させます。

## 接続

すべて普通の HTTP で、既定は `127.0.0.1:<port>` だけで待ち受けます。

| パス | 内容 |
|---|---|
| `GET /v1/state` | 現在の `snapshot` を 1 回返す (JSON) |
| `GET /v1/events` | Server-Sent Events。接続直後に `snapshot` を 1 回送り、以降は変化があるたびに `snapshot` を送る |
| `GET /v1/characters/<name>/...` | キャラクターパックの素材 (エージェントは中身を解釈せずに配る) |
| `GET /renderer/` | 標準 renderer のバンドル |

- 差分は送らない。1 台分なら十分に小さく、取りこぼしても次の `snapshot` で必ず正しい状態に戻る
- 負荷の値は 2 秒ごとに更新する
- 一方向の配信なので WebSocket ではなく SSE を使う。ブラウザの `EventSource` が切断時に自動で再接続する
- renderer は、つながらない間も落ちずに `offline` を描き続ける
- 別端末からの閲覧 (Backlog) では、待ち受けを LAN に広げ、読み取り専用のトークンを必須にする。操作の入口は作らない

## メッセージ

SSE の `event: snapshot`、`data:` に次の JSON を 1 行で載せます (`GET /v1/state` の本文も同じ形)。

```json
{
  "type": "snapshot",
  "v": 1,
  "machine": {
    "id": "mac-mini-1",
    "displayName": "ぽち 1 号",
    "character": "shiba",
    "characterRevision": "3f2a1c0"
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
        "startedAt": "2026-12-02T12:34:56Z",
        "url": "https://github.com/mylab/paper/actions/runs/1/job/2"
      }
    },
    { "name": "mac-mini-1-2", "scope": "org:mylab", "status": "idle", "job": null }
  ],
  "recent": [
    { "repo": "mylab/paper", "workflow": "build", "conclusion": "success", "finishedAt": "2026-12-02T12:30:00Z" }
  ],
  "host": { "cpu": 0.82, "mem": 0.61, "thermal": "nominal" },
  "sync": { "status": "ok", "revision": "9b8e7d6", "checkedAt": "2026-12-02T12:35:00Z" }
}
```

- `state` はマシン全体の状態で、[状態の語彙](#状態の語彙)のいずれか
- `runners[].status` は `idle` / `busy` / `offline`
- `runners[].job` の `job`・`url` は API の補完が済むまで `null` のことがある
- `host.cpu`・`host.mem` は 0〜1、`host.thermal` は macOS の `ProcessInfo.ThermalState` に合わせて `nominal` / `fair` / `serious` / `critical`
- `sync.status` は `ok` / `syncing` / `error`

## 状態の語彙

状態は pochi 本体が定義し、renderer はそれぞれに見た目を割り当てます。
割り当てが無い状態は、近い状態 (括弧内) にフォールバックさせることを推奨します。

| 状態 | 意味 |
|---|---|
| `idle` | ジョブ待ち |
| `picking_up` | ジョブを受け取った直後 (`working`) |
| `working` | ジョブ実行中 |
| `success` | ジョブが成功した直後 (`idle`) |
| `failure` | ジョブが失敗した直後 (`idle`) |
| `cancelled` | ジョブがキャンセルされた直後 (`failure`) |
| `offline` | ランナーが GitHub に接続していない (`idle`) |
| `syncing` | 設定を反映中 (`idle`) |
| `error` | 設定の反映に失敗、last-known-good で動作中 (`offline`) |

## 互換性

- フィールドの追加は同じバージョンのまま行う。renderer は知らないフィールドを無視する
- フィールドの削除・意味の変更をするときは、パスを `/v2/` に上げ、しばらく `/v1/` も配信し続ける

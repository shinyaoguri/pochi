# 状態プロトコル

エージェントが描画側へ状態を届ける形式です。描画側 (ローカルの全画面表示、将来の別端末、ユーザーが作る描画) にとって唯一の入口になるので、バージョンを付けて互換性を保ちます。
この文書は叩き台で、M3 の実装で v1 として確定させます。

## 接続

- `ws://127.0.0.1:<port>/v1/state` (既定は localhost だけで待ち受ける)
- 接続直後に `snapshot` を 1 回送り、以降は変化があるたびに `snapshot` を送る (差分は送らない。1 台分なら十分に小さい)
- 負荷の値は 2 秒ごとに更新する
- キャラクターパックの素材は `http://127.0.0.1:<port>/v1/characters/<name>/...` で配る
- 別端末からの閲覧 (Backlog) では、待ち受けを LAN に広げ、読み取り専用のトークンを必須にする。操作の入口は作らない

## メッセージ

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
        "step": "Run make",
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

- `state` はマシン全体の状態で、[キャラクターパックの状態の語彙](character-pack.md#状態の語彙)と同じ値を取る
- `runners[].status` は `idle` / `busy` / `offline`
- `host.cpu`・`host.mem` は 0〜1、`host.thermal` は macOS の `ProcessInfo.ThermalState` に合わせて `nominal` / `fair` / `serious` / `critical`
- `sync.status` は `ok` / `syncing` / `error`

## 互換性

- フィールドの追加は同じバージョンのまま行う。描画側は知らないフィールドを無視する
- フィールドの削除・意味の変更をするときは、パスを `/v2/` に上げ、しばらく `/v1/` も配信し続ける

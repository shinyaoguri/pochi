# 設定リポジトリ

Mac 1 台につき 1 つの GitHub リポジトリ (private を想定) を、そのマシンの設定の正本にします。ほかの Mac とは共有しません。
方針は [ADR-0003](../decisions/0003-gitops-config-repository.md) と [ADR-0011](../decisions/0011-independent-machines.md) を参照してください。
この文書のスキーマは叩き台で、M2 の実装で確定させます。

## 構成

```
pochi-config/
├── pochi.yaml              # このマシンの設定 (監視側が読む)
└── display/                # 表示側のファイル (監視側は解釈せずに配る)
    ├── display.json        # どのキャラクターを使うか (character-pack.md)
    └── characters/
        ├── shiba/          # キャラクターパック (character-pack.md)
        │   ├── character.json
        │   └── *.png
        └── neko/
```

`pochi.yaml` は監視側の設定、`display/` は表示側のファイルです。監視側は `display/` の中身を解釈しません ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。

設定リポジトリは template リポジトリ (`pochi-config-template`) から作れるようにします。
`pochi validate` をその CI で動かし、壊れた設定をマージ前に止めます。

## `pochi.yaml`

設定はリポジトリ直下の `pochi.yaml` 1 つにまとめます。

```yaml
version: 1
id: mac-mini-1                 # マシン ID (organization の中で重ならないようにする)
display_name: ぽち 1 号
sync:
  interval: 60s                # 設定を取りに行く間隔
github:
  app_id: 123456               # このマシンの GitHub App の ID (秘密鍵はマシン側にだけ置く)
runners:
  - scope: org:mylab           # org 単位
    group: lab-default         # runner group (省略時は Default)
    count: 2                   # このマシンで並列に動かす数
    labels: [macos, arm64, gpu]
```

- `scope` は `org:<org>` だけ。v1 の `pochi validate` はそれ以外を弾く ([ADR-0010](../decisions/0010-org-runners-only-in-v1.md))
- `id` はマシン ID で、ランナー名と GitHub App の名前に使う。App の名前は `pochi-<org>-<id>` を既定にする ([ADR-0015](../decisions/0015-app-manifest-flow.md))
- ランナー名は `<id>-<連番>` を既定にする (例: `mac-mini-1-1`)
- 書かれていないランナーは、pochi が作ったものに限って削除する (手で登録したランナーには触れない)

## 取得と反映

1. `sync.interval` ごとに、main の最新コミットを GitHub API の conditional request (ETag) で確かめる。変わっていなければ 304 で終わる
2. 変わっていたら、そのコミットの tarball を 1 回だけ取得する。ファイルごとに取らないので、途中でコミットが入っても別々のリビジョンが混ざらない
3. 取得したリビジョン丸ごとを検証し、通ったら一括で差し替える。通らなければ last-known-good のまま動き続け、`sync.status` を `error` にする
4. ランナーの構成を揃える
   - 足りないランナーを登録し、書かれていないランナーを削除する
   - scope・group・labels が変わったランナーは、その場で変更せず、idle になるのを待って削除・再登録する (作り直す)
   - ジョブを実行中のランナーは止めない。反映はジョブが終わってから行う

どの手順も、途中で失敗しても次の周期で同じ手順をやり直せば収束するようにします。

`display/` 配下は、検証で秘密情報の検査だけをかけ、エージェントが解釈せずにそのまま配ります (`GET /v1/display/...` — [state-protocol.md](state-protocol.md#接続))。
書式は表示側が定めます ([character-pack.md](character-pack.md))。

## 秘密情報の扱い

- トークンや秘密鍵は設定リポジトリに**書かない**。マシン側の `_pochi` ユーザーだけが読める場所に置く ([ADR-0004](../decisions/0004-github-app-authentication.md)・[ADR-0015](../decisions/0015-app-key-storage-and-token-source.md))
- `pochi validate` は、秘密情報らしき文字列 (トークンの接頭辞や PEM ブロック) を見つけたら失敗にする

# キャラクターパック

キャラクターの見た目と動きは、ユーザーが自由に差し替えられる「キャラクターパック」で定義します。
パックは設定リポジトリの `display/characters/<name>/` に置き、監視側 (エージェント) がそのマシンの表示側へ配ります ([config-repo.md](config-repo.md))。

この書式は**標準 renderer の書式**です ([ADR-0008](../decisions/0008-replaceable-renderer.md))。監視側はパックの中身を解釈せず、`display/` のファイルとして配るだけです ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。
別の renderer を作るときは、この書式に従っても、独自の書式を使ってもかまいません。
この文書の仕様は叩き台で、M5 の実装で v1 として確定させます。

## どのキャラクターを使うか

そのマシンでどのキャラクターを使うかは、設定リポジトリの `display/display.json` で決めます。

```json
{
  "version": 1,
  "character": "shiba"
}
```

- `character` は `display/characters/` 配下のパックの名前
- 標準 renderer は `GET /v1/display/display.json` を読み、snapshot の `sync.revision` が変わったら読み直す ([状態プロトコルの接続](state-protocol.md#接続))
- `display/` が無い・読めない・指すパックが無いときは、表示側に同梱した標準キャラクターで描く

## 表現を広げたいとき

パックは `character.json` とスプライトシートによる宣言だけにします。宣言なので、設定リポジトリ経由で配っても安全です。
これで足りない表現 (Lottie / Spine などのアニメーション形式、スクリプトによる動き) が欲しくなったら、パックの書式を広げるのではなく、**renderer ごと作り替えます**。

## 状態の語彙

状態は pochi 本体が定義します ([状態プロトコルの状態の語彙](state-protocol.md#状態の語彙))。
パックはそれぞれにアニメーションを割り当てるだけで、割り当てが無い状態は、語彙の表にある近い状態へフォールバックします。

## `character.json` の例

```json
{
  "version": 1,
  "name": "shiba",
  "displayName": "柴犬のぽち",
  "size": { "width": 128, "height": 128 },
  "animations": {
    "idle":    { "sheet": "idle.png",    "frames": 8, "fps": 6 },
    "working": { "sheet": "working.png", "frames": 12, "fps": 12,
                 "speedBy": { "metric": "cpu", "range": [0.5, 2.0] } },
    "success": { "sheet": "success.png", "frames": 10, "fps": 12, "loop": false },
    "failure": { "sheet": "failure.png", "frames": 10, "fps": 8,  "loop": false }
  },
  "overlays": [
    { "sheet": "sweat.png", "frames": 4, "fps": 8, "when": { "metric": "cpu", "above": 0.8 } },
    { "sheet": "heavy.png", "frames": 1,           "when": { "metric": "mem", "above": 0.9 } }
  ],
  "lines": {
    "working": "{actor} さんの {repo} をビルド中だワン"
  }
}
```

- スプライトシートは横一列にフレームを並べた PNG
- `speedBy` で、負荷に応じて再生速度を変える
- `overlays` は条件を満たす間だけ重ねて表示する。条件は式ではなく `{ "metric": ..., "above": ... }` の構造で書き、`metric` に使えるのは `cpu`・`mem`・`jobs` (実行中のジョブ数) だけにする
- `lines` は吹き出しに出す文言のテンプレートで、任意 ([ジョブの見せ方](#ジョブの見せ方))

## ジョブの見せ方

誰の・どんなジョブを作業しているかを、キャラクターの吹き出しで見せます。
この節は叩き台で、M4 (標準 renderer) と M5 (キャラクターパック) の実装で確定させます。

### キャラクターは常に 1 体

1 台のマシンにランナーがいくつあっても、キャラクターは 1 体のままです。
ランナーの数だけ増やしたり、分身させたりはしません。

### 吹き出し (カード)

実行中のジョブ 1 つにつき、吹き出し (カード) を 1 枚出します。カードには次を載せます。

- 誰の (`actor`)
- 何を (`repo` / `workflow`)
- きっかけ (`event`)
- 経過時間

出し方は次のとおりです。

- 同時に出すのは 3 枚まで。超えた分は「ほか n 件」にまとめる
- 実行中のジョブの数を示すバッジは、今のまま残す
- 終わったジョブのカードは、結果 (成功・失敗) を数秒見せてから消す

表示に使うフィールドは、状態プロトコルの `snapshot` から来ます ([状態プロトコルのメッセージ](state-protocol.md#メッセージ))。

### 口調 (`lines`)

キャラクターごとの口調は、`character.json` の `lines` に文言のテンプレートとして書けます。`lines` は任意です。

```json
{
  "lines": {
    "working": "{actor} さんの {repo} をビルド中だワン"
  }
}
```

- 使える差し込みは `{actor}`・`{repo}`・`{workflow}`・`{count}` だけ
- 式は書けない。文言は文字列として描き、HTML として解釈しない。これで、宣言だけというパックの方針 ([表現を広げたいとき](#表現を広げたいとき)) を保つ
- `lines` が無いパックでは、標準 renderer の既定の文言を使う

### 「仕事してる感」

「仕事してる感」は、カードの経過時間と、CPU 負荷に応じた動き (`speedBy`・`overlays`) で出します。

荷物を抱えるなど、1 体のままでの別の見せ方は、必要になったら書式に足します。

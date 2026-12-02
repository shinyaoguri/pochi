# キャラクターパック

キャラクターの見た目と動きは、ユーザーが自由に差し替えられる「キャラクターパック」で定義します。
パックは設定リポジトリの `characters/<name>/` に置き、エージェントが各マシンへ配ります ([config-repo.md](config-repo.md))。

この書式は**標準 renderer の書式**です ([ADR-0008](../decisions/0008-replaceable-renderer.md))。エージェントはパックの中身を解釈せず、ファイルとして配るだけです。
別の renderer を作るときは、この書式に従っても、独自の書式を使ってもかまいません。
この文書の仕様は叩き台で、M5 の実装で v1 として確定させます。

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
  ]
}
```

- スプライトシートは横一列にフレームを並べた PNG
- `speedBy` で、負荷に応じて再生速度を変える
- `overlays` は条件を満たす間だけ重ねて表示する。条件は式ではなく `{ "metric": ..., "above": ... }` の構造で書き、`metric` に使えるのは `cpu`・`mem`・`jobs` (実行中のジョブ数) だけにする

## 複数のジョブの見せ方

1 台のマシンに複数のランナーがあると、1 体のキャラクターが複数のジョブを同時に抱えます。
v1 では、キャラクターは 1 体のまま、実行中のジョブの数をバッジで出します。
どのジョブが成功・失敗したかは、画面の端にジョブごとの小さなカードで出します。

荷物を抱える・分身するなどの見せ方は、必要になったら書式に足します。

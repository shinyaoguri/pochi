# キャラクターパック

キャラクターの見た目と動きは、ユーザーが自由に差し替えられる「キャラクターパック」で定義します。
パックは設定リポジトリの `characters/<name>/` に置き、エージェントが各マシンへ配ります ([config-repo.md](config-repo.md))。
この文書の仕様は叩き台で、M5 の実装で v1 として確定させます。

## 段階

| レベル | 内容 | 時期 |
|---|---|---|
| 1 | `character.json` とスプライトシートによる宣言的な定義 | M4〜M5 |
| 2 | Lottie / Spine などのアニメーション形式に対応する | Backlog |
| 3 | 状態のイベントを受け取るユーザー作成の JS を sandbox 化した iframe で動かす | 必要になったら検討 |

レベル 1・2 は宣言だけなので、設定リポジトリ経由で配っても安全です。
レベル 3 はリポジトリに書ける人がマシン上でコードを動かせることを意味するので、入れるときは sandbox が前提です。

## 状態の語彙

状態は pochi 本体が定義し、パックはそれぞれに見た目を割り当てるだけにします。
割り当てが無い状態は、近い状態 (括弧内) にフォールバックします。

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
    { "sheet": "sweat.png", "frames": 4, "fps": 8, "when": "cpu > 0.8" },
    { "sheet": "heavy.png", "frames": 1, "when": "mem > 0.9" }
  ],
  "multiJob": {
    "mode": "carry",
    "max": 4,
    "item": { "sheet": "box.png", "frames": 1 }
  }
}
```

- スプライトシートは横一列にフレームを並べた PNG
- `speedBy` で、負荷に応じて再生速度を変える
- `overlays` は条件を満たす間だけ重ねて表示する。条件式に使えるのは状態プロトコルの値 (`cpu`・`mem`・`thermal`・`jobs`) だけにする

## 複数のジョブの見せ方

1 台のマシンに複数のランナーがあると、1 体のキャラクターが複数のジョブを同時に抱えます。
`multiJob.mode` で見せ方を選びます。

| mode | 見せ方 |
|---|---|
| `carry` | 実行中のジョブの数だけ荷物 (`item`) を抱える |
| `clone` | ジョブの数だけ分身する (半透明の分身を並べる) |
| `badge` | キャラクターは 1 体のまま、数字のバッジを出す |

どのジョブが成功・失敗したかは、画面の端にジョブごとの小さなカードで出します。

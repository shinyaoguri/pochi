# キャラクターパックとシーンパック

キャラクターの見た目と動き、背景とアイテムは、ユーザーが自由に差し替えられる**宣言パック** (JSON と画像だけ) で定義します。
パックは設定リポジトリの `display/` に置き、監視側 (エージェント) がそのマシンの表示側へ配ります ([config-repo.md](config-repo.md))。

この書式は**標準 renderer の標準プラグインの書式**です ([renderer.md](renderer.md)・[ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))。
監視側はパックの中身を解釈せず、`display/` のファイルとして配るだけです ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。
別のプラグインや別の renderer を作るときは、この書式に従っても、独自の書式を使ってもかまいません。
この文書の仕様は叩き台で、M5 の実装で v1 として確定させます。

```
display/
├── display.json              どのシーンとキャラクターを、どのレイヤーで重ねるか
├── characters/<name>/        キャラクターパック (character.json と画像)
└── scenes/<name>/            シーンパック (scene.json と画像)
```

## どのキャラクターを使うか

そのマシンで何を描くかは、`display/display.json` で決めます。

```json
{
  "version": 1,
  "scene": "room",
  "character": "shiba"
}
```

- `scene`・`character` は `display/scenes/`・`display/characters/` 配下のパックの名前。省略すると同梱の標準のもの
- パックは `display/` にあればそれを、無ければ同梱の標準素材の同じ名前のものを、それも無ければ同梱の標準のものを使う
- 標準 renderer は `sync.revision` が変わったら読み直す ([状態プロトコルの接続](state-protocol.md#接続))。読めない・検査に落ちたときは直前のものを使い続ける
- `display/` が無い・読めないときは、同梱の標準素材で描く

### レイヤー

画面はレイヤーの重ね合わせです。`layers` を省略すると、次を書いたのと同じになります。

```json
{
  "version": 1,
  "scene": "room",
  "character": "shiba",
  "layers": [
    { "use": "backdrop",  "with": { "part": "back" } },
    { "use": "sprite" },
    { "use": "backdrop",  "with": { "part": "front" } },
    { "use": "particles", "with": { "kind": "steam", "when": { "state": ["working"], "metric": "cpu", "above": 0.8 } } },
    { "use": "cards" }
  ]
}
```

- 先に書いたものが下になる
- `use` は renderer に入っているプラグインの id ([標準プラグイン](renderer.md#標準プラグイン))。知らない id のレイヤーは飛ばす
- `with` はそのプラグインに渡すデータ。`scene`・`character` を `with` に書くと、そのレイヤーだけ別のパックを使う
- URL やコードは書けない。プラグインのコードは renderer に同梱したものだけが動く ([ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))

## 表現を広げたいとき

パックは宣言 (JSON と画像) だけにします。宣言なので、設定リポジトリ経由で配っても安全です。
宣言で足りない表現 (Lottie / Spine などのアニメーション形式、物理演算、シェーダー) が欲しくなったら、
パックの書式にコードを持ち込むのではなく、**それを描くプラグインを renderer に足し**、`display.json` からデータを渡します ([renderer.md](renderer.md#プラグインを足す))。

## 座標と拡大

- 画面の座標はシーンパックの `stage` (例: 320 × 180) で決まり、全レイヤーが同じ座標を使う。renderer は stage を画面いっぱいに、縦横比を保って拡大する
- `stage.rendering` が `pixelated` なら整数倍で拡大し、画像をぼかさない (ドット絵向け)。`smooth` なら画面に合わせてなめらかに拡大する (イラスト向け)

## アニメーションの書き方

キャラクター・アイテム・重ねる演出のアニメーションは、どれも次のどちらかで書きます。

```json
{ "image": "idle.png", "frames": 8, "fps": 6 }
```

```json
{ "atlas": "shiba.json", "tag": "idle" }
```

- **横一列のスプライトシート**: `image` に横一列にフレームを並べた PNG、`frames` にフレーム数、`fps` に速さ。1 枚絵なら `frames` を省く
- **Aseprite の書き出し**: Aseprite で「スプライトシートを書き出し」(JSON は Array / Hash のどちらでもよい、タグ付き) したファイルを `atlas` に指定する。
  画像は JSON の `meta.image` を読む。`tag` を省くと全フレーム。フレームごとの長さ (`duration`) をそのまま使い、`fps` は無視する
- `loop: false` で 1 回だけ再生し、最後のフレームで止まる (既定は `true`)

## 表示条件 (`when`)

アイテム・重ねる演出・レイヤーの「いつ出すか」は、どれも同じ語彙で書きます。式は書けません。

| 書き方 | 意味 |
|---|---|
| `{ "state": ["working", "picking_up"] }` | マシン全体の状態がどれか ([状態の語彙](state-protocol.md#状態の語彙)) |
| `{ "metric": "cpu", "above": 0.8 }` | 負荷がこれより上 (`below` で下)。`metric` は `cpu`・`mem` (0〜1) と `jobs` (実行中のジョブ数) |
| `{ "thermal": ["serious", "critical"] }` | 熱状態がどれか |
| `{ "time": "18:00-06:00" }` | 表示しているマシンの時刻がこの範囲 (日をまたいでよい) |

- 1 つのオブジェクトに複数書くと、すべてを満たすとき (AND)
- 配列で並べると、どれかを満たすとき (OR)
- 負荷の値が無い (`host` が `null`) ときは、`metric`・`thermal` の条件は満たさない

## キャラクターパック

`display/characters/<name>/character.json`

```json
{
  "version": 1,
  "name": "shiba",
  "displayName": "柴犬のぽち",
  "rendering": "pixelated",
  "anchor": { "x": 0.5, "y": 1 },
  "animations": {
    "idle": [
      { "atlas": "shiba.json", "tag": "idle", "weight": 3 },
      { "atlas": "shiba.json", "tag": "yawn", "weight": 1, "loop": false }
    ],
    "working": { "atlas": "shiba.json", "tag": "work",
                 "speedBy": { "metric": "cpu", "range": [0.5, 2.0] } },
    "success": { "image": "success.png", "frames": 10, "fps": 12, "loop": false },
    "failure": { "image": "failure.png", "frames": 10, "fps": 8,  "loop": false }
  },
  "overlays": [
    { "image": "sweat.png", "frames": 4, "fps": 8, "offset": { "x": 10, "y": -40 },
      "when": { "metric": "cpu", "above": 0.8 } }
  ],
  "lines": {
    "working": "{actor} さんの {repo} をビルド中だワン"
  }
}
```

- `animations` は状態ごとのアニメーション。状態の語彙は pochi 本体が定義し ([状態の語彙](state-protocol.md#状態の語彙))、
  割り当てが無い状態は、語彙の表にある近い状態へフォールバックする
- **アニメーションを増やすときは、配列にして足す。** 状態に入ったときと、繰り返すアニメーションが 1 周したときに、`weight` (既定 1) の重みで選び直す。
  `loop: false` のものは最後まで再生したら選び直す (最後のフレームで止めたいときは、その状態に 1 つだけ書く)
- `anchor` はキャラクターの足元 (画像の中の割合)。シーンパックの `character` の位置にこの点を合わせる
- `speedBy` で、負荷に応じて再生速度を変える (`range` は負荷 0 と 1 のときの倍率。`jobs` は 4 件で 1 とみなす)
- `overlays` は `when` を満たす間だけキャラクターに重ねる。`offset` は `anchor` からのずれ
- `lines` は吹き出しに出す文言のテンプレートで、任意 ([ジョブの見せ方](#ジョブの見せ方))
- `rendering` はこのパックの画像の拡大のしかた。省略するとシーンの `stage.rendering` に従う

## シーンパック

`display/scenes/<name>/scene.json`。背景とアイテムを置きます。

```json
{
  "version": 1,
  "name": "room",
  "stage": { "width": 320, "height": 180, "rendering": "pixelated", "background": "#1d2330" },
  "character": { "x": 160, "y": 150 },
  "items": [
    { "image": "wall.png", "x": 0, "y": 0 },
    { "image": "lamp-on.png", "x": 40, "y": 60, "when": { "time": "18:00-06:00" } },
    { "image": "coffee.png", "frames": 4, "fps": 4, "x": 190, "y": 118, "when": { "state": ["working", "picking_up"] } },
    { "image": "desk.png", "x": 110, "y": 120, "front": true }
  ]
}
```

- `stage` は画面の座標の広さと拡大のしかた ([座標と拡大](#座標と拡大))。`background` は画像の無いところの色
- `character` はキャラクターの足元を置く位置
- `items` は先に書いたものが下になる。`x`・`y` は画像の左上。`front: true` のものはキャラクターより手前に描く
  (`backdrop` プラグインを `part: "front"` で重ねたレイヤーが描く)
- **アイテムを増やすときは、画像を置いて `items` に 1 行足す。** アニメーションさせるなら[アニメーションの書き方](#アニメーションの書き方)で書く
- `when` を満たす間だけ表示する ([表示条件](#表示条件-when))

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

# キャラクターパックとシーンパック

キャラクターの見た目と動き、背景とアイテムは、ユーザーが自由に差し替えられる**宣言パック** (JSON と画像だけ) で定義します。
パックは設定リポジトリの `display/` に置き、監視側 (エージェント) がそのマシンの表示側へ配ります ([config-repo.md](config-repo.md))。

この書式は**標準 renderer の標準プラグインの書式**です ([renderer.md](renderer.md)・[ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))。
監視側はパックの中身を解釈せず、`display/` のファイルとして配るだけです ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。
別のプラグインや別の renderer を作るときは、この書式に従っても、独自の書式を使ってもかまいません。

v1 として確定しています。書式の正本は JSON Schema ([書式の検査](#書式の検査)) で、この文書はその説明です。決めた根拠は [ADR-0030](../decisions/0030-pack-format-v1.md) にあります。

```
display/
├── display.json              どのシーンとキャラクターを、どのレイヤーで重ねるかと、キャラクターの性格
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

- `scene`・`character` は `display/scenes/`・`display/characters/` 配下のパックの名前 (ディレクトリの名前)。省略すると同梱の標準のもの。
  名前に使えるのは英小文字・数字・`_`・`-` で、64 文字まで (先頭は英小文字か数字)
- パックは `display/` にあればそれを、無ければ同梱の標準素材の同じ名前のものを、それも無ければ同梱の標準のものを使う。最後の場合はコンソールに、探した名前と代わりに使ったものを出す (`?debug` の行にも出す)
- 標準 renderer は `sync.revision` が変わったら読み直す ([状態プロトコルの接続](state-protocol.md#接続))。読めない・検査に落ちたときは直前のものを使い続ける
- `display/` や `display.json` が無い・読めないときは、同梱の標準素材で描く (`display.json` が無ければ、`display/` にパックを置いても使わない)

### 性格 (`personality`)

仕事の無いときの過ごし方を選べます。

```json
{
  "version": 1,
  "personality": "quiet"
}
```

| 値 | 過ごし方 |
|---|---|
| `playful` | 活発。よく歩き、仲間と遊びたがる |
| `quiet` | のんびり。昼寝が多く、ひとりで過ごすことが多い |
| `curious` | 好奇心旺盛。よく歩き、仲間とはほどほどに遊ぶ |

- 省略すると、マシン ID から決まる。再起動しても、どの端末で見ても同じ性格になる。指定を外すとその性格に戻る
- 効くのは、[標準の研究室](renderer.md#標準の研究室)と、2〜16 台の部屋。独自のシーンやレイヤーで描く 1 台の画面では、歩き回らないので変わらない
- パックではなくマシンの性質なので、`character.json` には書けない
- 性格を増やすときは指定できる値だけを足し、自動で割り当てる 3 つは変えない ([ADR-0071](../decisions/0071-room-activities.md#追記-2026-12-24-性格を-displayjson-で指定する))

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
    { "use": "cards" },
    { "use": "usage" },
    { "use": "stats" },
    { "use": "doctor" }
  ]
}
```

- 先に書いたものが下になる
- `layers` を書くと、書いたものだけを描く。既定のレイヤーがあとから増えても、書いた `display.json` の画面は変わらない
  (`doctor` は設定の抜けを知らせる小さな印 — [標準プラグイン](renderer.md#標準プラグイン)。要らなければ書かない)
- `use` は renderer に入っているプラグインの id ([標準プラグイン](renderer.md#標準プラグイン))。知らない id のレイヤーは飛ばす
- `with` はそのプラグインに渡すデータ。`scene`・`character` を `with` に書くと、そのレイヤーだけ別のパックを使う。
  `when` は[表示条件](#表示条件-when)。この 3 つは全プラグインで同じ意味を持ち、ほかのキーはプラグインが決める
  (標準プラグインの書き方は、それぞれの `renderer/plugins/<id>/with.schema.json`)
- URL やコードは書けない。プラグインのコードは renderer に同梱したものだけが動く ([ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))

## 表現を広げたいとき

パックは宣言 (JSON と画像) だけにします。宣言なので、設定リポジトリ経由で配っても安全です。
宣言で足りない表現 (Lottie / Spine などのアニメーション形式、物理演算、シェーダー) が欲しくなったら、
パックの書式にコードを持ち込むのではなく、**それを描くプラグインを renderer に足し**、`display.json` からデータを渡します ([renderer.md](renderer.md#プラグインを足す))。
Lottie はこの形で入っています (標準の `lottie` プラグイン。[renderer.md](renderer.md#lottie))。

## 座標と拡大

- 画面の座標はシーンパックの `stage` (例: 320 × 180) で決まり、全レイヤーが同じ座標を使う。renderer は stage を画面いっぱいに、縦横比を保って拡大する
- `stage` の `width`・`height` は 1〜4096 の整数
- `stage.rendering` が `pixelated` なら整数倍で拡大し、画像をぼかさない (ドット絵向け)。`smooth` なら画面に合わせてなめらかに拡大する (イラスト向け)

## アニメーションの書き方

キャラクター・アイテム・重ねる演出のアニメーションは、どれも次のどちらかで書きます。

```json
{ "image": "idle.png", "frames": 8, "fps": 6 }
```

```json
{ "atlas": "shiba.json", "tag": "idle" }
```

- **横一列のスプライトシート**: `image` に横一列にフレームを並べた PNG、`frames` にフレーム数 (1〜512)、`fps` に速さ (0 より大きく 60 以下。省くと 8)。
  1 枚絵なら `frames` を省く。画像の幅は `frames` で割り切れるようにする (同じ幅のフレームを、隙間も余白も無く並べる)
- **Aseprite の書き出し**: Aseprite で「スプライトシートを書き出し」(JSON は Array / Hash のどちらでもよい、タグ付き) したファイルを `atlas` に指定する。
  画像は JSON の `meta.image` を、JSON と同じディレクトリから読む。`tag` を省くと全フレーム。フレームごとの長さ (`duration`) をそのまま使い、`fps` は無視する。
  フレームを回転させて詰める書き出し (`rotated`) には対応しない
- `loop: false` で 1 回だけ再生し、最後のフレームで止まる (既定は `true`)

画像は PNG (`.png`) だけです。ファイル名はパックのディレクトリからの相対で書き、パックの外 (`..`・絶対パス・URL) は指せません。
使えるのは英数字と `_`・`-`・`.`、区切りの `/` で、256 文字まで。`.` で始まる名前は、エージェントが配らないので書けません ([state-protocol.md](state-protocol.md#display-の配信))。

## 表示条件 (`when`)

アイテム・重ねる演出・レイヤーの「いつ出すか」は、どれも同じ語彙で書きます。式は書けません。

| 書き方 | 意味 |
|---|---|
| `{ "state": ["working", "picking_up"] }` | マシン全体の状態がどれか ([状態の語彙](state-protocol.md#状態の語彙)) |
| `{ "metric": "cpu", "above": 0.8 }` | 負荷がこれより上 (`below` で下)。`metric` は `cpu`・`mem` (0〜1) と `jobs` (実行中のジョブ数) |
| `{ "thermal": ["serious", "critical"] }` | 熱状態がどれか |
| `{ "time": "18:00-06:00" }` | 表示しているマシンの時刻がこの範囲 (日をまたいでよい) |

- 1 つのオブジェクトに複数書くと、すべてを満たすとき (AND)
- 配列で並べると、どれかを満たすとき (OR)。配列の中に配列は書けない
- `state`・`thermal` には、語彙にある値を 1 つ以上並べる。表に無い条件は、読み飛ばすと意味が変わるので誤りにする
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
- `speedBy` で、負荷に応じて再生速度を変える (`range` は負荷 0 と 1 のときの倍率で、どちらも 0 以上。`jobs` は 4 件で 1 とみなす)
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

- `stage` は画面の座標の広さと拡大のしかた ([座標と拡大](#座標と拡大))。`background` は画像の無いところの色 (`#rrggbb`。`#rgb`・`#rgba`・`#rrggbbaa` も書ける)
- `character` はキャラクターの足元を置く位置
- `items` は先に書いたものが下になる。`x`・`y` は画像の左上。`front: true` のものはキャラクターより手前に描く
  (`backdrop` プラグインを `part: "front"` で重ねたレイヤーが描く)
- **アイテムを増やすときは、画像を置いて `items` に 1 行足す。** アニメーションさせるなら[アニメーションの書き方](#アニメーションの書き方)で書く
- `when` を満たす間だけ表示する ([表示条件](#表示条件-when))

## ジョブの見せ方

誰の・どんなジョブを作業しているかを、キャラクターの吹き出しで見せます。
どのプラグインで描いても同じになるよう、出し方の規則はホストの [view model](renderer.md#view-model) が持ちます。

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
- 終わったジョブのカードは、結果 (成功・失敗) を数秒見せてから消す。結果が遅れて分かったときも、分かってから数秒見せる
  (終了から 30 秒を過ぎて分かったものは見せない。[結果が分かるまで](state-protocol.md#結果が分かるまで))
- 一部のランナーが使えない (未接続・接続を確かめていない・GitHub を確認できていない) ときは、キャラクターを増やさずに、バッジの下へ小さな注記を出す。
  文言は固定で、`lines` では変えない (view model の [`runners`](renderer.md#view-model))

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

- 使える差し込みは `{actor}`・`{repo}`・`{workflow}`・`{count}` だけ。ほかの差し込みは誤りで、波括弧をほかの用途にも使えない
- キーは状態の語彙。書いていない状態では、近い状態の文言を使う。空文字列にすると何も言わない
- 式は書けない。文言は文字列として描き、HTML として解釈しない。これで、宣言だけというパックの方針 ([表現を広げたいとき](#表現を広げたいとき)) を保つ
- `lines` が無いパックでは、標準 renderer の既定の文言を使う

### 「仕事してる感」

「仕事してる感」は、カードの経過時間と、CPU 負荷に応じた動き (`speedBy`・`overlays`) で出します。

荷物を抱えるなど、1 体のままでの別の見せ方は、必要になったら書式に足します。

## 書式の検査

書式の正本は、リポジトリの直下に置いた JSON Schema (draft 2020-12) です。エディタにスキーマを教えるための `"$schema"` は、3 つのファイルのどれにも書けます。

| 場所 | 中身 |
|---|---|
| [`schema/display/v1/`](../../schema/display/v1/) の `display`・`character`・`scene` の `.schema.json` | 3 つのファイルのスキーマ |
| [`common.schema.json`](../../schema/display/v1/common.schema.json) | 共通の定義 (`when`・アニメーション・ファイル名) |
| [`cases/`](../../schema/display/v1/cases/) | 通る例と弾く例。Go・JS・スキーマの 3 つのテストが、同じ例を読む |

検査する場面は 2 つあります。

| | 標準 renderer (`display/` を読むとき) | [`pochi validate`](config-repo.md#pochi-validate) (PR の CI と手元) |
|---|---|---|
| 落ちると | 直前のものを使い続ける | 場所を示して失敗する |
| 構造 (必須のキー・型・範囲・語彙・`when`・`lines` の差し込み) | 見る | 見る (同じ判定) |
| 知らないキー | 読み飛ばす | 誤りにする (綴りの間違いを見つける) |
| 参照する画像・Aseprite の JSON・タグがあるか、フレームの数と画像の大きさが合うか | 見ない (読み込めなければ、そのレイヤーだけが止まる) | 見る |
| 標準プラグインの `with` (`scene`・`character`・`when` のほか) と、`lottie` が指す Lottie の JSON | プラグインが見る (読めなければ、そのレイヤーだけが止まる) | 見る (知らない `use` の id は見ない) |

エージェントはどちらの検査もしません。パックが誤っていても、ランナーの構成は反映されます ([ADR-0030](../decisions/0030-pack-format-v1.md))。

### 例の書き方

- `cases/display.json`・`character.json`・`scene.json` は、`doc` (中身) と `result` を並べる。`valid` はどの検査でも通り、`invalid` はどの検査でも落ちる。
  `unknown_key` は知らないキーだけが誤りの例で、`pochi validate` だけが落とす。落ちる例は、問題を 1 つだけにして、その項目を `at` に書く
- `cases/files.json` は、スキーマでは表せない検査の例。`files` に `display/` の中身 (`json`・`text`・`png` の大きさ)、`problems`・`notes` に `pochi validate` が指摘する場所を書く
- 標準プラグインの `with` の例は `renderer/test/plugin-cases/<id>.json` (`with` と `result`・`at`。意味は上と同じ)、
  Lottie の JSON の例は `renderer/test/plugin-cases/lottie-files.json` (`problems` に問題の場所、`markers` に再生できるマーカーかどうか) に書く ([プラグインを足す](renderer.md#プラグインを足す))

### 互換性

- 任意のキーと語彙 (状態・`when` の条件・差し込みなど) を足すのは、v1 のまま行う。新しい語彙を使うパックを古い renderer が読むと、受け付けずに直前のもので描き続ける
- 既にあるキーの意味を変えるときは、`version` を上げる

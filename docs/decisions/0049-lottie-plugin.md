# 0049. Lottie を描く標準プラグイン `lottie` を足し、lottie-web の light 版を同梱する

## 状態

採用 (2026-12-14)。#23。下の「`pochi validate` は Lottie を見ない」は、[0030 の追記](0030-pack-format-v1.md#追記-標準プラグインの-with-はプラグインの横のスキーマで検査する) (#243) で置き換えた

## 文脈

スプライトシートより表現力の高いアニメーションを、宣言のままで使いたい (#23)。
[0027](0027-renderer-host-and-layer-plugins.md) で、こうした形式はパックの書式を広げるのではなく、それを描くプラグインを renderer に足し、
`display.json` の `layers` からデータを渡す形で入れると決めた。ここでは、どの形式を・どのライブラリで・どこまで受け付けるかを決める。

`display/` は設定リポジトリに書ける人が各マシンへ渡せるので、そこから読むのは宣言だけで、動くコードは読まない ([0027](0027-renderer-host-and-layer-plugins.md))。
Lottie の JSON はデータだが、形式としては次を持つ。

- **式 (expressions)**: プロパティの `x` に書いた JavaScript。lottie-web の完全版は `eval` 相当で評価する
- **外のファイルを読む素材**: 埋め込みでない画像・音 (`u` + `p` の URL)、フォントのファイル (`fonts.list[].fPath`。CSS やスクリプトを差し込む経路がある)

## 決定

- **形式は Lottie にする。** Spine は採らない。公式のランタイムは Spine エディタのライセンスを持つ人が使う前提で、
  設定リポジトリに書く人全員にそれを求めることになる。Lottie は After Effects (Bodymovin) のほか、無料の道具でも書き出せる
- **ライブラリは lottie-web の light 版 (5.13.0、MIT) を同梱する。** 配布物の `build/player/esm/lottie_light.min.js` をそのまま
  `renderer/plugins/lottie/vendor/lottie_light.js` に置く。版・取得元・照合値・取り直す手順は `vendor/VENDOR.md` に書く
  - light 版は SVG で描き、式を評価しない (`eval`・`new Function` を含まない)。renderer の CSP (`script-src 'self'`) のままで動く
  - ESM の版は minify されておらず読めるので、更新の差分を読める。大きさは約 360 KB (`renderer/` は pochi のバイナリに埋め込む)
  - npm の依存とビルドは持ち込まない ([0008](0008-replaceable-renderer.md))。テストが同梱したファイルの sha256 と、`eval`・`new Function` を含まないことを確かめる
- **ライブラリには再生させない。** 時計はホストの `dt` で進め、整数のフレームが変わったときだけ `goToAndStop` で描かせる。
  レイヤーが隠れている間も時計を進めるホストの決めごとと、負荷で速さを変える `speedBy` をそのまま使えるようにするため
- **宣言の形** は `with` に書く (書き方は [renderer.md](../design/renderer.md#lottie))。状態ごとのアニメーション (`file`・`marker`・`weight`・`loop`・`speedBy`)・
  大きさ (`scale`)・足元 (`anchor`)。意味は `character.json` の `animations` にそろえる。ファイルはそのレイヤーのキャラクターパックのディレクトリから読む
- **次の Lottie は、プラグインが描く前に誤りにする** (そのレイヤーだけが止まり、理由をコンソールに出す)
  - 式。light 版は無視するので、読み飛ばすと書いた人の意図と違う動きになる
  - 埋め込み (`e: 1` の `data:image/png|jpeg|webp;base64,`) でない素材。外へ取りにいくため。音は描かないので受け付けない
  - フォントのファイル (`fPath`)。文字はグリフ (`chars`) として書き出してもらう
  - 描くのに要る構造 (`fr`・`ip`・`op`・`w`・`h`・`layers`) の欠けと、`with` で指したマーカーが無いこと
- **パックの書式は変えない。** `layers[].with` はもともとプラグインが決める。`schema/display/v1/` のスキーマと例・`runtime/packs.js` は触らない。
  Lottie で描くキャラクターでも `character.json` は要る (名前と `lines` を `cards` が使う。`animations` は、Lottie を読めない renderer で描く絵を兼ねる)
- **`with` の知らないキーは、読み飛ばさずに誤りにする。** 決めたときは `pochi validate` が標準プラグインの `with` も Lottie も見ず、誤りに気付ける場所がプラグインだけだったため。
  その後、`pochi validate` も `with` (`renderer/plugins/lottie/with.schema.json`) と指す Lottie の JSON を同じ判定で見るようにした
  ([0030 の追記](0030-pack-format-v1.md#追記-標準プラグインの-with-はプラグインの横のスキーマで検査する))。知らないキーを誤りにするのは、そのまま変えない

### 却下した案

- **完全版 (`lottie.min.js`) を同梱して式も使えるようにする**: 式は `display/` から任意のコードを動かすことになる ([0027](0027-renderer-host-and-layer-plugins.md) の前提に反する)。CSP にも `unsafe-eval` が要る
- **dotLottie (ThorVG の WebAssembly)**: 描画は速いが、WebAssembly のバイナリを同梱して追うことになり、`.lottie` (zip) の展開も要る。中身を読んで確かめにくい
- **`character.json` に Lottie の指定を足す**: 0027 のとおり、書式を広げると標準の書式を読むすべての renderer と `pochi validate` に波及する
- **`pochi validate` に `lottie` の `with` の検査を足す**: Go がプラグインの id ごとの `with` を知ることになる。別の判断として扱う (#243)。
  その後、0030 の追記で標準プラグインの `with` を検査することにした

## 影響

- `display.json` の `layers` で `sprite` の代わりに `lottie` を重ねれば、Lottie でキャラクターを動かせる。既定のレイヤーは変わらない
- `?mock=<筋書き>&display=<名前>` で、`renderer/dev/displays/<名前>/` を `display/` として試せる。Lottie の例は `dev/displays/lottie/`
- lottie-web を更新するときは `vendor/VENDOR.md` の手順で取り直し、表とテストの値を一緒に直す
- `with` の誤りや参照するファイルの欠けは、`pochi validate` では見つからない。表示を見てコンソールで気付くことになる (#243)。
  → 0030 の追記で、`pochi validate` が PR の時点で見つけるようにした

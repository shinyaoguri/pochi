# 0030. パックの書式を v1 として確定し、JSON Schema と共通の例を正本にして `pochi validate` でも検査する

## 状態

採用 (2026-12-12)。#18。[0019](0019-yaml-subset-and-config-template.md) の「`pochi validate` が見る範囲」のうち、
`display/` の書式とパックの参照を見ないとした部分を置き換える。エージェントが `display/` を解釈しないこと
([0012](0012-split-monitor-and-display.md)) は変えない。

2026-12-14 追記 (#243): 「[標準プラグインの `with` は、プラグインの横のスキーマで検査する](#追記-標準プラグインの-with-はプラグインの横のスキーマで検査する)」を足した。
下の「`with` の中はプラグインが決めるので、知らないキーを許す」は、`use` が標準 renderer のプラグインでないときに限る

## 文脈

[0027](0027-renderer-host-and-layer-plugins.md) で決めたパックの書式 (`display.json`・`character.json`・`scene.json`) は、
標準 renderer の実装とともに形が固まった。素材を作り始める前に、書式を v1 として確定させたい。

いまの検査は renderer の中 (`renderer/runtime/packs.js`) にしか無い。パックの誤りは、マージして Mac に届いてから
「表示が変わらない」という形でしか分からず、理由は表示アプリのコンソールにしか出ない。参照する画像が無いことは、
そのレイヤーが描かれなくなるまで分からない。PR の時点で止めるには、設定リポジトリの CI が呼ぶ `pochi validate` で見るのがいちばん近い。

そのために、次を決める。

- 監視側 (Go) が表示側の書式を検査することと、0012 の分離をどう両立させるか
- 同じ検査が Go と JS の 2 か所に要る。ずれをどう防ぐか
- 知らないキーをどう扱うか (前方互換)
- `display.json` が、`display/` に無いパックを指しているときどうするか
- 参照するファイルのどこまでを見るか

## 決定

### 呼ぶのは `pochi validate` だけ。エージェントの同期には入れない

- 検査は `internal/displaypack` に置き、`cmd/pochi/validate.go` だけが呼ぶ
- `config.Load`・`LoadDir` には入れない。これらはエージェントの同期 (`internal/configsync`) が「通らなければ前の設定のまま動く」の判定に使う。
  入れると、吹き出しの文言 1 つの誤りで、同じコミットに入っているランナーの構成まで反映されなくなる。
  パックの誤りは、renderer が「直前のものを使い続ける」で受け止める
- この線引きはテストで守る (`displaypack` を import しているのが `validate.go` だけであること・パックの誤った設定が `LoadDir` を通ること)
- 検査するのは標準 renderer の書式。別の renderer で独自の書式を使うときは、`display.json`・`characters/*/character.json`・`scenes/*/scene.json`
  と違う名前のファイルにする。`pochi validate` は、知らない名前のファイルの中身を見ない

### 正本は `schema/display/v1/` の JSON Schema。判定のずれは、共通の例で見つける

| 場所 | 中身 |
|---|---|
| `schema/display/v1/{display,character,scene}.schema.json` | 3 つのファイルのスキーマ |
| `schema/display/v1/common.schema.json` | 共通の定義 (`when`・アニメーション・パックの中のファイル名) |
| `schema/display/v1/cases/{display,character,scene}.json` | 構造の例。どの検査でどう判定されるはずか (`result`) と、問題の項目 (`at`) を持つ |
| `schema/display/v1/cases/files.json` | `display/` のファイル一式の例。構造はどれも正しく、参照するファイルの側に問題がある |

- 同じ例を、Go の検査・JSON Schema (`internal/displaypack` のテスト) と、JS の検査 (`renderer/test/pack-cases.test.js`) が読む。
  どれか 1 つだけを変えると、テストが落ちる。問題の項目まで比べるので、別の理由で落ちて通ったように見えることも無い
- Go と JS は、スキーマを読んで判定するのではなく、それぞれ手で書いた検査を持つ。「何をどう直すか」の分かる日本語の文を、場所と一緒に出すため
- スキーマの語彙は、テスト用の検証器 (`internal/protocol/schematest`。[0023](0023-state-server.md)) が見るものに限る。要る語彙と、同じディレクトリのファイルへの `$ref` を足した

### 知らないキーは、renderer は読み飛ばし、`pochi validate` は誤りにする

既にある 2 つの方針は逆を向いている。

| | 知らないキー | 理由 |
|---|---|---|
| 状態プロトコル ([互換性](../design/state-protocol.md#互換性)) | 読み飛ばす | 監視側と表示側が別々に新しくなる |
| `pochi.yaml` ([0019](0019-yaml-subset-and-config-template.md)) | 誤り | 人が手で書くので、綴りの間違いを黙って無視しない |

パックは両方の性質を持つ。人が手で書き、設定リポジトリの `pochi` とは別に更新される表示アプリが読む。そこで、読む場面ごとに分ける。

- **renderer は読み飛ばす** (これまでどおり)。新しいキーを使ったパックも、古い renderer が分かる範囲で描ける。
  誤りにすると、1 つのキーのためにパック全体が拒まれ、直前のもの (起動し直したあとなら同梱の素材) に戻ってしまう
- **`pochi validate` は誤りにする。** `"frame": 4` のような間違いは、読み飛ばすと「コマ送りされずに横長の絵が出る」という形でしか分からない。
  マージ前に人へ見せる検査なので、`pochi.yaml` と同じ側に倒す。設定リポジトリの CI は最新の `pochi` を入れるので、正しい新しいキーを誤りにすることも起きにくい
- スキーマは知らないキーを許し (renderer と同じ)、例の側で `unknown_key` として区別する。`pochi validate` と同じ判定は、検証器の `ValidateStrict` で得る
- どのキーを書けるかは場所ごとに決める。状態のアニメーションに書いた `when` のように、ほかの場所のキーを書いたものも「知らないキー」として扱う
- `with` の中はプラグインが決めるので、知らないキーを許す (`scene`・`character`・`when` だけは共通の意味を持つので検査する)。
  `use` が標準 renderer のプラグインなら、そのプラグインの書き方で見る (下の追記)

**意味が変わってしまうものは、どちらも誤りにする。** `when` の知らない条件 (読み飛ばすと「いつも出る」になる)・語彙に無い状態や `metric`・`lines` の未知の差し込み。

### v1 のまま足せるものと、版を上げるもの

- 任意のキーを足す・語彙 (状態・`when` の条件・差し込み・画像の形式) を増やすのは v1 のまま行う。
  足した語彙を使うパックは、それを知らない renderer では受け付けられず、直前のもので描き続ける
- 既にあるキーの意味を変える・必須のキーを足す・範囲を狭めるときは `version` を 2 にし、スキーマも `schema/display/v2/` に分ける

足すのは後からでも互換を保てるが、狭めるのはできない。そのため v1 では、使い道の分からない書き方を最初から受け付けないようにした。

| 狭めたところ | 理由 |
|---|---|
| 画像は PNG (`.png`) だけ | 文書はもともと PNG と書いていた。大きさを標準ライブラリで確かめられる。ほかの形式は、要るようになったら足す |
| `lines` の波括弧は、決まった差し込みにだけ使える | `{branch}`・`{ actor }`・閉じ忘れが、そのまま吹き出しに出るのを防ぐ |
| `when` の `state` は語彙にあるものだけ。空の配列と、配列の入れ子は書けない | どれも「決して満たさない」か、書いても意味が増えない |
| `stage` の `width`・`height` は 1〜4096 の整数。`background` は CSS の 16 進の色として正しい桁数だけ | 文字列の `"320"` や 5 桁の色が、これまでは検査を通っていた |
| パックの中の名前に `.` で始まる部分を書けない | エージェントは `.` で始まるファイルを配らない ([0023](0023-state-server.md)) |

### `display/` に無いパックを指していても、失敗にせずに知らせる

renderer は、`display/` に無い名前なら同梱の同じ名前のものを、それも無ければ同梱の標準のものを使う。
同梱の素材の名前は renderer ごとに違い、監視側は知らない。だから `"character": "shiba"` (同梱の素材) と `"character": "sihba"` (綴りの間違い) は、
`pochi validate` からは見分けられない。

- 失敗にはせず、標準出力に「お知らせ」を 1 行出す。終了コードは変えない
- `display.json` が無いのにパックが置いてあるときも、同じくお知らせにする (renderer は `display.json` が無ければ、`display/` のパックを見ない)
- 判断できるものは誤りにする: パックのディレクトリに `character.json`・`scene.json` が無い、ディレクトリの名前が `display.json` に書けない形

### 参照するファイルは、標準 renderer が描けるかどうかで決める

| 見ること | 標準 renderer での結果 |
|---|---|
| 画像・Aseprite の JSON・その `meta.image` が、パックの中にあること | そのレイヤーが描かれない |
| PNG のヘッダーが読めること | 同上 |
| 画像の幅が `frames` で割り切れること | 幅を割って切り捨てた値を 1 フレームの幅にするので、1 フレームごとにずれていく。`frames` が幅より大きいと何も描かれない |
| `tag` が `meta.frameTags` にあり、その範囲がフレームの数に収まること | 無ければレイヤーが描かれない。はみ出した分は短く再生される |
| Aseprite の各フレームの `frame` がそろい、画像の中に収まること | 無ければレイヤーが描かれない。外にはみ出した部分は何も描かれない |
| フレームが回転していない (`rotated`) こと | 横倒しのまま描かれる |

- これらは renderer の側の検査 (`packs.js`) には足さない。読み込むときに分かり、そのレイヤーだけが止まる ([0027](0027-renderer-host-and-layer-plugins.md))
- 見るのは `display.json` が指すパックだけでなく、`display/` にあるすべてのパック。次に使うつもりで置いたパックも、置いた PR で確かめる
- ファイルの有無は、名前の一覧と 1 文字ずつ突き合わせる。開いて確かめると、大文字と小文字を区別しない macOS と、区別する CI (Linux) で結果が変わる
- Aseprite の書式は pochi のものではないので、スキーマは作らず、知らないキーも見ない

### 追記: 標準プラグインの `with` は、プラグインの横のスキーマで検査する

2026-12-14 (#243)。上の決定のとき、`use` の id は renderer ごとに違うので、`with` の中はプラグインに任せた。
ところが、標準の `lottie` ([0049](0049-lottie-plugin.md)) の `with` の綴りの間違い・指す Lottie の JSON が無いこと・式を使っていることや、
`particles` の `with.kind` の誤りは、設定リポジトリの PR の CI では落ちず、表示を見てそのレイヤーが止まってから気付く。

- **見るのは、`use` が標準 renderer の登録表 (`renderer/plugins/registry.js`) にある id のときだけ。** 知らない id は、差し替えた renderer のものとして今までどおり通す
- **正本は、プラグインの横に置く JSON Schema (`renderer/plugins/<id>/with.schema.json`)。** 共通の `display.schema.json` に `use` ごとの条件を足す形はとらない (プラグインの定義と離れるため)。
  共通のキー (`scene`・`character`・`when`) は `display.schema.json` が見るので、プラグインのスキーマでは何でも通す (`{}`)
- **ずれは、上と同じく共通の例で見つける。** `renderer/test/plugin-cases/<id>.json` (`with` の例。`result` と `at` の意味は `cases/` と同じ) を、
  Go の検査と JSON Schema (`internal/displaypack` のテスト) と、プラグインの `readParams` (`renderer/test/plugin-cases.test.js`。持っている `backdrop`・`particles`・`lottie` だけ) が読む。
  例はテストのためのものなので、バイナリに埋め込む `renderer/plugins/` ではなく `renderer/test/` に置く
- **Go は上と同じく手で書く。** `internal/protocol/schematest` はテスト専用のまま、製品のコードからは読まない。
  #243 で決めたときの「Go は `renderer.go` の埋め込みからスキーマを読む」は、Go のテストが埋め込んだ renderer (`pochi.Renderer()`) からスキーマを読む形で満たす。
  別の端末に配る renderer にスキーマが入っていることも、そこで一緒に確かめる。Go の id の表・登録表・`with.schema.json` のあるディレクトリ・例のファイルが一致することもテストが確かめる
- **知らないキーの扱いは、標準 renderer に合わせて分ける。** `lottie` は `with` と再生の宣言の知らないキーを renderer も誤りにする (そのレイヤーを描かない) ので、例では `invalid`。
  ほかのプラグインは renderer が読み飛ばすので `unknown_key` (`pochi validate` だけが落とす)。指摘の文も、renderer がどうするかで言い分ける
- **`lottie` が参照する Lottie の JSON の中身も見る。** `with.animations` の `file` を、そのレイヤーのキャラクターパック (`with.character`、無ければ `display.json` の `character`。
  それも省けば標準 renderer の既定 `shiba`。`renderer/runtime/packs.js` の `DEFAULT_CHARACTER` と一致することをテストが確かめる) の中に探す。
  無ければ誤り。あれば、renderer が描く前に止めるもの (描くのに要る構造の欠け・式・埋め込みでない素材・フォントのファイル。1 つのファイルで 20 件まで) と、
  `marker` がありその区間が合成の `ip`〜`op` に収まることを、`renderer/plugins/lottie/params.js` と同じ判定で見る。例は `renderer/test/plugin-cases/lottie-files.json`。
  そのパックが `display/` に無いときは見ない (同梱の素材かもしれない。上の「`display/` に無いパック」と同じ考え)。`character` の書き方が誤っていても見ない (その誤りは別に指摘する)。
  Lottie の JSON は JS の `JSON.parse` と違い、`1e400` のような範囲外の数を JSON として読めない誤りにする。書き出された Lottie では起きない
- 合わせて、標準 renderer の `backdrop` も、`part` が `back`・`front` のどちらでもなければ誤りにする (これまでは黙って `back` として描いていた)。
  `particles` の `kind` は文字列だけを受け付ける (`["steam"]` を `steam` として読んでいた)
- `particles` の `kind` は標準 renderer がもともと要るキーで、`with` を見るようになって `pochi validate` でも必須になった。
  そのため、`kind` を書いていなかった `schema/display/v1/cases/display.json` の例 (`with` の `when` の誤り) に `kind` を足した

標準プラグインの `with` を変えるときは、スキーマ・例・Go (`internal/displaypack/plugins.go`)・プラグイン (`readParams`) を一緒に直す。

### 却下した案

| 案 | 評価 |
|---|---|
| `config.Load` に入れる | 呼ぶ場所が 1 つで済むが、見た目の誤りがランナーの構成の反映を止める。0012 の分離も崩れる |
| 検査を renderer の側のコマンド (Node) にする (0019 の「表示側の検査として別に作る」) | 検査は 1 つで済むが、設定リポジトリの CI と手元に、`pochi` のほかに Node と renderer の一式が要る。パックを直す人が打つコマンドも 2 つになる |
| Go の検査をやめ、`pochi validate` で JSON Schema を解釈する | スキーマがそのまま検査になるが、テスト用の検証器を製品に入れることになる。`anyOf` の誤りは「どれにも合わない」としか言えず、参照するファイルの検査は別に要る |
| 知らないキーを、renderer でも誤りにする | 判定は完全にそろうが、古い renderer が新しいパックをまるごと拒む |
| 知らないキーを、`pochi validate` でも許す | 綴りの間違いに、マージして画面を見るまで気付けない |
| 同梱の素材の名前を Go に持ち、指す先が無いことを誤りにする | renderer を作り替えられる ([0008](0008-replaceable-renderer.md)) ので、正しい名前の一覧は決まらない |
| (追記) 標準プラグインの `with` を、`pochi validate` がスキーマを解釈して検査する | スキーマを足すだけで検査が増えるが、上の「JSON Schema を解釈する」と同じく、テスト用の検証器を製品に入れ、場所の分かる日本語の指摘も出せない |

## 影響

- パックの誤りが、設定リポジトリの PR で場所と一緒に分かる。renderer の同梱の標準素材も、同じ検査を通ることをテストで確かめる
- これまで標準 renderer が受け付けていた書き方の一部が、v1 では受け付けられない (上の「狭めたところ」)
- 書式を変える PR は、スキーマ・例・Go (`internal/displaypack`)・JS (`renderer/runtime/packs.js`・`conditions.js`)・[character-pack.md](../design/character-pack.md) を一緒に直す。
  前の 4 つは、どれかを忘れるとテストが落ちる。状態の語彙を足したときも、スキーマと `cases/` の分だけ手が増える
- `pochi validate` は、既にある設定リポジトリの `display/` に新しく誤りを見つけることがある。エージェントの動きは変わらない
- 描いた結果が意図どおりか (`frames` の数え間違いで、たまたま割り切れる場合など) は分からない。renderer のモックか実機で見る
- (追記) 標準プラグインの `with` の誤りと、`lottie` が指す Lottie の JSON の誤りも、PR の時点で場所と一緒に分かる。
  既にある設定リポジトリで、標準プラグインの `with` の綴りの間違いが新しく見つかることがある

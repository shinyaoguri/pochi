# 標準 renderer

標準 renderer は、技術に依らない**ホスト**と、描画を持つ**レイヤープラグイン**からなります ([ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))。
ホストは状態プロトコル ([state-protocol.md](state-protocol.md)) と `display/` を読み、描画に使う形 (view model) にしてプラグインへ渡します。
プラグインは、渡された要素の中で好きな Web 技術を使って描きます。

renderer 全体の契約 (使ってよいのは状態プロトコルと `display/` だけ、ネイティブを呼ぶブリッジは無い) は [ADR-0008](../decisions/0008-replaceable-renderer.md) のままです。
この文書の仕様は叩き台で、M4・M5 の実装で確定させます。

## 標準の研究室

同梱の部屋・柴犬でレイヤーの指定が無いときは、1 台でも仲間がいても [研究室](../decisions/0370-lab.md) を描きます。
左上の画面が CPU とメモリ、机の左にある依頼箱が研究室の待ち候補、付箋が自分の実行中の依頼者です。
依頼書は 3 件ずつ、付箋は 2 件ずつ切り替わります。確認中と待ちなしは区別します。
通常の受注・完了は短い台詞で伝え、ジョブや負荷のパネルは出しません。
単独ページで従来の標準レイヤーを見るには `?layout=classic` を付けます。
独自パック・明示したレイヤーには、以下の従来のホストとプラグインを使います。

## 置き場

ビルド不要の静的なファイルで、リポジトリの `renderer/` に置きます ([ADR-0014](../decisions/0014-repository-layout.md))。npm の依存は持ちません。
表示アプリに同梱するほか、別の端末に見せるために pochi のバイナリにも埋め込みます (`renderer.go`。[ADR-0033](../decisions/0033-lan-view.md))。
根にファイルやディレクトリを足したら、そちらにも足します (忘れると `go test` が落ちます)。

```
renderer/
├── index.html          入口
├── peers.html          一覧のページ (別の端末向けの待ち受けと表示アプリの入口。複数台なら共通の仕事部屋を描く)
├── runtime/            ホスト (依存ゼロ)
├── plugins/
│   ├── registry.js     読み込んでよいプラグインの登録表
│   └── <id>/index.js   プラグイン (ライブラリを使うなら、ここに同梱する。例: lottie/vendor/)
├── builtin/            同梱の標準素材 (display/ が無いときに使う)
│   ├── characters/<name>/
│   └── scenes/<name>/
├── dev/scenarios/      モックで流す状態の筋書き
├── dev/displays/       モックで読む display/ の例 (?display=)
└── test/               node --test で回すテスト
```

`index.html` のクエリで入口を選べます。

| クエリ | 意味 |
|---|---|
| `?agent=<URL>` | 状態とファイルを読むエージェント。省略すると `http://127.0.0.1:27624`。一覧のページは、自分の枠に一覧のページの `?agent=` をそのまま、仲間の枠にはその下の `peers/<マシン ID>/` (display/ の中継) を付けて開く |
| `?source=parent` | 状態を `/v1/events` からでなく、同じオリジンの親のページ (一覧のページ) から `postMessage` で受け取る (`runtime/source-parent.js`)。display/ は `?agent=` の下から読む。集計は読まない |
| `?mock=<名前>` | エージェントにつながず、`dev/scenarios/<名前>.json` の筋書きを流す (開発用) |
| `?fps=<1〜59>` | 描く回数を毎秒その回数までに落とす (`runtime/pacer.js`)。アニメーションの速さは変わらない。無い・範囲外なら毎フレーム描く。従来表示の仲間の帯の枠に `10` を付ける |
| `?display=<名前>` | `?mock` と一緒に使う。`dev/displays/<名前>/` を `display/` として読む (開発用。無ければ同梱の標準素材) |

### 一覧のページ

別の端末向けの待ち受けの `/` は `peers.html` へ送ります。表示アプリも同梱の同じページを開きます。
1 台なら従来の単独表示、2〜16 台なら [共通の仕事部屋](../decisions/0069-shared-workroom.md) です。

| クエリ | 意味 |
|---|---|
| `?agent=<URL>` | `/v1/peers/events` と `/v1/state` を読むエージェント。省略すると `/` (同じオリジン)。表示アプリは `agentURL` の設定 (既定 `http://127.0.0.1:27624/`) を渡す |
| `?focus=self` | 表示アプリが付ける。自分のジョブの吹き出しと、設定の警告の印を出す。一覧の SSE が切れたら自分の単独表示に戻る |
| `?layout=classic` | 従来の格子を使う。`?focus=self&layout=classic` なら従来の帯 |

`runtime/peers-display.js` が名簿に合わせて表示を切り替え、直近の状態を引き継ぎます。
`runtime/workroom.js` は、読み先の Mac の部屋を 1 つ描きます。机は持ち主の 1 つだけで、仕事の無い仲間が遊びに来ます。各 Mac の `display/` (仲間は中継) のキャラクターを同じ時計で動かします。
キャラクターは 1 匹ずつ 72×68 の舞台に置き、足元を (36, 63) に合わせます。大きな素材は枠からはみ出した部分が隠れます。
`runtime/activities.js` が 60 秒の区間ごとに行動と相手を選び、`runtime/roaming.js` が部屋の間取りと、床の上の位置・向き・印を決めます ([ADR-0071](../decisions/0071-room-activities.md))。
移動は絵の反転と上下の足踏みで見せるので、パックに歩く絵は要りません。右に机があるので、キャラクターは右向きに描きます。机へ戻る間と戸口から帰る間は、`working` の代わりに `picking_up` を渡します。
留守の仲間 (仕事中・切断中) は壁の板に名前と理由を出します。件数・板・モニターは、状態が届いた時点で変わります。状態は `/v1/peers/events` から受け取ります。
部屋に出す情報のプラグインは `cards` と `doctor` だけで、`usage` と `stats` は 1 台の表示で使います。
公式サイトのデモには一覧のページを写しません。

#### 従来の格子と帯 (`?layout=classic`)

- SSE は一覧のページが 1 本だけ読みます (`/v1/peers/events`)。1 台ずつの状態を、その iframe へ `postMessage` で渡します。
  iframe は読み込んだら親へ `pochi:ready` を送り、親はそれを受けてから最新の状態 (`pochi:state`) を送ります。どちらも同じオリジンのものだけを受け取ります
- 列数は、1 台分の枠に収まる 16:9 の大きさが最も大きくなるものを選びます。同じなら枠が正方形に近いほう
- 2 台以上なら、左上に名前 (`displayName`) の札を付け、読めない仲間には「つながりません」を添えます。1 台なら札を付けず、今までの 1 台分の画面と同じに見えます
- 一覧のページの SSE が 401 で切れたら `/login` へ移ります。`?agent=` が別のオリジンのとき (表示アプリ) は移らず、つなぎ直します

##### 自分を大きく (`?focus=self&layout=classic`)

- 画面の 3/4 に自分、残りの 1/4 の帯に仲間をマシン ID の順に並べます。帯は下か右で、自分の枠の縦横比が 16:9 に近くなるほうです (同じなら下)。
  帯の中の列数は、上と同じ決め方を帯の大きさで使います (`focusLayout`)。仲間がいなければ、自分を全面に出します
- 自分の枠は最初から作り、今までの 1 台分の renderer (`index.html?agent=<agent>`) をそのまま開きます。`?source=parent` にしないので集計も出て、
  `/v1/peers/events` が読めない (古いエージェント) ときも自分は出ます。名前の札は仲間の枠にだけ付けます
- 表示アプリが読むこの Mac の中の待ち受けは、仲間の snapshot を要約して渡します ([state-protocol.md](state-protocol.md#この-mac-の中に出す仲間の要約))。
  仲間の枠は、ジョブの中身が無いのでカードを出しません (キャラクター・ジョブの数・負荷は出ます)
- 仲間の枠は `?fps=10` で開き、描く回数を毎秒 10 回までに落とします (`BAND_FPS`)。帯の枠は小さく、台数分の renderer がランナーの Mac で常時動くためです。
  自分の枠と、別の端末向けの一覧のページ (`focus` なし) は毎フレーム `update` を呼びます。測った負荷は [ADR-0065](../decisions/0065-display-app-peers.md#仲間が多いときの負荷)
- Canvas は、`clearRect` だけでも触るたびに、その面積の合成を起こします。プラグインで使うときは、描く範囲だけの大きさにして、描くものが変わらない回は触らないでください
  (負荷の測定は [ADR-0065](../decisions/0065-display-app-peers.md#自分の枠の負荷))

## ホストがすること

1. 状態を受け取る。`EventSource` で `/v1/events` を読み、つながらない間は `offline` として描かせる。
   エージェントが配ったページ ([別の端末からの閲覧](state-protocol.md#別の端末からの閲覧)) では、トークンが無効になったら (401) `/login` へ移る
2. snapshot と現在時刻から view model を作る ([view model](#view-model))。時刻だけで変わる部分 (経過時間・終わったジョブを消す) のため、snapshot が来なくても 1 秒ごとに作り直す
3. `sync.revision` が変わったら `display/display.json` と、そこから参照されるパックを読み直す (`runtime/display-loader.js`)。
   読みたいリビジョン (snapshot の `sync.revision`) と読めたリビジョンを分けて持ち、読み込みは 1 本ずつ行う。読めないときは直前のものを使い続け、
   1 度も読めていなければ同梱の標準素材を使う
   - 一時的な失敗 (HTTP 503・通信断など) なら、同じリビジョンを待ってから読み直す。待ち時間は 5 秒から失敗のたびに倍にし、60 秒で止める。
     再試行のタイマーは 1 本だけで、同じリビジョンの snapshot が届いても読みにいかない
   - [検査](character-pack.md#書式の検査)に落ちたときは、そのリビジョンでは読み直さない (中身が変わらない限り結果も変わらないため)
   - 新しいリビジョンが届いたら、再試行のタイマーを捨てて待ち時間を 5 秒に戻し、すぐ読みにいく。読み込み中に届いたら、
     いま読んでいる古いリビジョンの結果は使わず、終わり次第新しいほうを読む
4. シーンパックの `stage` から、全レイヤーで共通の座標と拡大を決める ([座標と拡大](character-pack.md#座標と拡大))
5. `display.json` の `layers` の順に、レイヤーを下から重ねる。各レイヤーに専用の `<div>` (画面全体を覆い、重ね順はホストが決める) を作り、プラグインの `mount` を呼ぶ
6. 毎フレーム (`requestAnimationFrame`) 各レイヤーの `update(view, dt)` を呼ぶ。読み直しで構成が変わったら、レイヤーを `destroy` して組み直す

プラグインが例外を出したら、そのレイヤーだけを止めて ( `destroy` して要素を空にする) 記録し、ほかのレイヤーは描き続けます。

## プラグイン

プラグインは、`default` で次の形のオブジェクトを書き出す ES module です。

```js
export default {
  id: "sprite",
  // handlesWhen: true,      // with.when を自分で判定するときだけ書く (下の「レイヤーの表示条件」)
  async mount(el, ctx) {
    // el: このレイヤーの <div>。中に DOM を作っても、canvas を作って何を使って描いてもよい
    return {
      update(view, dt) {},   // 毎フレーム。dt は前回からの秒数
      resize(width, height) {},
      destroy() {},          // 作ったものを片付ける (タイマー・イベント・WebGL のコンテキストなど)
    };
  },
};
```

`ctx` には次が入ります。

| 名前 | 内容 |
|---|---|
| `ctx.params` | `display.json` でこのレイヤーの `with` に書いたデータ (JSON)。検査はプラグインが行う |
| `ctx.scene`・`ctx.character` | このレイヤーが使うシーンパック・キャラクターパック (読み込み済みの JSON と、その中の画像の URL を返す `url(path)`) |
| `ctx.peers` | 仕事部屋では留守の仲間と自分を含む全員の配列。更新のたびに読み直す。1 台分は `{id, name, connected, state, jobs, host}`。`host` は CPU・メモリ・熱状態 (`cpu, mem, thermal`) または `null`。仕事部屋以外では空配列 |
| `ctx.stage` | 画面の座標 (`width`・`height`) と、実際の画面への拡大 (`scale`・`offsetX`・`offsetY`・`rendering`)。全レイヤーで共通 |
| `ctx.stageBox()` | stage の座標で描ける要素を作って返す。画面への拡大と位置は、画面の大きさが変わってもホストが合わせ続ける |
| `ctx.when(cond, view)` | 共通の表示条件 ([`when`](character-pack.md#表示条件-when)) を判定する |
| `ctx.pickState(available, view)` | 割り当てのある状態の中から、`view.state` にいちばん近いものを返す (語彙のフォールバックを辿る) |
| `ctx.log(...)` | 開発用の記録 (どのレイヤーからかが分かる形で出す) |

`with` を読めないとき (知らない値・欠けた座標など) は、`mount` で例外にします。ホストがそのレイヤーだけを止め、理由をコンソールに出します。
黙って既定の値で描くと、書いた人が誤りに気付けません。

### レイヤーの表示条件

`with.when` は全プラグインで同じ意味を持ち、ホストが判定します。外れている間はレイヤーの要素を隠し、`update` は呼び続けます (アニメーションの時計を飛ばさない)。
書き方の検査は `display.json` を読むときに済ませます。

隠れ方を自分で決めたいプラグインは、`handlesWhen: true` を宣言して `ctx.when(ctx.params.when, view)` で判定します。
標準では `particles` だけが宣言します (条件が外れても、出した粒は消え切るまで描くため)。

### プラグインを足す

1. `renderer/plugins/<id>/index.js` を書く。PixiJS・p5.js などを使うなら、そのライブラリの ES module 版を同じディレクトリに置いて import する
2. `renderer/plugins/registry.js` に id と読み込み先を足す
3. `display.json` の `layers` に `{ "use": "<id>", "with": { ... } }` を書く

標準 renderer に同梱するプラグインなら、`pochi validate` がその `with` を検査できるように、次も足します ([ADR-0030 の追記](../decisions/0030-pack-format-v1.md#追記-標準プラグインの-with-はプラグインの横のスキーマで検査する))。
登録表・スキーマ・例・Go の表のどれかが欠けると、テストが落ちます。

4. `renderer/plugins/<id>/with.schema.json` に `with` の JSON Schema を書く。共通のキー (`scene`・`character`・`when`) は `{}` にする。
   使えるキーワードは `internal/protocol/schematest` が見るものだけ (足りなければ、そこに足す)。別のファイルへの `$ref` は書けない
5. `renderer/test/plugin-cases/<id>.json` に、通る例・弾く例を並べる (`name`・`result`・`at`・`with`。`result` の意味は[例の書き方](character-pack.md#例の書き方)と同じ)。
   `with` を読み取る関数 (`readParams`) を書いたら、`renderer/test/plugin-cases.test.js` にも足す
6. `internal/displaypack/plugins.go` の表に id を足し、スキーマと同じ判定を書く。知らないキーをプラグインも誤りにする (レイヤーを描かない) なら `closed` にする

ホストが読み込むのは登録表にある id だけです。`display/` は設定リポジトリに書ける人が渡せるものなので、そこからコードは読み込みません ([ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))。
登録表に無い id のレイヤーは飛ばして描き続けます。

### 標準プラグイン

| id | 描くもの | 技術 |
|---|---|---|
| `backdrop` | シーンパックの背景とアイテム ([シーンパック](character-pack.md#シーンパック)) | DOM |
| `sprite` | キャラクターパックのキャラクター ([キャラクターパック](character-pack.md#キャラクターパック)) | DOM |
| `particles` | 汗・湯気などの粒 (`with.kind`・`with.offset`・`with.rate`)。`with.when` は自分で判定する。Canvas は粒の届く範囲だけの大きさで、描くのは毎秒 20 回まで。粒が無い間は触らない | Canvas 2D |
| `cards` | 吹き出し ([ジョブの見せ方](character-pack.md#ジョブの見せ方)) | DOM (文字列は `textContent` で描く) |
| `usage` | Mac 全体の CPU 使用率・メモリ使用量と直近 60 秒の推移を右下に表示。スワップ (使っている間) とジョブの作業先の空き・その増減も文字で添える ([ADR-0048](../decisions/0048-host-usage.md)・[ADR-0051](../decisions/0051-swap-and-work-volume.md)) | DOM と SVG |
| `stats` | この Mac の今日・今週の完了件数、結果の内訳、実行時間の中央値と稼働率を左下に表示。設定の警告があればその上に置く ([ADR-0052](../decisions/0052-job-stats.md)) | DOM |
| `doctor` | 設定の抜け (`pochi doctor` の警告) を件数で知らせる、左下の小さな印 ([ADR-0032](../decisions/0032-doctor.md#結果は警告の-id-だけを状態プロトコルに載せる)) | DOM と Canvas 2D (ドット絵の札) |
| `lottie` | Lottie のアニメーションで描くキャラクター ([Lottie](#lottie)・[ADR-0049](../decisions/0049-lottie-plugin.md))。既定のレイヤーには入らない | SVG (同梱の lottie-web の light 版) |

### Lottie

`sprite` の代わりに `lottie` を重ねると、キャラクターを Lottie (After Effects の Bodymovin などで書き出した JSON) で動かせます。

```json
{ "use": "lottie", "with": {
    "animations": {
      "idle": [
        { "file": "blob.json", "marker": "idle", "weight": 3 },
        { "file": "blob.json", "marker": "blink", "loop": false }
      ],
      "working": { "file": "blob.json", "marker": "work", "speedBy": { "metric": "cpu", "range": [0.8, 1.6] } },
      "failure": { "file": "blob.json", "marker": "droop", "loop": false }
    },
    "scale": 0.375,
    "anchor": { "x": 0.5, "y": 1 }
} }
```

- Lottie の JSON は、このレイヤーのキャラクターパック (`display/characters/<name>/`。`with.character` で選べる) に置き、`file` にパックの中のファイル名を書く
- `animations` のキーは状態の語彙で、値は 1 つか配列。`weight`・`loop`・`speedBy` と選び直しは [`character.json` の `animations`](character-pack.md#キャラクターパック) と同じ
- `marker` は Lottie のマーカーの名前 (`cm`。`{"name": ...}` の JSON でもよい)。その区間だけを再生する。省くと合成の全体 (`ip`〜`op`)
- 大きさは合成の `w` × `h` に `scale` (既定 1) を掛けた stage の座標。シーンの `character` の位置に、合成の `anchor` (既定は足元の中央) を合わせる
- キャラクターパックには `character.json` も要る (名前と口調の `lines` を `cards` が使う。`animations` は Lottie を読めない renderer で描く絵を兼ねる。1 枚絵でよい)
- 描く前に誤りにして、そのレイヤーだけを止めるもの: `with` の知らないキー・式 (expressions)・埋め込みでない素材 (画像は PNG・JPEG・WebP を JSON に埋め込む)・
  フォントのファイル (`fPath`。文字はグリフとして書き出す)・無いマーカー。`pochi validate` も同じものを、PR の時点で場所と一緒に指摘する
  (ファイルを探すパックは `with.character`、無ければ `display.json` の `character`、それも無ければ既定の `shiba`。そのパックが `display/` にあるときだけ探す)

## view model

プラグインが受け取る `view` です。状態プロトコルの snapshot から作り、期間の集計だけは別に読みます。
`stats` レイヤーがあれば、`main.js` が `runtime/source-stats.js` から今日と今週の集計をまとめて渡します。
`?mock=stats` では筋書きの `stats` を使い、エージェントには接続しません。

```js
{
  connected: true,               // エージェントにつながっているか
  state: "working",              // マシン全体の状態。つながっていなければ "offline"
  machine: { id: "mac-mini-1", displayName: "ぽち 1 号" } | null,
  host: { cpu: 0.82, mem: 0.61, memTotalBytes: 17179869184, thermal: "nominal" } | null,   // null のときは負荷を描かない
                                 // swap・work (ADR-0051) は snapshot にあればそのまま入る。無ければ未確認
  jobs: 1,                       // 実行中のジョブの数 (ランナーの busy の数)
  stats: { today: Summary, week: Summary } | null, // /v1/agent/stats の応答 2 期間分。取得できなければ null
  runners: { total: 2, offline: 1, unknown: 0, checkedAt: 1764678880000 | null } | null,   // 枠の数と、使えない枠の数
  cards: [                       // 吹き出し。最大 3 枚
    { key: "mac-mini-1-1", phase: "running", repo: "mylab/paper", workflow: "build", job: "latex",
      actor: "alice", event: "pull_request", ref: "feat/login", elapsed: 42, conclusion: null },
    { key: "done:mylab/paper:2026-12-02T12:30:00Z", phase: "done", ..., conclusion: "success" }
  ],
  more: 0,                       // 3 枚に入りきらなかった件数 (「ほか n 件」)
  sync: { status: "ok", revision: "9b8e7d6" } | null,
  doctor: { warnings: ["filevault", "firewall"] } | null,   // 警告になった項目の id。件数はこの長さ
  now: 1764678896000             // view を作った時刻 (ms)
}
```

- `cards` は、実行中のジョブ (`runners[].job`、開始の古い順) のあとに、終わったジョブ (`recent[]` の順) を並べ、先頭 3 枚を出す。残りは `more` に数える
  - 終わったジョブは、結果を待つ間は終了 (`finishedAt`) から 5 秒、結果は分かった時刻 (`concludedAt`) から 5 秒だけ並べる。
    終了から 30 秒を過ぎて分かった結果は並べない (エージェントが一瞬の状態にしないのと同じ判定)。
    `concludedAt` の無い古いエージェントの `snapshot` では、結果があっても終了から 5 秒だけ並べる ([結果が分かるまで](state-protocol.md#結果が分かるまで))
- 実行中なのに `job` が `null` のランナー (API で busy と分かっただけ) は、カードにせず `jobs` にだけ数える
- `conclusion` は状態プロトコルの値のまま。知らない値は `null` にそろえる
- `runners` は枠 (`runners[]`) の数と、そのうち `status` が `offline`・`unknown` の数。知らない `status` はどちらにも数えない。
  `checkedAt` はランナーの一覧を最後に読めた時刻 (`runnerList.checkedAt`) で、まだ読めていない・`runnerList` の無い古いエージェント・API で見ない動かし方では `null`。
  つながっていないときは `runners` が `null`。標準の `cards` は、状態の文言の下に、一部の枠が使えないことを固定の文言の注記で出す
  (`2 枠中 1 枠が未接続`・`ランナーの接続を確かめています`・`GitHub を 12 分確認できていません`。#251)。
  全枠が未接続で `state` が `offline` のときは状態の文言と重なるので、未接続の注記は出さない。表示のためのもので、保守で止めてよいかの根拠にはしない
- `doctor` が `null` になるのは、まだ調べていない・キーの無い古いエージェント・知らない形・つながっていないとき。`null` と空の `warnings` のどちらでも、何も出さない。
  項目は増えるので、知らない id も件数に入れる
- `connected` が `false` のときの `offline` は、エージェントにつながらないこと。状態プロトコルの `offline` (ランナーが GitHub につながらない) とは
  見せ分けてよい (標準の `cards` は、パックの `lines` を使わずに「エージェントにつながっていません」と出す)

## 開発のしかた

ランナーも organization も無い手元の Mac で、表示側だけを動かせます。

- `renderer/` を静的に配り (例: `python3 -m http.server 5173 --directory renderer`。Claude Code の `.claude/launch.json` の `renderer` も同じ)、
  `http://localhost:5173/?mock=demo` を開く。`&display=lottie` を足すと、`dev/displays/lottie/` を `display/` として読み、Lottie のキャラクターで描く
  (例の素材は `dev/displays/lottie/make-blob.mjs` で作り直せる)。筋書きは `dev/scenarios/` にあり (`demo`・`four-jobs`・`offline`・`doctor`・`partial` (一部の枠が使えない)。公式サイトのデモが使う状態ごとの `idle`・`working`・`busy`・`success`・`failure`)、`?debug` で隅に状態を出す
- 実際のエージェントにつなぐなら、手元の設定リポジトリを渡して起動する。`display/` を書き換えて試せる
  (`--config-dir` のときは `sync.revision` が変わらないので、書き換えたらページを読み直す)

  ```bash
  pochi agent --hook-inbox ./tmp/inbox --config-dir ../pochi-config --allow-origin http://localhost:5173
  ```

- 別の端末に見せるときの動き (認証・埋め込んだ renderer) は、公開せずにこの Mac の中だけで試せる。トークンは英大文字と `2`〜`7` の 26 文字を、自分だけが読めるファイルに置く。
  埋め込みはビルドしたときの `renderer/` なので、直したらビルドし直す

  ```bash
  (umask 077; LC_ALL=C tr -dc 'A-Z2-7' < /dev/urandom | head -c 26 > ./tmp/lan-token)
  ```

  ```bash
  pochi agent --hook-inbox ./tmp/inbox --config-dir ../pochi-config --lan-listen 127.0.0.1:27625 --lan-token-file ./tmp/lan-token
  ```

- 仲間が多いときの一覧のページ (表示アプリの既定の入口) は、`./scripts/peers-load.sh [仲間の台数] [idle|busy] [builtin|lottie]` で、
  127.0.0.1 にエージェントを並べて試せる (自分を含む 16 台の確認には仲間 15 台を指定。閲覧のトークンと名簿は一時ディレクトリに作り、Ctrl-C で全台を止めて消す)。
  表示アプリは表示されたポートを `-agentURL` に渡して起こす (負荷は描く面積で変わるので、測るときは全画面にする)。従来の帯で測った負荷と条件は [ADR-0065](../decisions/0065-display-app-peers.md)
- 表示アプリに載せて見るなら、`./scripts/build-app.sh` で同梱し直し、画面を覆わないウィンドウ表示で起こす ([表示アプリ](../guide/display-app.md#メニューに無い設定))。
  前面を奪わず、Esc か閉じるボタンで閉じる。アプリはメニューバーに残るので、「pochi を終了」で終わらせる

  ```bash
  open -n -g app/build/pochi.app --args -windowed YES -mock demo
  ```

  - `-g` は前面に出さない指定、`-n` は別に起こす指定。`-n` が無いと、既に動いている pochi が開き直され、引数が渡らずに全画面が始まる
  - ほかのウィンドウに完全に隠れると、WebKit が描画を止めることがある。動きを見る間は一部を見せておく
  - 開発サーバーの renderer を殻に読み込ませるなら、`-mock demo` の代わりに `-rendererURL 'http://localhost:5173/?mock=demo'`
  - メニューバーと Dock を覆うことと、全画面での負荷は、`-windowed YES` を外して確かめる
- パックの書式と、参照するファイルがそろっているかは `pochi validate ../pochi-config` で確かめられる。
  書式を変えるときは、`runtime/packs.js`・`conditions.js` と一緒に、JSON Schema・例・Go の検査も直す ([書式の検査](character-pack.md#書式の検査))。
  標準プラグインの `with` を変えるときも、`with.schema.json`・`test/plugin-cases/`・Go の検査を一緒に直す ([プラグインを足す](#プラグインを足す))
- ロジックのテストは `node --test 'renderer/test/*.test.js'` (npm の依存は無い。`renderer/package.json` は ES modules にするためだけのもの)

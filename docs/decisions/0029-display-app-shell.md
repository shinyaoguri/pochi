# 0029. 表示アプリの殻は Swift (AppKit) + WKWebView で作り、renderer を `pochi://app/` で同梱する

> [0386](0386-standalone-menubar.md) で一部変更。全画面アプリを廃止し、ブラウザ表示と単体のメニューバーに移行。

## 状態

採用 (2026-12-12)。#16。表示専用ユーザーのセッションでは、全画面を終えず、Esc を保守の出口にする ([0046](0046-display-user-kiosk.md))

## 文脈

[0012](0012-split-monitor-and-display.md) で、表示アプリの殻の実装は M4 で別の ADR にすると決めた (第一候補は Swift (AppKit) + WKWebView)。
標準 renderer ([0027](0027-renderer-host-and-layer-plugins.md)) が入ったので、殻を作る前に次を決める。

- 殻を何で書き、どうビルドするか
- 同梱の renderer をどう読み込むか。ES modules は `file://` から読めず、オリジンも `null` になる
- 全画面の出し方と終わり方
- `.app` の配り方 ([0002](0002-swift-and-web-rendering.md) が「M4 で決める」とした点)

## 決定

### Swift (AppKit) + WKWebView。Swift Package とスクリプトで `.app` にする

- `app/` の Swift Package に置く。依存は持たない。対象は macOS 15 以上
- 画面を出さずにテストできる部分 (`PochiDisplayCore`) と、AppKit に触る薄い部分 (`PochiDisplay`) に分ける
- Xcode プロジェクトは置かない。`scripts/build-app.sh` が、ビルドしたバイナリ・`app/Info.plist`・`renderer/` を `.app` に組み立てる。
  中身が読める差分になり、CI でも同じスクリプトを回せる
- JS からネイティブを呼ぶブリッジは作らない ([0008](0008-replaceable-renderer.md) のまま)。
  WebView は renderer のオリジンの外へ移動させず、新しいウィンドウも開かない

### renderer はカスタムスキーム `pochi://app/` で配り、そのオリジンをエージェントが既定で許可する

- 同梱のファイルを `WKURLSchemeHandler` で返す。ページのオリジンは `pochi://app` になる
- `pochi agent` は、このオリジンをいつも CORS で許可する。`--allow-origin` はそれに足すものになる。
  アプリの中だけのスキームなので、Web サイトのページはこのオリジンを名乗れない。`*` と `null` の扱いは [0023](0023-state-server.md) のまま
- renderer を替えるときは、設定 `rendererURL` で http / https の URL へ向ける。そのオリジンは `--allow-origin` で許可する

### 全画面は、枠の無いウィンドウをディスプレイに重ねる

- macOS 標準のフルスクリーン (専用の Space) は使わない。選んだディスプレイの大きさの枠の無いウィンドウを、メニューバーより上の重なり順に置く
- Dock とメニューバーは `presentationOptions` で隠す。効くのは前面にある間だけなので、ほかのディスプレイで別のアプリを使えばメニューバーは戻る
- 選んだディスプレイは UUID で覚える。外れている間は主ディスプレイに出し、つなぎ直せば戻る
- 終了は Esc。renderer がキーを使っていても終われるよう、WebView へ渡す前に拾う。管理者の認証は求めない ([0005](0005-security-baseline.md))
- 全画面の間だけディスプレイのスリープを止める。終えたら WebView ごと捨てる
- 描画プロセスが落ちた・読み込めなかったときは、1 秒から 60 秒まで間隔を延ばしながら読み直す
- ログイン時の起動は `SMAppService.mainApp`。登録はメニューで人が入れる。起動したら全画面にするのが既定

### 開発中は、画面を覆わないウィンドウで動かせるようにする (#364)

全画面は重なり順でも前面でもその Mac を占有するので、実装の途中で動かすたびに、同じ Mac での作業が止まる。
設定 `windowed` (`-windowed YES`) を足し、ふつうのウィンドウで出せるようにした。既定は全画面のまま変えない。

- 前面を奪わず、Dock・メニューバー・カーソル・ディスプレイのスリープのどれにも触らない。中身 (WebView・`pochi://app`・同梱の renderer) は全画面と同じものを使う
- 見せ方は `LaunchMode.windowStyle` が決める。表示専用ユーザーのセッションでは設定を見ない ([0046](0046-display-user-kiosk.md) の閉じられない全画面の抜け道にしない)
- メニューには出さない。`mock` と同じく、使う人の設定ではないため
- 覆い方・キオスク・全画面での負荷は、ウィンドウ表示では確かめられない

### 通常起動の足あとにランナーの状態を出す (#309)

全画面を閉じると WebView を捨てるため、通常ユーザーのメニューバーでは全画面とは独立して Swift から `GET /v1/state` を読む。
GitHub API の問い合わせはエージェントに任せる。全画面を閉じていても見られるようにし、表示専用ユーザーとモックでは読み取りを始めない。

- 取得が終わってから 5 秒後に再取得する。通信の上限は 3 秒とし、取得に失敗したら前の表示を消して状態不明にする。
  これなら全画面の renderer が使う SSE の接続を増やさず、応答が遅くても要求が重ならない
- マシン全体の `state` では一部の未接続が分からないので、`runners[].status` を集計する。未接続、未確認、実行中、待機中の順に優先する。
  0 台と未確認は同じ疑問符にし、メニューで区別する
- 18 pt 四方の肉球の色と抜きの形を一緒に変える。メニューバーの明暗に合わせて描き、読み上げにも台数と内訳を渡す

### 配り方は、手元でビルドした ad-hoc 署名の `.app`

`/Applications/pochi.app` に置く。Developer ID の署名と公証は、ビルド済みの配布物を置くとき (#65) に決める。
→ ビルド済みの `.app` も GitHub Releases に置き、署名は ad-hoc のままにした ([0031](0031-release-by-tag-and-github-releases.md))

## 検討した案

| 案 | 評価 |
|---|---|
| Electron | Chromium を同梱するので 100 MB を超え、更新も追い続けることになる。全画面・常駐・スリープ抑止は macOS の API で足りる |
| Tauri | [0002](0002-swift-and-web-rendering.md) のとおり。対象が macOS だけなので、間に 1 枚挟む利点が無い |
| 殻の中で HTTP サーバーを立てて renderer を配る | ポートが 1 つ増え、ほかのページから読まれない手当ても要る |
| エージェントが renderer を配る | 監視側に表示の関心が戻る ([0012](0012-split-monitor-and-display.md) で却下済み) |
| 標準のフルスクリーン (`toggleFullScreen`) | 専用の Space へ移る動きが入り、起動直後に始めるときの順序の面倒も見ることになる |
| Xcode プロジェクトを置く | 設定がプロジェクトファイルに散り、差分が読みにくい。`.app` の組み立ては数行で書ける |

## 確かめたこと (macOS 27.2・Apple シリコン)

- `pochi://app/` から ES modules と動的 import が読める。`--allow-origin` 無しの `pochi agent` の SSE につながり、
  エージェントを止めて起こし直すと、つなぎ直す。Info.plist に通信の例外は要らない
- 描画プロセスを落とすと、1 秒後に読み直して描き続ける。renderer の外への移動と `window.open` は断られる

## まだ確かめていないこと

- ログインし直したときに、自動で起動して全画面になること (ad-hoc 署名の `.app` で `SMAppService` の登録が残るか。作り直した `.app` に置き換えたあとも含む)
- ディスプレイの抜き差しと、選んだディスプレイへの戻り
- 画面のロックやユーザーの切り替えから戻ったときの動き
- ~~Intel の Mac での動き~~ → [0037](0037-apple-silicon-only.md) で対象から外した

## 影響

- 表示側の CI に `app` ジョブ (`macos-26`) が増える。Swift の依存は無いので、dependabot には足さない。
  → 表示アプリに関わる変更のときだけ走らせ、いつも走るゲート `app-required` を必須チェックにする ([0053](0053-app-check-required-via-gate.md))
- `RendererBundle.origin` (Swift) と `displayAppOrigin` (Go) は同じ値でなければならない。Swift のテストが Go のソースと突き合わせる
- 別端末からの閲覧 (#21) は、この殻とは別に、renderer をどこから配るかを決める

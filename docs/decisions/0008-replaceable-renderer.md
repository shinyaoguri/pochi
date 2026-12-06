# 0008. 描画は差し替え可能な Web バンドルにし、表示アプリは薄い殻にする

## 状態

採用 (2026-12-02)。[0002](0002-swift-and-web-rendering.md) の描画の部分 (TypeScript + PixiJS) を置き換える。エージェントが renderer とキャラクターパックを配る部分と、ツールチェーンを Swift の 1 系統に保つ前提は [0012](0012-split-monitor-and-display.md) で置き換え。標準 renderer を素の JavaScript + Canvas 2D で書く部分は [0027](0027-renderer-host-and-layer-plugins.md) で、ホストとレイヤープラグインに分ける形に置き換え

## 文脈

[0002](0002-swift-and-web-rendering.md) では、キャラクターの描画を TypeScript + PixiJS で書き、WKWebView に載せることにした。
一方で、描画は見た目の好みや表現の幅によって後から大きく作り替えたくなる部分で、今その技術を決め打ちしたくない。
また、今の仕様 (スプライトシートを決まった fps で回す) に、描画エンジンやビルドの仕組みは要らない。
npm の依存とビルドを持ち込むと、ツールチェーン・dependabot・CI が 1 系統ずつ増える。

## 決定

- **描画 (renderer) は、`index.html` を入口とする静的な Web バンドルにする。** renderer が使ってよいのは次だけとし、これを renderer との契約にする
  - 状態プロトコル (`GET /v1/state`・`GET /v1/events`) — [state-protocol.md](../design/state-protocol.md)
  - キャラクターパックの素材 (`GET /v1/characters/<name>/...`)
- **表示アプリは薄い殻にする。** 全画面表示・スリープ抑止・メニューバーからの操作だけを持ち、renderer の URL を WKWebView に読み込む
  - JS からネイティブを呼ぶブリッジ (`WKScriptMessageHandler`) は作らない。renderer は特権を持たないので、何に差し替えても安全側に倒れる
- **標準の renderer は、ビルド不要の素の JavaScript + Canvas 2D で書いて同梱する。** エージェントが `/renderer/` で配る
- renderer を替えるときは、別のバンドルを作り、表示アプリの設定で renderer の URL をそちらへ向ける (開発中は開発サーバーを指してもよい)。PixiJS などを使う renderer も、この契約を守れば自由に作れる
- キャラクターパックの書式は「標準 renderer の書式」と位置づける。エージェントはパックを解釈せず、ファイルとして配るだけにする

## 影響

- 本体 (Swift) は描画の技術に依存しない。描画を作り替えても、エージェント・CLI・表示アプリは変えずに済む
- 状態プロトコルが描画との唯一の境界になるので、その互換性 ([state-protocol.md](../design/state-protocol.md#互換性)) を守ることが重要になる
- 標準 renderer にはビルドの工程が無く、npm の依存も持たない。CI と dependabot は Swift の系統だけで済む
- renderer を設定リポジトリ経由で配る仕組みは Backlog とする (入れるときは、リポジトリに書ける人が各マシンでコードを動かせることになる点を検討する)

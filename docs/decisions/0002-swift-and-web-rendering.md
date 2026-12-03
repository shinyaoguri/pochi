# 0002. 本体は Swift、描画は Web 技術にする

## 状態

採用 (2026-12-02)。描画の部分 (TypeScript + PixiJS) は [0008](0008-replaceable-renderer.md)、CLI とエージェントを Swift で書く部分は [0012](0012-split-monitor-and-display.md)・[0013](0013-monitor-in-go.md) で置き換え

## 文脈

pochi には、ランナーを導入する CLI、常駐して状態を集めるエージェント、キャラクターを全画面に描く表示アプリが要る。
条件は次のとおり。

- 対象 OS は macOS だけ
- 当面はランナー機の画面に表示するが、将来は別の端末からも見たい
- キャラクターの見た目と動きを、ユーザーが自由に差し替えられるようにしたい

### 検討した案

| 案 | 構成 | 評価 |
|---|---|---|
| A | Swift (CLI・エージェント・メニューバーアプリ) + WKWebView 上の Web 描画 (TypeScript + PixiJS) | macOS の機能 (`SMAppService`・`IOPMAssertion`・Keychain・`host_statistics`・`ProcessInfo.thermalState`) を素直に使える。依存が少ない |
| B | Tauri (Rust + Web 描画) | A とほぼ同じ形で macOS 以外にも出せるが、macOS 固有の機能には別途バインディングが要る |
| C | Go の単一バイナリ + ブラウザのキオスクモード | 最も手早いが、全画面・常駐・スリープ抑止がブラウザ頼みで、常時表示の画面として不安定 |

## 決定

**A を採る。** CLI・エージェント・表示アプリは Swift で書き、キャラクターの描画は TypeScript + PixiJS で書いて WKWebView に載せる。

- macOS 以外に広げる予定は無いので、B の利点 (複数 OS 対応) より A の利点 (macOS との連携の素直さ) を取る
- 描画を Web 技術にしておけば、キャラクターパックの差し替えがしやすく、同じ描画をエージェントから別端末へ配るだけで遠隔表示もできる

## 影響

- Swift と TypeScript の 2 言語になる。描画との境界は[状態プロトコル](../design/state-protocol.md)に限る
- 署名・公証をしない `.app` は Gatekeeper の警告が出る。CLI とエージェントは Homebrew でソースからビルドする形で配り、`.app` の配り方は M4 で決める
- [0001](0001-record-decisions-and-defer-stack.md) の「影響」にある一式 (CI の検証ジョブ・テストディレクトリ・dependabot・検証コマンドの記載・required checks) は、この ADR と同じ PR ではなく M0 の骨格づくり (#2) で行う。まだコードが無く、テストも検証コマンドも中身を持てないため、骨格と一緒に入れる方が意味のある形になる

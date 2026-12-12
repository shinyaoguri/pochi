# 0013. 監視側は Go で書く

## 状態

採用 (2026-12-03)。[0002](0002-swift-and-web-rendering.md) の「CLI とエージェントを Swift で書く」部分を置き換える。経緯は #37。
YAML の扱い (表の「依存が 1 つ要る」と、影響の「#9 で決める」) は [0019](0019-yaml-subset-and-config-template.md) で決めた (依存は足さない)
影響の「Homebrew で配る方針は続ける」は、[0028](0028-distribution-and-uninstall.md)・[0031](0031-release-by-tag-and-github-releases.md) で置き換えた (GitHub Releases の配布物を `/usr/local/bin` に root の所有で置く。リリースのバイナリを macOS でビルドすることは変わらない)

## 文脈

[0012](0012-split-monitor-and-display.md) で監視側と表示側を分けたので、監視側 (`pochi` の CLI とエージェント) は
GUI を持たないデーモンと CLI として言語を選べる。
[0002](0002-swift-and-web-rendering.md) が Go の案 (C) を退けた理由は「全画面・常駐・スリープ抑止がブラウザ頼みになる」で、
表示側の事情だった。

監視側の仕事を、依存を増やさない方針 ([overview.md](../design/overview.md#設計の方針)) の下で比べると次のとおり。

| 監視側の仕事 | Go | Swift |
|---|---|---|
| manifest フローのコールバック受け (#4)・HTTP + SSE の配信 (#15) | `net/http` | 標準に HTTP サーバーが無い。`NWListener` の上に自作するか、依存を足す |
| GitHub App の JWT (RS256) (#5) | `crypto/rsa`・`encoding/pem` | Security.framework |
| runner と設定リポジトリの tarball の展開 (#6・#10) | `archive/tar`・`compress/gzip` | `tar` コマンドを呼ぶか、自作する |
| YAML の読み込み (#9) | 依存が 1 つ要る | 依存が 1 つ要る |
| CPU・メモリ・熱状態 (#14) | cgo で macOS の API を呼ぶ | `host_statistics64`・`ProcessInfo.thermalState` を直接呼べる |
| 配るもの | ランタイムの要らない単一バイナリ | 単一バイナリ |
| CI | macOS に依存する部分以外は Linux で回せる | macOS が必須 |

## 決定

**監視側は Go で書く。**

- 標準ライブラリで足りるものには依存を足さない、という方針は続ける
- macOS の API が要る部分 (CPU・メモリ・熱状態) は、darwin 専用のファイル (cgo) に閉じ込める。それ以外は OS に依存しない形で書き、Linux でもテストできるようにする
- 表示側の言語はこの ADR では決めない (M4 で別の ADR にする)。標準 renderer がビルド不要の素の JS であること ([0008](0008-replaceable-renderer.md)) は変わらない

### 却下した案

- **Swift**: M0 の骨格 (#35) をそのまま使え、#14 は素直に書ける。しかし HTTP サーバーを自作することになり、
  別端末からの閲覧 (#21) で LAN に公開すると、自作部分がそのまま攻撃面になる。#35 の中身は状態の語彙だけなので、作り直しのコストは小さい
- **Node**: 標準で揃うものが多く、renderer と言語を揃えやすい。しかし各 Mac にランタイムが要り、`_pochi` の LaunchDaemon から使う
  ランタイムの置き場所と版の追随という問題が増える

## 影響

- M0 の骨格 (#35) を Go で作り直す (M0')。Swift の骨格・CI の `swift` ジョブ・Swift の dependabot は外し、表示アプリの殻は M4 で入れ直す
- CI は監視側の大半を Linux で回し、darwin 専用の部分だけ macOS でビルドとテストをする
- cgo を使うので、リリースのバイナリは macOS でビルドする。Homebrew で配る方針 ([0002](0002-swift-and-web-rendering.md)) は続ける
- #14 (CPU・熱状態) は、M0' のときに cgo で取れることを小さく試して確かめる
- YAML の依存をどれにするか (または設定を別の形式にするか) は #9 で決める

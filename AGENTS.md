# AGENTS.md

pochi で作業する AI エージェント (Claude Code・Codex など) に共通する、リポジトリ固有の文脈の正本。
開発フロー (ブランチ・PR・コミット規約) は [CONTRIBUTING.md](CONTRIBUTING.md) にあり、ここには写さない。
`CLAUDE.md` はこのファイルを読み込むだけの入口なので、追記はこちらへ行う。

## 現状

- 目的と全体設計は [docs/design/overview.md](docs/design/overview.md)。pochi は監視側 (CLI とエージェント) と
  表示側 (表示アプリと renderer) に分かれ、状態プロトコルと設定リポジトリの `display/` だけでつながる
  ([0012](docs/decisions/0012-split-monitor-and-display.md))。監視側は Go で書く
  ([0013](docs/decisions/0013-monitor-in-go.md))。表示アプリの殻は M4 で決める
- M0 の骨格 (Swift Package・CI の `swift` ジョブ・テスト・dependabot) が入っているが、これは 0013 より前のもので、
  M0' で Go の骨格に置き換えるまでの暫定。中身があるのは `PochiKit` の状態の語彙だけ。
  **M0' が済むまで M1 以降の実装 (#4〜) には着手しない**。各マイルストーンの範囲は overview.md の表を参照
- [0001](docs/decisions/0001-record-decisions-and-defer-stack.md) が「CLAUDE.md の検証コマンド」と書く箇所は、
  いまはこのファイルの「検証コマンド」節を指す
- 描画 (renderer) はビルド不要の素の JS で、npm の依存は持たない
  ([0008](docs/decisions/0008-replaceable-renderer.md))

## 検証コマンド

CI の `swift` / `lint` / `pr-policy` ジョブと同じ:

```bash
swift build
swift test
shellcheck scripts/*.sh
actionlint
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
```

`Package.swift` の `swift-tools-version` は、ci.yml の `swift` ジョブの `runs-on` に入っている Xcode で通る版に
合わせてある。上げるときはイメージ側の Swift の版を先に確かめる。

## 構成

- `Package.swift` — Swift Package の定義。依存を足したら `Package.resolved` もコミットする
- `Sources/pochi/` — CLI と `pochi agent` (1 つの実行ファイル)
- `Sources/PochiKit/` — CLI・エージェント・表示アプリが共有するライブラリ
- `Sources/PochiDisplay/` — 表示アプリ (殻。実装は M4)
- `Tests/` — Swift Testing によるテスト (`<ターゲット名>Tests/`)
- `docs/design/` — 設計の叩き台
- `docs/decisions/` — ADR (状態 / 文脈 / 決定 / 影響)。設計判断はここへ残す
- `scripts/` — CI とローカルで共用する検査スクリプト
- `.github/workflows/freshness.yml` — 週次のリンク切れ検知。検知結果は label:freshness の Issue に起票される

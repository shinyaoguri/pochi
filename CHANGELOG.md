# Changelog

このプロジェクトの主な変更を記録する。形式は [Keep a Changelog](https://keepachangelog.com/ja/1.1.0/) に倣う。

## [Unreleased]

### Added

- リポジトリの雛形 (README・CLAUDE.md・CONTRIBUTING.md・ADR・CI・Issue / PR テンプレート)
- エージェント共通の規約ファイル `AGENTS.md` (CLAUDE.md の内容を移し、CLAUDE.md は読み込むだけの入口にした)
- Swift Package の骨格 (`pochi`・`PochiKit`・`PochiDisplay`) と、CI の `swift` ジョブ・Swift の dependabot
- 初期設計の叩き台 (`docs/design/`) と設計判断 0002〜0006 (スタック・GitOps・GitHub App 認証・セキュリティ方針・ジョブ状態の取得元)
- 設計判断 0012・0013 (監視側と表示側を分ける、監視側を Go で書く)。0002・0003・0008 の一部を置き換え、設計の叩き台を改訂した
- 監視側の Go の骨格 (`cmd/pochi`・`internal/protocol`・`internal/host`) と、CI の `go-linux`・`go-macos` ジョブ・Go の dependabot。
  ディレクトリの置き方は設計判断 0014。cgo で CPU・メモリ・熱状態が取れることを確かめた

### Removed

- Swift Package の骨格と、CI の `swift` ジョブ・Swift の dependabot (Go の骨格に置き換えた。表示アプリの殻は M4 で入れ直す)

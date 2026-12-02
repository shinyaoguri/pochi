# Changelog

このプロジェクトの主な変更を記録する。形式は [Keep a Changelog](https://keepachangelog.com/ja/1.1.0/) に倣う。

## [Unreleased]

### Added

- リポジトリの雛形 (README・CLAUDE.md・CONTRIBUTING.md・ADR・CI・Issue / PR テンプレート)
- エージェント共通の規約ファイル `AGENTS.md` (CLAUDE.md の内容を移し、CLAUDE.md は読み込むだけの入口にした)
- Swift Package の骨格 (`pochi`・`PochiKit`・`PochiDisplay`) と、CI の `swift` ジョブ・Swift の dependabot
- 初期設計の叩き台 (`docs/design/`) と設計判断 0002〜0006 (スタック・GitOps・GitHub App 認証・セキュリティ方針・ジョブ状態の取得元)

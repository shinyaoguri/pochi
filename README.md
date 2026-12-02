# pochi

macOS で動く GitHub Actions のセルフホストランナーを、簡単に構築・運用するための支援ツールです (開発中)。
ランナーの構成とキャラクターを Mac ごとの設定リポジトリで管理し、ジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

## 構成

- `Sources/` — Swift Package のソース (`pochi`: CLI とエージェント / `PochiKit`: 共有ライブラリ / `PochiDisplay`: 表示アプリ)
- `Tests/` — テスト
- `docs/design/` — 設計の叩き台 (全体像は [overview.md](docs/design/overview.md))
- `docs/decisions/` — 設計判断の記録 (ADR)
- `scripts/` — CI とローカルで共用する検査スクリプト

## 開発

開発フローと検証コマンドは [CONTRIBUTING.md](CONTRIBUTING.md) を参照。

## License

[MIT](LICENSE)

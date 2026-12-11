# pochi

macOS で動く GitHub Actions のセルフホストランナーを、簡単に構築・運用するための支援ツールです (開発中)。
ランナーの構成とキャラクターを Mac ごとの設定リポジトリで管理し、ジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

## 導入

ランナーにする Mac で、ビルドして置き、初期設定します。手順の詳細・更新・取り除き方は [docs/guide/install.md](docs/guide/install.md)。

```bash
go build -o pochi ./cmd/pochi
sudo ./pochi install
sudo pochi init --org <org>
```

## 構成

- `cmd/pochi/`・`internal/` — 監視側 (CLI とエージェント) の Go のソースとテスト
- `docs/guide/` — 使い方 (導入・更新・取り除き)
- `docs/design/` — 設計の叩き台 (全体像は [overview.md](docs/design/overview.md))
- `docs/decisions/` — 設計判断の記録 (ADR)
- `scripts/` — CI とローカルで共用する検査スクリプト

## 開発

開発フローと検証コマンドは [CONTRIBUTING.md](CONTRIBUTING.md) を参照。

## License

[MIT](LICENSE)

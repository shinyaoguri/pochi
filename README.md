# pochi

macOS で動く GitHub Actions のセルフホストランナーを、簡単に構築・運用するための支援ツールです (開発中)。
ランナーの構成とキャラクターを Mac ごとの設定リポジトリで管理し、ジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

## 導入

ランナーにする Mac に pochi を置き、初期設定します。pochi は [Releases](https://github.com/shinyaoguri/pochi/releases) から取るか、
手元でビルドします (まだ版が出ていない間はビルドだけ)。取り方・更新・取り除き方は [docs/guide/install.md](docs/guide/install.md)。

```bash
sudo ./pochi install
sudo pochi init --org <org>
```

キャラクターを画面に出すには、表示アプリを入れます。手順は [docs/guide/display-app.md](docs/guide/display-app.md)。
同じ画面を、別の端末のブラウザからも見られます (既定では見せません)。手順は [docs/guide/lan-view.md](docs/guide/lan-view.md)。

## 構成

- `cmd/pochi/`・`internal/` — 監視側 (CLI とエージェント) の Go のソースとテスト
- `app/` — 表示アプリの殻 (Swift)
- `renderer/` — 標準 renderer (描画)
- `docs/guide/` — 使い方 (導入・更新・取り除き・ランナーを使い始める・表示アプリ・別の端末からの閲覧・設定の抜けの検査)
- `docs/design/` — 設計の叩き台 (全体像は [overview.md](docs/design/overview.md))
- `docs/decisions/` — 設計判断の記録 (ADR)
- `scripts/` — CI とローカルで共用するスクリプト

## 開発

開発フローと検証コマンドは [CONTRIBUTING.md](CONTRIBUTING.md) を参照。

## License

[MIT](LICENSE)

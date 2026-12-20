# pochi

macOS で動く GitHub Actions のセルフホストランナーを、簡単に構築・運用するための支援ツールです (開発中)。
ランナーの構成とキャラクターを Mac ごとの設定リポジトリで管理し、ジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

**[公式サイト](https://shinyaoguri.github.io/pochi/)** で、[表示アプリを試し](https://shinyaoguri.github.io/pochi/#demo)、[公開版のインストール手順](https://shinyaoguri.github.io/pochi/#install)を確認できます。

## 全体像

使うのに、このリポジトリを clone・fork する必要はありません。管理者は [Releases](https://github.com/shinyaoguri/pochi/releases) の配布物をランナーにする Mac に入れ、
Mac ごとに次の 2 つを organization に用意します。

- **GitHub App** — その Mac のエージェントが、ランナーを登録し、設定リポジトリとジョブの情報を読むためのもの。`pochi setup` がブラウザで作ります
- **設定リポジトリ** — その Mac のランナーの構成 (`pochi.yaml`) とキャラクター (`display/`) の正本。
  `gh` 本体は `pochi setup` がジョブの道具として入れます (前もって入れなくてよい)。管理者が Mac の `gh` にログインしていれば、
  `pochi setup` が [pochi-config-template](https://github.com/shinyaoguri/pochi-config-template) から作り、その Mac の `pochi.yaml` を書きます。
  ログインしていないか作れないときは、`pochi setup` が作り方と、作れる人に頼む内容を表示します

対象は Apple シリコン (M1 以上) の Mac です。どの Mac も同じ手順で、ほかの Mac とは独立して管理します。

## Mac を用意する人 (管理者)

公開中の版では、まずコマンドでランナーを入れます。キャラクターを見る場合だけ表示アプリを追加します。
[アプリからの初回導入](https://github.com/shinyaoguri/pochi/issues/376) は検証中です。

**公開中の版を入れるときは、[最新のリリース](https://github.com/shinyaoguri/pochi/releases/latest) のノートのリンクから、その版のタグの手順に従います。**
このリポジトリの `docs/` は main の版で、次のリリースに合わせて書き換わるため、配布物の名前などが公開中の版と違うことがあります。

ランナーにする Mac で `sudo` を使えるアカウント (macOS の管理者) が要ります。使えないときは、その Mac の管理者に導入を依頼します。

1. ランナーにする Mac で、次の 1 行を実行する。配布物を取ってチェックサムを確かめ、`pochi setup` で pochi を置き、GitHub App の作成、設定リポジトリの用意、
   ランナーの登録とサービス化を行い、ランナーが GitHub に接続したことまで確かめます。途中で止まっても、同じコマンドで続きから進みます。
   `setup.sh` を添付していない版 (v0.2.1 まで) では `curl: (22) ... 404` で止まるので、上のとおり、その版のタグの手順に従います

   ```bash
   curl -fsSL -o pochi-setup.sh https://github.com/shinyaoguri/pochi/releases/latest/download/setup.sh && sh pochi-setup.sh --org <org>
   ```

2. 任意で、キャラクターを画面に出す表示アプリを入れる。同じ画面を別の端末のブラウザから見ることもできます (既定では見せません)

手順は [導入・更新・取り除き](docs/guide/install.md)・[表示アプリ](docs/guide/display-app.md)・[別の端末からの閲覧](docs/guide/lan-view.md)・
[設定の抜けの検査](docs/guide/doctor.md)・[保守の前の休止](docs/guide/maintenance.md) にあります。ランナーをどのリポジトリに使わせるか (runner group) は [ランナーを使い始める](docs/guide/using-runners.md)。

## ジョブを流す人

使いたいリポジトリのワークフローで、ジョブの `runs-on` にランナーのラベルを書きます。

```yaml
jobs:
  test:
    runs-on: [self-hosted, macOS, ARM64]
```

`pochi.yaml` で足したラベルも使えます。ジョブは `sudo` のできないユーザーで動くので、要る道具は管理者に入れてもらいます。
詳しくは [ランナーを使い始める](docs/guide/using-runners.md)。

## 変更がどう届くか

| 変えるもの | どこを変えるか | Mac に届くまで |
|---|---|---|
| ランナーの構成・キャラクター | その Mac の設定リポジトリ (`pochi.yaml`・`display/`) を PR で直して main へマージ | 自動。エージェントが既定では 1 分ごとに取りに来て反映する |
| pochi 本体 (CLI とエージェント) | このリポジトリ | 下の 3 段を経る。既定は手で適用し、設定リポジトリで版を選ぶこともできる |
| 表示専用ユーザーの表示アプリ | このリポジトリ | 本体と同じ版に pochi が揃える (人は入れ替えない) |
| 自分で `/Applications` に置いた表示アプリ | このリポジトリ | 手で入れ替える ([表示アプリ の「更新する・取り除く」](docs/guide/display-app.md#更新する取り除く)) |
| actions/runner | GitHub | ランナーが自分で更新する。pochi は関わらない |

pochi 本体の修正は、次の順に進みます。

1. **このリポジトリの main へのマージ** — まだどの Mac にも届きません
2. **リリースの公開** — [Releases](https://github.com/shinyaoguri/pochi/releases) に配布物ができます。導入済みの Mac は、これだけでは変わりません
3. **各 Mac への適用** — Mac ごとに、次のどちらかで行います
   - **手で (既定)**: 管理者がその Mac で `sudo pochi setup` を実行すると、最新の版を取って確かめ、置き直します。
     手順は [導入・更新・取り除き の「更新する」](docs/guide/install.md#更新する)
   - **設定リポジトリで版を選ぶ**: その Mac の `pochi.yaml` に `update.version` (固定の版か `latest`) を書いて main へ入れると、
     エージェントがジョブの合間にその版へ更新します。v0.3.0 より前の版のままの Mac に先に書くと、設定の同期が止まります。
     書く前に [設定リポジトリで更新する の「使い始める前に」](docs/guide/update.md#使い始める前に) を読みます

表示専用ユーザー (`pochi display-user on`) の表示アプリは pochi が置いたもので、どちらの方法で本体を更新しても、そのあとで同じ版に揃います
([表示アプリ の「表示アプリの更新」](docs/guide/display-app.md#表示アプリの更新))。

## 構成

- `cmd/pochi/`・`internal/` — 監視側 (CLI とエージェント) の Go のソースとテスト
- `app/` — 表示アプリの殻 (Swift)
- `website/` — 公式サイト (デモとインストール手順を載せ、詳しいガイドは GitHub の公開タグへ案内する)
- `renderer/` — 標準 renderer (描画)
- `templates/config/` — 設定リポジトリの雛形 (pochi-config-template の中身の正本)
- `docs/guide/` — 使い方 (導入・更新・取り除き・ランナーを使い始める・表示アプリ・別の端末からの閲覧・設定の抜けの検査)
- `docs/design/` — 設計の叩き台 (全体像は [overview.md](docs/design/overview.md))
- `docs/decisions/` — 設計判断の記録 (ADR)
- `scripts/` — CI とローカルで共用するスクリプト

## 開発

開発フローと検証コマンドは [CONTRIBUTING.md](CONTRIBUTING.md) を参照。

## License

[MIT](LICENSE)

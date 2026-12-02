# pochi 全体設計

pochi は、macOS で動く GitHub Actions のセルフホストランナーを簡単に構築・運用するための支援ツールです。
ランナーのジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

想定する利用者は、自分と研究室です。OSS として公開して開発します。

## 前提

- 対象 OS は macOS だけ ([ADR-0002](../decisions/0002-swift-and-web-rendering.md))
- ランナーは repo 単位と org 単位の両方に対応する。1 台の Mac に複数のランナーを置いてもよい
- **物理マシン 1 台にキャラクター 1 体**を割り当てる。1 台のマシンに複数のランナーがあれば、1 体のキャラクターが複数のジョブを同時に抱える
- 設定はすべて 1 つの設定リポジトリで管理し、遠隔から変更できる ([ADR-0003](../decisions/0003-gitops-config-repository.md))
- セキュリティは研究室での性善説を前提に、使い勝手を落とさない範囲で対策する ([ADR-0005](../decisions/0005-security-baseline.md))

## 構成要素

```
GitHub
├── 設定リポジトリ (研究室で 1 つ)  … machines/*.yaml・characters/*・pochi.yaml
├── GitHub App (研究室で 1 つ)       … 秘密鍵はマシンごとに発行
└── Actions API / ランナーサービス
        ▲  1 分ごとに pull・API の補完
        │
各 Mac
├── pochi CLI           … 初期設定 (init / app create / runner add など)
├── pochi エージェント   … LaunchDaemon (_pochi ユーザー)
│   ├── 設定の取得と、ランナー構成・キャラクターの反映 (リコンサイル)
│   ├── ジョブ状態の収集 (ランナーのログ + API)
│   ├── ホストの負荷の収集
│   └── 状態の配信 (WebSocket・localhost)
├── actions/runner × N  … LaunchDaemon (_pochi ユーザー)
└── pochi 表示アプリ     … メニューバー常駐 + 全画面の WKWebView (PixiJS で描画)
```

| 要素 | 実装 | 役割 |
|---|---|---|
| CLI | Swift | GitHub App の作成、ランナーの導入・登録・削除、サービス化、`init`・`validate`・`doctor` |
| エージェント | Swift | 設定リポジトリとの同期、ランナー構成の反映、状態の収集と配信 |
| 表示アプリ | Swift (AppKit) + WKWebView | 全画面表示、スリープ抑止、メニューバーからの操作 |
| 描画 | TypeScript + PixiJS | キャラクターパックを読み込み、状態に応じて動かす |

CLI とエージェントは同じ Swift Package の中で、ロジックを共有します。

## データの流れ

1. エージェントが設定リポジトリから `machines/<id>.yaml` と、そこで指定されたキャラクターパックを取得する ([config-repo.md](config-repo.md))
2. ランナーの実際の構成を設定に揃える (登録・削除・ラベル変更)
3. ランナーのログを監視し、ジョブを受け取った・終わったなどのイベントを拾う。リポジトリ名や結果は API で補完する ([ADR-0006](../decisions/0006-job-status-sources.md))
4. CPU・メモリ・熱状態を定期的に取得する
5. 1〜4 をまとめた状態を WebSocket で配信する ([state-protocol.md](state-protocol.md))
6. 描画側はキャラクターパックの宣言に従ってキャラクターを動かす ([character-pack.md](character-pack.md))

状態の配信と描画を分けてあるので、将来は同じ画面を別の端末からも見られます。

## マイルストーン

| MS | 内容 |
|---|---|
| M0 基盤 | Swift Package と Web フロントの骨格、CI |
| M1 セットアップ CLI | GitHub App、ランナーの登録・削除、サービス化、`pochi init` |
| M2 設定リポと GitOps | 設定のスキーマと検証、pull と反映 |
| M3 収集と配信 | ジョブ状態・負荷の収集、状態プロトコル v1 の配信 |
| M4 全画面表示 | 表示アプリ、PixiJS での描画、標準キャラクター |
| M5 キャラクターパック | パックの読み込み・ホットリロード・配布 |
| Backlog | `pochi doctor`、別端末からの閲覧、JIT ランナー、Lottie / Spine 対応 |

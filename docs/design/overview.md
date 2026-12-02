# pochi 全体設計

pochi は、macOS で動く GitHub Actions のセルフホストランナーを簡単に構築・運用するための支援ツールです。
ランナーのジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

想定する利用者は、自分と研究室です。OSS として公開して開発します。

## 想定する使い方

- 研究室に 1 台以上の Mac を分散して置き、それぞれにディスプレイをつなぐ
- どの Mac も organization のセルフホストランナーで、1 台ごとに独立して管理する ([ADR-0011](../decisions/0011-independent-machines.md))
- 1 台にランナーが複数あっても、キャラクターは 1 体

## 前提

- 対象 OS は macOS だけ ([ADR-0002](../decisions/0002-swift-and-web-rendering.md))
- ランナーは org 単位だけに対応する ([ADR-0010](../decisions/0010-org-runners-only-in-v1.md))。1 台の Mac に複数のランナーを置いてもよい
- **物理マシン 1 台にキャラクター 1 体**を割り当てる。1 台のマシンに複数のランナーがあれば、1 体のキャラクターが複数のジョブを同時に抱える ([ジョブの見せ方](character-pack.md#ジョブの見せ方))
- 設定は Mac ごとに 1 つの設定リポジトリで管理し、遠隔から変更できる ([ADR-0003](../decisions/0003-gitops-config-repository.md)・[ADR-0011](../decisions/0011-independent-machines.md))
- セキュリティは研究室での性善説を前提に、使い勝手を落とさない範囲で対策する ([ADR-0005](../decisions/0005-security-baseline.md))

## 設計の方針

**軽量・単純・堅牢**を優先します。迷ったら次に従います。

- 部品と依存を増やさない。標準の仕組み (launchd・HTTP・macOS の API) で足りるなら外部ライブラリを入れない
- 公式に文書化されたものだけに依存する (例: ランナーのログではなく job hooks — [ADR-0007](../decisions/0007-job-status-from-runner-hooks.md))
- どこかが落ちても、ほかは動き続ける。ランナーはエージェントが止まってもジョブを続け、表示アプリはエージェントにつながらなくても `offline` を描き続ける
- 操作は冪等にする。設定の反映は「1 リビジョン丸ごとを検証してから差し替える」「変わったランナーは作り直す」で、どの状態からでも同じ手順で収束させる
- 描画は差し替えられる部品として切り離す ([ADR-0008](../decisions/0008-replaceable-renderer.md))

## 構成要素

```
GitHub
├── 設定リポジトリ (Mac ごとに 1 つ)  … pochi.yaml・characters/*
├── GitHub App (Mac ごとに 1 つ)       … 秘密鍵はその Mac にだけ置く
└── Actions API / ランナーサービス
        ▲  1 分ごとに pull・API の補完
        │
各 Mac
├── pochi (1 つのバイナリ)
│   ├── CLI のサブコマンド   … 初期設定 (init / app create / runner add など)
│   └── pochi agent         … LaunchDaemon (_pochi ユーザー)
│       ├── 設定の取得と、ランナー構成の反映 (リコンサイル)
│       ├── ジョブ状態の収集 (job hooks + API)
│       ├── ホストの負荷の収集
│       └── 状態・renderer・キャラクターパックの配信 (HTTP + SSE・localhost)
├── actions/runner × N       … LaunchDaemon (_pochi ユーザー)。job hooks でエージェントへ通知
└── pochi 表示アプリ          … メニューバー常駐 + 全画面の WKWebView (renderer を読み込むだけの殻)
```

| 要素 | 実装 | 役割 |
|---|---|---|
| CLI | Swift (`pochi` のサブコマンド) | GitHub App の作成、ランナーの導入・登録・削除、サービス化、`init`・`validate`・`doctor` |
| エージェント | Swift (`pochi agent`) | 設定リポジトリとの同期、ランナー構成の反映、状態の収集と配信 |
| 表示アプリ | Swift (AppKit) + WKWebView | 全画面表示、スリープ抑止、メニューバーからの操作。描画は renderer に任せる |
| renderer | 静的 Web バンドル (標準はビルド不要の JS + Canvas 2D) | 状態プロトコルを読み、キャラクターを動かす。差し替え可能 |

CLI とエージェントは 1 つのバイナリで、配るもの・版を合わせるものを 1 つに保ちます。

## データの流れ

1. エージェントが設定リポジトリの最新コミットを確かめ、変わっていれば tarball を取得して検証する ([config-repo.md](config-repo.md))
2. ランナーの実際の構成を設定に揃える (登録・削除。変わったランナーは作り直す)
3. ランナーの job hooks から、ジョブを受け取った・終わったというイベントと、誰が起こしたジョブかを受け取る。結果や URL は API で補完する ([ADR-0007](../decisions/0007-job-status-from-runner-hooks.md))
4. CPU・メモリ・熱状態を定期的に取得する
5. 1〜4 をまとめた状態を HTTP + SSE で配信する ([state-protocol.md](state-protocol.md))
6. renderer は状態に応じてキャラクターを動かす。標準 renderer はキャラクターパックの宣言に従う ([character-pack.md](character-pack.md))

状態の配信と描画を分けてあるので、描画を作り替えても本体は変わらず、将来は同じ画面を別の端末からも見られます。

## マイルストーン

| MS | 内容 |
|---|---|
| M0 基盤 | Swift Package の骨格、CI |
| M1 セットアップ CLI | GitHub App、ランナーの登録・削除、サービス化、`pochi init` |
| M2 設定リポと GitOps | 設定のスキーマと検証、pull と反映 |
| M3 収集と配信 | job hooks・API・負荷の収集、状態プロトコル v1 の配信 |
| M4 全画面表示 | 表示アプリ (殻)、標準 renderer、標準キャラクター |
| M5 キャラクターパック | パックの読み込み・ホットリロード・配布 |
| Backlog | `pochi doctor`、別端末からの閲覧、JIT ランナー、renderer の設定リポジトリ経由の配布、PAT 対応、repo 単位のランナー、キャラクター同士の連携 |

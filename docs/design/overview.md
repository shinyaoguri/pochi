# pochi 全体設計

pochi は、macOS で動く GitHub Actions のセルフホストランナーを簡単に構築・運用するための支援ツールです。
ランナーのジョブの状態とマシンの負荷を、キャラクターが働く様子として全画面に表示します。

想定する利用者は、自分と研究室です。OSS として公開して開発します。

pochi は次の 2 つに分かれます ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。

- **監視側** (`pochi` の CLI とエージェント): ランナーの導入・登録・リコンサイルと、ジョブ状態・負荷の収集。結果を[状態プロトコル](state-protocol.md)で配る。GUI は持たない
- **表示側** (表示アプリと renderer): 状態プロトコルを読み、キャラクターを描くクライアントの 1 つ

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

- 部品と依存を増やさない。標準の仕組み (launchd・HTTP・macOS の API・言語の標準ライブラリ) で足りるなら外部ライブラリを入れない
- 公式に文書化されたものだけに依存する (例: ランナーのログではなく job hooks — [ADR-0007](../decisions/0007-job-status-from-runner-hooks.md))
- どこかが落ちても、ほかは動き続ける。ランナーはエージェントが止まってもジョブを続け、表示アプリはエージェントにつながらなくても `offline` を描き続ける
- 操作は冪等にする。設定の反映は「1 リビジョン丸ごとを検証してから差し替える」「変わったランナーは作り直す」で、どの状態からでも同じ手順で収束させる
- 監視側は表示の語彙を持たない。表示側とは状態プロトコルと設定リポジトリの `display/` のファイルだけでつなぐ ([ADR-0012](../decisions/0012-split-monitor-and-display.md))
- 描画は差し替えられる部品として切り離す ([ADR-0008](../decisions/0008-replaceable-renderer.md))。標準 renderer の中でも、描画はレイヤーごとのプラグインに分ける ([ADR-0027](../decisions/0027-renderer-host-and-layer-plugins.md))

## 構成要素

```
GitHub
├── 設定リポジトリ (Mac ごとに 1 つ)  … pochi.yaml・display/*
├── GitHub App (Mac ごとに 1 つ)       … 秘密鍵はその Mac にだけ置く
└── Actions API / ランナーサービス
        ▲  1 分ごとに pull・API の補完
        │
各 Mac
├── pochi (1 つのバイナリ)        … 監視側
│   ├── CLI のサブコマンド   … 初期設定 (init / app create / runner add など)
│   └── pochi agent         … LaunchDaemon (_pochi ユーザー)
│       ├── 設定の取得と、ランナー構成の反映 (リコンサイル)
│       ├── ジョブ状態の収集 (job hooks + API)
│       ├── ホストの負荷の収集
│       └── 状態と display/ の配信 (HTTP + SSE・localhost。別の端末に見せるときは、トークン必須の待ち受けを足す)
├── actions/runner × N       … LaunchDaemon (_pochirunner ユーザー。ジョブもこのユーザーで動く)。job hooks でエージェントへ通知
└── pochi 表示アプリ          … 表示側。メニューバー常駐 + 全画面表示 (同梱の renderer を読み込むだけの殻)
```

| 要素 | 実装 | 役割 |
|---|---|---|
| CLI | Go (`pochi` のサブコマンド) | GitHub App の作成、ランナーの導入・登録・削除、サービス化、`init`・`validate`・`doctor`・`lan` |
| エージェント | Go (`pochi agent`) | 設定リポジトリとの同期、ランナー構成の反映、状態の収集と配信、`display/` をそのまま配る |
| 表示アプリ | Swift (AppKit) + WKWebView (`app/`。[ADR-0029](../decisions/0029-display-app-shell.md)) | 全画面表示、スリープ抑止、メニューバーからの操作。renderer を同梱し、描画は renderer に任せる |
| renderer | 静的 Web バンドル (標準はビルド不要の JS のホスト + レイヤープラグイン — [renderer.md](renderer.md)) | 状態プロトコルと `display/` を読み、背景・キャラクター・吹き出しを重ねて動かす。プラグインの描画は好きな Web 技術で書け、renderer ごと差し替えもできる |

CLI とエージェントは 1 つのバイナリで、配るもの・版を合わせるものを 1 つに保ちます。
監視側の言語は [ADR-0013](../decisions/0013-monitor-in-go.md)、表示アプリの殻は [ADR-0029](../decisions/0029-display-app-shell.md) で決めました。

エージェントは `_pochi`、ランナー (とジョブ) は `_pochirunner` のユーザーの LaunchDaemon として、`pochi service` で登録します。ユーザーの作り方、データ・秘密情報・ログの置き場、
管理者権限が要る操作の見せ方は [ADR-0017](../decisions/0017-launchdaemon-service-layout.md) と、ユーザーを分けた [ADR-0036](../decisions/0036-separate-runner-user.md) にあります。
ランナーの取得・登録・削除は `pochi runner` が行います。トークンは `_pochi` が取り、ランナーのディレクトリは `_pochirunner` として触ります。配布物の確かめ方、名前の決め方、
pochi が作ったランナーを見分ける印は [ADR-0020](../decisions/0020-runner-install-and-registration.md) にあります。
ジョブが当てにしてよい道具 (標準環境) は、GitHub 公式の macOS ランナーと比べて [runner-environment.md](runner-environment.md) で定義しています ([ADR-0041](../decisions/0041-runner-standard-environment.md))。
`pochi doctor` は、FileVault・共有サービス・置き場の権限などの抜けを調べます。警告だけで、何も変えません ([ADR-0032](../decisions/0032-doctor.md))。

## データの流れ

1. エージェントが設定リポジトリの最新コミットを確かめ、変わっていれば tarball を取得して検証する ([config-repo.md](config-repo.md))
2. ランナーの実際の構成を設定に揃える (登録・削除。変わったランナーは作り直す)
3. ランナーの job hooks から、ジョブを受け取った・終わったというイベントと、誰が起こしたジョブかを受け取る。結果や URL は API で補完する ([ADR-0007](../decisions/0007-job-status-from-runner-hooks.md)・[ADR-0022](../decisions/0022-job-info-from-api.md))
4. CPU・メモリ・熱状態を定期的に取得する
5. 1〜4 をまとめた状態を HTTP + SSE で配信する。設定リポジトリの `display/` も、中身を解釈せずにそのまま配る ([state-protocol.md](state-protocol.md))
6. 表示側の renderer は状態に応じてキャラクターを動かす。標準 renderer は `display/` に置いたキャラクターパック・シーンパックの宣言に従う ([character-pack.md](character-pack.md)・[renderer.md](renderer.md))

1〜5 が監視側、6 が表示側です。状態の配信と描画を分けてあるので、描画を作り替えても監視側は変わらず、同じ画面を別の端末のブラウザからも見られます (既定では見せません — [ADR-0033](../decisions/0033-lan-view.md))。

## マイルストーン

M1〜M3 は監視側、M4・M5 は表示側の作業です。表示側は状態プロトコルの JSON Schema に沿った fixture を相手にすれば、M3 を待たずに進められます。

| MS | 内容 |
|---|---|
| M0 基盤 | Swift Package の骨格、CI (完了。M0' で置き換えた) |
| M0' 監視側の骨格 | Go の骨格・CI・dependabot、CPU・熱状態の取得を試す ([ADR-0013](../decisions/0013-monitor-in-go.md)・[ADR-0014](../decisions/0014-repository-layout.md)。完了) |
| M1 セットアップ CLI | GitHub App、ランナーの登録・削除、サービス化、`pochi init` (`sudo pochi init --org <org>` で、App の作成からランナーの LaunchDaemon までを通す — [ADR-0025](../decisions/0025-init-and-machine-settings.md)) |
| M2 設定リポと GitOps | 設定のスキーマと検証、pull と反映 |
| M3 収集と配信 | job hooks・API・負荷の収集、状態プロトコル v1 の配信 |
| M4 全画面表示 | 表示アプリの殻の選定と実装、標準 renderer、標準キャラクター |
| M5 キャラクターパック | パックの読み込み・ホットリロード、`display/` からの読み込み |
| Backlog | 複数のマシンを並べて見る画面、JIT ランナー (見送り中。見直す条件は [ADR-0034](../decisions/0034-defer-jit-runners.md))、renderer の設定リポジトリ経由の配布、PAT 対応、repo 単位のランナー、キャラクター同士の連携 |

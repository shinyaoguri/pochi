# AGENTS.md

pochi で作業する AI エージェント (Claude Code・Codex など) に共通する、リポジトリ固有の文脈の正本。
開発フロー (ブランチ・PR・コミット規約) は [CONTRIBUTING.md](CONTRIBUTING.md) にあり、ここには写さない。
`CLAUDE.md` はこのファイルを読み込むだけの入口なので、追記はこちらへ行う。

<!-- repo-core:begin sha256=db4c0334333a 生成物。直すのは shinyaoguri/claude-plugins の plugins/repo-standards/core/core.md -->
## 共通の核

shinyaoguri のリポジトリに共通する最低限の規約。**食い違うときは、この節の外に書いたリポ固有の規約が優先する。**

1. 変更は Issue から始め、PR 本文の `Closes #N` で閉じる (コミット側に書くと squash で消える)。閉じる Issue が無い例外には `no-issue` ラベルを付ける。CI が紐づけを見ていないリポでは任意
2. main へは PR と CI を通してだけ入れる。直接 push・force push・検査の迂回をしない
3. ブランチは `<type>/<短い説明>`。PR タイトルとコミットは Conventional Commits (`<type>(<scope>): <要約>`。type は feat / fix / docs / refactor / test / chore / ci / perf / build)。squash merge なので、PR タイトルがそのまま履歴になる
4. 1 PR は 1 つの説明で筋が通る範囲にする。途中で見つけた問題は、根本原因が同じなら同じ PR で直し、違えば起票する
5. 着手したら Issue に `status: in progress` を付け、merge か中断で外す
6. プラン・経過・決定は、会話や記憶ではなく Issue / PR に残す。PR 本文には目的・変更点・確認方法を書く
7. 恒久的な設計判断は ADR に書く。置き場は既にある所 (無ければ `docs/decisions/`)、新しい番号はその決定を扱う Issue の番号にする
8. バグ修正は、失敗する再現テストを先に書く
9. 新しいゲート・フック・ラベル・ワークフローは、塞ぐ実害を Issue で示せるときだけ足す
10. 秘密情報・個人情報・実データを、コミットにも投稿にも載せない
11. エージェントの投稿と、新しく作る Issue / PR の本文には、末尾にエージェント名とモデルの署名を付ける
12. PR 本文が揃い、必須チェックがあるリポでは、指示を待たず `gh pr merge --auto --squash` を掛けてよい。人の判断を待つ PR は Draft にして、理由を先頭に書く
<!-- repo-core:end -->

## 現状

- 対象は Apple シリコン (M1 以上) の Mac だけ。Intel の Mac は考えない ([0037](docs/decisions/0037-apple-silicon-only.md))
- 目的と全体設計は [docs/design/overview.md](docs/design/overview.md)。pochi は監視側 (CLI とエージェント) と
  表示側 (メニューバーとブラウザの renderer) に分かれ、状態プロトコルと設定リポジトリの `display/` だけでつながる
  ([0012](docs/decisions/0012-split-monitor-and-display.md))。監視側は Go で書く
  ([0013](docs/decisions/0013-monitor-in-go.md))。足あとと一覧は Swift の単体実行ファイルを同梱する
  ([0386](docs/decisions/0386-standalone-menubar.md))
- 状態プロトコル v1 が確定している ([state-protocol.md](docs/design/state-protocol.md)・[0023](docs/decisions/0023-state-server.md))。
  `pochi agent` は、負荷 (`internal/host`) と job hooks (`internal/jobhook`) を状態モデル (`internal/state`) へ入れ、
  HTTP + SSE で配る (`internal/server`)。マシン側の設定 (`internal/machine`) があれば、設定の同期 (`internal/configsync`)・
  API による補完 (`internal/jobinfo`)・リコンサイル (`internal/reconcile`) もつなぐ ([0026](docs/decisions/0026-agent-wiring.md)。
  配線は `cmd/pochi/agent_wiring.go`。部品同士は import でつながず、値を写すのは配線の役目)。無ければ hook と負荷だけを配る。
  実機 (実際の organization・sudoers) での確認は残っている (手順は [docs/guide/real-machine-check.md](docs/guide/real-machine-check.md))。各マイルストーンの範囲は overview.md の表を参照
- 導入・更新・修復の入口は `sudo ./pochi setup --org <org>` で、置く (`pochi install`)・初期設定 (`pochi init`)・動作の確認を続けて行う
  ([0039](docs/decisions/0039-setup-as-single-entry.md))。`install` と `init` は setup の段として残っている。`pochi agent` は起動時にマシン側の設定を読む。
  pochi は、GitHub Releases の配布物か手元でビルドしたものを `/usr/local/bin` に root の所有で置き、`sudo pochi uninstall` で取り除く
  ([0025](docs/decisions/0025-init-and-machine-settings.md)・[0028](docs/decisions/0028-distribution-and-uninstall.md)・[docs/guide/install.md](docs/guide/install.md))
- 設定の読み込みと検証 (`internal/config`・`pochi validate`) が入っている。スキーマは [config-repo.md](docs/design/config-repo.md)。
  `pochi validate` は `display/` のパックの書式も見る。**エージェントの同期が使う `config.Load` には入れない** ([0030](docs/decisions/0030-pack-format-v1.md))
- 監視側は標準ライブラリで書き、依存を足すときは理由を PR に書く。
  `pochi.yaml` も YAML ライブラリを使わず、必要な部分集合だけを `internal/config` で読む ([0019](docs/decisions/0019-yaml-subset-and-config-template.md))。
  macOS の API を呼ぶ部分は `_darwin.go` (cgo) に閉じ込め、darwin 以外と cgo 無しではスタブを返すようにして、Linux でも
  C コンパイラの無い Mac でもビルド・テストできる形を保つ。負荷を取れないビルドは `pochi setup`・`pochi install`・`pochi init` が止める
- [0001](docs/decisions/0001-record-decisions-and-defer-stack.md) が「CLAUDE.md の検証コマンド」と書く箇所は、
  いまはこのファイルの「検証コマンド」節を指す
- 描画 (renderer) はビルド不要の素の JS で、npm の依存は持たない
  ([0008](docs/decisions/0008-replaceable-renderer.md))。技術に依らないホストと、描画を持つレイヤープラグインに分け、
  プラグインの中は好きな Web 技術で書いてよい (ライブラリは同梱する)。プラグインのコードは renderer に同梱したものだけを動かし、
  `display/` からは宣言 (JSON と画像) しか読まない ([0027](docs/decisions/0027-renderer-host-and-layer-plugins.md)・[renderer.md](docs/design/renderer.md))

## 検証コマンド

CI の `go-linux` / `go-macos` / `go-race` / `lint` / `pr-policy` / `renderer` / `app` ジョブと同じ (最後の 3 つは macOS でだけ動く。
`app` はメニューバーやその配布に関わる PR と main への push でだけ走り、必須チェックには結果を確かめるゲート `app-required` を登録する。[0053](docs/decisions/0053-app-check-required-via-gate.md)):

```bash
gofmt -l .
go vet ./...
go build ./...
go test ./...
go test -race ./...
GOOS=linux go vet ./...
CGO_ENABLED=0 go vet ./...
shellcheck scripts/*.sh internal/jobhook/*.sh templates/update-probe/*.sh
actionlint
actionlint templates/config/.github/workflows/*.yml
actionlint templates/update-probe/*.yml
node scripts/check-action-pins.mjs --remote
node scripts/check-action-pins.mjs --remote templates/update-probe/*.yml
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
node --test 'renderer/test/*.test.js'
node --test 'scripts/test/*.test.mjs'
swift test --package-path app
./scripts/build-menubar.sh
go build -tags pochi_menubar ./cmd/pochi
```

`gofmt -l .` は何も出なければよい。`GOOS=linux go vet ./...` は、darwin 専用のファイルを外しても
ビルドが通ること (CI の `go-linux` ジョブ) を手元で確かめる。
`CGO_ENABLED=0 go vet ./...` は、C コンパイラの無い Mac でもビルドが通ること (CI の `go-macos` ジョブ。設定リポジトリの検査が使う) を確かめる。
`go test -race ./...` はデータ競合の検査 (CI の `go-race` ジョブ。Linux で回す)。競合を見つけるとテストが落ち、`WARNING: DATA RACE` の下に競合した読み書きの場所が出る。
`node scripts/check-action-pins.mjs --remote` は、ワークフローの Action がコミット SHA で固定され、公式のリポジトリの版のタグと一致することを確かめる (CI の `lint` ジョブ。github.com に届く網が要る。[0054](docs/decisions/0054-pin-workflow-dependencies.md))。
Go の版は `go.mod` の `go` ディレクティブ (minor まで) が正本で、CI はその minor の最新パッチを使う。
CI の `go-coverage` ジョブは、Go の文カバレッジと比較元からの増減を run の Summary に出す。合否には使わない。手元での測り方と表の読み方は CONTRIBUTING.md の「カバレッジ」。
ワークフローのジョブには `timeout-minutes` を付け、横に根拠 (実績と内側の期限) を 1 行書く。上限は `go test` の期限 (既定の 10 分) などの内側の期限より長くする ([0056](docs/decisions/0056-job-timeouts.md))。

`website/` か `renderer/` を変えたときは、公式サイトのビルドと検査も通す (CI の Website ワークフローの `build` ジョブ。必須チェックではない)。
導入コマンドとガイドの一覧は公開中の最新版のタグから読むので、タグを取ってある (`git fetch --tags`) こと。網が無ければ `CHECK_OFFLINE=1` で最も新しいタグを使い、版の照合を飛ばせる
(クラウドでは、プロキシを通すために `NODE_USE_ENV_PROXY=1` を前に付ける):

```bash
cd website && npm ci && npm test && npm run build && npm run check
```

## クラウドで作業するとき

クラウドのセッション (環境変数 `CLAUDE_CODE_REMOTE` が `true`) は Linux で動き、実機には触れない。上の節と食い違うところは、この節のとおりに読み替える
([0402](docs/decisions/0402-cloud-development.md)。環境の作り方は CONTRIBUTING.md の「クラウドで開発する」)。

- **動かせない検査は CI に任せる**: `swift test`・`./scripts/build-menubar.sh`・`go build -tags pochi_menubar` は `app` ジョブ、darwin の cgo は `go-macos` ジョブの結果で見る。
  darwin のコードを変えたら、push の前に `GOOS=darwin CGO_ENABLED=0 go vet ./...` を通す (cgo を使うファイルは見ない)。
  `node scripts/check-action-pins.mjs --remote` が外のリポジトリに届かなければ、`lint` ジョブに任せる
- **道具**: shellcheck と actionlint は環境の setup script が入れる。無ければ `./scripts/cloud-setup.sh` を動かす。
  Node は既定が 22 なので、JS のテストと `website/` は、`PATH=/opt/node24/bin:$PATH` を同じコマンドの前に付けて CI と同じ 24 で動かす (22 では `scripts/test/` が落ちる)
- **GitHub の操作**: `gh pr` と `gh issue` は使えない (GraphQL が拒否される)。組み込みの GitHub のツールか、REST の `gh api repos/shinyaoguri/pochi/...` を使う
- **マージ**: `gh pr merge --auto` の代わりに、必須チェックがすべて通ったのを見てから、確かめたコミットの SHA を付けて squash する。拒まれたら理由を読み、検査を迂回しない

  ```bash
  gh api -X PUT repos/shinyaoguri/pochi/pulls/<番号>/merge -f merge_method=squash -f sha=<確かめたコミットの SHA>
  ```

- **セッションへのリンク**: コミットメッセージと PR 本文に、Claude のセッションへのリンク (`Claude-Session:` 行・`claude.ai/code/session_…`・
  「project thread」の `claude.ai/code/project/…`) を入れない。エージェントとモデルの署名は残す。
  `.claude/settings.json` の `attribution.sessionUrl` でも止めているが、Project のスレッドなど、この設定の一部しか読まれないセッションがある
- **衝突**: main が進んで起きた衝突は通知されない。マージの前に見て、main を merge で取り込んで解く
- **中断する前に push する**: 環境は回収されることがあり、push していない変更は消える
- **実機の確認は人に渡す**: `pochi setup` など、Mac を変えるコマンドは動かさない。PR か Issue に、[real-machine-check.md](docs/guide/real-machine-check.md) の節・打つコマンド・期待する結果を書いて頼む。
  結果が返るまで「確認済み」と書かず、その確認が完了の条件になっている Issue は閉じない (`Closes` ではなく `Refs` で結ぶ)

## 構成

置き方の根拠は [0014](docs/decisions/0014-repository-layout.md)。

- `go.mod` — 監視側の Go モジュール (`github.com/shinyaoguri/pochi`)。依存を足したら `go.sum` もコミットする
- `cmd/pochi/` — CLI と `pochi agent` (1 つのバイナリ)
- `cmd/pochi/agent.go` — `pochi agent` の入口 (sampler・hook の読み取り・状態モデル・HTTP サーバーをつなぐ)
- `cmd/pochi/agent_wiring.go`・`agent_auth.go` — 設定の同期・API の補完・リコンサイルを状態モデルへつなぐ配線と、
  最初に要るときまで作らないトークンの取得元 ([0026](docs/decisions/0026-agent-wiring.md))。外部 (置き場・GitHub・時計・ランナーと LaunchDaemon の境界) は `agentDeps` で差し替える
- `cmd/pochi/agent_doctor.go` — エージェントが起動時と 1 日 1 回回す `internal/doctor` の検査 ([0032](docs/decisions/0032-doctor.md))。状態にもログにも、警告の id までしか出さない。
  `agentDeps.doctor` のゼロ値は「調べない」(テストが、動かしている Mac を調べないように)
- `cmd/pochi/init.go` — `pochi init` ([0025](docs/decisions/0025-init-and-machine-settings.md))。root で通して動かし、`_pochi` の段は同じコマンドを起こし直す。
  段を足すときは「済んでいるかを先に確かめる」形を保つ。`machineTokens` は、エージェントがマシン側の設定からトークンの取得元を作るのにも使う
- `cmd/pochi/setup.go`・`setup_check.go` — `pochi setup` ([0039](docs/decisions/0039-setup-as-single-entry.md))。install を同じプロセスで、標準環境を揃える段 (`setup_env.go`。[0044](docs/decisions/0044-runner-environment-provisioning.md)) を同じプロセスで、init を置いた `/usr/local/bin/pochi` の子プロセスで行い、
  確かめる段は、置いたランナーごとに `_pochirunner` として `pochi runner-user probe` を起こしてから、`_pochi` として同じコマンドを起こし直す (エージェントの版・同期のリビジョン・ランナーの台数・GitHub での online)。新しい判定は持たず、段の判定は install と init に任せる。
  その前の「版を確かめる」段 (`setup_fetch.go`) は、適用する版が自分と違えば、その版の配布物を取って確かめ、その版の `pochi setup` に `--version` を付けて引き継ぐ
- `internal/dist/` — pochi 自身の配布物 (GitHub Releases の `pochi-macos-arm64.tar.gz` と `SHA256SUMS`) を調べ、取って照合し、`pochi` を取り出す ([0039](docs/decisions/0039-setup-as-single-entry.md))。
  失敗は `ErrUnavailable`・`ErrNotFound`・`ErrBroken` で見分ける。配布物の名前は `scripts/build-release.sh` と一致させる。
  `SHA256SUMS` の署名 (`SHA256SUMS.sig`) を、埋め込んだ公開鍵 (`allowed_signers`) で確かめてから使う (`sshsig.go`。[0045](docs/decisions/0045-managed-update.md))。名前空間は `scripts/sign-release.sh` と一致させる
- `cmd/pochi/update.go` — `pochi update start|run|status` ([0045](docs/decisions/0045-managed-update.md))。`start` はエージェントが sudoers の規則で root として呼び、要求を書いて更新ジョブ
  (`service.UpdateJob`。root で動く唯一の LaunchDaemon) を kickstart し、今回の版と要求時刻に対応する開始記録まで確かめる。`run` が取得・署名と照合の確認・取り出した版の `install --dry-run`・busy の確認・`install` を行い、
  結果を `internal/selfupdate` の形で `/Library/Logs/pochi/update-result.json` に書く。更新ジョブの中の `install` は、更新ジョブ自身の LaunchDaemon を入れ直さない。
  取り出した版の隠しの `update compat` が、いまの版の受け付ける hook の呼び出しの形 (`jobhook.AcceptedContracts`) を全部含めば、busy の確認を飛ばす
  ([0061](docs/decisions/0061-update-during-jobs.md)。`pochi setup` の版の取得 (`setup_fetch.go`) も同じ)
- `internal/selfupdate/` — 更新の要求と結果のファイルの形と、理由ごとのやり直しの可否 (`Reason.Retryable`)。書くのは root、読むのはエージェントと人。
  エージェントが要求するかを決める `Decide` (純粋な関数。待ち時間の数字を変えるときは ADR-0045 と `docs/guide/update.md` の表と一緒に直す) も持つ。
  busy でも要求し、同じ版が busy で見送られていれば空くのを待つ ([0061](docs/decisions/0061-update-during-jobs.md))
- `cmd/pochi/agent_update.go` — エージェントの側の更新 ([0045](docs/decisions/0045-managed-update.md))。1 分ごとに設定 (last-known-good)・ランナーの busy・結果のファイル・GitHub の最新 (latest のときだけ、通常 6 時間ごとと再要求の直前) を集めて `Decide` に渡し、
  要求は `sudo -n <bin> update start v<版>` の 1 コマンドだけ。snapshot の `agent.update` へ写す。`agentDeps.selfUpdate` のゼロ値は「扱わない」(テストがこの Mac の pochi を更新しないように)
- `cmd/pochi/install.go` — `pochi install` (自分を `service.Layout.BinPath` へ置く) と `pochi uninstall` (`pochi init` の逆) ([0028](docs/decisions/0028-distribution-and-uninstall.md))
- `cmd/pochi/maintenance.go` — `pochi maintenance on|off|status` ([0060](docs/decisions/0060-maintenance-drain.md))。root で動き、GitHub と記録に触る段は同じコマンドを `_pochi` として起こし直す。
  `on` は空いたと確かめられたときだけランナーを止めて 0 で終わる。`pochi init` と同じ鍵を取る。`pochi setup`・`pochi init` は、休止中なら `refuseDuringMaintenance` で止まる
- `cmd/pochi/agent_room.go` — 研究室にいちばん多く集まった台数の記録 (`/var/pochi/room.json`) と、最後におやつをあげた時刻。仲間の snapshot と揃えて、snapshot の `room` へ写す
  ([0071](docs/decisions/0071-room-activities.md) の追記)。`agentDeps.roomFile` のゼロ値は「覚えない」。おやつの口 (`POST /v1/room/treat`) は別の端末向けの待ち受けだけに渡し、この Mac の中の待ち受けには渡さない (ジョブから書けてしまう)。何台で何が増えるかは `renderer/runtime/lab/furniture.js` が決め、変えるときは ADR と `docs/guide/display-app.md` の表と一緒に直す
- `cmd/pochi/runner_reload.go` — 定義の変わったランナーを、半数ずつ受付を止めて完走を待ってから入れ直す ([0314](docs/decisions/0314-rolling-runner-reload.md))。`pochi init` の 6 の段 (root) が進め、
  GitHub と記録に触る段は隠しサブコマンド `pochi runner-reload prepare|drain|resume|restore` を `_pochi` として起こす (sudoers には載せない)。
  ジョブは中断しない。どこで止まっても受付を戻し、戻せなければ `/var/pochi/reload.json` が残って、次の setup が最初に戻す。
  テストの土台 (`reloadFixture`) は時計・GitHub・launchd を模し、ジョブの実行中に外したら落ちる
- `internal/maintenance/` — 休止の手順 (空の runner group `pochi-maintenance` へ移す・60 秒を超えて空き続けるのを待つ・戻す) と、記録 (`/var/pochi/maintenance.json`)。
  記録があることが「休止中」の正本で、読めない記録も休止中とみなす (`Active`)。ランナーを足す・起こす処理を新しく書くときは、これを見る。
  入れ直しでは、対象を `Session.Names` で絞り、記録を `Layout.ReloadFile` に分ける。記録の有無は、休止と入れ直しの両方を見る
- `cmd/pochi/doctor.go` — `pochi doctor` の表示と終了コード。検査は `internal/doctor`
- `internal/doctor/` — 設定の抜けの検査 ([0032](docs/decisions/0032-doctor.md))。読むだけで、`sudo` を呼ばない。分からないものは「問題なし」にせず `Unknown` にする。
  項目を足すときは、id (変えない約束)・ADR の表・3 つの結果のテストを一緒に足す
- `internal/protocol/` — 状態プロトコル ([state-protocol.md](docs/design/state-protocol.md)) の語彙と、`Snapshot` の型。
  文書・JSON Schema (`schema/v1/`) と一緒に直す。`schematest/` は、JSON がスキーマに合うかを確かめるテスト用の検証器
  (対応するキーワードを絞ってある。スキーマに語彙を足すときは、ここにも足す)
- `internal/state/` — 入力 (hook・補完・ランナーの online/busy・負荷・同期・検査の警告) から snapshot を組み立てる状態モデル。
  マシン全体の `state` の決め方と、時間で決まる部分 (一瞬の状態・結果を待つ長さ) を持つ。HTTP も GitHub も知らない
- `internal/server/` — `/v1/state`・`/v1/events` (SSE)・`/v1/display/...` の配信。`Host` と `Origin` の検査、`display/` の境界を持つ。
  仲間の状態の SSE (`/v1/peers/events`) と `display/` の中継は、この Mac の中の待ち受け (ブラウザが読む) にもあり、そちらでは仲間の snapshot を要約する
  (`summarizePeer`。許す項目を並べる形。項目を足すときは [0065](docs/decisions/0065-display-app-peers.md) の表と漏れてはいけない語のテストを一緒に直す)。
  `/v1/agent/activity` は、`pochi setup` がランナーを入れ直す前に読む、設定の同期と同じ判定 (`Options.Activity`。#248)。この Mac の中の待ち受けだけで答える。
  別の端末に見せるための待ち受けは、`LANOptions` を渡した別の `Server` (`lan.go`。[0033](docs/decisions/0033-lan-view.md)): トークンと Cookie・renderer の静的ファイル・
  トークンを渡すページ (`login/`)・仲間の名簿 (`/v1/peers`。`LANOptions.Peers`)・一覧のページの SSE (`/v1/peers/events`) と仲間の `display/` の中継 (`/peers/<ID>/v1/display/`) (`peers.go`)。仲間からの SSE (名乗り付き) はブラウザとは別の枠で数える。認証の無い `--listen` の側には、この Mac の外から届く道を作らない
- `internal/lantoken/` — 閲覧のトークンの作成・保管 (`/var/pochi/secrets/lan-token`) と、動いている間の作り直しに追いつく読み手
- `internal/peers/` — 閲覧のトークンを共有する同じネットワークの pochi (仲間) の名簿 (`/var/pochi/lan-peers.json`) と、仲間ごとの `/v1/events` の購読 ([0064](docs/decisions/0064-lan-peers.md))。
  名乗り (`Pochi-Peer-Id`・`Pochi-Peer-Port`) を受けたら接続元へつなぎ返し、同じトークンで入れて `machine.id` が合った相手だけを載せる。仲間へ書き込む口は無い。
  HTTP サーバーとは `server.Peers` でつなぐ (配線は `cmd/pochi/agent_lan.go`)。上限と時間の数字を変えるときは ADR の表と一緒に直す
- `cmd/pochi/display_user.go` — 旧版の `pochi display-user status|off` と、旧更新ジョブからの `refresh` (何もしない)。
  旧設定の読み取りは保ち、明示されたときだけ LaunchAgent と管理下のアプリを撤去する。アカウント、ホーム、手動配置のアプリは消さない ([0382](docs/decisions/0382-browser-only.md))
- `cmd/pochi/menubar.go` — `pochi menubar [on|off]`。ログイン中のユーザーでだけ起動する。自動起動には本人の LaunchAgent を使う
- `cmd/pochi/lan.go`・`agent_lan.go` — `pochi lan` (見せる・やめる・作り直す・`--join` で仲間に入る。置き場には `_pochi` として触り、仲間のリンクは引数でなく標準入力で渡す) と、エージェントが別の端末向けの待ち受けと仲間の名簿を開く部分
- `renderer.go` — 標準 renderer の静的ファイルの埋め込み (`go:embed`)。`renderer/` に `.go` を置かないため、ここだけ根に置く
- `schema/v1/` — 状態プロトコルの JSON Schema と、その例 (表示側が fixture に使う)。監視側にも表示側にも属さない契約なので `internal/` の外に置く
- `schema/display/v1/` — パックの書式 (`display.json`・`character.json`・`scene.json`) の JSON Schema と、通る例・弾く例 (`cases/`)
  ([character-pack.md](docs/design/character-pack.md)・[0030](docs/decisions/0030-pack-format-v1.md))。書式を変えるときは、スキーマ・例・`internal/displaypack`・
  `renderer/runtime/packs.js` と `conditions.js` を一緒に直す (Go と JS のテストが同じ例を読むので、忘れると落ちる)。
  標準プラグインの `with` の書式は、ここではなくプラグインの横 (`renderer/plugins/<id>/with.schema.json`) に置く (0030 の追記)
- `internal/displaypack/` — `display/` のパックの検査 (構造と、参照する画像・Aseprite の JSON)。呼ぶのは `cmd/pochi/validate.go` だけ。
  `use` が標準プラグインのときは `with` も見て (`plugins.go`。id の表は `renderer/plugins/registry.js` と一致させる)、`lottie` が指す Lottie の JSON の中身も見る (`lottie.go`。`renderer/plugins/lottie/params.js` を写したもの)
- `internal/host/` — CPU・メモリ・熱状態と OS の起動時刻の取得 (darwin だけ cgo) と、定期的に取る sampler。
  スワップとジョブの作業先の空き (`statfs`。cgo は使わない) も取り、失敗はキーごとに数える ([0051](docs/decisions/0051-swap-and-work-volume.md))。
  作業先のパスは配線が渡す (`cmd/pochi/agent_host.go`。`agentDeps.workPaths` のゼロ値は「読まない」で、テストがこの Mac の `/var/pochi` を読まないように)
- `internal/ghauth/` — GitHub App の秘密鍵の保管と、インストールトークンの取得元 (`TokenSource`)。
  GitHub API を呼ぶパッケージは `TokenSource` を受け取る ([0015](docs/decisions/0015-app-key-storage-and-token-source.md))
- `internal/jobhook/` — job hooks でジョブの開始・終了を受け取る。hook スクリプト (`hook.sh`。バイナリに埋め込む) と、受け口の読み取り ([0018](docs/decisions/0018-job-hook-inbox.md))。
  hook は追記のあとで `pochi job-clean` を呼び、開始 hook だけは片付けられなければ 0 以外で終わる ([0040](docs/decisions/0040-per-runner-job-area.md))。
  hook は本体の更新では書き直されず、ジョブの途中で入れ替わった pochi も呼ぶので、呼び出しの形 (`Contract`・`contract.go`) は版をまたぐ約束 ([0061](docs/decisions/0061-update-during-jobs.md))。
  変えるときは番号と `AcceptedContracts` の扱いを ADR と一緒に決める (`job-clean` の引数・終了コード・読む環境変数・印を残さないことをテストが固定する)
- `internal/jobclean/` — ジョブの前後に、ランナー 1 つの作業領域 (HOME・TMPDIR) と作業ディレクトリ (`_work`) を初期状態に戻す ([0040](docs/decisions/0040-per-runner-job-area.md))。
  `os.Root` の上で消し、リンクをたどらず、mount 先に降りない。`_work` の直下で残すもの (`RunnerManaged`) は actions/runner が管理するもの。
  そのうち道具のキャッシュ (`_work/_tool`) は、容量と期限 (`CachePolicy`。既定は 5 GiB・7 日) で回収する (`toolcache.go`)。上限の数字を変えるときは ADR の表と一緒に直す
  段ごとの所要時間と件数は `ResetWithStats` が返し、`pochi job-clean` が `::debug::` の 1 行で出す (パスや名前は出さない)。ベンチマークは `bench_test.go` (測り方は CONTRIBUTING.md の「片付けの所要時間」。#254)
- `cmd/pochi/job_clean.go` — 隠しサブコマンド `pochi job-clean started|completed`。job hooks から `_pochirunner` として呼ばれ、`RUNNER_NAME` と `GITHUB_WORKSPACE` で
  片付けるランナーを確かめてから `jobclean.Reset` を呼ぶ。出力はジョブのログに載る
- `internal/jobinfo/` — hook で拾ったジョブのジョブ名・URL・結果と、ランナーの idle / busy / offline を GitHub API で補う
  ([0022](docs/decisions/0022-job-info-from-api.md))。間隔・やり直し・負のキャッシュの数字を変えるときは ADR の表と一緒に直す
- `internal/jobstats/` — ジョブの処理件数・実行時間・稼働率の記録 (JSON Lines への追記) と、期間ごとの集計 ([0052](docs/decisions/0052-job-stats.md))。
  負荷 (snapshot の `host`) も 10 分ごと・同時に busy だった数ごとに積算する (`load` の行。0052 の追記 #247)。測れていない負荷・スワップ・作業先の空きを 0 にしない。
  入力はこのパッケージの型で受け、ほかの部品を import しない。記録にリポジトリ名・起こした人・ref・ジョブ名・URL を入れない (テストが確かめる)。
  集計の決め方や数字 (10 分・5 秒・92 日・8 MiB・標本の下限・負荷のしきい値 0.9) を変えるときは ADR と `docs/guide/stats.md` と一緒に直す。
  集計には枠数の推奨 (`advice`。純粋な関数 `Advise`・`advise.go`) も入る。見せるだけで、枠数は変えない (自動調整は無く、足すなら別の ADR)。
  推奨の決め方・しきい値 (`Advice*` の定数)・理由の id (`Reason*`。変えない約束) を変えるときは [0062](docs/decisions/0062-slot-advice.md) の表と `docs/guide/stats.md` と一緒に直す。
  配線は `cmd/pochi/agent_stats.go` で、`agentDeps.statsDir` のゼロ値は「記録しない」(テストがこの Mac の `/var/pochi` に書かないように)。
  この Mac の中の待ち受けの `/v1/agent/stats` で答え (`server.Options.Stats`。別の端末向けの待ち受けでは 404)、`pochi stats` (`cmd/pochi/stats.go`) が読む
- `internal/config/` — `pochi.yaml` のパーサー (YAML の部分集合)・スキーマの検証・秘密情報の検査
  ([config-repo.md](docs/design/config-repo.md))。スキーマを変えるときは表と雛形を一緒に直す
- `internal/configsync/` — 設定リポジトリの取得 (ETag で確かめ、tarball を展開して検査) と last-known-good の保存
  ([0021](docs/decisions/0021-config-sync-and-last-known-good.md))。有効な設定・同期の状態・切り替えの通知を後続へ見せる
- `internal/reconcile/` — ランナーの構成を設定 (`runners[]`) どおりに揃える (休止中 (`Options.Paused`) は比べるだけ。[0060](docs/decisions/0060-maintenance-drain.md)): 操作を決める `Plan` (純粋な関数)・境界の向こうで実行する部分・
  周期ときっかけで回す `Reconciler`・LaunchDaemon を sudoers が許したコマンドで操作する `SudoServices` ([0024](docs/decisions/0024-reconcile.md))・
  `pochi runner-user` を `_pochirunner` として呼ぶ `SudoRunnerUser` ([0036](docs/decisions/0036-separate-runner-user.md))。
  `RunnerNamePattern` を変えるときは、ADR の sudoers の規則と一緒に直す
- `internal/configrepo/` — `pochi init` が管理者本人の gh の認証で、設定リポジトリを作り・`pochi.yaml` を書き・App のインストール先に足す部分
  ([0038](docs/decisions/0038-init-prepares-config-repo-with-admin-gh.md))。エージェントからは使わない。トークンの取得 (`SUDO_USER` として `gh auth token`) は `cmd/pochi/init_admin.go`、
  init の 2 の段への組み込みは `cmd/pochi/init_configrepo.go`。template の仮の値 (`id: my-mac`・`app_id: 1`) を変えたら、`templateMachineID`・`templateAppID` も直す
- [`templates/update-probe/`](templates/update-probe/README.md) — 導入後のビルド試験 (#353) と先行機の更新前後の検査 (#330) の雛形。受付・片付けと hook の判定を共有する。対象の選択や配信は行わない。
  `collect.mjs` (管理側) が検査用の run を起こし、GitHub の記録と、対象の Mac で `_pochi` として打つ `observe.sh` の出力を合わせて入力を作る ([0330](docs/decisions/0330-probe-collection.md))。
  `observe.sh` は `internal/jobstats` の `JobHash` と同じ式を持つ (変えるときは一緒に直す。Go と Node のテストが同じ値を確かめる)。出す項目を足すときは ADR と、漏れてはいけない語のテストを一緒に直す。
  `report.mjs` は観測から許可した項目だけを渡し、`ledger.mjs` は管理側の非公開台帳で、繰り返す異常か先行検査の初回の異常 (`record --canary`)・調査の開始と終了・修正後の回復を追う ([0067](docs/decisions/0067-probe-incidents.md))。外部へ起票しない。
  `evidence.mjs` は検査の前に決めた期待値と観測を照合し、合ったものだけを `record --canary` へ渡す。`rollout.mjs` (段階配信の模擬判定) も同じ照合を使い、台帳の `blocked` (不良版の一覧) を必ず受け取って、その版を候補にも復旧先にも選ばない ([0070](docs/decisions/0070-staged-rollout.md))。
  `reproduce.sh` は、異常コードと 2 つの版だけを受け取り、使い捨ての Linux で本物の hook と `job-clean` を動かして再現を確かめる。hook の代入の形 (`internal/jobhook` の `render`) と印の書式 (`internal/runner`) を写しているので、変えるときは一緒に直す。
  配信は台帳ごとに 1 つに絞り (`open`・`close`)、組の適用の直前に `permit` で不良版を確かめ直す。異常の記録と同じトランザクションの列に並べるので、別のファイルに分けない。
- `templates/config/` — 設定リポジトリの雛形 (template リポジトリ `pochi-config-template` の中身の正本)。
  中のワークフローはこのリポジトリの CI としては動かない。`go test` が、雛形が `pochi validate` を通ることを確かめる
- `internal/ghapp/` — GitHub App を manifest フローで作る (`pochi app create`。[0016](docs/decisions/0016-app-manifest-flow.md))。秘密鍵は `KeySaver` に渡すだけで、保管は持たない
- `internal/service/` — `_pochi`・`_pochirunner` ユーザーと置き場、LaunchDaemon ([0017](docs/decisions/0017-launchdaemon-service-layout.md)・[0036](docs/decisions/0036-separate-runner-user.md))。操作の組み立てと実行を分け、マシンに触るのは `Commander` の向こうだけ。
  sudoers の文面 (`sudoers.go`) のランナー名の正規表現は、`internal/reconcile` の `RunnerNamePattern` と一致させる ([0025](docs/decisions/0025-init-and-machine-settings.md))。
  更新の要求の規則 (`UpdateStartPattern`) は、`cmd/pochi/update.go` の `parseStartVersion` と一致させる ([0045](docs/decisions/0045-managed-update.md))
  置き場の pochi は、隣の一時ファイル (`Layout.StagingBinPath`) に権限まで付けてから `mv` で置き換える (`install -S` は名前を付け替えてから権限を付け、その間 job hooks が起こせない。[0061](docs/decisions/0061-update-during-jobs.md))。
  ジョブの `HOME`・`TMPDIR` はランナーごとの作業領域 (`Layout.JobArea`。`/var/pochi/jobs/<名前>`) で、中はジョブの持ち物として root が辿らない。
  作るのは `_pochirunner` 自身 (`internal/runner` の `AddLocal` と、置き直すときの `Layout.JobAreaSteps`) ([0040](docs/decisions/0040-per-runner-job-area.md))
- `internal/machine/` — マシン側の設定 (`/var/pochi/machine.json`: マシン ID・organization・App ID・設定リポジトリ・別の端末に見せるポート) の読み書き。秘密は入れない
- `internal/runnerenv/` — ランナーの標準環境の定義 (ジョブが当てにしてよい道具の分類。[0041](docs/decisions/0041-runner-standard-environment.md))。セットアップ (`internal/envsetup`) と診断 (#133) が読む。
  表 [runner-environment.md](docs/design/runner-environment.md) と ID・分類・順・揃え方 (`Provision`) を一致させる (テストが確かめる)。実行ファイルをジョブの PATH (`service.JobPath`) から `stat` だけで探す `Find` と、項目ごとに「ある・無い・調べられない」を返す `Locate` も持つ。公式の macOS ランナーの道具の記録 (`docs/design/runner-environment/official-tools.txt`) は、
  週次の freshness が `scripts/runner-image-tools.mjs` で取り直して比べる
- `internal/envsetup/` — `pochi setup` の 2 の段で、標準環境の足りないものを揃える ([0044](docs/decisions/0044-runner-environment-provisioning.md))。調べる (`Inspect`・`Plan`) と揃える (`Apply`) を分け、マシンに触るのは `Machine` の向こうだけ
  (実物は `cmd/pochi/setup_env.go`)。インストール元は Apple のインストール画面・Homebrew の公式の署名付き pkg (`HomebrewTeamID` で署名者を確かめる)・`runnerenv` の表にある formula と cask だけ。
  brew は Homebrew の持ち主 (= sudo した管理者) として動かし、root では動かさない。入っているものは版も設定も変えない
- `internal/envprobe/` — ランナーがジョブを受け取れる環境かを、ジョブと同じ HOME・PATH・TMPDIR で確かめる ([0044](docs/decisions/0044-runner-environment-provisioning.md)): 作業領域とキャッシュへの書き込み・
  Git の一時リポジトリでの差分 (2.18 以上)・道具の起動 (`VersionArgs`)。結果は項目ごとに OK・失敗・未確認で、どれか 1 つでも OK でなければ通さない。
  `runnerenv` の項目に `Commands` を足したら、`VersionArgs` にも足す (テストが確かめる)
- `internal/workflowcheck/` — 移す前のワークフローの静的な診断 (`pochi doctor --workflows`。[0042](docs/decisions/0042-workflow-static-diagnosis.md))。リポジトリのファイルを読むだけで、何も実行しない。
  ワークフローの YAML を読む部分集合のパーサー (`yaml.go`)・`run` からコマンドを取り出す部分 (`shell.go`)・`if:` を macOS・ARM64 として評価する部分 (`expr.go`)・アクションとコマンドの知識 (`rules.go`。分類の正本は `internal/runnerenv`) を持つ。
  YAML のパーサーは `internal/config` のものとは別で、ほかの用途には使わない。読む範囲を変えるときは、ADR の「読む」「誤りにする」とテストを一緒に直す。
  結果に `run` の中身や `with` の値を出さない (テストが確かめる)。表示は `cmd/pochi/doctor_workflows.go` で、
  `--this-mac` のときだけ、道具をこの Mac のジョブの PATH で探す (`runnerenv.Locate`。マシンに触るのは `thisMac` の向こうだけ。#170)
- `internal/runner/` — actions/runner の取得・検証・展開と、organization への登録・削除 (`pochi runner`。[0020](docs/decisions/0020-runner-install-and-registration.md))。
  トークンは `_pochi` が取り、ディレクトリを触る部分 (`AddLocal`・`RemoveLocal`) は `Switcher` 越しに `_pochirunner` として動かす (`switch.go`。[0036](docs/decisions/0036-separate-runner-user.md))。
  pochi が作ったディレクトリには印を置く。`AddLocal` は、登録 (`config.sh`) の前に `Manager.Probe` (`envprobe`) で確かめ、通らなければ作りかけを消して登録しない。
  `Probe` が無ければ登録しない (確かめずに通さない)。選んだ道具は `Manager.Tools` (マシン側の設定の `tools`) で、`AddRequest` で `_pochirunner` へ渡す
  runner group の作成とランナーの移動は `groups_move.go` (使うのは `internal/maintenance` だけ)。
  runner group の利用範囲を読む (`groups.go`。[0050](docs/decisions/0050-runner-group-access.md))。分類 (`Group.Access`) は setup の表示 (`cmd/pochi/init_groups.go`) と doctor の `runner-group-access` で共有する。
  リポジトリの名前は読まず、件数だけを持つ (端末・ログ・状態に一覧を出さない)
- `cmd/pochi/runner_user.go` — 隠しサブコマンド `pochi runner-user add|remove|forget|probe`。`_pochirunner` としてだけ動き、トークンは標準入力で受け取る。
  `probe` は root の `pochi setup` だけが起こすもので、sudoers には載せない (エージェントから呼べない)。
  引数の形を変えるときは、sudoers の規則 (`internal/service/sudoers.go`) と `SudoRunnerUser` の検査を一緒に直す
- テストは対象と同じディレクトリの `_test.go`
- `renderer/` — 標準 renderer ([renderer.md](docs/design/renderer.md)・[0027](docs/decisions/0027-renderer-host-and-layer-plugins.md))。
  `runtime/` がホスト (依存ゼロ)、`plugins/` がレイヤープラグインと登録表 (`registry.js`)、`builtin/` が同梱の標準素材 (仮素材)、
  `peers.html` (と `peers.js`・`peers.css`・`runtime/peers-page.js`) が別の端末向けとローカルの一覧のページ (仲間を `index.html?source=parent` の iframe で並べる。[0064](docs/decisions/0064-lan-peers.md)。ローカルは `/local/` で自分を中心に表示する。[0065](docs/decisions/0065-display-app-peers.md)。公式サイトのデモには写さない)、
  2〜16 台なら読み先の Mac の部屋 (`runtime/workroom.js`。机は 1 つで、仕事の無い仲間が遊びに来る) を描く。仕事の無い子が何をするかは `runtime/activities.js` が選び、間取りと床の上の位置・向き・印は `runtime/roaming.js` が決める (どちらも DOM と時計を持たない。[0071](docs/decisions/0071-room-activities.md))。
  `dev/scenarios/` がモックの筋書き。`?mock=demo` で、エージェント無しで動かせる。テストは `renderer/test/` (`node --test`)。
  `idle`・`working`・`busy`・`success`・`failure` の筋書きは公式サイトのデモが名前で指す (`renderer/test/scenarios.test.js`)
  `plugins/lottie/` は Lottie を描くプラグインで、lottie-web の light 版を `vendor/` に同梱する ([0049](docs/decisions/0049-lottie-plugin.md))。同梱物は手で直さず、`vendor/VENDOR.md` の手順で取り直す。
  `?mock=<筋書き>&display=<名前>` で `dev/displays/<名前>/` を `display/` として読む (Lottie の例は `dev/displays/lottie/`)。
  標準プラグインの `with` を変えるときは、`plugins/<id>/with.schema.json`・例 (`test/plugin-cases/`)・`internal/displaypack` を一緒に直す (Go と JS のテストが同じ例を読む。[0030](docs/decisions/0030-pack-format-v1.md))
- `app/` — メニューバー (Swift Package、外部依存なし。[0386](docs/decisions/0386-standalone-menubar.md))。
  `Sources/PochiDisplayCore` はランナーの状態判定、`Sources/PochiDisplay` は AppKit の足あと・一覧とブラウザを開く操作。
  `scripts/build-menubar.sh` で作る単体実行ファイルを `-tags pochi_menubar` で CLI に埋め込む。通常の Go ビルドは Swift 不要
- `website/` — 公式サイト (Astro。[0043](docs/decisions/0043-website.md))。npm の依存はこの中だけに置く。
  トップにデモとインストール手順を載せる。導入コマンドとリンク先を公開タグの `docs/guide/` から取り出し (`scripts/prepare-release.mjs`)、デモは `renderer/` を写して CSP を足す (`scripts/copy-demo.mjs`)。
  どちらの生成物もコミットしない。詳しい手順は GitHub の同じタグを指す。旧 URL には転送だけを残す。
  ビルドした `dist/` は `scripts/check-site.mjs` が検査する (内部リンクとサブパス・案内する版と配布物・デモの隔離)。テストは `scripts/test/`
- `docs/guide/` — 使う人向けの手順 (導入・更新・取り除き、ランナーを使い始める、ブラウザとメニューバー、別の端末からの閲覧、設定の抜けの検査、保守の前の休止) と、実機確認の手順 (`real-machine-check.md`)
- `docs/design/` — 設計の叩き台
- `docs/decisions/` — ADR (状態 / 文脈 / 決定 / 影響)。設計判断はここへ残す
- `scripts/` — CI とローカルで共用するスクリプト (検査と、メニューバーのビルド)。リリース ([0031](docs/decisions/0031-release-by-tag-and-github-releases.md)) のものは、
  `release.mjs` (版の計算とノート。テストは `scripts/test/`)・`release-github.mjs` (出してよいコミットかの確認と、下書きの Release の作成・確認・公開・片付け、公開した版が immutable になったかの確認 ([0058](docs/decisions/0058-immutable-releases.md))。下書きは id で指し、この実行が作ったものだけを消す。テストは偽の GitHub を渡し、GitHub には触れない)・`build-release.sh` (配布物を `dist/` に作る)・`sign-release.sh` (`SHA256SUMS` に署名する。[0045](docs/decisions/0045-managed-update.md))・`verify-release.sh` (展開して確かめる)。
  配布物の名前を変えるときは、README と `docs/guide/` の手順と一緒に直す (`scripts/test/release-assets.test.mjs` が確かめる)。
  `setup.sh` は pochi の無い Mac で最初に打つ取得用スクリプトの雛形 (POSIX sh。[0039](docs/decisions/0039-setup-as-single-entry.md))で、
  `build-release.sh` が版を埋め込んで配布物に入れる。テストは `scripts/test/setup-sh.test.mjs`
  `peers-load.sh` は、127.0.0.1 にエージェントを並べて、仲間が多いときのブラウザの負荷を手元で測る仕掛け (#80。CI では使わない。使い方は `docs/design/renderer.md` の「開発のしかた」)
  `coverage-diff.mjs` は CI の `go-coverage` が使う、Go のカバレッジの比較 (2 組の profile から増減の表を作る。依存なし。テストは `scripts/test/coverage-diff.test.mjs`)
  `app-affected.mjs` は CI の `app-changes`・`app-required` が使う、メニューバーの検査を走らせるかとゲートの判定 ([0053](docs/decisions/0053-app-check-required-via-gate.md))。
  対象の一覧 (`APP_INPUTS`) は Swift と CLI への組み込み、配布と検査のスクリプトを含む
  `cloud-setup.sh` は、クラウドのセッションに足りない道具を入れる。環境の setup script から呼ぶ ([0402](docs/decisions/0402-cloud-development.md)。導入用の `setup.sh` とは別物)
  `check-action-pins.mjs` はワークフローの Action がコミット SHA と版のコメントで固定されていることの検査 (`--remote` で公式のリポジトリのタグとの一致も。CI の `lint`)、
  `install-actionlint.sh` は actionlint を公式リリースから取り、書いた SHA-256 と照合してから置く (CI の `lint`。版は人が上げる) ([0054](docs/decisions/0054-pin-workflow-dependencies.md))
- `.github/workflows/` — Action は `uses: owner/repo@<40 桁の SHA> # vX.Y.Z` で固定する (Dependabot が SHA とコメントを書き換える。形が違うと `scripts/test/check-action-pins.test.mjs` が落ちる)。
  `templates/config/` の雛形は固定しない ([0054](docs/decisions/0054-pin-workflow-dependencies.md))
- `.github/workflows/ci.yml` — Go のジョブは `setup-go` のキャッシュを切り、ビルドキャッシュをジョブごと・日ごとのキーで持つ (保存は main だけ。[0057](docs/decisions/0057-go-build-cache.md))。
  `go test` には `-count=1` を付ける。Go のジョブを足したら同じ段を置く (`scripts/test/ci-go-cache.test.mjs` が確かめる)
- `.github/workflows/release.yml` — 人が起こすリリース (既定は `dry_run`)。版の正本は git のタグで、リリースはリポジトリのファイルを変えない。
  `prerelease` を選ぶと先行版になり、版を固定した Mac にだけ届く ([0333](docs/decisions/0333-candidate-release.md))。版を選ぶ処理を足すときは、最も新しいタグではなく `releases/latest` を見る。
  タグを手で打たない。**人に頼まれずに起こさない**。`CHANGELOG.md` には書き足さない (変更履歴はリリースノート)
- `.github/workflows/freshness.yml` — 週次のリンク切れ検知、`templates/config/` と template リポジトリのずれの検知 (`scripts/check-template-drift.sh`。template が SHA-1 形式であることも見る)、公式の macOS ランナーの道具の増減の検知 (`scripts/runner-image-tools.mjs`)。
  検知結果は label:freshness の Issue に起票される。`templates/config/` を変えたら template リポジトリへ写す。
  検査のジョブ (`check`) は読み取り権限だけで動き、本文まで組み立てて (`scripts/freshness-report.sh`。テストは `scripts/test/`) artifact で渡す。
  `issues: write` を持つのは書き込みのジョブ (`report`) だけで、checkout せず、受け取った本文を実行しない。検査の失敗・結果の欠けは「差分なし」にせず、別のタイトルで報告する (#275)
- `.github/workflows/website.yml` — 公式サイトのビルド・検査 (対象の PR・main・正式リリース後・手動) と GitHub Pages への公開。
  Release の完了時は同じ試行の `publish` ジョブの成功まで確かめる ([0392](docs/decisions/0392-website-after-release.md))。
  公開は main でリポジトリ変数 `WEBSITE_DEPLOY` が `true` のときだけ。再公開は CONTRIBUTING.md の「公式サイトの更新」
- `.github/workflows/issue-labels.yml` — Issue が閉じたら、着手中の目印 `status: in progress` を外す (#261)。開いたまま中断した Issue からは手で外す

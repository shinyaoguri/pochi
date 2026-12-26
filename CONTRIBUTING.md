# Contributing

## 開発フロー

- GitHub Flow。`main` から `<type>/<短い説明>` ブランチを切り、PR を出す (main への直接 push は ruleset で禁止)
- マージは squash のみ。PR タイトルがそのままコミットメッセージになる
- PR タイトルは Conventional Commits: `<type>(<scope>): <要約>`
  (type は feat / fix / docs / refactor / test / chore / ci / perf / build)。CI の `pr-policy` が検査する
- Issue を閉じる `Closes #N` は PR 本文に書く
- 設計判断は `docs/decisions/` に ADR として残す

## 検証コマンド

監視側は Go (docs/decisions/0013)、メニューバーは Swift (docs/decisions/0386)。CI は次の検査を回している (`gofmt -l .` は何も出なければよい):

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

`GOOS=linux go vet ./...` は、darwin 専用のファイルを外してもビルドが通ること (CI の `go-linux` ジョブ) を手元で確かめる。
`CGO_ENABLED=0 go vet ./...` は、C コンパイラの無い Mac でもビルドが通ること (CI の `go-macos` ジョブ) を確かめる。
`go test -race ./...` はデータ競合の検査 (CI の `go-race` ジョブ。Linux で回す)。競合を見つけるとテストが落ち、`WARNING: DATA RACE` の下に、競合した読み書きのスタック (ファイルと行) が出る。
最後の 3 つは macOS で実行する。CI の `app` ジョブは Swift のテストに加え、メニューを埋め込んだ配布物を一時鍵で署名し、照合する。
対象はメニューバーや配布に関わる PR (一覧は `scripts/app-affected.mjs` の `APP_INPUTS`) と main への push。
ブラウザの描画だけの変更は `renderer` で確かめる ([ADR-0386](docs/decisions/0386-standalone-menubar.md))。

### 必須チェック

main の ruleset は、CI のジョブ名を required status checks に登録している (ジョブ名を変えるときは ruleset も直す)。
メニューバーは、飛ばすことのある `app` ではなく、いつも走るゲート `app-required` を登録する。`app-required` は、対象の PR では `app` の成功だけを、
対象でない PR では `app` が飛ばされたことを確かめ、対象かの判定 (`app-changes`) が落ちたときは止める。
登録は人が行う: メニューバーに関わる PR と関わらない PR の両方で `app-required` の動きを確かめてから、
Settings → Rules → Rulesets → `main` の Require status checks に `app-required` を足す (`app` と `app-changes` は足さない)。

公式サイト (`website/`) と renderer を変えたときは、サイトのビルドと検査も通す (CI の Website ワークフロー。[ADR-0043](docs/decisions/0043-website.md))。
導入コマンドとガイドの一覧は公開中の最新版のタグから読むので、先に `git fetch --tags` しておく:

```bash
cd website && npm ci && npm test && npm run build && npm run check
```

## クラウドで開発する

Claude Code のクラウドのセッションでも開発できる ([ADR-0402](docs/decisions/0402-cloud-development.md))。macOS の検査は CI、実機の確認は人が受け持つ。
作業のしかたの違いは [AGENTS.md](AGENTS.md#クラウドで作業するとき) にある。

環境は人が作る:

1. [Claude の GitHub App](https://github.com/apps/claude) をリポジトリに入れる (Auto-fix に要る)
2. [claude.ai/code](https://claude.ai/code) で環境を足す。Network access は既定 (Limited・Allow package managers) のまま、Setup script に次を貼る

   ```bash
   #!/bin/bash
   git clone --depth 1 https://github.com/shinyaoguri/pochi /tmp/pochi-setup && /tmp/pochi-setup/scripts/cloud-setup.sh
   rm -rf /tmp/pochi-setup
   exit 0
   ```

3. 自分の規約やプラグインを使うなら、自分の環境に足す (手元の `~/.claude` は引き継がれない)。環境変数と setup script は、その環境を使う人が読めるので、秘密を書かない

`scripts/cloud-setup.sh` を変えても、環境のキャッシュ (約 2 日) が切れるまでは前のものが使われる。急ぐときは、セッションの中で `./scripts/cloud-setup.sh` を動かす。

最初のセッションでは、小さな変更を 1 つ PR まで通して、次を確かめる:

- `shellcheck --version`・`actionlint -version`・`go version` が通る (GitHub Releases と Go の配布元に届く)
- `node scripts/check-action-pins.mjs --remote` が外のリポジトリのタグを引けるか
- コミットに署名が付き、ruleset に止められずにマージできる
- REST での PR の作成・ラベル・コメント・マージが通る

## ワークフローの依存

`.github/workflows/` の Action は、完全なコミット SHA で固定し、版をコメントに書く ([ADR-0054](docs/decisions/0054-pin-workflow-dependencies.md))。
形が違うと `node --test 'scripts/test/*.test.mjs'` が落ちる。実ジョブ検査の雛形 (`templates/update-probe/`) も独立に固定し、CI でタグを照合する。設定リポジトリの雛形 (`templates/config/`) は固定しない。共通の核の検査 (`repo-core.yml`) だけは `@main` で呼ぶ。

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
```

- 更新は Dependabot の PR で来る。コメントの版とリリースノートを読み、`lint` ジョブ (版のタグと SHA の一致) が通ってからマージする
- 手で足す・上げるときは、SHA を公式のリポジトリのタグから引き、タグとの一致を確かめる:

```bash
git ls-remote https://github.com/actions/checkout refs/tags/v7.0.1 'refs/tags/v7.0.1^{}'   # ^{} の行があればそちら
node scripts/check-action-pins.mjs --remote
node scripts/check-action-pins.mjs --remote templates/update-probe/*.yml
```

- actionlint は `scripts/install-actionlint.sh` が公式リリースの配布物を取り、書いてある SHA-256 と照合してから置く (`./scripts/install-actionlint.sh <置くディレクトリ>`)。
  Dependabot は追えないので、版は人が上げる。手順はスクリプトの冒頭にある

## CI の Go のビルドキャッシュ

CI の Go のジョブ (`go-linux`・`go-macos`・`go-race`・`go-coverage`) は、ビルドキャッシュ (`GOCACHE`) をジョブごとに持つ。決め方と測定値は
[0057](docs/decisions/0057-go-build-cache.md)。

- 保存するのは main への push だけで、検査がすべて通ったときに 1 日 1 回。PR はそれを復元するだけで、保存しない。Release はキャッシュを使わない
- テストは `-count=1` で毎回実行する。キャッシュで省くのはコンパイルと `go vet` だけ
- キャッシュを疑うときは、`gh cache list --key go-build-` で見て、`gh cache delete <id>` で消す。次の run は残っているものを復元し、何も無ければ空から作る

## カバレッジ

CI の `go-coverage` ジョブが、PR と main への push のたびに Go の文カバレッジを測り、run の Summary に表で出す (#174)。
数値はテストの合否に使わない (下がってもジョブは落ちない)。テストが落ちたときは、レポートを出したあとでジョブが落ちる。

- 計測の条件: ubuntu-latest (linux/amd64)・`go.mod` の Go・cgo 有効・`go test -coverprofile` の既定 (パッケージごとに、そのパッケージのテストで実行された文の割合)。
  darwin 専用のファイル (`_darwin.go`) は Linux ではビルドされないので数えない。Summary の冒頭に、OS・Go の版・cgo の有無を出す
- 比較元: PR では base ブランチの先端。CI が測るのは PR を base に取り込んだ merge commit なので、比較元との差がその PR の増減になる。
  main への push では 1 つ前の main。比較元も同じジョブの中で、同じランナー・同じ Go で測る。
  main の計測結果は再利用しない (縮む時間が小さく、待ち時間に効かないため。[ADR-0059](docs/decisions/0059-coverage-base-remeasure.md))。
  比較元が無い・取り出せない・テストが落ちたときは「比較元なし」と理由を出し、この変更の値だけを並べる
- 表の読み方: 全体の割合と増減、増減のあったパッケージ (すべてのパッケージは畳んである)、カバレッジが下がった関数、
  この変更で 1 度も実行されない関数 (新しく足したもの・0 % に落ちたもの)。増減は割合のポイント差で、0.05 ポイント未満は「±0」
  時間に左右される分岐を持つ関数 (例: `internal/ghapp` の `Create`) は、コードを変えなくても 1 回ごとに少し増減する。関数の表で、変えた箇所かどうかを確かめる
- 未実行の行: run の artifact `go-coverage` の `cover.html` をブラウザで開く (実行されなかった文は赤)

手元で測るとき:

```bash
go test -coverprofile=cover.out ./...
go tool cover -func=cover.out    # 関数ごとの割合。最後の行が全体
go tool cover -html=cover.out    # 未実行の行をブラウザで見る
```

比較元とも比べるときは、比較元のコミットでも同じように測り、`go tool cover -func` の出力と一緒に 2 組を `scripts/coverage-diff.mjs` に渡す
(引数はスクリプトの冒頭にある)。手元の Mac の数値は、darwin 専用のファイルも数えるので CI と変わる。

## 片付けの所要時間

ジョブの前後の片付け (`internal/jobclean`) の所要時間は、ベンチマークで測る (#254・[ADR-0040](docs/decisions/0040-per-runner-job-area.md) の「片付けの所要時間」)。
`go test ./...` はベンチマークを走らせないので、CI の合否と時間には入らない。木は一時ディレクトリ (`TMPDIR` の下) にだけ作って消す。

```bash
go test -run '^$' -bench . -benchtime 3x -count 5 ./internal/jobclean
go test -short -run '^$' -bench . -benchtime 1x ./internal/jobclean    # 1,000 ファイルだけ
```

- `ResetCompleted` は終了 hook 相当 (作業ツリー 1,000・10,000・30,000 ファイル × 深さ 1・8 を消す)、`ResetStarted` は開始 hook 相当 (期限内の tool cache を残して調べる)、
  `ResetConcurrent` はランナー 1・2・4 の終了 hook が同時に走る場合。`-short` では 10,000 以上を飛ばす
- 出る値: `ns/op` (片付け全体)、段ごとの時間 `area-ms/op`・`work-ms/op`・`toolcache-ms/op`、件数 `*-removed/op`・`toolcache-scanned/op`
- 変更の前後を比べるときは、同じ Mac・同じ条件・同じ `-count` で両方を測り、中央値で比べる
- Go の無い Mac では、テストバイナリを作って持っていく: `go test -c -o jobclean.test ./internal/jobclean` で作り、測る Mac で
  `./jobclean.test -test.run '^$' -test.bench . -test.benchtime 3x -test.count 5`
- 値は Mac (機種・ディスク・空き容量) に強く依存する。しきい値やテストの合否には使わない

## PR の出し方

テンプレート (目的・変更点・確認方法) を埋める。CI が green になってからマージする。

## リリース

版の正本は git のタグ `v0.x.y` ([ADR-0031](docs/decisions/0031-release-by-tag-and-github-releases.md))。リリースのための PR は要らない。

main の CI が成功すると、Actions の **Release advice** の Summary に、前回タグからの変更、推奨版、確認箇所が出る
([ADR-0068](docs/decisions/0068-release-advice.md))。手元ではタグと履歴を揃えて `node scripts/release-advice.mjs` で HEAD までを試算できる。
「修正候補」でも互換性は未確認。差分を確かめてから人が版を選ぶ。試算でタグや Release は作られない。

- 変更履歴は手で書かない。リリースノートが、前のタグからの PR タイトルを type ごとに並べる (だから PR タイトルは使う人が読む文にする)
- 出すのは main の先端で、CI が通っているときだけ。まず `dry_run` (既定) で起こし、run の画面のノートと、artifact の配布物を見る

```bash
gh workflow run release.yml -f bump=minor
```

- よければ `dry_run` を外して起こす。配布物が揃ってから Release が公開され、タグもそのとき付く

```bash
gh workflow run release.yml -f bump=minor -f dry_run=false
```

- 公開の直前にも、main の先端であることと CI が通っていることを確かめ直す。ビルドの間に main が進んだ・CI が終わっていない・照会できない、のどれでも公開せずに止まるので、main の先端から起こし直す
- 止まったときに消すのは、その実行が作った下書き (id で記録したもの) だけ。記録の無い下書きや公開済みの Release は、理由をログに出して残す。
  同じタグの下書きが残っていると次の実行は作る前に止まるので、中身を確かめてから手で消す
- `bump` は、機能の追加か互換性の無い変更があれば `minor`、直しだけなら `patch` (最初のリリースはどちらでも `v0.1.0`)
- 出した版は消したり打ち直したりしない。壊れていたら次の `patch` を出す (下の「公開した版は変えられない」)
- 配布物の組み立ては手元の Mac でも試せる: `./scripts/build-release.sh 0.0.1`、`./scripts/sign-release.sh --ephemeral` (使い捨ての鍵で署名)、
  続けて `./scripts/verify-release.sh 0.0.1 <sign-release.sh が示した allowed_signers>` (`dist/` にできる)

### 先行版を出す

1 台で確かめてから広げたい版は、先行版 (GitHub の prerelease) として出す ([ADR-0333](docs/decisions/0333-candidate-release.md))。
版を固定した Mac にだけ届き、`latest` の Mac・公式サイト・設定リポジトリの検査には届かない。

1. 先行機で、いまの版の[更新前の検査](templates/update-probe/README.md#観測を集める)を済ませる
2. 先行版として出す (`dry_run` で確かめてから)

   ```bash
   gh workflow run release.yml -f bump=minor -f prerelease=true -f dry_run=false
   ```

3. 先行機の設定リポジトリで `update.version` をその版に固定し、更新後の検査を通す
4. 正常なら、同じ配布物のまま正式版に切り替え、公式サイトを作り直す。先行機の設定も `latest` に戻す

   ```bash
   gh release edit <先行版のタグ> --prerelease=false --latest
   gh workflow run website.yml --ref main
   ```

   異常か未確認なら切り替えない。先行機を前の版に固定し直し、直したものは次の版で出す

切り替えたあとで止めるときは、先行版に戻し、前の版を latest にする。更新済みの Mac は戻らないので、設定で前の版に固定する。

```bash
gh release edit <止める版のタグ> --prerelease
gh release edit <前の版のタグ> --latest
```

### 公式サイトの更新

正式リリースに成功すると、Website が公開タグから導入コマンドとガイドのリンクを取り直し、検査して GitHub Pages に反映する
([ADR-0392](docs/decisions/0392-website-after-release.md))。Release の `dry_run` でも Website の実行履歴はできるが、判定だけで終わり、ビルドと公開は行わない。

公開した版がサイトに反映されないときは、[Website の実行履歴](https://github.com/shinyaoguri/pochi/actions/workflows/website.yml) で
`release`・`build`・`deploy` の結果を確認する。公開にはリポジトリ変数 `WEBSITE_DEPLOY=true` が必要。
Release の公開後に検査が失敗したときは、先に下の「途中で止まったとき」でタグと配布物を確認する。
公開済みの版に問題がなく、サイトだけを更新し直す場合は、原因を解消して次を実行する。

```bash
gh workflow run website.yml --ref main
```

手動実行では `release` の判定を飛ばす。完了後に[公式サイト](https://shinyaoguri.github.io/pochi/)の導入コマンドとガイドが最新版を指すことを確認する。

### 途中で止まったとき

ジョブが落ちた・取り消した・上限 (`timeout-minutes`。[ADR-0056](docs/decisions/0056-job-timeouts.md)) に当たったときは、run の画面で止まった段を見てから、次を確かめる。
plan・build・sign で止まったなら、run の artifact しか作っていないので、そのまま起こし直す。publish で止まったら、`<タグ>` は plan が決めた版:

```bash
gh release view <タグ> --json isDraft,assets,url
git ls-remote origin refs/tags/<タグ>
```

- Release が無い: 何も残っていない。起こし直す
- 下書きのまま残っている (タグはまだ無い): 最後の段 (`公開できなかった下書きを消す`) が消せなかったか、この run が作ったと確かめられなかった。
  その段のログに、消さなかった理由と下書きの id が出る。この run の下書きだと確かめてから `gh release delete <タグ> --yes` で消し、起こし直す
  (残したままだと、次の run の「まだ main の先端で、版が空いていること」が止める)
- 公開されている: タグが付いている。タグが run のコミットを指し、配布物 (`SHA256SUMS` に載ったものと `SHA256SUMS.sig`) が揃っていれば出せている。
  欠けていても消さずに、次の `patch` を出す。「公開した版を、もう変えられないこと」の段で落ちていたら、次の節を見る

### 公開した版は変えられない

リポジトリの [Immutable releases](https://docs.github.com/en/code-security/concepts/supply-chain-security/immutable-releases) を有効にしてあり、
公開した版の配布物とタグは、管理者でも変えられない ([ADR-0058](docs/decisions/0058-immutable-releases.md)。v0.4.0 までの版には効いていない)。

- 題名・ノート・latest の指定は、公開したあとも変えられる。次の `patch` を出すまで壊れた版を最新として見せたくなければ、前の版を latest にする:
  `gh release edit <前のタグ> --latest`
- **Release を消さない。** 消すと、同じタグ名は二度と使えない。次の版の計算が消した版と同じ番号になったら、もう一方の `bump` を選ぶ
- 「公開した版を、もう変えられないこと」の段が落ちたら、公開は済んでいて、設定が外れている疑いがある。設定を確かめて有効に戻し (管理者だけができる)、その版はそのまま残す:

```bash
gh api repos/shinyaoguri/pochi/immutable-releases
```

```bash
gh api -X PUT repos/shinyaoguri/pochi/immutable-releases
```

- 公開した版が GitHub の記録 (release attestation) と合うことは、`gh release verify <タグ>` で確かめられる

### 署名の鍵

`SHA256SUMS` には ed25519 の署名 (`SHA256SUMS.sig`) を付け、pochi はバイナリに埋め込んだ公開鍵 (`internal/dist/allowed_signers`) で確かめてから更新する
([ADR-0045](docs/decisions/0045-managed-update.md))。秘密鍵は、environment `release` の secret `RELEASE_SIGNING_KEY` に置き、リリースの `sign` ジョブだけが使う。
公開鍵が一覧に無い・secret が無い・両者が食い違う、のどれでも、`dry_run` でないリリースは公開する前に止まる (`dry_run` は使い捨ての鍵で確かめるので通る)。

最初の 1 回 (と鍵を作り直すとき) は次を行う。秘密鍵はパスフレーズなしで作り、secret に入れたら手元から消す (控えはパスワードマネージャーに置く)。

```bash
ssh-keygen -t ed25519 -N "" -C "pochi-release $(date +%Y)" -f pochi-release-key
```

1. Settings → Environments で `release` を作り、Deployment branches を `main` だけにする
2. その environment に secret `RELEASE_SIGNING_KEY` として `pochi-release-key` (秘密鍵) の中身を登録する (`gh secret set RELEASE_SIGNING_KEY --env release < pochi-release-key`)
3. `internal/dist/allowed_signers` に `pochi-release namespaces="pochi-release" <pochi-release-key.pub の中身>` の 1 行を足す PR を出し、マージする
4. 公開鍵が入った main からリリースを出す (その版から、署名を確かめて更新するようになる)

鍵を入れ替えるときは、新しい鍵を一覧に足した版を出し、それが各 Mac に行き渡ってから secret を新しい鍵に替え、古い鍵を一覧から外す。
秘密鍵が漏れたときは、すぐ secret を消し、漏れた鍵を外して新しい鍵を足した版を、各 Mac で `sudo pochi setup --version …` により入れる (漏れた鍵で署名された版は、外した版からは入らない)。

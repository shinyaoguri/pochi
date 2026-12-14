# Contributing

## 開発フロー

- GitHub Flow。`main` から `<type>/<短い説明>` ブランチを切り、PR を出す (main への直接 push は ruleset で禁止)
- マージは squash のみ。PR タイトルがそのままコミットメッセージになる
- PR タイトルは Conventional Commits: `<type>(<scope>): <要約>`
  (type は feat / fix / docs / refactor / test / chore / ci / perf / build)。CI の `pr-policy` が検査する
- Issue を閉じる `Closes #N` は PR 本文に書く
- 設計判断は `docs/decisions/` に ADR として残す

## 検証コマンド

監視側は Go (docs/decisions/0013)、表示アプリは Swift (docs/decisions/0029)。CI は次の検査を回している (`gofmt -l .` は何も出なければよい):

```bash
gofmt -l .
go vet ./...
go build ./...
go test ./...
go test -race ./...
GOOS=linux go vet ./...
CGO_ENABLED=0 go vet ./...
shellcheck scripts/*.sh internal/jobhook/*.sh
actionlint
actionlint templates/config/.github/workflows/*.yml
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
node --test 'renderer/test/*.test.js'
node --test 'scripts/test/*.test.mjs'
swift test --package-path app
./scripts/build-app.sh
```

`GOOS=linux go vet ./...` は、darwin 専用のファイルを外してもビルドが通ること (CI の `go-linux` ジョブ) を手元で確かめる。
`CGO_ENABLED=0 go vet ./...` は、C コンパイラの無い Mac でもビルドが通ること (CI の `go-macos` ジョブ) を確かめる。
`go test -race ./...` はデータ競合の検査 (CI の `go-race` ジョブ。Linux で回す)。競合を見つけるとテストが落ち、`WARNING: DATA RACE` の下に、競合した読み書きのスタック (ファイルと行) が出る。
最後の 2 つは macOS でだけ動く (CI の `app` ジョブ)。

公式サイト (`website/`) と renderer を変えたときは、サイトのビルドと検査も通す (CI の Website ワークフロー。[ADR-0043](docs/decisions/0043-website.md))。
ガイドは公開中の最新版のタグから取り込むので、先に `git fetch --tags` しておく:

```bash
cd website && npm ci && npm test && npm run build && npm run check
```

## カバレッジ

CI の `go-coverage` ジョブが、PR と main への push のたびに Go の文カバレッジを測り、run の Summary に表で出す (#174)。
数値はテストの合否に使わない (下がってもジョブは落ちない)。テストが落ちたときは、レポートを出したあとでジョブが落ちる。

- 計測の条件: ubuntu-latest (linux/amd64)・`go.mod` の Go・cgo 有効・`go test -coverprofile` の既定 (パッケージごとに、そのパッケージのテストで実行された文の割合)。
  darwin 専用のファイル (`_darwin.go`) は Linux ではビルドされないので数えない。Summary の冒頭に、OS・Go の版・cgo の有無を出す
- 比較元: PR では base ブランチの先端。CI が測るのは PR を base に取り込んだ merge commit なので、比較元との差がその PR の増減になる。
  main への push では 1 つ前の main。比較元も同じジョブの中で、同じランナー・同じ Go で測る。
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

## PR の出し方

テンプレート (目的・変更点・確認方法) を埋める。CI が green になってからマージする。

## リリース

版の正本は git のタグ `v0.x.y` ([ADR-0031](docs/decisions/0031-release-by-tag-and-github-releases.md))。リリースのための PR は要らない。

- 変更履歴は手で書かない。リリースノートが、前のタグからの PR タイトルを type ごとに並べる (だから PR タイトルは使う人が読む文にする)
- 出すのは main の先端で、CI が通っているときだけ。まず `dry_run` (既定) で起こし、run の画面のノートと、artifact の配布物を見る

```bash
gh workflow run release.yml -f bump=minor
```

- よければ `dry_run` を外して起こす。配布物が揃ってから Release が公開され、タグもそのとき付く

```bash
gh workflow run release.yml -f bump=minor -f dry_run=false
```

- `bump` は、機能の追加か互換性の無い変更があれば `minor`、直しだけなら `patch` (最初のリリースはどちらでも `v0.1.0`)
- 出した版は消したり打ち直したりしない。壊れていたら次の `patch` を出す
- 配布物の組み立ては手元の Mac でも試せる: `./scripts/build-release.sh 0.0.1`、続けて `./scripts/verify-release.sh 0.0.1` (`dist/` にできる)

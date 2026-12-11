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
GOOS=linux go vet ./...
shellcheck scripts/*.sh internal/jobhook/*.sh
actionlint
actionlint templates/config/.github/workflows/*.yml
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
node --test 'renderer/test/*.test.js'
swift test --package-path app
./scripts/build-app.sh
```

`GOOS=linux go vet ./...` は、darwin 専用のファイルを外してもビルドが通ること (CI の `go-linux` ジョブ) を手元で確かめる。
最後の 2 つは macOS でだけ動く (CI の `app` ジョブ)。

## PR の出し方

テンプレート (目的・変更点・確認方法) を埋める。CI が green になってからマージする。

# Contributing

## 開発フロー

- GitHub Flow。`main` から `<type>/<短い説明>` ブランチを切り、PR を出す (main への直接 push は ruleset で禁止)
- マージは squash のみ。PR タイトルがそのままコミットメッセージになる
- PR タイトルは Conventional Commits: `<type>(<scope>): <要約>`
  (type は feat / fix / docs / refactor / test / chore / ci / perf / build)。CI の `pr-policy` が検査する
- Issue を閉じる `Closes #N` は PR 本文に書く
- 設計判断は `docs/decisions/` に ADR として残す

## 検証コマンド

本体は Swift Package (docs/decisions/0002)。CI は次の検査を回している:

```bash
swift build
swift test
shellcheck scripts/*.sh
actionlint
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
```

## PR の出し方

テンプレート (目的・変更点・確認方法) を埋める。CI が green になってからマージする。

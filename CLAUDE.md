# CLAUDE.md

pochi 固有の文脈だけを書く (全般の進め方はグローバル CLAUDE.md と CONTRIBUTING.md)。

## 現状

- 目的・技術スタックは未確定 (docs/decisions/0001)。スタックを決めるときは同 ADR の「影響」にある
  一式 (CI ジョブ・テストディレクトリ・dependabot・検証コマンドの記載・required checks) を同じ PR でそろえる

## 検証コマンド

スタック確定まではスタックに依存しない検査だけ。CI の `lint` / `pr-policy` ジョブと同じ:

```bash
shellcheck scripts/*.sh
actionlint
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
```

## 構成

- `docs/decisions/` — ADR (状態 / 文脈 / 決定 / 影響)
- `scripts/` — CI とローカルで共用する検査スクリプト
- `.github/workflows/freshness.yml` — 週次のリンク切れ検知。検知結果は label:freshness の Issue に起票される

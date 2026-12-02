# CLAUDE.md

pochi 固有の文脈だけを書く (全般の進め方はグローバル CLAUDE.md と CONTRIBUTING.md)。

## 現状

- 目的と全体設計は docs/design/overview.md、技術スタックは docs/decisions/0002 (Swift + Web 描画) で確定済み
- ただし 0001 の「影響」にある一式 (CI ジョブ・テストディレクトリ・dependabot・検証コマンドの記載・required checks) は
  まだ入っていない。M0 の骨格づくり (#2) で、骨格と同じ PR でそろえる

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

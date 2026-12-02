# AGENTS.md

pochi で作業する AI エージェント (Claude Code・Codex など) に共通する、リポジトリ固有の文脈の正本。
開発フロー (ブランチ・PR・コミット規約) は [CONTRIBUTING.md](CONTRIBUTING.md) にあり、ここには写さない。
`CLAUDE.md` はこのファイルを読み込むだけの入口なので、追記はこちらへ行う。

## 現状

- 目的と全体設計は [docs/design/overview.md](docs/design/overview.md)、技術スタックは
  [docs/decisions/0002](docs/decisions/0002-swift-and-web-rendering.md) (Swift + Web 描画) で確定済み
- ただし [0001](docs/decisions/0001-record-decisions-and-defer-stack.md) の「影響」にある一式
  (CI ジョブ・テストディレクトリ・dependabot・検証コマンドの記載・required checks) はまだ入っていない。
  M0 の骨格づくり (#2) で、骨格と同じ PR でそろえる。0001 が「CLAUDE.md の検証コマンド」と書く箇所は、
  いまはこのファイルの「検証コマンド」節を指す

## 検証コマンド

スタック確定まではスタックに依存しない検査だけ。CI の `lint` / `pr-policy` ジョブと同じ:

```bash
shellcheck scripts/*.sh
actionlint
PR_TITLE="feat: 例" ./scripts/check-pr-title.sh
```

## 構成

- `docs/design/` — 設計の叩き台
- `docs/decisions/` — ADR (状態 / 文脈 / 決定 / 影響)。設計判断はここへ残す
- `scripts/` — CI とローカルで共用する検査スクリプト
- `.github/workflows/freshness.yml` — 週次のリンク切れ検知。検知結果は label:freshness の Issue に起票される

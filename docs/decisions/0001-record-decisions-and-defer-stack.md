# 0001. 設計判断を ADR で残し、技術スタックの決定は先送りする

## 状態

採用 (2026-12-02)

## 文脈

pochi は目的・技術スタックが未確定の段階でリポジトリだけを先に整えた。
なぜその形なのかはコードにも履歴にも残らないため、判断はこのディレクトリに ADR として残す。
一方で、スタックが無いうちは検証コマンド (lint / test) もテストディレクトリも決められない。

## 決定

- 設計判断は `docs/decisions/NNNN-<短い説明>.md` に、状態 / 文脈 / 決定 / 影響の 4 節で書く
- 技術スタックは今は決めない。CI (`.github/workflows/ci.yml`) はスタックに依存しない検査
  (actionlint・shellcheck・PR タイトル lint) だけを回す
- テストディレクトリと、テストを CI で回す設定はスタック確定時に作る

## 影響

- スタックを決めたら、その判断を次の ADR に書き、同じ PR で次を行う:
  - ci.yml に検証コマンドのジョブを足す
  - テストディレクトリ (種別の慣習に沿った `tests/` ・`Tests/` 等) を作る
  - `.github/dependabot.yml` にそのエコシステムを足す
  - CLAUDE.md・CONTRIBUTING.md の検証コマンドを埋める
  - ruleset の required_status_checks に新しいジョブを登録し、/repo-audit を回す

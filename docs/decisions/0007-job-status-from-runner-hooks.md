# 0007. ジョブ状態はランナーの公式 job hooks を主に、GitHub API を補助にして取る

## 状態

採用 (2026-12-02)。[0006](0006-job-status-sources.md) を置き換える。
hook とジョブを動かすユーザーは [0036](0036-separate-runner-user.md) で `_pochirunner` に改めた (「影響」の `_pochi` は、そう決める前の記述。#325)

## 文脈

[0006](0006-job-status-sources.md) では、ランナーのローカルログ (`_diag/Runner_*.log`・`Worker_*.log`) を解析してジョブの開始・終了を拾うことにした。
しかしログ形式は非公式で、actions/runner は自動更新されるので、ある日黙って解析が壊れうる。pochi で最も脆い箇所になる。

actions/runner には、ジョブの前後にスクリプトを実行する公式の仕組み (job hooks) がある。
環境変数 `ACTIONS_RUNNER_HOOK_JOB_STARTED` / `ACTIONS_RUNNER_HOOK_JOB_COMPLETED` にスクリプトのパスを指定すると、
ジョブの開始時と終了時にそれが実行され、スクリプトからは `GITHUB_REPOSITORY`・`GITHUB_WORKFLOW`・`GITHUB_RUN_ID` などを読める。
誰が起こしたジョブか (`GITHUB_TRIGGERING_ACTOR`・`GITHUB_EVENT_NAME`・`GITHUB_HEAD_REF` / `GITHUB_REF_NAME`) も同じ環境変数から読めるので、誰の・どのリポジトリのジョブかは hook だけで分かる。

## 決定

- **job hooks を主にする。** pochi はランナーの環境に hook スクリプトを設定する。hook は `GITHUB_*` の値を 1 行の JSON にしてエージェントの受け口 (`_pochi` だけが書けるディレクトリ) に追記し、**必ず `exit 0` で終える** (hook の失敗はジョブの失敗になるため)。受け口の形式と片付け方は [0018](0018-job-hook-inbox.md)
- **API を補助にする。** 結果 (conclusion)・ジョブ名・URL は、hook で拾ったジョブについて API で補う。hook が届かないときは、ランナーの `busy` のポーリングで最低限の状態 (idle / busy) を保つ
- ランナーのログは解析しない。ステップ単位の進捗は表示しない
- Webhook は使わない ([0006](0006-job-status-sources.md) と同じ)

## 影響

- ランナーの更新でログ形式が変わっても表示は壊れない。依存するのは公式に文書化された hook と API だけになる
- 誰の・どのリポジトリのジョブかは hook だけで分かるので、API の補完を待たずに表示できる ([state-protocol.md](../design/state-protocol.md#誰のジョブか))
- hook スクリプトはジョブと同じ `_pochi` ユーザーで動く。中身は「追記して `exit 0`」だけに保ち、ジョブの時間をほとんど延ばさない
- ステップ名を表示できなくなる。必要になったら、ログ解析を「失敗してもよい追加情報」として足す

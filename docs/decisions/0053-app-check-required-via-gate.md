# 0053. 表示アプリの検査は関わる変更のときだけ走らせ、いつも走るゲート `app-required` を必須チェックにする

> [0386](0386-standalone-menubar.md) で一部変更。必須ゲートは継続。対象をメニューバーと配布の検査に変更。

## 状態

採用 (2026-12-15)。#268。ruleset への登録は、実際の PR で動きを確かめてから人が行う (下の「登録の手順」)

## 文脈

表示アプリの検査 (CI の `app` ジョブ。`macos-26` で `swift test --package-path app` と `./scripts/build-app.sh`) は #69 で入れ、
必須にするかは別に決めることにしていた ([0029](0029-display-app-shell.md) の「影響」)。main の ruleset の必須チェックは
`lint`・`pr-policy`・`go-linux`・`go-macos`・`go-race`・`renderer` の 6 つで、`app` は入っていない。

- 34 件の PR のうち 9 件が、`app` が終わる前にマージされていた。Swift のテストや組み立てが落ちても、マージは止まらない
- `app` は macOS のランナーで数分かかる。表示アプリに関わらない PR (監視側だけ・文書だけ) でも毎回走らせたくはない
- ワークフローの `paths` で workflow ごと飛ばすと、必須チェックの結果が出ず、Pending のまま残ってマージできない
- ジョブを `if:` で飛ばすと skipped になり、必須チェックとしては通った扱いになる。前のジョブ (判定) が落ちたときも
  `needs` の先は skipped になるので、`app` をそのまま必須にすると、判定が壊れたときに素通りする
- Swift のテストは `app/` の外も読む (`renderer/` の下すべてと、`cmd/pochi/agent.go` の `displayAppOrigin`)。
  `.app` には `renderer/` を同梱する (`scripts/build-app.sh`)

## 決定

### 3 つのジョブに分け、必須にはゲートだけを登録する

| ジョブ | ランナー | 走る条件 | 役目 |
|---|---|---|---|
| `app-changes` | ubuntu | いつも | 表示アプリに関わる変更かを `affected` (true / false) で出す |
| `app` | macos-26 | `affected` が `true` のとき | これまでどおり、Swift のテストと `.app` の組み立て |
| `app-required` | ubuntu | いつも (`always()`) | `app-changes` と `app` の結果を確かめる。**ruleset に登録するのはこれ** |

`app` のジョブ名は変えない (`app/Package.swift` の tools-version の注記などが名前で指す)。`app` と `app-changes` は必須に登録しない。

### 対象の変更

`scripts/app-affected.mjs` の `APP_INPUTS` が正本。どれかに当たるパスが 1 つでも変われば対象にする。

- `app/` の下すべて (Swift Package・Info.plist)
- `renderer/` の下すべて (`.app` に同梱する。Swift のテストが `test/` も含めて読む)
- `scripts/build-app.sh` (組み立て)
- `cmd/pochi/agent.go` (Swift のテストが `displayAppOrigin` と突き合わせる)
- `.github/workflows/ci.yml` と `scripts/app-affected.mjs` (判定そのもの)

`build-app.sh` が読むリポジトリのファイルと、Swift のテストが `#filePath` から読むファイルが一覧に入っていることは、
`scripts/test/app-affected.test.mjs` が両方のソースを読んで確かめる。一覧から外れたものを足すと、テストが落ちる。

### 差分の取り方

- PR では、CI がチェックアウトする merge commit (PR の head を base ブランチの先端に取り込んだもの) と、その 1 つ目の親の差分を
  `git diff --name-status --no-renames -z` で取る。取り込んだときに main へ入る変更そのものなので、base ブランチ側の新しい変更は入らない。
  タイトルだけの変更 (`edited`) でも同じ merge commit を見るので、同じ結果になる
- `--no-renames` で、移動は「移動元の削除」と「移動先の追加」になる。移動元・削除したパスも判定に入る
- merge commit の 2 つ目の親が PR の head と違う・merge commit でない・git が失敗する・出力を読めない、のどれでも対象にする (走らせて確かめる)
- main への push (と PR 以外のイベント) はいつも対象にする

### ゲートの判定

`app-changes` が success でなければ止める (対象かが分からない)。そのうえで:

| `affected` | `app` の結果 | ゲート |
|---|---|---|
| `true` | success | 通す |
| `true` | failure・cancelled・skipped・結果なし | 止める |
| `false` | skipped (飛ばした) | 通す |
| `false` | success | 通す (走らせる理由は無いが、通ったものは止めない) |
| `false` | failure・cancelled・結果なし | 止める |
| それ以外 (空など) | どれでも | 止める |

ゲートのジョブにも段にも `always()` を付ける。run がキャンセルされると、条件の無い段は飛ばされ、何も確かめずにジョブが成功するため。

### 登録の手順 (人の作業)

1. この判定が入ったあと、表示アプリに関わる PR と関わらない PR の両方で、`app-required` が期待どおりに通る・止めることを確かめる
   (関わらない PR では `app` が skipped、`app-required` が success になる)
2. main の ruleset (Settings → Rules → Rulesets → `main`) の Require status checks に `app-required` を足す (GitHub Actions のチェック)。
   `app` と `app-changes` は足さない
3. ジョブ名を変えたときは、ruleset も同じ PR の前後で直す ([0001](0001-record-decisions-and-defer-stack.md))

## 検討した案

| 案 | 評価 |
|---|---|
| `app` を毎回走らせて必須にする | 一番単純だが、関わらない PR でも macOS のランナーを数分使い、待ち時間が延びる |
| ワークフローの `paths` で、表示アプリ用のワークフローを分ける | 関わらない PR で結果が出ず、必須チェックが Pending のまま残る |
| `app` を `if:` で飛ばし、`app` 自体を必須にする | 判定のジョブが落ちると `app` が skipped になり、通った扱いで素通りする |
| 外部のアクション (`dorny/paths-filter` など) で判定する | 依存が増え、移動元の扱いや取れないときの振る舞いを自分で確かめにくい。判定は数十行で書け、テストもできる |
| GitHub API (`pulls/{n}/files`) で変更の一覧を取る | 権限 (`pull-requests: read`) と件数の上限 (3,000) の扱いが増える。merge commit の差分なら手元と同じ git で確かめられる |

## 影響

- 必須チェックの登録が済むまでは、これまでどおり `app` の失敗でマージは止まらない (ゲートの結果は見えるようになる)
- 対象の一覧を変えるときは、`APP_INPUTS` と、この ADR の一覧と、テストを一緒に直す。Swift のテストが新しくリポジトリのファイルを読むようにしたら、
  テストが一覧への追加を求める
- `cmd/pochi/agent.go` を変える PR では、監視側の変更でも `app` が走る

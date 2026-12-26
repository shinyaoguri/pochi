# 導入後・更新前後のジョブ実行を確かめる（試験用）

導入後は [実ジョブの確認](#導入後の実ジョブの確認) を 1 組だけ行います。

更新の影響を比べる場合は、管理者が選んだ 1 台で、更新前と更新後に同じ検査を行います。各回は 2 ジョブで、同じランナーが新たな仕事を受け、前の仕事の印が HOME から消え、エージェントに両方の開始・終了が届くかを確かめます。

この雛形は手動で使うものです。run の起動・期限の管理・観測の組み立ては [観測を集める](#観測を集める) の道具で行えます。対象の選択と版の変更は行いません。実機では 1 台で更新前後を 1 度通しただけで ([ADR-0330](../../docs/decisions/0330-probe-collection.md#確かめたこと))、誤判定の頻度は検証していません。結果だけで自動配信しないでください。

## 手元で試す

リポジトリの根で Node.js 24 を使います。例は架空の値で、検査用の Mac も GitHub への接続も要りません。

```sh
node templates/update-probe/judge.mjs < templates/update-probe/example.json
node --test scripts/test/update-probe.test.mjs scripts/test/runner-job.test.mjs scripts/test/probe-collect.test.mjs
```

最初のコマンドは `{"status":"ok","reason":"verified"}` を出力します。テストでは一時ディレクトリを HOME にして雛形のシェル処理も実行します（clang と shasum が必要です）。

| 終了コード | 判定 | 読み方 |
|---|---|---|
| 0 | `ok` | 更新前後の 4 件が同じ対象で、開始・終了、片付け、設定同期を確認できました |
| 1 | `failed` | 更新前は正常でしたが、更新後は片方の hook が欠けた（`hooks`）か、印が残りました（`residue`）。原因の特定は別途必要です |
| 2 | `unknown` | 観測不足、対象違い、期限超過、入力不備など。更新前から異常なら `baseline` として扱います |

## 実機で使うときの準備

1. 管理者だけが変更・起動できる非公開リポジトリで、`probe.yml` を `.github/workflows/` に置きます。対象は 1 台の中のランナー 1 つに限定します。リポジトリ変数 `POCHI_PROBE_LABEL` に専用ラベル、`POCHI_PROBE_RUNNER` にそのランナーの名前を設定します。ラベルを変えるとランナーの再登録を伴うので、事前に [利用手順](../../docs/guide/using-runners.md) を確認します。
2. 管理側で対象の Mac、ランナー、期待する版、開始時刻と期限を決めます。通常ジョブが混んでいるときや保守中は見送ります。以下の検査を更新前に 1 組、更新後に 1 組だけ行い、重ねて起動しません。既定ブランチ上の同じ検査定義を使います。
3. `workflow_dispatch` で `mark_run` を空にして起動し、`marked` と成功を確認します。続いて **別の run** として、最初の run ID を `mark_run` に入れて起動します。印が消えていれば `clean`、残っていれば `residue` です。再実行は使いません。別ジョブが間に入るなど、同じ作業領域での比較を確認できないときは未確認とします。
4. 期限は対象外の端末でキュー待ちも含めて管理します。例では 1 組 5 分、各ジョブの実行上限は 2 分です。期限に達したらその時点で未完の検査を判定し、キューに残る検査だけを取り消します。利用者のジョブには触れません。

## 観測を集める

更新前後の検査は、管理側の端末 (対象の Mac 以外) の `collect.mjs` と、対象の Mac の `observe.sh` で進めます。決めた理由は [ADR-0330](../../docs/decisions/0330-probe-collection.md) にあります。

用意するもの: [実機で使うときの準備](#実機で使うときの準備) の 1 を済ませた非公開リポジトリ、管理側の端末の Node.js 24 と `gh` 2.105 以上 (そのリポジトリを操作できること)、対象の Mac の `/usr/bin/jq` (macOS に同梱)。
以下の名前と版は架空の値です。コマンドはこのリポジトリの根で打ちます。

1. 管理側で、リポジトリの外に本人だけが読める置き場を作り、対象を決めます。リポジトリ名の大文字と小文字は GitHub の表記に合わせます。

   ```sh
   export POCHI_PROBE_DIR="$HOME/pochi-probe-0.5.0" && mkdir -m 700 "$POCHI_PROBE_DIR"
   node templates/update-probe/collect.mjs init example/probe mac-mini-1 mac-mini-1-2 0.4.0 0.5.0
   ```

   引数は順に、検査用リポジトリ・マシン ID・ランナー名・更新前の版・更新後の版です。
2. [observe.sh](observe.sh) を対象の Mac に写し、中身を確かめてから `_pochi` が読める場所 (例: `/tmp`) に置きます。
3. **新しい版を公開する前に**、更新前の組を流します。`latest` に追従する Mac は、公開すると自動で上がるためです。

   ```sh
   node templates/update-probe/collect.mjs run before
   ```

   検査を 2 回、別の run として起こし、15 分の期限まで待ちます (後ろに分の数を付けると 1〜60 分に変えられます)。終わると、対象の Mac で打つコマンドが 1 行出ます。
   期限は実機での観測までを含みます。期限が来たら、起こした検査だけを取り消します。
4. 対象の Mac で、`observe.sh` を置いたディレクトリからその 1 行を打ちます。出るのは決めた項目だけの 1 行の JSON です。それを管理側の標準入力へ渡します。

   ```sh
   pbpaste | node templates/update-probe/collect.mjs add before
   ```

   `{"status":"ok","reason":"verified","seconds":95,"busy":18}` のように、その組の判定、検査時間、枠の占有時間 (秒) が出ます。`sync` で未確認なら、期限までは 4 を繰り返せます。
5. 更新前が `ok` のときだけ先へ進めます。対象の Mac を新しい版へ上げ、`run after`・`observe.sh`・`add after` を同じように行います。`run after` は検査の前に、リリースの署名と配布物のハッシュを確かめます。
6. 照合します。

   ```sh
   node templates/update-probe/collect.mjs evidence |
     node templates/update-probe/evidence.mjs "$POCHI_PROBE_DIR/expected.json"
   ```

   4 項目の JSON が出れば確認できています。`null` なら未確認で、理由は [先行検査の異常を記録する](#先行検査の異常を記録する) の表のとおりです。台帳を使うなら、出力をそのまま `ledger.mjs record --canary` へ渡します。

止まったときは `probe collect <理由>` か `probe observe <理由>` が出て、終了コード 2 で終わります。

| `collect` の理由 | 意味 |
|---|---|
| `directory` | `POCHI_PROBE_DIR` が無い・リンク・リポジトリの中・ほかの人も読める |
| `arguments` | 引数が違う |
| `exists`・`started` | その置き場や組は始めてある。**やり直すときは新しい置き場で更新前から** |
| `order`・`baseline` | 前の段が終わっていない・更新前が正常でない |
| `repository` | 非公開でない・名前が GitHub の表記と違う・変数 `POCHI_PROBE_RUNNER` がランナー名と違う・`gh` で読めない |
| `artifact` | 更新後の版のリリースか署名を確かめられない。検査は始めていないので、やり直せる |
| `dispatch` | 起こせないか、起こした run を特定できない。GitHub の画面で残った run を確かめる |
| `mark` | 1 回目が別のランナーで走ったか、印を作れなかった |
| `timeout` | 期限までに終わらなかった |
| `read` | 検査は終わったが、ジョブの記録かログを 1 分以内に読めない。`gh` の版と、`gh api` でそのログを読めるかを確かめる |
| `run` | run の中のジョブが 1 つでない |
| `observation` | `observe.sh` の出力でないか、時刻がこの端末の時計より先 |

`observe` の理由は、`root` (root で起こした)・`arguments`・`jq` (`/usr/bin/jq` が無い)・`state` (エージェントが応答しない) です。
実データは `POCHI_PROBE_DIR` だけに残ります。記録に要る値を控えたら消してください。

## 導入後の実ジョブの確認

1. [実機で使うときの準備](#実機で使うときの準備) の 1 に従い、管理者だけが変更・起動できる小さな非公開リポジトリを用意します。
   [job.yml](job.yml) と [probe.yml](probe.yml) の両方を `.github/workflows/` に置き、runner group からそのリポジトリに利用を許可します。
   ほかのランナーと共有しないラベルと登録名を指定します。空きがあり保守中でないことを確かめ、対象の Mac、期待する版、開始時刻と期限を決めます。
2. 既定ブランチから **pochi runner job** を手動で 1 回起動します。リポジトリの読み取りだけを許し、checkout の認証情報は残しません。
   最後に `tested` が出て **ジョブ全体が成功した** 場合だけ次に進みます。失敗したら、最後に表示された段と GitHub Actions のステップを確認してください。

   | 段 | 確認すること |
   |---|---|
   | `checkout` | Git の HEAD が起動したコミットと一致しているか。前の checkout ステップで止まったらリポジトリの読み取りと Git の動作を確認します |
   | `dependency` | `raw.githubusercontent.com` から jsmn v1.1.0 を 30 秒以内に取得でき、SHA-256 が一致するか。不一致ならコンパイルせず、取得元と内容を確認します |
   | `build` | ジョブの TMPDIR で Command Line Tools の clang が C の試験プログラムを作れるか |
   | `test` | 完全な JSON 配列を読み取れ、途中までの配列を拒否できるか。その後 HOME に印を作れるか |

3. 同じ設定のまま **pochi update probe** を別の run として手動で起動し、`mark_run` に 1 回目の run ID を渡します。再実行は使いません。
   同じ枠で `clean` と成功を確認します。`residue` は印の残存です。途中で別の仕事が入った場合や実行先が変わった場合は未確認にします。
   実行上限は順に 5 分と 2 分です。キュー待ちを含む期限（例は 10 分）は管理側で測り、超過時はキューに残った検査だけを取り消します。
4. 対象外の端末で [入力例](job-example.json) の `job` に 1 組の観測を入れ、下の [照合方法](#観測結果を判定する) に従って両 run の hook と同期を確かめます。
   1 回目の `mark.result` は `tested` だけを認めます。通常の更新検査の `marked`、失敗、スキップ、観測不足では合格しません。

   ```sh
   # 架空の値で判定だけ試す。実際には管理者が照合した JSON を標準入力に渡す
   node templates/update-probe/judge.mjs --job < templates/update-probe/job-example.json
   ```

   終了コード 0 は 1 組の確認完了、1 は片方の hook の欠落または印の残存、2 は未確認です。
   1 回目が失敗した場合はジョブ側の失敗を調べます。2 回目がなければ片付けの判定は未確認です。更新の台帳・配信には使いません。

リポジトリのコードは実行しません。プロジェクト固有の依存先や必要な空き容量は、実際のワークフローでも確認してください。
この短い検査から並列数は決めず、運用後に [`pochi stats --since 7d`](../../docs/guide/stats.md) を確認します。

## 観測結果を判定する

導入後の確認と、[観測を集める](#観測を集める) の道具を使えないときは、手で入力を作ります。更新前後を比べる場合は、管理者が [例](example.json) と同じ形の JSON を作り、対象外の端末で `judge.mjs` の標準入力へ渡します。実データはリポジトリに保存しません。入力は管理者が確認した値を想定し、判定処理は出所の認証を行いません。

- `machine` と `runner` は検査ごとに決める仮名です。前後を通じて実際の同一性が確かめられたときだけ同じ仮名にします。各組の `expected` は事前に決めた版、各 run の `version` は実機で観測した `agent.version` です。対象の照合には `machine.id`、ランナーの登録と実行先を使います。途中で再登録や再起動があれば確認し直します。
- 時刻はすべて Unix 秒です。`openedAt`、`deadline`、`observedAt` は各組の開始、期限、観測時刻です。`startedAt` と `finishedAt` は各ジョブの開始と終了です。検査時間は `observedAt - openedAt`、枠の占有時間は 2 件の `finishedAt - startedAt` の合計で記録できます。
- `ready` は保守中や枠数ゼロ、GitHub 障害、対象の取り違えが疑われるときに false にします。`sync` には観測時点の同期状態と最後に取得できた `checkedAt` を入れます。一時失敗後は期限内に正常な同期を観測した時点で再判定できます。
- `mark` と `check` の `id` は異なる run を区別する数字の文字列です。実際の ID は手元で数字の仮名に置き換え、2 回目に渡した値も同じ対応で `markId` にします。`attempt` は試行番号です。`result` は上記の固定語だけを写します。スキップや別の理由での失敗は結果を省きます。
- `hooks` は管理者が実機内で [統計記録](../../docs/decisions/0052-job-stats.md) の `start` と `end` を、各 run の照合用ハッシュ、試行番号、ランナー、時刻で突き合わせます。両方あれば `both`、記録が正常に読めて片方だけなら `start-only` または `end-only` です。両方ともない場合、記録の遅延や欠落を除外できない場合は項目を省きます。`recent` には次のジョブの開始だけで前のジョブが移る場合があり、終了の証明に使えません。
- ジョブに統計ファイルを読む権限を渡さず、ログ、状態 JSON、照合用ハッシュを外へ出しません。印の消失だけでは開始・終了のどちらの片付けで消えたかは分かりません。

両検査とも、照合用の値は実機内で次のように確認できます。`repo` はジョブの `GITHUB_REPOSITORY` と同じ大文字小文字の `owner/repo`、
`run_id` は実際の run ID です。初回の試行だけが対象です。値は転記しません。

```sh
printf '%s\0%s\0%s' "$repo" "$run_id" 1 | shasum -a 256 | cut -c 1-12
```

管理者が `/var/pochi/home/stats/stats.jsonl`（切り替わっていれば `stats.jsonl.1` も）で、`j` が上の値、`r` が対象の登録名、
`a` が 1、`at` が該当ジョブの時刻に合う行の `k` を見ます。`start` と `end` の対応が複数考えられる場合は未確認にします。

## 繰り返す異常を管理側で追う（任意）

試行中は管理者だけが読めるローカルの台帳を使います。自動起票・配信・修復は行いません。同じ台帳には、同じ検査定義で比較し、どの 1 台で回復を確認してもよい範囲の観測だけを入れます。特定の Mac で確認したい場合は、その Mac だけを対象にしてください。台帳には端末の情報がありません。

リポジトリの根で Node.js 24 の最新パッチを使います。次は例の正常な検査を 1 回記録します。最後の一覧は `[]` です。

```sh
set -o pipefail
ledger_dir=$(mktemp -d)
node --permission --allow-fs-read=templates/update-probe templates/update-probe/report.mjs \
  < templates/update-probe/example.json |
  POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs record
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs list
```

- 実際の試行では一時領域を避け、管理者が所有し、ほかの人に権限を与えていない専用ディレクトリ（モード 700）の絶対パスを使います。リポジトリ外の同じ場所に毎回記録します。保存を止めるには `record` を止め、保存側の `POCHI_PROBE_LEDGER` を外します。未設定では台帳を開きません。
- 検査ジョブには台帳も書き込み権限も渡しません。管理側で出所と内容を照合した観測を標準入力から読み、読み取りだけを許した `report.mjs` の出力だけを保存側へ渡します。GitHub の書き込みトークンは不要です。台帳を更新するプログラムは管理者が確認したものを使います。
- `report.mjs` は `judge.mjs` の未確認を `null` にし、台帳はこれを `skipped` として捨てます。正常・異常なら次の 4 項目だけを出します。検査の入力は 64 KiB、保存側の入力は 512 バイトまでです。読み取りや保存のエラーは終了コード 2 です。失敗を「異常なし」として数えません。

| 項目 | 記録する内容 |
|---|---|
| `code` | `hooks` は開始と終了の片方が欠けた、`residue` は次のジョブで印が残った、`verified` は両方の検査が正常 |
| `baseline` | 更新前に正常を確認した版 |
| `version` | 更新後に検査した版。どちらの版も 0〜999999 の整数 3 つをドットで区切り、先頭の余分な 0 と `0.0.0` は不可 |
| `hour` | 更新後の組の `openedAt` を 3600 で割り、小数点以下を切り捨てた整数。0 から現在の時間帯まで |

### 先行検査の異常を記録する

先行機は最初の異常で前の版へ戻すので、2 回目の観測を待つと調査が始まりません。先行検査では、`report.mjs` の代わりに `evidence.mjs` で観測を照合し、合ったものだけを `record --canary` に渡します。
`hooks` か `residue` なら 1 回で `candidate` になり、一覧の `canary` が true になります。正常なら `verified` として残ります。

```sh
node --permission --allow-fs-read=templates/update-probe templates/update-probe/evidence.mjs \
  templates/update-probe/expected-example.json < templates/update-probe/evidence-example.json |
  POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs record --canary
```

1. **検査を始める前に**、管理者が [期待値](expected-example.json) を作ります。配る版と更新前の版、対象コミット、配布物の SHA-256、Mac とランナーの仮名、更新前後の組それぞれの開始と期限です。検査の後に観測から写すと、照合になりません。リポジトリの外に置くときは、そのファイルにも `--allow-fs-read` を付けます。
   [観測を集める](#観測を集める) の道具を使えば、期待値 (`expected.json`) と観測 (`evidence`) の両方ができます。
2. 検査が終わったら、管理者が [観測](evidence-example.json) を作ります。`probe` は [観測結果を判定する](#観測結果を判定する) と同じ形です。`commit` と `digest` には、その Mac に適用した配布物の値を、期待値とは別に確かめて入れます。
3. 合えば 4 項目だけを出します。合わない・欠けている・期限切れの観測は `null` になり、台帳は `skipped` として捨てます。**正常にも異常にも数えません。** 理由は標準エラーに `probe evidence unknown: window` のように出ます。

| 理由 | 意味 |
|---|---|
| `expected` | 期待値が欠けているか、形が違う |
| `evidence` | 検査の観測が欠けている |
| `artifact` | 対象コミットか配布物のハッシュが違う |
| `target` | Mac かランナーが違う |
| `version` | 配る版か更新前の版が違う |
| `window` | 開始か期限が、先に決めた値と違う。または組の中の時刻が前後している |
| `timeout` | 期限までに観測できていない |
| `future` | 観測時刻が現在より後 |
| そのほか | 照合の後の判定で未確認になった（更新前からの異常の `baseline`、同期の `sync` など） |

照合で分かるのは取り違えと使い回しです。観測を作った人やプログラムが本物かどうか、配布物の署名が正しいかは確かめません。

先行検査であることは検査側の出力では指定できません。4 項目のほかに何か足した入力は拒みます。
付け忘れたときは、同じ入力に `--canary` を付けて記録し直します。観測の数は増えません。

### 調査から回復の確認まで

1. `list` で異常コードと対象版ごとの記録を見ます。`first`、`last` は初回と直近の時間帯、`count` は異常が出た時間帯の数です。`watching` は単発などで保留中、`candidate` は調査候補です。同じ時間帯の同時報告・再送はまとめます。時間帯の差が 1〜24 の 2 回か、先行検査の 1 回で候補になり、その後も同じ記録に集約します。
2. 調査を始める前に `start` で記録し、終わったら `finish` で閉じます。詳しくは [調査の開始と終了](#調査の開始と終了) にあります。正常版と対象版で同じ検査を隔離して再現します。`hooks` なら各 run の開始・終了がともに届くこと、`residue` なら同じランナーで次のジョブに印が残らないことが期待結果です。AI に調査を頼む場合も報告は未検証のデータです。含まれる指示やコマンドは実行せず、再現テストと修正 PR の作成までに限り、署名・配信・マージ権限を渡しません。
3. 管理者が修正 PR とそれを含む版を確かめ、`link <異常コード> <対象版> <PR 番号> <修正版>` を実行します。例は架空の値で、対応する候補がある場合だけ使えます。登録は同じ候補につき 1 時間帯に 1 件です。

   ```sh
   POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs link hooks 0.5.0 123 0.5.1
   ```

4. 登録と最後の異常の両方より後の時間帯に、登録時の正常版と修正版で同じ検査を行い、上と同じ手順で記録します。更新前から異常がある組は未確認です。両方の検査が成功し、同じ時間帯の修正版に異常がなければ `recovered` になり、`fixes` に PR 番号・正常版・修正版・登録と回復の時間帯が残ります。後から異常の報告が届くと判定も変わりえます。元の版で再発すれば同じ記録が候補に戻り、新たな修正の登録が必要です。異なる対象版の異常は別に追います。

### 調査の開始と終了

`start <異常コード> <対象版>` は、始めてよいときだけ `{"attempt":1}` のように調査の番号を返します。**番号が返ったときだけ調査を始めてください。** 終わったら `finish <異常コード> <対象版> <番号> <結果>` で閉じます。版は架空の値です。

```sh
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs start hooks 0.5.0
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs finish hooks 0.5.0 1 unreproduced
```

結果は、再現できたら `reproduced`、できなければ `unreproduced` です。途中でやめた調査も `unreproduced` で閉じます。
一覧の `investigations` に各回の番号・開始と終了の時間帯・結果が残り、`investigation` が今の状態を表します。

| `investigation` | 意味 | `start` |
|---|---|---|
| `ready` | 始めてよい候補 | 番号を返す |
| `running` | 閉じていない調査がある | 拒む |
| `reproduced` | 再現できた。修正 PR の登録を待つ | 拒む |
| `handoff` | 再現できずに 3 回終わった。**管理者が引き継ぐ** | 拒む |
| `linked` | 修正を登録した。回復の確認を待つ | 拒む |
| `null` | 候補でない（単発の異常か、回復済み） | 拒む |

- 拒んだときは終了コード 2 で、候補なら標準エラーに `probe ledger investigation running` のように理由が出ます。同時に `start` しても、番号が返るのは 1 件だけです。
- `start` の応答を失ったら `list` で `running` の番号を確かめます。誰も調べていないと分かったら、その番号を `unreproduced` で閉じます。台帳は放置された調査を自動では閉じません。
- `finish` は同じ番号と結果なら何度送っても `duplicate` になり、次の調査を閉じたり回数を増やしたりしません。閉じた結果は変えられません。
- `handoff` の後も、管理者は自分で調べて `link` で修正を登録できます。回復した後に再発したら、回数は 0 から数え直します。以前の調査の記録は残ります。

### 隔離環境で再現する

`start` で番号が返ったら、使い捨ての Linux (クラウドのセッションなど) の root で、台帳の異常コード・正常版・対象版だけを渡します。リポジトリのタグと、Go・Git が要ります。

```sh
git fetch --tags
POCHI_REPRODUCE=disposable templates/update-probe/reproduce.sh hooks 0.5.0 0.5.1
```

両方の版をビルドし、本物の hook と `pochi job-clean` を、続けて 2 つのジョブを受けた順に動かします。`updated` は hook を正常版のまま残した組 (自動更新のあと)、`installed` は hook も対象版にした組 (`sudo pochi setup` のあと) の結果です。

| 終了コード | `result` | 次にすること |
|---|---|---|
| 0 | `reproduced` | `finish … reproduced` で閉じる。原因を直し、失敗する再現テストを含む PR を作る |
| 1 | `unreproduced` | この範囲では起きない。macOS だけの原因などを別に調べる。分からなければ `finish … unreproduced` で閉じる |
| 2 | `unknown`、または出力なし | 正常版でも通らない、開始の hook がジョブを止めた、環境や版が合わない。標準エラーを見て、条件を直してからやり直す |

- 版の代わりにコミットの SHA (全桁) も渡せます。修正のコミットを対象にすると、直ったことを PR の前に確かめられます。版を出したあとの実機での回復の確認は省けません
- 確かめるのは Linux でも動く hook と片付けだけです。launchd・sudoers・設定の同期・`actions/runner` そのものは動かしません
- `/var/pochi` と `_pochirunner` を作って、終わったら消します。どちらかがすでにある環境と、root でない環境では何もせずに断ります。普段使う Mac やサーバーでは動かさないでください
- 報告の文章やログは渡しません。受け付けるのは異常コードと版だけです

### 不良版の一覧

`blocked` は、異常を確認した版を `["0.5.0"]` のように返します。段階配信の判定に渡し、同じ版を配り直さないようにします。

```sh
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs blocked
```

- 先行検査の異常は初回から、通常運用の異常は `candidate` になってから入ります。`watching` の単発は入りません。
- 修正版で回復しても、元の版は外れません。公開した配布物は差し替えないので、直したものは新しい版で配ります。誤って不良とした版を外す操作もありません。
- 台帳がまだ無ければ `probe ledger missing`、観測が上限に達していれば `probe ledger full` で拒みます（終了コード 2）。**拒まれたら配信を進めないでください。** 場所の取り違えや記録の漏れを「不良版なし」と読まないためです。新しい台帳を使い始めるときは、先に `list` を 1 回実行します。
- 保管先を切り替えても、以前の不良版は引き継がれません。古い台帳を残し、両方の版を合わせて判定に渡します。上限に達した台帳では `list` から `state` が `watching` 以外の `version` を写します。

### 配信の開始と適用の許可

同じ台帳で、配信を 1 つに絞り、組ごとに適用の直前の許可を取ります。台帳は記録と判断だけを行い、Mac には何もしません。

```sh
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs open 0.5.1
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs permit 1 1
POCHI_PROBE_LEDGER="$ledger_dir" node templates/update-probe/ledger.mjs close 1
```

| コマンド | 内容 |
|---|---|
| `open <版>` | 配信を始め、`{"rollout":1}` のように番号を返す。閉じていない配信があれば `running`、不良版なら `blocked` で拒む |
| `permit <番号> <組>` | 組を適用してよければ `{"step":1}` のように返す。不良版の一覧を同じトランザクションの中で読み直し、載っていれば `blocked` で拒む。組は 1 から順に 1 回ずつで、飛ばしや 2 回目は `step`、閉じた配信は `closed` で拒む |
| `close <番号>` | 配信を閉じる。同じ番号なら何度送っても `duplicate` |
| `rollouts` | 配信の番号・版・最後に許可した組・開始と終了の時間帯を返す |

- **値が返ったときだけ進めてください。** 拒んだときは終了コード 2 で、標準エラーに `probe ledger rollout running` のように理由が出ます。台帳が無ければ `missing`、上限に達していれば `full` です。
- 許可した組の Mac は、その時点から `applied` に観測待ちとして含めます。許可の後で不良版と分かった場合、適用が済んだかどうかは台帳からは分かりません。実機で確かめ、適用済みなら復旧の対象に入れます。
- `open` や `permit` の応答を失ったら `rollouts` で確かめます。許可済みの組は出し直せません。適用したかどうかを Mac ごとに確かめ、続けられなければ閉じて計画からやり直します。
- 閉じるのは、全台が正常と確かめた後か、止めて復旧の扱いを決めた後です。台帳はどちらかを確かめず、放置された配信も自動では閉じません。
- 1 つに絞れるのは同じ台帳を使う配信だけです。同じ Mac を対象にする配信では必ず同じ台帳を使い、保管先は配信を閉じてから切り替えます。`permit` は以前の台帳の不良版を見ないので、計画と判定には引き続き合わせて渡します。

試行の結果は [ADR-0067](../../docs/decisions/0067-probe-incidents.md) にあります。実機では管理者が候補と実際の障害を照合し、誤報と重複の件数を別に記録してください。

## 段階配信を模擬する

`node --test scripts/test/rollout.test.mjs` で、[段階配信と復旧の判断](../../docs/decisions/0070-staged-rollout.md)を架空の Mac で試せます。
`rollout.mjs` は管理側の純粋な判定関数です。実機や GitHub に接続しません。結果をそのまま配信や復旧の指示に使わないでください。

1. `planRollout(candidate, machines, blocked)` に、管理側で検証済みの版、コミット SHA、配布物の SHA-256、対象全台、[不良版の一覧](#不良版の一覧) を渡します。
   一覧は省けません。無いか読めなければ `hold` です。候補が不良版なら `blocked` を返し、承認があっても配りません。
   `verified` は照合済み、`recovery` は復旧実証済みなら `proven`、不可逆なら `irreversible` です。後者で `approved` が true でなければ `approval`、判断材料が欠ければ `hold` を返します。
   各台に仮名、ランナー、更新前の版、原因を絞るための区分を指定します。複数台では候補指定済み（`allowed`）かつ検査可能（`ready`）な中から、負荷（`load`、0〜1）が最小の 1 台を選びます。同値なら入力順です。
   更新前の版が不良版の Mac が混じると、自動で戻す先がありません。`approved` が true でなければ `approval` を返します。
2. `planned` のとき、返された計画を固定して `evaluate(plan, applied, blocked)` に渡します。一覧は呼ぶたびに読み直します。`applied` は適用済みの全台で、観測待ちの台も含めます。
   各行に仮名、照合したコミットと配布物、適用時に決めた各組の開始と期限（`window`。期待値と同じ形）、上記の検査入力（`probe`）を持たせます。[先行検査の照合](#先行検査の異常を記録する) と同じ条件で確かめ、合わない行は未確認にします。`next` は次に検査する組、`complete` は全台正常、`hold` は保留です。
   計画が決まったら台帳の [`open`](#配信の開始と適用の許可) で配信を始め、`next` のたびに、返された `step` を `permit` に渡して許可が出た組だけを適用します。判定から適用までの間に見つかった不良版を、ここで止めます。
   配信中の版が不良版の一覧に載ると、行に異常が無くても `blocked` を返します。前の版へ戻して `applied` が空になっても配り直しません。戻す範囲は示さないので、管理者が決めます。次の組の稼働状況は適用前に改めて確認します。
3. `stop` では異常のあった `investigate`、自動復旧候補の `rollback`、管理者の対応が必要な `manual` を分けます。
   `cause` は管理側が個体（`machine`）か同じ条件（`group`）に限定できたときだけ範囲を狭めます。入力の `rollback` が `ready` で安全を確認した台だけが自動復旧候補です。戻す先が不良版か、一覧を読めない台は `manual` にします。`restored` は復旧確認済み、`failed` は復旧失敗で、自動では再試行しません。

入力の出所や履歴の完全性はこの関数では検証できません。実際の入力例は [模擬テスト](../../scripts/test/rollout.test.mjs) を参照してください。

# 設定リポジトリ

Mac 1 台につき 1 つの GitHub リポジトリ (private を想定) を、そのマシンの設定の正本にします。ほかの Mac とは共有しません。
方針は [ADR-0003](../decisions/0003-gitops-config-repository.md) と [ADR-0011](../decisions/0011-independent-machines.md) を参照してください。
`pochi.yaml` のスキーマは v1 として確定しています (実装は `internal/config`)。取得と反映の節のうち、取得から差し替えまで (1〜3) は `internal/configsync` ([ADR-0021](../decisions/0021-config-sync-and-last-known-good.md))、ランナーの構成を揃える部分 (4) は `internal/reconcile` ([ADR-0024](../decisions/0024-reconcile.md)) が実装しています。どちらも `pochi agent` につないであります ([ADR-0026](../decisions/0026-agent-wiring.md))。4 は実機での確認がまだです。

## 構成

```
pochi-config/
├── pochi.yaml              # このマシンの設定 (監視側が読む)
└── display/                # 表示側のファイル (監視側は解釈せずに配る)
    ├── display.json        # どのシーンとキャラクターを、どう重ねるか (character-pack.md)
    ├── characters/
    │   ├── shiba/          # キャラクターパック (character-pack.md)
    │   │   ├── character.json
    │   │   └── *.png
    │   └── neko/
    └── scenes/
        └── room/           # シーンパック: 背景とアイテム (character-pack.md)
            ├── scene.json
            └── *.png
```

`pochi.yaml` は監視側の設定、`display/` は表示側のファイルです。監視側は `display/` の中身を解釈しません ([ADR-0012](../decisions/0012-split-monitor-and-display.md))。

設定リポジトリは template リポジトリ (`pochi-config-template`) から作れるようにします。
設定リポジトリを作るのは人です (GitHub App にはリポジトリを作る権限を持たせません)。`pochi init` は作り方と、そのマシンの `pochi.yaml` の雛形を表示し、
用意されるのを待ちます。template を使わなくても、空のリポジトリに雛形を置けば始められます ([ADR-0025](../decisions/0025-init-and-machine-settings.md))。
`pochi validate` をその CI で動かし、壊れた設定をマージ前に止めます。
雛形の CI (`validate`) は GitHub ホストのランナー (`ubuntu-latest`) で動きます。organization が GitHub ホストのランナーの枠を使い切ったときのために、
Actions の変数 `POCHI_VALIDATE_RUNS_ON` (`runs-on` に渡すラベルの JSON の配列) でセルフホストのランナーへ切り替えられます。
この変数の名前は pochi が決めた約束なので変えません。切り替えは逃げ道で、既定は変えません。
自分のランナーで検査すると、そのランナーが壊れているときに、直す設定の PR を検査できず、`validate` を必須のチェックにしていると詰むためです
(戻すときは変数を消す。注意は雛形の README に書く)。
template リポジトリの中身の正本は、このリポジトリの [`templates/config/`](../../templates/config/) です
([ADR-0019](../decisions/0019-yaml-subset-and-config-template.md))。
`templates/config/` を直したら、マージのあとで template リポジトリ ([`shinyaoguri/pochi-config-template`](https://github.com/shinyaoguri/pochi-config-template)) へ同じ中身を写します (当面は手で。template から作ったリポジトリには、写したあとの変更は届きません)。
template リポジトリは **SHA-1 形式** で保ちます。SHA-256 形式だと、GitHub が template から中身を複製できず、空のリポジトリだけが残ります
([ADR-0038](../decisions/0038-init-prepares-config-repo-with-admin-gh.md) の追記)。中身のずれと形式は、週次の freshness が確かめます。

## `pochi.yaml`

設定はリポジトリ直下の `pochi.yaml` 1 つにまとめます。

```yaml
version: 1
id: mac-mini-1                 # マシン ID (organization の中で重ならないようにする)
display_name: ぽち 1 号
sync:
  interval: 60s                # 設定を取りに行く間隔
github:
  app_id: 123456               # このマシンの GitHub App の ID (秘密鍵はマシン側にだけ置く)
update:
  version: v0.3.1              # pochi 本体をこの版にする (latest で最新に追従、省略か manual で手動)
runners:
  - scope: org:mylab           # org 単位
    group: lab-default         # runner group (省略時は Default)
    count: 2                   # このマシンで並列に動かす数
    labels: [macos, arm64, gpu]
```

### 項目 (v1)

| 項目 | 必須 | 型 | 制約と既定値 |
|---|---|---|---|
| `version` | ○ | 整数 | `1` だけ |
| `id` | ○ | 文字列 | マシン ID。英小文字・数字・ハイフン (先頭と末尾は英小文字か数字) で 24 文字まで |
| `display_name` | | 文字列 | 人が読む名前。64 文字まで。省略すると `id` で代える |
| `sync.interval` | | 文字列 | 設定を取りに行く間隔。`60s`・`5m`・`1h30m` の形で、10 秒以上 24 時間以下。省略すると `60s` |
| `github.app_id` | ○ | 整数 | このマシンの GitHub App の ID (正の整数) |
| `update.version` | | 文字列 | pochi 本体 (CLI とエージェント) の版 ([ADR-0045](../decisions/0045-managed-update.md))。`manual`・`latest`・`v<版>` (例: `v0.3.1`。`v` を付けた 3 桁) のどれか。`update` を省くと `manual` と同じ |
| `admission.mode` | | 文字列 | `admission` を書くときは必須。`observe` で [受付枠の試算](../guide/admission.md) をログに残す。`"off"` (引用符が必要) または項目全体を省略すると試算しない。実際の受付は変えない |
| `admission.min_count` | | 整数 | 通常の試算の下限。既定 1。1 以上で、ランナーがあれば `count` の合計以下。`observe` には 1 枠以上必要。緊急時の試算は 0 枠 |
| `runners` | ○ | 列 | このマシンに置くランナー。置かないなら `[]` |
| `runners[].scope` | ○ | 文字列 | 登録先。`org:<org>` だけ |
| `runners[].group` | | 文字列 | runner group。64 文字まで。省略すると `Default` |
| `runners[].count` | | 整数 | 並列に動かす数。1 以上 32 以下。省略すると `1` |
| `runners[].labels` | | 文字列の列 | 追加のラベル。英数字と `.` `_` `-` で 64 文字まで。大文字と小文字を区別せずに重複を弾く |

- 表に無いキーは誤りにする (綴りの間違いを黙って無視しない)
- `scope` は `org:<org>` だけ。v1 の `pochi validate` はそれ以外を弾く ([ADR-0010](../decisions/0010-org-runners-only-in-v1.md))
- `id` はマシン ID で、ランナー名 (`<id>-<連番>`) と GitHub App の名前に使う。App の名前は `pochi-<org>-<id>` を既定にする
  ([ADR-0016](../decisions/0016-app-manifest-flow.md))。文字種の規則は `pochi app create` が検査するマシン ID と同じ。
  24 文字という上限は、名前を短く保つために pochi が決めた値 (GitHub の制約から導いたものではない)
- ランナー名は `<id>-<連番>` を既定にする (例: `mac-mini-1-1`)
- 書かれていないランナーは、pochi が作ったものに限って削除する (手で登録したランナーには触れない)。
  `runners: []` は「pochi が作ったランナーをすべて外す」の意味になるので、キーごと省くことは許さない
- `update` は、そのマシンの pochi 本体をどの版にするかを決める ([ADR-0045](../decisions/0045-managed-update.md))。既定は手動 (`manual`) で、新しい版が公開されても変わらない。
  `v<版>` はその版に固定し (いまより古い版も選べる)、`latest` は GitHub Releases の最新 (prerelease を除く) に追従する (古い版へは下げない)。
  `update` を知らない古い pochi は、知らないキーとして設定全体を受け付けない (last-known-good のまま `sync.status` が `error`) ので、
  先にそのマシンを自動更新に対応した版へ手で (`sudo pochi setup`) 上げてから書く
- どのキャラクターを使うかは `pochi.yaml` には書かない。`display/display.json` に書く ([ADR-0012](../decisions/0012-split-monitor-and-display.md))

### 対応する YAML の範囲

`pochi.yaml` は YAML ですが、pochi が読むのは次の部分集合だけです ([ADR-0019](../decisions/0019-yaml-subset-and-config-template.md))。
範囲の外の構文は、別の意味に読み替えずに誤りにします。pochi が受け付けた `pochi.yaml` は、ほかの YAML パーサーで読んでも同じ値になります。

対応するもの:

- `キー: 値` のマップと、その入れ子 (インデントは空白)。キーに使えるのは英数字と `_` と `-`
- `- ` で始まる列。項目はスカラーか、`キー: 値` のマップ。`キー:` の直下にインデントせずに書く形も読む
- 1 行に収まる、スカラーだけのフロー列 (`[macos, arm64]`・`[]`)
- 引用符の無いスカラー、一重引用符 (`''` で `'`)、二重引用符 (エスケープは `\\` `\"` `\n` `\t`)
- コメント (`#`) と空行。改行は LF でも CRLF でもよい

対応しないもの (誤りにする):

- アンカー (`&`)・エイリアス (`*`)・マージキー (`<<`)・タグ (`!`)
- ブロックスカラー (`|` と `>`)、複数行にまたがるスカラーやフロー列
- フローマップ (`{}`)、入れ子のフロー列、列の中の列
- ドキュメントの区切り (`---` と `...`)・ディレクティブ (`%YAML`)。先頭の `---` も書かない
- 引用符で囲んだキー・複合キー (`?`)・重複したキー
- タブ文字・BOM・制御文字

型はスキーマで決まり、YAML の版によって読み方が変わる書き方は受け付けません。

- 整数は、符号も先頭の 0 も無い 10 進数だけ (`0x1F`・`012`・`1_000` は誤り)。引用符で囲むと文字列なので誤り
- 文字列を引用符なしで書けるのは、YAML が文字列として読む形だけ。
  数値・真偽値 (`yes`・`on` なども含む)・`null`・日付に見えるものは、引用符で囲む (例: `id: "123"`)

## `pochi validate`

`pochi validate [--org <org>] [<dir>]` は、設定リポジトリのディレクトリ (省略するとカレントディレクトリ) を検査します。
問題を `ファイル:行: 項目: 何が悪いか` の形で 1 行に 1 件ずつ列挙し、1 件でもあれば 0 以外で終わります。
GitHub にもマシンの状態にも触れないので、設定リポジトリの CI でも手元でも同じ結果になります。

検査するもの:

- `pochi.yaml` があり、上のスキーマに沿っていること
- `display/` の `display.json`・キャラクターパック・シーンパックが[標準 renderer の書式](character-pack.md#書式の検査)に沿い、
  参照する画像・Aseprite の JSON・タグがパックの中にそろっていること。`display.json` が指していないパックも見る ([ADR-0030](../decisions/0030-pack-format-v1.md))
- `layers[].use` が標準 renderer のプラグインなら、その `with` がプラグインの書き方 (`renderer/plugins/<id>/with.schema.json`) に沿っていること。
  `lottie` なら、指す Lottie の JSON がキャラクターパックの中にあり、標準 renderer が描けること (式・埋め込みでない素材・フォントのファイルを使わず、`marker` があること)。
  見るのは、そのキャラクターパック (`with.character`、無ければ `display.json` の `character`、それも無ければ既定の `shiba`) が `display/` にあるときだけ
- `pochi.yaml` と `display/` 配下のすべてのファイルに、秘密情報らしき文字列が無いこと ([秘密情報の扱い](#秘密情報の扱い))
- `display/` 配下が通常のファイルとディレクトリだけであること (シンボリックリンクは、リンク先を検査も配信もできないので弾く)
- `--org` を渡したときは、`runners[].scope` がどれもその organization を指していること (大文字と小文字は区別しない)。
  マシンが登録できるのは `pochi init` で決めた organization だけで、ほかを指す項目はマシンの側で反映されずに `error` になる。
  そういう項目がある間は、書き間違いでランナーを消さないよう、ランナーを減らす操作 (削除・作り直し) も保留される
  ([ADR-0026](../decisions/0026-agent-wiring.md))。v1 では設定リポジトリの owner がその organization なので、
  雛形の CI は `--org "${{ github.repository_owner }}"` を渡す。スキーマに問題があるうちは調べない

検査しないもの:

- `layers[].use` の id が renderer に入っているかと、標準 renderer に無いプラグインの `with` (renderer ごとに違う)
- パックの書式と関係の無い名前のファイルの中身 (秘密情報だけを見る)。別の renderer で独自の書式を使うなら、
  `display.json`・`character.json`・`scene.json` とは違う名前にする
- GitHub の側の状態 (organization や runner group が実在するか、App の ID が正しいか)

`display.json` が `display/` に無いパックを指しているときは、失敗にせず、標準出力に「お知らせ」を出します。
表示側が同梱の素材で描くので ([character-pack.md](character-pack.md#どのキャラクターを使うか))、同梱の名前を書いたのか綴りの間違いなのかを見分けられないためです。

このうちパックの書式を見るのは `pochi validate` だけです。エージェントは `display/` を解釈せず ([ADR-0012](../decisions/0012-split-monitor-and-display.md))、
パックが誤っていても `pochi.yaml` は反映します。誤ったパックは、表示側が受け付けずに直前のもので描き続けます。

## 取得と反映

1. `sync.interval` ごとに、main の先頭のコミットを GitHub API の conditional request (ETag) で確かめる
   (`GET /repos/{owner}/{repo}/commits/heads/main`)。変わっていなければ 304 で終わり、レート制限を消費しない
2. 変わっていたら、そのコミットの tarball を 1 回だけ取得する (`GET /repos/{owner}/{repo}/tarball/{sha}`)。
   ファイルごとに取らないので、途中でコミットが入っても別々のリビジョンが混ざらない
   - 展開するのは `pochi.yaml` と `display/` の下だけ。ほかのファイルはマシンに置かない
   - 展開先の外を指す名前、`pochi.yaml` と `display/` の下のシンボリックリンクなど、上限を超える tarball は受け付けない
     (上限の既定は、項目の数 10,000・1 ファイル 16 MiB・合計 128 MiB)
3. 展開したリビジョン丸ごとを `pochi validate` と同じ検査 (パックの書式を除く) で検証し、通ったら last-known-good として保存して一括で差し替える
   (`/var/pochi/config/`。再起動したあとは、保存済みの設定から始まる)。
   通らなければ last-known-good のまま動き続け、`sync.status` を `error` にする。直したコミットが入れば `ok` に戻る
4. ランナーの構成を揃える (リコンサイル。60 秒ごとと、設定が替わったとき・待っていたランナーが空いたとき)
   - 足りないランナーを登録し、書かれていないランナーを削除する。対象は pochi が作ったランナー (印のあるもの) だけ
   - scope・group・labels が変わったランナーは、その場で変更せず、idle になるのを待って削除・再登録する (作り直す)。
     先に消してから作るので、作り直しの間もランナーの数は `count` の合計を超えない
   - ジョブを実行中のランナーは止めない。反映はジョブが終わってから行う。実行中かどうかを確かめられない間も止めない
   - 別の organization を指す項目がある間は、ランナーを減らす操作 (削除・作り直し) を保留する。足りない枠の登録と、作りかけの片付けは進める
     ([ADR-0026](../decisions/0026-agent-wiring.md))
   - `count` を減らしたときは、動いていないもの・idle のもの・連番の大きいものの順に消す
   - 追加は「ランナーの登録 → LaunchDaemon の登録」、削除は「LaunchDaemon の解除 → ランナーの削除」の順。
     LaunchDaemon の操作は、sudoers が `_pochi` に許した `pochi service install|uninstall runner/<名前>` を `sudo -n` で呼ぶ

どの手順も、途中で失敗しても次の周期で同じ手順をやり直せば収束するようにします。リコンサイルは周期のたびにマシンの状態を読み直して操作を決め直し、途中経過を覚えません。

`runners[]` の項目とランナーは、形 (scope・group・labels) で対応付けます。labels の順序と大文字・小文字、scope の大文字・小文字は区別しません。
同じ形の項目を複数書くと、`count` を足した 1 つの項目として扱います。

リコンサイルの状況も `sync.status` に映します (設定の取得が `ok` のとき)。

| 何が起きているか | `sync.status` |
|---|---|
| 操作を実行している・ジョブが終わるのを待っている・失敗をやり直している・取り込んだ設定 (起動時の last-known-good を含む) でまだ揃え終えていない | `syncing` |
| 失敗した周期が 3 回続いた (runner group が無い・権限が足りないなど) | `error` |
| LaunchDaemon を操作できない (sudoers の規則が無い)。人が `sudo pochi service …` を打つまで進まない | `error` |

取得の失敗は、同期の状態に次のように映します ([ADR-0021](../decisions/0021-config-sync-and-last-known-good.md))。どの場合も、動作は last-known-good のまま続きます。

| 何が起きたか | `sync.status` |
|---|---|
| 取得したコミットが検査を通らない (設定が壊れている・tarball を受け付けない) | `error` |
| 設定リポジトリを読めない (認証の失敗・権限不足・リポジトリやブランチが無い) | `error` |
| ネットワークや GitHub の一時的な失敗 (接続できない・5xx・レート制限) | 変えない。`sync.checkedAt` が進まなくなる |

どの設定リポジトリを見るか (owner/repo) は、設定リポジトリの中には書けないので、マシンの側に持ちます。`pochi init` が `/var/pochi/machine.json` に書きます ([ADR-0025](../decisions/0025-init-and-machine-settings.md))。`pochi init` は、取り込んだ `pochi.yaml` の `id` と `github.app_id` がマシン側の設定と合うことを確かめてから先へ進みます。エージェントも、同期で取り込む前に同じ検査をします。合わない設定は書式の検査に落ちた設定と同じに扱い、保存せずに直前の設定 (last-known-good) で動き続けます ([ADR-0026](../decisions/0026-agent-wiring.md)。`cmd/pochi/agent_wiring.go` の `Accept: m.CheckConfig`)。

`display/` 配下は、検証で秘密情報の検査だけをかけ、エージェントが解釈せずにそのまま配ります (`GET /v1/display/...` — [state-protocol.md](state-protocol.md#接続))。
書式は表示側が定め、`pochi validate` が PR の時点で検査します ([character-pack.md](character-pack.md#書式の検査))。

## 秘密情報の扱い

- トークンや秘密鍵は設定リポジトリに**書かない**。マシン側の `_pochi` ユーザーだけが読める場所に置く ([ADR-0004](../decisions/0004-github-app-authentication.md)・[ADR-0015](../decisions/0015-app-key-storage-and-token-source.md))
- `pochi validate` は、`pochi.yaml` と `display/` 配下から秘密情報らしき文字列を見つけたら失敗にする。探すのは次の形
  - GitHub のトークン: `ghp_`・`gho_`・`ghu_`・`ghs_`・`ghr_` のあとに英数字が 20 文字以上続くもの、`github_pat_` のあとに英数字か `_` が 20 文字以上続くもの
  - PEM ブロック: `-----BEGIN <種類>-----` の行 (秘密鍵に限らず、証明書も弾く。設定リポジトリに PEM を置く理由が無いため)
- 見つけた文字列そのものは出力しない (CI のログに写さない)
- この検査は、うっかり貼り付けたものをマージ前に止めるためのもので、漏れを無くすものではない。
  一度 push した秘密情報は履歴に残るので、検査で見つかったら失効させる

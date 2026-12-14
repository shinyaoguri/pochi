# 0017. `_pochi` ユーザーと LaunchDaemon の作り方・置き場を決める

## 状態

採用 (2026-12-04)。[0005](0005-security-baseline.md) が決めた「ランナーとエージェントは隠しユーザー `_pochi` の
LaunchDaemon として動かす」の、具体的な作り方を決める。経緯は #7。
ランナーのディレクトリの中身と作り方は [0020](0020-runner-install-and-registration.md) で決めた。
ランナーの LaunchDaemon のユーザー・ランナーのディレクトリの所有者・`/var/pochi` の mode は [0036](0036-separate-runner-user.md) で改めた (ランナーは `_pochirunner`)。
「`root` を指定した定義は弾く」には、pochi 本体の更新ジョブ (`io.github.shinyaoguri.pochi.update`) だけを例外として [0045](0045-managed-update.md) で足した

実機での確認 (再起動後にログインなしでランナーがオンラインになること、launchd がログをどちらのユーザーで開くか) は、
この ADR を書いた時点では済んでおらず、#66 で確かめた (下の「実機で確かめたこと」)。

## 文脈

0005 は方針だけを決めていて、次が決まっていなかった。

- `_pochi` をどう作るか (どのコマンドで、UID をどう選ぶか)
- データ・秘密情報・ログ・plist をどこに置くか
- plist に何を書くか (ランナーの入口、落ちたときの扱い)
- 管理者権限が要る操作を、CLI がどう実行するか
- 開始・停止を launchctl のどの操作に対応させるか

## 決定

### ユーザーは dscl で作り、UID は 450〜499 の空きを使う

`dscl . -create` を 1 属性ずつ実行して、グループ `_pochi` とユーザー `_pochi` を作る (無いときだけ)。

| 属性 | 値 | 既にあるとき | 理由 |
|---|---|---|---|
| `UniqueID`・`PrimaryGroupID` | 450〜499 のうち、ユーザーにもグループにも使われていない最小の番号 (UID と GID を同じにする) | その値を使う。ユーザーの `PrimaryGroupID` はグループの GID と一致を求める | 500 未満はログイン画面に出ない。Apple の予約は 200 番台から 300 番台の前半へ伸びており、Nix のビルドユーザーは 351 から使うので、離れた範囲を選ぶ。固定の番号にせず、その Mac の空きを探す |
| `NFSHomeDirectory` | `/var/pochi/home` | 一致を求める | 下の「置き場」 |
| `UserShell` | `/usr/bin/false` | 一致を求める | 対話ログインさせない。launchd とランナーはログインシェルを使わない |
| `Password` (ユーザーとグループ) | `*` | 一致を求める | パスワードでログインできない |
| `RealName` | `pochi agent` | 求めない | #91 より前に作った `_pochi` は `pochi runner` になっている |
| `IsHidden` | `1` | 求めない | 設定画面などの一覧にも出さない |

作る途中で止まっても、同じコマンドで続けられるようにする (#123)。計画の前に、pochi のアカウントのレコードを
`dscl -plist . -read` で属性ごとに読み、無いレコードは作り、無い属性だけを足す。片方の番号だけが決まっていれば、
空いている限りもう片方も同じ番号にする。`dscl . -list /Users UniqueID` は属性の無いレコードを出さないので、
レコードがあるかは `dscl . -list /Users` (名前だけ) で知る。

既にある属性が上の表の「一致を求める」値と違えば、何も変えずに、レコード・属性・いまの値をまとめて示して止まる。
pochi が作りかけたものではなく、同じ名前の別のアカウントかもしれないため。`RealName`・`IsHidden` は食い違っても
害が無いので、無いときに足すだけにする。ユーザーだけがあってグループが無い状態も直さずに誤りにする
(作る順はグループが先なので途中で止まっても起きず、ユーザーの `PrimaryGroupID` と食い違うグループを足してしまうため)。

### 置き場

| 場所 | 所有者・権限 | 中身 |
|---|---|---|
| `/var/pochi/` | `_pochi`・700 | データの根 |
| `/var/pochi/home/` | `_pochi`・700 | `_pochi` のホーム。ジョブが `~` に書くものを根に散らさない |
| `/var/pochi/runners/<名前>/` | `_pochi`・本人だけ (`chown -R` と `chmod -R go-rwx`) | ランナー 1 インスタンス。中身は #6 |
| `/var/pochi/secrets/` | `_pochi`・700 | 秘密鍵・トークン ([0004](0004-github-app-authentication.md))。中のファイルも本人だけにする。GitHub App の秘密鍵は `app-private-key.pem` ([0015](0015-app-key-storage-and-token-source.md)) |
| `/var/pochi/config/` | `_pochi`・700 (`pochi init` が作る。エージェントが作ると親のグループを継ぐ。[0036](0036-separate-runner-user.md)) | 設定リポジトリの last-known-good ([0021](0021-config-sync-and-last-known-good.md)) |
| `/Library/Logs/pochi/<agent\|runner.名前>.log` | ディレクトリは root・755、ファイルは `_pochi`・644 (#54) | 標準出力と標準エラー (同じファイル) |
| `/Library/LaunchDaemons/<ラベル>.plist` | root・644 | LaunchDaemon の定義 |
| `/usr/local/bin/pochi` | root・755 (`pochi install` が置く。[0028](0028-distribution-and-uninstall.md)) | pochi のバイナリ。sudoers が許すので、root の所有で管理者以外が書けない場所に置く |

- ラベルは `io.github.shinyaoguri.pochi.agent` と `io.github.shinyaoguri.pochi.runner.<名前>`。持っているドメインが無いので
  GitHub のアカウントを逆順にする。ランナー名は英数字で始まる英数字・`_`・`-` の 64 文字まで (ラベルの区切りの `.` を含めない)
- データを `/var` に置くのは、パスに空白が入らないため (`/Library/Application Support` はジョブのスクリプトが壊れやすい)。
  `/Users/_pochi` にしないのは、普通のユーザーの並びに隠しユーザーのホームを混ぜないため
- ログだけ `/Library/Logs` に出して誰でも読めるようにするのは、様子を見るのに sudo を要らなくするため。
  ランナーの標準出力に出るのは、受けたジョブの名前と結果くらいで、ジョブのログは出ない (ジョブのログは `runners/<名前>/_diag` に残り、本人しか読めない)
- ログの置き場は root の所有にする (#54)。`_pochi` はジョブを動かすユーザーなので、置き場を書けると、ジョブがログの名前を
  シンボリックリンクなどへ差し替えられる。launchd がログを root で開くなら、任意のファイルへの追記になりうる。
  launchd がログを root と `UserName` のどちらで開いても書けるよう、ファイルは LaunchDaemon を置くときに `_pochi` の所有で先に作る。
  既にあるファイルがシンボリックリンクやほかに名前を持つファイルなら、消して作り直す (置き場が `_pochi` の所有だった頃の名残を消す)

### plist の中身

どのサービスも `UserName`・`GroupName` に `_pochi` を指定し、`RunAtLoad` と `KeepAlive` を true にする。
`root` を指定した定義は plist にする前に弾く。

- **ランナーの入口は `run.sh`** にし、環境変数 `RUNNER_MANUALLY_TRAP_SIG=1` を渡す。`run.sh` は公式に文書化された入口で、
  この変数があると SIGTERM を受けてリスナーへ SIGINT を送る (launchd が止めるときに、実行中のジョブを畳む間ができる)。
  公式のサービスが使う `runsvc.sh` は `svc.sh install` が複製して初めてできるファイルなので、当てにしない
- **`KeepAlive` は条件を付けず true。** `run.sh` は「登録が消えた」など再試行しない終わり方でも 0 を返すので、
  「異常終了のときだけ起こす」にすると一時的な失敗でも止まったままになりうる。エージェントは `_pochi` で動くので、
  止まったランナーを launchd に起こさせ直す権限が無い。代わりに、ランナーは `ThrottleInterval` を 30 秒にして、
  起こし続けても空回りが軽いようにする
- ランナーは公式の plist と同じ `ProcessType` = `Interactive` にする (ジョブが launchd の絞り込みを受けない)
- `Umask` は 077 (plist には 10 進の 63)。`_pochi` が作るファイルを本人だけのものにする
- `HOME`・`USER`・`LOGNAME`・`PATH` を明示する。`PATH` には Homebrew (`/opt/homebrew/bin` など) を足す
- 公式の plist にある `SessionCreate` は入れない。キーチェーンを使うジョブ (コード署名など) に要るかは実機で確かめてから決める

### 管理者権限が要る操作は、計画として見せてから実行する

`internal/service` は「何を実行するか」を操作の列 (コマンドの argv、ファイルの書き込み・削除) として組み立てる部分と、
それを実行する部分を分ける。組み立てはマシンの状態を読むだけで (`dscl -list`・`launchctl print`・plist の読み込み)、変えない。

- `pochi service install|uninstall|start|stop` は、実行する操作をすべて表示してから実行する。plist は中身も表示する
- root でなければ表示だけして終わり、sudo を付けて実行し直すよう伝える。**pochi が自分で sudo を呼ぶことはしない**
  (どの操作に権限を使ったかが、利用者が打った 1 行に対応するようにする)
- `--dry-run` は root でも表示だけで終わる
- root で実行するコマンドは絶対パスで呼ぶ (`/usr/bin/dscl`・`/bin/launchctl` など)
- どの操作も冪等にし、途中で失敗しても同じコマンドを実行し直せば続きから収束する。plist が同じ内容で読み込み済みなら何もしない

### launchctl との対応

| 操作 | launchctl | 補足 |
|---|---|---|
| install | `enable` → `bootstrap system <plist>` | 読み込み済みで plist が変わったときは、先に `bootout` して外れるのを待つ |
| stop | `disable` → `bootout` | `KeepAlive` なので kill では止まらない。`disable` を付けて、再起動しても止まったままにする。この無効の印が「管理者が止めた」の正本で、status とリコンサイルが読む ([0024](0024-reconcile.md)・#145) |
| start | `enable` → `bootstrap` (読み込み済みなら `kickstart`) | |
| status | `launchctl print system/<ラベル>` | 管理者権限は要らない。出力の形式は約束されていないので、読めない項目は空にして誤りにしない。plist があって読み込まれていないときだけ `launchctl print-disabled system` も読み、無効の印があれば `stopped`、無ければ `not-started` (bootstrap だけが失敗した・手で `bootout` した) にする。こちらは読めなければ誤りにする |
| uninstall | `bootout` → plist を消す | `_pochi` とデータ・ログは残す |

### 却下した案

- **`sysadminctl -addUser` で作る**: 1 コマンドで済むが、UID の範囲やホームの扱いを細かく指定しにくく、
  「何を実行するか」を属性ごとに見せられない。dscl は 1 属性 1 コマンドで、作りかけからもやり直せる
- **公式の `svc.sh`**: ログインしたユーザーの LaunchAgent になり、誰もログインしていないと動かない (0005 で却下済み)
- **pochi が内部で `sudo` を呼ぶ**: 利用者が打つのは楽になるが、パスワードを求めるのが pochi なのか別のものなのかが
  分かりにくくなる。無人で動かす手順 (構成管理から呼ぶ) でも、全体を root で実行するほうが単純
- **stop を `bootout` だけにする (再起動で戻る)**: メンテナンスで止めたランナーが、再起動で黙って動き出す

## 影響

- `pochi service` は macOS でだけ動く。plist とコマンド列の組み立ては OS に依存しないので、Linux の CI でもテストできる
- ランナーを作る側 (#6) は、ディレクトリを用意してから「所有者と権限 → LaunchDaemon の登録」の順で `internal/service` を使う
- エージェント (`_pochi`) は LaunchDaemon を操作できない。設定の変更でランナーを作り直す仕組み (M2) は、
  root が要る操作をどう扱うかを別に決める必要がある → [0024](0024-reconcile.md) で、sudoers が許した 2 つのコマンドを `sudo -n` で呼ぶことにした
- ログは回していない (伸び続ける)。`newsyslog` の設定を置くかは別に決める
- `_pochi` とデータを消す操作は用意していない。uninstall は登録を外すだけ

## 実機で確かめたこと

#66 の実機確認 (v0.2.1・Apple シリコンの Mac) で、次を確かめた。

- **launchd はログを root ではなく `UserName` として開く。** ログファイルを消して `launchctl kickstart -k` すると、
  ファイルは作り直されず、ジョブは `EX_CONFIG` (`spawn failed`) で起動しなくなる。置き場は root の所有なので、
  `_pochi` (ランナーは `_pochirunner`) は作り直せない。決定どおりファイルを先に作っておけば書ける。
  root で開いて任意のファイルへ追記する、という #54 の心配は当たらなかったが、置き場を root の所有にする決定は変えない
- 消えたログファイルは `sudo pochi service install agent` (ランナーは `runner/<名前>`) が作り直し、起動し直す。
  消えたことに気付けるようにする件は #97
- **再起動のあと、誰もログインしないまま、エージェントとランナーが動き出し、organization の一覧でオンラインに戻る。**
  FileVault が有効な Mac で、`fdesetup authrestart` で再起動して確かめた。起動から `Listening for Jobs` まで約 2 分半かかり、
  その間ランナーは、再起動で切れた前のセッションが GitHub 側に残っているため `Conflict` でやり直していた (actions/runner の振る舞い)

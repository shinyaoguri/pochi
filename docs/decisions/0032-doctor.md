# 0032. `pochi doctor` は読むだけで調べ、分からないものは「問題なし」にしない

## 状態

採用 (2026-12-12)。[0005](0005-security-baseline.md) が決めた「`pochi doctor` で環境を検査する。警告だけで作業は止めない」の、
項目・調べ方・結果の形 (#20 の前半) と、結果を画面に出すところ (#20 の後半) を決める。
後半で「ランナーの版は、公開から 10 日の猶予を置いてから警告する」と「結果は警告の id だけを状態プロトコルに載せる」の節を足した。
あとから `command-line-tools` の項目を足した (#103)。`update-held` の項目を足した (#214。[0045](0045-managed-update.md))。`display-app-version` の項目を足した (#220。[0047](0047-managed-display-app.md))。`runner-group-access` の項目を足した (#250。[0050](0050-runner-group-access.md))。`maintenance` の項目を足した (#252。[0060](0060-maintenance-drain.md))。`runner-reload` の項目を足した (#314。[0314](0314-rolling-runner-reload.md))。環境診断の 4 項目 (#354) とアプリや通信の干渉の 6 項目 (#356) を足した。実機では #66 で一部を確かめた (「実機で確かめたこと」)

## 文脈

0005 は性善説で運用し、設定の抜けは `pochi doctor` で気付ければよいとした。決まっていなかったのは次のとおり。

- 何を、どのコマンドやファイルで調べるか。管理者でないユーザー・`_pochi`・root のどれで、どこまで分かるか
- 分からないときに何と言うか。macOS のコマンドの出力は版で変わりうる
- fork からの PR の承認設定を、App の 3 つの権限 ([0004](0004-github-app-authentication.md)) で読めるか
- 次の段で、エージェント (`_pochi` の LaunchDaemon) が起動時と 1 日 1 回、同じ検査を回せる形

## 決定

### 結果は「問題なし・警告・調べられない」の 3 つ。知らないものは「調べられない」に倒す

- **確かめられたときだけ「問題なし」と言う。** コマンドの出力と終了コードが、知っている組み合わせのときだけ判断し、
  権限の不足・知らない出力・コマンドが無い・時間切れは、理由を添えて「調べられない」にする
- 見えた範囲に問題があれば、ほかに調べられない場所が残っていても「警告」にする
- 警告があっても終了コードは 0。使い方の誤りは 2。macOS でない・途中で止めた (Ctrl-C) ときは、結果を出していないので 1
- 何も変えない。`sudo` も呼ばない ([0017](0017-launchdaemon-service-layout.md))。管理者権限が要る項目は `sudo pochi doctor` を案内する
- `pochi init` の前の Mac では、pochi が置くものを調べる項目がすべて「調べられない」になる (警告にはしない)

### 項目と、誰として調べられるか

id は安定した名前で、表示の文面を変えても変えない (状態プロトコルに載せる約束)。
○ は「問題なし」まで言える、△ は問題は見つけられるが「問題なし」とは言えない、× は調べられない。

| id | 調べること | 調べ方 | 管理者 (sudo なし) | `_pochi` | root |
|---|---|---|---|---|---|
| `filevault` | ディスクの暗号化 | `fdesetup isactive` | ○ | ○ | ○ |
| `remote-login` | SSH が有効でないか | `launchctl print system/com.openssh.sshd` | ○ | ○ | ○ |
| `screen-sharing` | 画面共有が有効でないか | `launchctl print system/com.apple.screensharing` | ○ | ○ | ○ |
| `firewall` | アプリケーションファイアウォール | `socketfilterfw --getglobalstate` | ○ | ○ | ○ |
| `command-line-tools` | Xcode Command Line Tools (か Xcode) が入っているか。無いとジョブ (`_pochirunner`) から git・python3・clang を使えず、`actions/checkout` は REST API で取るので `.git` が無い (#103) | `env -u DEVELOPER_DIR xcode-select -p` と、示す場所の `lstat` | ○ | ○ | ○ |
| `data-permissions` | `/var/pochi` と下のディレクトリ、ログの置き場の所有者・グループと権限。`_pochi` が `_pochirunner` のグループに入っているか ([0036](0036-separate-runner-user.md)) | `lstat` と `user.Lookup(...).GroupIds`。期待値は `service.Layout.Dirs`。ジョブのホームの中 (`Documents`・`Library`) はジョブの持ち物なので見ない ([0036](0036-separate-runner-user.md)) | △ (`/var/pochi` とログの置き場だけ見える) | ○ | ○ |
| `log-files` | 登録されている LaunchDaemon ごとに、ログファイルがあり、通常のファイルで、ジョブのユーザーの持ち物か (#97)。launchd はログを `UserName` として開き、root の所有の置き場には作り直せないので、消えるとジョブは `EX_CONFIG` で起動しなくなる ([0017](0017-launchdaemon-service-layout.md)) | `lstat`。期待値は `service.Layout.LogPlacement`。無い・差し替えられているものの直し方は `sudo pochi service install <対象>` | ○ | ○ | ○ |
| `private-key` | GitHub App の秘密鍵の所有者と権限 | `lstat`。条件は `ghauth` が読むときと同じ | × | ○ | ○ |
| `sudoers` | `/etc/sudoers.d/pochi` の文面と、許しているバイナリを書き換えられないこと | `service.SudoersBinary`・`service.CheckSudoersBinary` | △ (文面は 0440 で読めない) | △ (同じ) | ○ |
| `runner-version` | 導入済みのランナーが最新か | ランナーの置き場と GitHub Releases API (認証なし) | × | ○ | ○ |
| `update-held` | 設定リポジトリの `update.version` で選んだ版に、やり直さない失敗 (`broken`・`unsupported`・`needs-setup`・`rolled-back`・`stuck`) で届かずに止まっていないか ([0045](0045-managed-update.md))。結果のファイルだけでは、管理者が設定を変えたあとも古い失敗で警告し続けるので、設定・最新の版・結果を合わせたエージェントの判断を読む | エージェントの `/v1/state` の `agent.update` (`status` が `held` で、`last` が同じ版の `failed` なら警告)。エージェントに届かない・更新を扱っていないなら「調べられない」 | ○ | ○ | ○ |
| `display-app-version` | [0382](0382-browser-only.md) で廃止。旧仕様では、 表示専用ユーザーを使う Mac で、pochi が置いた表示アプリがあり、pochi と同じ版か ([0047](0047-managed-display-app.md))。本体の更新のあとで置けなかったときに気付くため。手元でビルドした pochi では版を比べない | マシン側の設定の `display_user`、表示アプリの実行ファイルの `lstat`、Info.plist の `CFBundleShortVersionString` (`plutil -extract`)。初期設定の前は「調べられない」 | ○ | ○ | ○ |
| `fork-pr-approval` | fork からの PR の承認設定 | 確かめる画面の URL を案内するだけ | × | × | × |
| `runner-group-access` | この Mac のランナーが入っている runner group の利用範囲 ([0050](0050-runner-group-access.md))。公開リポジトリを許す・選んだリポジトリが 0 件なら警告。限定と全 private は問題なし | runner group の API (一覧・group ごとのランナー・リポジトリの件数。App のインストールトークン)。秘密鍵は所有者でないと使えない (root も) | × | ○ | × |
| `maintenance` | 保守のために休止したまま (`pochi maintenance on`) でないか ([0060](0060-maintenance-drain.md))。長さに依らず、休止中なら警告。保守の最中か戻し忘れかは見分けられない | `/var/pochi/maintenance.json` (誰でも読める)。読めない・壊れているときは「調べられない」 | ○ | ○ | ○ |
| `runner-reload` | ランナーの入れ直しが途中で止まっていないか、ランナーの LaunchDaemon が古い定義のままでないか ([0314](0314-rolling-runner-reload.md))。どちらも警告 | `/var/pochi/reload.json` と `/Library/LaunchDaemons` の plist (誰でも読める) を、この版が置く内容と比べる。ランナーの一覧は置き場の印から読むので、読めないユーザーでは「調べられない」 | × | ○ | ○ |
| `ac-sleep` | AC 電源で本体の自動スリープが有効なら警告 | `pmset -g custom` の AC Power の `sleep` と `pmset -g` の全体設定 | ○ | ○ | ○ |
| `power-restart` | 停電後の自動起動が無効なら警告 | AC Power の `autorestart`。項目の無い機種では「調べられない」 | ○ | ○ | ○ |
| `work-space` | 作業先の空きが 10 GiB 未満なら警告 | [0051](0051-swap-and-work-volume.md) と同じ `host.ReadWorkSpace`。両方の置き場を読めるときだけ判定 | ○ | ○ | ○ |
| `other-runners` | 管理外のランナーが動いていれば警告 | `ps -Aww -o uid=,comm=` で実行ユーザーと実行ファイルの場所を調べ、管理下の登録と照合 | △ | ○ | ○ |
| `time-machine` | 作業先を含むバックアップが進行中なら警告 | 作業領域とランナーの置き場で `tmutil isexcluded`、対象なら `tmutil status` | ○ | ○ | ○ |
| `spotlight` | 作業先に検索結果があり、索引作成の負荷と Mac の逼迫が続けば警告 | `mdfind -count -onlyin` と下記の負荷。両方の置き場が読めなければ「問題なし」とは言わない | △ | △ | ○ |
| `vm-load` | Docker や仮想マシンの負荷と Mac の逼迫が続けば警告 | `ps` と `host.Read` | ○ | ○ | ○ |
| `macos-auto-install` | macOS の自動インストールがローカル設定で有効なら再起動の可能性を警告 | `plutil` で `AutomaticallyInstallMacOSUpdates` の真偽値だけを読む | ○ | ○ | ○ |
| `job-https` | ジョブ用ユーザーから GitHub に接続できない場合に警告 | `_pochirunner` で 2 宛先に認証なしの HEAD | × | × | ○ |
| `job-access` | 登録済みランナーの作業先・起動ファイルのアクセス権不足を警告 | `_pochirunner` で `/bin/test` | × | × | ○ |

- `管理者 (sudo なし)` の列のうち、上の 5 つのコマンドが root なしで読めることは macOS 27.2 で確かめた。`_pochi` と root の列は、
  ファイルの権限と man page からの見込み (「まだ確かめていないこと」)
- `_pochi` でも `sudoers` の「問題なし」と `fork-pr-approval` は確認できない。電源設定の有無や、ほかのユーザーのプロセスがどこまで見えるかでも結果は変わる

### setup の環境診断 (#353 の Phase 1、#354)

着手時の計画は、導入時・手動・定期検査の判定を共用し、初回・再実行と取得できない条件をテストすること。
`setup` の 4/4 の冒頭で、作業先ができたあと、ランナーが 0 台でもこの Mac で 1 回だけ `RunEnvironment` を実行する。
全検査を root で繰り返すと、GitHub への重複した問い合わせや、鍵の所有者しか調べられない項目が生じるので、環境診断の項目に絞る。
通常と同じく並列に調べ、全体で 15 秒まで待つ。警告・未確認は完了時にも件数を伝える。明示的な中断、[0044](0044-runner-environment-provisioning.md)
のジョブ環境の確認失敗、接続確認の失敗は引き続き成功にしない。電源設定を変更せず、ほかのプロセスに操作を加えない。

- 電源設定は 1 回の診断で 1 度だけ読み、次の診断で取り直す。`pmset(1)` に従い `sleep` は 0 が無効、正の分数が有効。
  現在の電源に左右されないよう AC 電源の設定を使い、画面消灯、ディスク、アプリによる一時的な抑止は含めない。
  有効でも全体の `SleepDisabled` と矛盾するか、全体設定を読めなければ未確認。`autorestart` は 0 が無効、1 が有効で、電源をつなぐと起動する `autorestartatconnect` は別の設定。
- 空きは `JobsDir` と `RunnersDir` の小さい方。しきい値は [0062](0062-slot-advice.md)・[0063](0063-admission-observe.md) の逼迫と合わせ、
  ちょうど 10 GiB は警告しない。1 回の値だけで枠数は変えない。
- 実行中の `bin/Runner.Listener` と自己更新後の `bin.<版>/Runner.Listener` の絶対パスを対象にする。
  `/private/var` と `/var` の違いを吸収し、置き場の外なら件数を警告する。中なら実行ユーザーと登録済みの印の両方が合うときだけ管理下と判断する。
  パスが省略された候補や登録と合わない候補は未確認。プロセス名だけでは判定せず、引数・環境変数を収集しない。パス、ユーザー番号、生の出力を表示・配信しない。
- 導入前の実機で、`autorestart` キーが無い場合と未作成の作業先が未確認になることを確認した。登録済みの実機での権限差と運用中の確認は
  [実機確認手順](../guide/real-machine-check.md) に残す。

### 常駐アプリと通信の干渉 (#353 の Phase 2、#356)

着手時に、インストールの有無を根拠にせず、作業先の設定・負荷の重なり・ジョブ用ユーザーでの結果を調べると決めた。
既存の環境診断に 6 項目を加え、警告では止めず、情報を取得できなければ未確認とする。アプリを停止せず、設定も変更せず、実ジョブは投入しない。

- Time Machine は `JobsDir` と `RunnersDir` の除外を別々に確認する。`tmutil` が返す `/private/var/` と `/var/` を同一視する。
  対象が 1 か所以上あり、かつバックアップ中なら、ディスク利用が重なる可能性を示す。対象内の個々のファイルをコピーしているかは分からない。
- Spotlight の `mdutil -s` はボリュームの状態なので、作業先ごとに読み取り・通過の権限を確認し、`mdfind` で索引に載る項目の件数だけを取る。
  件数が正でも、現在そこを索引作成中とは限らない。高負荷と重なったときに限って確認を促す。0 件だけで除外を断定しない。
- Spotlight と Docker・仮想マシンは測定を共有する。`ps -Aww -o %cpu=,rss=,comm=` を使い、実行ファイル名が既知のものだけを分類ごとに合計する
  (一覧は `internal/doctor/pressure.go` の `processUsage`)。未知の名前は対象外。ファイル名・プロセスの引数・環境変数・生のコマンド出力は結果やログに残さない。
- 負荷の基準は暫定。既存の診断期限内で短い山を区別するため、約 2 秒の区間を 2 回測り、両方で次のいずれかが成立した場合に限る。
  CPU は Mac 全体が 90% 以上で対象の合計が 1 コア相当以上。メモリは Mac 全体が 90% 以上でスワップ書き出しがあり、対象の RSS 合計が物理メモリの 10% 以上。
  RSS は共有ページを重複して数えることがある。時刻の逆行、3 秒を超える途切れ、必要な値の欠測は未確認。ジョブが遅い原因や長期的な傾向は判定しない。
- macOS 更新はローカルの `/Library/Preferences/com.apple.SoftwareUpdate.plist` のみを参照する。キーの欠落や型違いは未確認。
  管理ポリシーの有効値や再起動予定は判定できない。更新を止める操作は行わず、計画した再起動には [0060](0060-maintenance-drain.md) の休止を案内する。
- root の setup と doctor が既存の `execAs` でジョブ用ユーザーに切り替える。呼び出し元の環境は引き継がない。一般ユーザーや定期検査では
  `job-https`・`job-access` は未確認とし、sudoers の許可を広げない。
- HTTPS はシステムの curl で `https://github.com/` と `https://api.github.com/` の 2 件だけを 1 件 4 秒まで調べる。
  curl の個人設定は読まず、認証・リダイレクト追従を行わず、本文やヘッダーを保存しない。両方が 200 なら問題なし。
  名前解決・接続・TLS の失敗、HTTP 403・407・451 は警告。時間切れ、起動失敗、想定外の応答は未確認。特定の製品の関与やワークフロー固有の通信は判定しない。
- `job-access` は登録済みの各ランナーで HOME・TMPDIR・`_work` のディレクトリへの移動と書き込み、`run.sh` が実行できる通常ファイルかを確認する。
  [0036](0036-separate-runner-user.md) の `data-permissions` は引き続きジョブ内の所有者やモードを検査しない。ジョブが置いたリンクを root でたどらず、
  ファイルは作らず、ランナーのプログラムは実行しない。実際の書き込みや道具の起動は [0044](0044-runner-environment-provisioning.md) の必須確認で行う。

### 既存の検査の根拠

- **FileVault**: `fdesetup isactive` は、有効なら `true` と 0、無効なら `false` と 1 を返すと man page に書かれている。
  人が読む文の `fdesetup status` より、こちらに頼る。言葉と終了コードの両方が合うときだけ判断する
- **共有サービス**: `systemsetup -getremotelogin` は root が要る。`launchctl print` は要らず、有効なら 0、読み込まれていなければ 113
  (`launchctl error 113` = Could not find specified service) で終わる。この macOS に無いラベルでも 113 になるので、
  先に `/System/Library/LaunchDaemons/` に定義があることを確かめ、無ければ「調べられない」にする
- **ファイアウォール**: 出力の言葉 (`enabled`・`disabled`) と番号 (`State = 0`・`1`・`2`) の両方が、知っている組み合わせのときだけ判断する
- **Command Line Tools**: 入っていないと、`/usr/bin/git` などは呼ぶとインストールを促すだけの代わりのもので、GUI の無いジョブからは
  `No developer tools were found` で失敗する。`xcode-select -p` は、開発者ツールが見つからなければ
  `Unable to get active developer directory` (古い版は小文字の `unable`) と 2 で終わる (macOS 27.2 で、Xcode と `/Library/Developer` を
  読めなくして確かめた)。この組み合わせだけを警告にする。成功しても示す場所があるとは限らない (`DEVELOPER_DIR` を無い場所にしても成功する) ので、
  示す場所が無ければ警告、ディレクトリでなければ「調べられない」にする。呼んだ人の `DEVELOPER_DIR` に左右されず、ジョブが使うマシンの既定を見るよう、
  外してから呼ぶ。Xcode を選んでいて、その使用許諾に同意していないとき (git が同意を求めて止まる) は見ない
- **所有者と権限**: 期待値を doctor に写さず、用意する側と同じ値を使う。想定より緩いものだけを警告にし、厳しいものは警告にしない
- **sudoers**: root なら文面を読み、pochi が置く文面と同じかを確かめてから、許しているバイナリを `CheckSudoersBinary` に通す。
  読めないときは既定の置き場 (`/usr/local/bin/pochi`) を調べる。エージェントが入っているのに sudoers が無いのも警告にする
  (設定を変えるたびに、人が `sudo pochi service install` を打つことになる)。
  直し方は `pochi init` と同じに原因で分ける (#191): 置き場の上のディレクトリ (`/usr/local/bin`) が通らないときは、置き直しを案内せず、
  共有のディレクトリなので pochi は変えないことと、管理者が直すコマンド (`UntrustedPathError.FixCommand`) を示す。sudo を呼ばないので、sudo の版は見ない
- **ランナーの版**: 印 ([0020](0020-runner-install-and-registration.md)) の版は導入したときのもので、ランナーは自分で更新する。
  更新すると `bin` が `bin.<版>` へのリンクに替わる (actions/runner の `update.sh.template`) ので、リンクならその名前、
  展開したままのディレクトリなら印の版を使う。文書化されていない作りなので、知らない形なら「調べられない」にする。
  **`Runner.Listener --version` は実行しない。** ランナーのディレクトリはジョブ (いまは `_pochirunner`。[0036](0036-separate-runner-user.md)) が書き換えられ、`sudo pochi doctor` が root として動かすことになる

### ランナーの版は、公開から 10 日の猶予を置いてから警告する

ランナーは、ジョブを受け取ったときか、受け取らなければ公開から 1 週間のうちに、自分で更新する
([GitHub の文書](https://docs.github.com/en/actions/reference/runners/self-hosted-runners))。新しい版が出た直後はどのランナーも古いので、
すぐ警告にすると、放っておけば直るものが新しい版のたびに数日出る。画面に出す (下の節) と煩わしいので、猶予を置く。

- 最新版の公開 (GitHub Releases API の `published_at`) から **10 日** (1 週間 + 余裕の 3 日) は、古いランナーがあっても警告にせず、
  「調べられない」にする。更新が止まっているのか、これから更新するのかを見分けられないので、「問題なし」とも言わない
- **CLI と画面で同じ判断を使う。** 猶予は `internal/doctor` が持つので、猶予のあるなしで食い違うことは無い
- 公開された時刻が分からなければ、猶予を置かずに警告にする
- 猶予は、いちばん新しい版の公開から数える。更新が止まったランナーがあっても、次の版が出るとまた 10 日黙る。
  公開の間隔は、直しの版を除けば 2024 年以降どれも 15 日以上空いているので (リリースの一覧で確かめた)、黙ったままにはならない

| 案 | 評価 |
|---|---|
| 公開からの猶予を置く | 採用。更新が止まったランナー (63 日遅れるとジョブが割り当てられなくなる) には、CLI でも画面でも気付ける |
| 状態プロトコルに載せる項目から外す | 画面では、止まったままのランナーに気付けない。CLI と件数が食い違う |
| 導入済みの版の、次の版の公開から数える | 上の「また 10 日黙る」が無くなるが、リリースの一覧を別に取って並べることになる。得るものが小さい |

### fork からの PR の承認設定は、権限を増やさずに画面を案内する

設定を返す API は `GET /orgs/{org}/actions/permissions/fork-pr-contributor-approval` で、GitHub App には organization の
**Administration: read** が要る ([権限の一覧](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps))。
pochi の App が持つのは Contents: read・Actions: read・Self-hosted runners: write だけなので読めない。

Administration: read は organization の設定を広く読める権限で、この 1 項目のためにマシンに置く鍵へ足すのは
[0005](0005-security-baseline.md) の「用途に必要な分だけ」に合わない。いつも「調べられない」とし、
`https://github.com/organizations/<org>/settings/actions` と選ぶ値を示す。`<org>` は、`machine.json` を読めれば埋める。

### PAT で運用しているかは調べない

#20 と [0004](0004-github-app-authentication.md) は、PAT で運用していれば警告するとしていた。[0009](0009-github-app-only-in-v1.md) で v1 の認証は
GitHub App だけになり、pochi に PAT を渡す道が無い。いつも「問題なし」になる項目は、調べたように見えるだけなので入れない。PAT に対応するときに足す。

### `internal/doctor` は CLI を知らず、固まったコマンドを待ち続けない

- `doctor.New(layout).Run(ctx)` が、id・状態・説明・次の手を、決まった順に返す。表示と終了コードは `cmd/pochi/doctor.go` が持つ
- 項目は並べて調べ、全体を 15 秒で打ち切る (ctx でも打ち切れる)。時間切れの項目だけが「調べられない」になり、終わった項目の結果は残る
- コマンドは打ち切りで kill する。子プロセスが出力を握って残っても 1 秒で戻る。kill しても終わらないときは、結果を待たずに `Run` が返る
  (そのコマンドを待つ goroutine は、コマンドが終わるまで残る)
- 外部コマンドは `service.Commander`、ファイルとユーザーの読み取りは関数で差し替え、項目ごとに 3 つの結果をテストする。OS で分けるビルドは無い

### 結果は警告の id だけを状態プロトコルに載せる

`pochi doctor` を打たなくても抜けに気付けるよう、エージェントが検査を回し、snapshot の `doctor` に載せる ([state-protocol.md](../design/state-protocol.md#メッセージ))。

```json
"doctor": { "warnings": ["filevault", "firewall"] }
```

- **載せるのは警告になった項目の id だけ。** 件数は配列の長さで、別のキーにはしない (食い違わせない)。説明・パス・直し方は載せない。
  状態は読み取り専用で配るもので、この Mac の外の端末にも広がりうる。ログにも id までしか書かない
- まだ調べていないときは `null`。**調べられなかった項目は警告に数えず、載せもしない。** だから空の配列は「警告が無い」で、「すべて問題なし」ではない。
  いつも「調べられない」の項目 (`fork-pr-approval`) があるので、数えると印が消えなくなる
- フィールドの追加なので v1 のまま。JSON Schema の `required` には入れない (足す前のエージェントの snapshot も v1 なので)。renderer はキーが無いことを `null` と同じに扱う
- マシン全体の `state` の語彙も決め方も変えない。警告は作業を止めず ([0005](0005-security-baseline.md))、ジョブの様子を隠すほどのことでもない

**検査を回すのは、起動時と、前の検査が終わってから 1 日ごと。** 実装は `cmd/pochi/agent_doctor.go`。

- 自分のゴルーチンで回す。最長 15 秒かかるので、終わるまでは前の結果 (初回は `null`) のまま配る。エージェントが止まるときは打ち切り、
  打ち切った結果 (「調べられない」ばかりになる) は捨てる
- **`pochi init` が済んだマシンとして動くときだけ回す。** `--config-dir` を渡したときと `machine.json` が無いとき
  ([0026](0026-agent-wiring.md) の表の 1 行目と 3 行目) は、開発と表示側の作業なので、その Mac の設定を画面に出しても意味が無い。
  `machine.json` があるのに読めないときは回す (置き場の権限が原因かもしれない)
- macOS 以外では回さない
- `agentDeps` の検査がゼロ値なら回さない。テストが、動かしている Mac の設定を調べないようにするため

**画面には、隅に小さな印 (「設定の確認 2 件 pochi doctor」) だけを出す。** 標準プラグイン `doctor` が描き、`display.json` の `layers` を省いたときの既定に足す ([renderer.md](../design/renderer.md#標準プラグイン))。

- 件数が 0・`null`・キーが無い・エージェントにつながらないときは何も出さない。動かさず、色も抑える
- 自分で `layers` を書いた `display.json` の画面は変わらない。出したければ `{ "use": "doctor" }` を足す

| 描く場所 | 評価 |
|---|---|
| 専用のプラグイン | 採用。[0027](0027-renderer-host-and-layer-plugins.md) の「画面はレイヤーの重ね合わせで組む」のとおり、出すかどうか・重ね順を `layers` だけで選べる |
| `cards` (吹き出し) に足す | `layers` を書いた画面にも出るが、ジョブの見せ方 ([character-pack.md](../design/character-pack.md#ジョブの見せ方)) と関心が違い、消すには `cards` ごと外すか設定を増やすことになる |
| キャラクターの `state` や動きにする | 続く警告が、ジョブの様子 (見たいもの) を覆う |

**FileVault や SSH の警告が、承知のうえで残ることは受け入れる。** 無人で再起動させたい Mac では FileVault を無効にしておくことがあり、印は出続ける。

| 案 | 評価 |
|---|---|
| 印を控えめにして受け入れる | 採用。仕組みが増えない。邪魔なら `layers` から `doctor` を外せる (印ごと消える) |
| 項目ごとに黙らせる設定を足す | 設定リポジトリのスキーマ・CLI の表示・文書が増える。黙らせたことを忘れると、0005 の「気付ければよい」が崩れる |
| `filevault` を状態に載せる項目から外す | 秘密鍵が暗号化されずに載っている、という一番気付きたい抜けが画面に出なくなる |

## 検討した案

- **警告があれば終了コードを 1 にする**: 不採用。スクリプトや CI から呼んだときに作業が止まり、0005 の「警告だけ」に反する
- **分からない項目を表示しない**: 不採用。出ていない項目は「問題なし」と読まれる
- **権限の要る項目のために doctor が `sudo` を呼ぶ**: 不採用。pochi は `sudo` を呼ばない。エージェントからも呼ばれる
- **ポート (22・5900) に接続して共有サービスを調べる**: 不採用。別のプログラムが同じポートを使っていても区別が付かない

## 実機で確かめたこと

#66 の実機確認 (v0.2.1・Apple シリコンの Mac) で、次を確かめた。

- `sudo pochi doctor` では、警告はファイアウォール (無効) だけ、「調べられない」は fork からの PR の承認設定だけだった。
  置き場・秘密鍵・sudo・ランナーの版は問題なし。`sudo -u _pochi pochi doctor` では、それに加えて sudo の項目だけが「調べられない」になる
- エージェント (`_pochi` の LaunchDaemon) が起動時に調べた結果 (snapshot の `doctor.warnings` が `["firewall"]`) が、
  `sudo -u _pochi pochi doctor` の警告と一致する。`_pochi` の LaunchDaemon からも、上のコマンドは警告の id の単位で同じ結果を返している
- エージェントの結果は、次の検査 (起動時と 1 日 1 回) まで変わらない。ファイアウォールを有効にしたあとも snapshot の警告は残り、
  その場の `sudo pochi doctor` は「問題なし」になった

## まだ確かめていないこと

- Command Line Tools の入っていない実機で、`xcode-select -p` が上の文言と 2 で終わること (読めなくして確かめただけ)
- SSH と画面共有を有効にした Mac で、`launchctl print` が 0 で終わること。「リモートマネジメント」で画面共有が動いているときに、どう見えるか
- ファイアウォールが「すべての受信接続をブロック」のときの出力 (`State = 2`)。違っていれば「調べられない」になる
- 自分で更新したランナーの `bin` が、実機でも `bin.<版>` へのリンクになっていること

確かめる手順は [real-machine-check.md](../guide/real-machine-check.md) にある。

## 影響

- `sudo` なしの `pochi doctor` では、pochi の置き場に関わる項目の多くが「調べられない」になる。すべて見るには `sudo pochi doctor` が要る
- FileVault と無人運転は両立しない部分がある。有効にすると、再起動のあと誰かがロックを解くまで LaunchDaemon は動かず、
  0005 の「誰もログインしていなくても再起動後に動き出す」が成り立たない。どちらを取るかは置き場所によるので、doctor は知らせるだけにする。
  計画した再起動なら、有効のまま `fdesetup authrestart` でログインなしの復帰を保てる (#66 で確かめた)。止まるのは停電などの予期しない再起動
- SSH や画面共有で手入れしている Mac では、その警告が出続ける (画面の印も)。項目ごとに黙らせる仕組みは入れていない
- エージェントは 1 日 1 回と起動のたびに、GitHub Releases API へ認証なしで 1 回問い合わせる (導入済みのランナーがあるときだけ)
- 設定を直しても、画面の印は次の検査 (最長 1 日) まで残る。すぐ消したければエージェントを起こし直す
- 項目を足すときは、id を決め、上の表に行を足し、3 つの結果のテストを書く

## 追記 — 導入後の実ジョブの確認 (#353 Phase 3)

着手時の計画は、管理者が選んだ 1 枠で checkout・外部依存の取得・ビルド・テストまでを通し、
[#330 の手動検査](../../templates/update-probe/README.md) と同じ基準で受付・片付け・両方の hook を確かめること。
枠を占有し、リポジトリの読み取り権限が要るため、setup・doctor・エージェントからは起こさない。

- 1 回目だけに読み取りを許す。リポジトリ内のプログラムは動かさず、標準環境の clang と、
  コミットと SHA-256 を固定した単一のヘッダーで小さな試験を行う。実際のプロジェクトの依存先すべてに届くことまでは保証しない。
- 既存の片付け検査を別の run として起こす。同じ run の複数ジョブは統計の照合用ハッシュが同じになるため ([0052](0052-job-stats.md))。
  1 組の結果は導入時の確認だけに使い、更新前後の 2 組を要する台帳や配信の判断には使わない。
- 一時 HOME で依存の破損・試験失敗・印の残存、架空の観測で対象違い・期限超過・hook の欠落を検証する。
  実機の結果は管理者が別途確認する。並列数の判断には運用後の統計を使う。

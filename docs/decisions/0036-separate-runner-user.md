# 0036. ジョブはランナー専用のユーザー `_pochirunner` で動かし、エージェントの `_pochi` から離す

## 状態

採用 (2026-12-12)。[0005](0005-security-baseline.md)・[0017](0017-launchdaemon-service-layout.md)・[0018](0018-job-hook-inbox.md)・
[0020](0020-runner-install-and-registration.md)・[0024](0024-reconcile.md)・[0025](0025-init-and-machine-settings.md) の「ランナーとエージェントは同じ `_pochi`」を改める。
[0034](0034-defer-jit-runners.md) が JIT より先に検討すべきものとして挙げた。経緯は #71

コードと文書を読んで決めた。#71 で実装した。実装で変えたところは「実装で改めたこと」にまとめた。
実機では #66 で試し、改めたところは「実機で改めたこと」、確かめたことは「実機で確かめたこと」にまとめた。残りは「確かめていないこと」

## 文脈

いまはエージェントもランナー (= ジョブ) も `_pochi` の LaunchDaemon で動く。`/var/pochi` を 0700 にしても、同じユーザーのジョブには効かない。ジョブからは次のことができる。

- **App の秘密鍵 (`/var/pochi/secrets/app-private-key.pem`) を読める。** 鍵の権限 (Organization の Self-hosted runners: write) があれば、マシンの外から
  ランナーを登録でき、runner group の公開範囲も変えられる。[0005](0005-security-baseline.md) が抑えとする「runner group で信頼できるリポジトリに絞る」を、ジョブの側から外せる。
  App を入れたすべてのリポジトリの中身も読める (Contents: read は設定リポジトリだけに限られない)
- hook のスクリプト・受け口・`machine.json`・設定 (`/var/pochi/config`) を読み書きできる
- sudoers が `_pochi` に許した `pochi service install runner/<名前>` ([0024](0024-reconcile.md)) で、自分で作った `/var/pochi/runners/<それらしい名前>/run.sh` を
  LaunchDaemon にでき、再起動しても動き続ける (root にはならない)

これらの効果は、ランナーを常駐させたまま、ジョブを別のユーザーで動かすだけで得られる ([0034](0034-defer-jit-runners.md) の「どこまで分ければ効くか」の 1)。

## 決定

### ランナー用のユーザーを 1 つ足す

- **`_pochirunner`** (グループも同名) を足す。作り方は `_pochi` と同じ ([0017](0017-launchdaemon-service-layout.md)):
  UID・GID は 450〜499 の空きから同じ値を取り、ログインシェルは `/usr/bin/false`、パスワードは `*`、隠しユーザーにする。ホームは `/var/pochi/runner-home`
- **すべてのランナーで 1 つのユーザーを共有する。** ランナーの LaunchDaemon は `UserName=_pochirunner`・`GroupName=_pochirunner`。エージェントは `_pochi` のまま
- **`_pochi` を `_pochirunner` グループのメンバーにする** (`GroupMembership`)。エージェントは、ランナーの印 (`.pochi-runner.json`) と受け口を、グループの権限で読み書きする。
  逆向き (`_pochirunner` が `_pochi` の物を読む) は与えない
  - LaunchDaemon は launchd が補助グループを与える (`initgroups`) 前提。エージェントの plist には `InitGroups` を明示する。
    `sudo pochi init` が `_pochi` へ下げる段 (`syscall.Credential`) には、補助グループを明示して渡す

### 置き場

| パス | 所有者 | mode | 変わる点 |
|---|---|---|---|
| `/var/pochi` | `_pochi:_pochirunner` | 0751 | 0700 から。`_pochirunner` が一覧して、下の `runners`・`hooks`・`runner-home` へ通り抜けられるように。ほかの人は通り抜けだけ (決定では `_pochi:_pochi` 0711。下の「実機で改めたこと」) |
| `/var/pochi/home`・`secrets`・`config` | `_pochi:_pochi` | 0700 | 変えない。ジョブからは読めなくなる |
| `/var/pochi/runner-home` | `_pochirunner:_pochirunner` | 0700 | 新しい。ジョブの `HOME`。中の `Documents`・`Library` (0700) は、無いときだけ作る (下の「実機で改めたこと」)。**[0040](0040-per-runner-job-area.md) で、ジョブの `HOME` はランナーごとの `/var/pochi/jobs/<名前>/home` に移した** (ここは `_pochirunner` のアカウントのホームとして残る) |
| `/var/pochi/runners` と各ランナー | `_pochirunner:_pochirunner` | 0750 | `_pochi` から。印は 0640 (エージェントがグループで読む) |
| `/var/pochi/hooks` (スクリプト) | `_pochi:_pochi` | 0755 | ジョブから実行はできるが、書き換えはできない |
| `/var/pochi/hooks/inbox` | `_pochi:_pochirunner` | 0770 | 0700 から。hook (ジョブのユーザー) が書き、エージェントが読んで回す |

- hook のスクリプトの umask を 077 から 007 にし、受け口のファイルを 0660 で作る。ファイルのグループはディレクトリのもの (`_pochirunner`) を継ぐので、
  エージェントがグループで読み、いまの回転 (`.1` への rename) もそのまま動く
- `machine.json` (0644) は通り抜けでジョブからも読める。秘密を入れない約束 ([0025](0025-init-and-machine-settings.md)) のままなので、そのままにする

### ランナーの導入・登録・削除は `_pochirunner` として行う

ランナーのディレクトリは `_pochirunner` の持ち物なので、展開・`config.sh`・`config.sh remove`・ディレクトリの削除は `_pochirunner` として動かす。
鍵は `_pochi` にしか読めないので、トークンの取得は `_pochi` に残す。

- ランナーの操作を、トークンを取る側 (`_pochi`) と、ディレクトリを触る側 (`_pochirunner`) に分ける。後者は隠しサブコマンド `pochi runner-user add|remove|forget` にし、
  **登録トークン・削除トークンは標準入力で渡す** (argv に載せないので、同じマシンのほかのユーザーから見える時間が、いままで ([0020](0020-runner-install-and-registration.md)) より短い。
  `config.sh` の argv には、いままでどおり載る)
- `_pochi` から `_pochirunner` への切り替えは、どの呼び手 (`sudo pochi init` の `_pochi` の段・エージェント・`pochi runner`) も
  `sudo -n -u _pochirunner <pochi> runner-user …` で行う。sudoers に次の規則を足す (引数は正規表現で縛る。`SETENV` は付けない。`forget` は登録を解除せずに消す)

    ```
    _pochi ALL = (_pochirunner) NOPASSWD: <pochi> ^runner-user (add|(remove|forget) <ランナー名>)$
    ```

  切り替える前に `sudo -n -l` で規則があるかを確かめ、無ければ LaunchDaemon の操作と同じく `ErrNeedsAdmin` にする ([0024](0024-reconcile.md))

- **`_pochirunner` には sudo を一切許さない。** ジョブから sudoers の経路 ([0024](0024-reconcile.md) の `service install|uninstall runner/<名前>`) が消える。
  `_pochi` に許す規則 (root として `service install|uninstall runner/<名前>`) は変えない
- 印 (`.pochi-runner.json`) の中身は、いままでどおりジョブが書き換えうる。root と `_pochi` は、印の値を特権操作の材料にしない ([0025](0025-init-and-machine-settings.md) と同じ)

### 移行は自動化しない

v0.1.0 で入れたマシンは、`sudo pochi uninstall` のあと `sudo pochi init` し直す。

- `sudo pochi init` は、ランナーのディレクトリが `_pochi` の所有 (古い置き方) なら、何も変えずに止まって手順を示す
- `pochi doctor` も古い置き方を警告する
- `pochi runner` は、古い置き方の置き場なら切り替えずに `_pochi` のまま操作する。古い置き方のマシンの `sudo pochi uninstall` が、登録を解除できるように
- 入れているのが試験機だけの段階で決めた。本番の導入が増えてから置き方を変えるときは、自動の移行を改めて考える

| 案 | 評価 |
|---|---|
| ランナー用のユーザー 1 つ (全ランナーで共有) | 採用。App の秘密鍵・設定・hook のスクリプト・sudoers を、ジョブから離せる |
| ランナーごとにユーザーを分ける | 不採用。ジョブ同士 (ほかのランナーの認証情報) も分けられるが、`count` (最大 32) に合わせてユーザーを作り消すことになり、root に頼む操作がリコンサイルの中に増える。JIT と合わせて考える ([0034](0034-defer-jit-runners.md)) |
| グループの代わりに ACL で `_pochi` に読ませる | 不採用。`ls -l` で見えず、`pochi doctor` と人の確認が難しい。グループで足りる。グループが launchd から与えられないと分かったときの代案として残す |
| ランナーの置き場を `/var/pochi` の外 (たとえば `/var/pochi-runners`) に分ける | 不採用。`/var/pochi` を `_pochirunner` に一覧させれば足り、パス・sudoers の正規表現・手順書を動かさずに済む。hook のスクリプトを `_pochi` の持ち物のまま置ける |
| ランナーの操作を root に頼む | 不採用。root が鍵を読めるよう所有者の検査を緩めることになる ([0020](0020-runner-install-and-registration.md) と同じ理由) |
| 分けないまま、文書で注意する | 不採用。鍵が読めるのは、ランナーの認証情報よりはるかに強い (上の「文脈」) |

## 実装で改めたこと

#71 の実装で、上の決定のうち次を改めた。

- **`sudo pochi init` も sudo で切り替える。** 決定では root から `syscall.Credential` で `_pochirunner` へ下げるとしたが、init のランナーの導入は
  `_pochi` の段 (鍵を読む側) の中で行うので、root の資格は使えない。エージェントと同じ経路 (`sudo -n -u _pochirunner`) にそろえた
- **そのため、sudoers を init の 1 の段 (ユーザーと置き場) で置き、置けなければ init を止める。** いままでは sudoers を最後の段で置き、置けなければ
  警告して続けていた ([0025](0025-init-and-machine-settings.md))。sudoers の規則はバイナリのパスを書くので、init は root の持ち物の場所にある pochi
  (`sudo ./pochi install` で置いた `/usr/local/bin/pochi`) で動かすことが前提になった。`/usr/local/bin` を管理者の所有で使っている Mac
  (Intel の Mac の Homebrew。[0028](0028-distribution-and-uninstall.md)) では、init が止まるので導入できない。→ [0037](0037-apple-silicon-only.md) で Intel の Mac を対象から外し、置き場は変えないことにした
- **古い置き方の検査は、init のほか `pochi install` と `pochi service install` でも行う。** 新しい版を置き直すとエージェントが起こし直され、
  置き場の当て直しで `runners` だけが `_pochirunner` の物になり、中の各ランナーは `_pochi` の物のまま残る (古い置き方とも見分けられなくなる)。
  そのため取り除くのは、いま入っている古い版の `sudo pochi uninstall` で行う
- `pochi runner list` などエージェントの側の一覧は、`.` で始まる名前を飛ばす。配布物の置き場 (`runners/.cache`) は `_pochirunner` の 0700 で、`_pochi` からは中を覗けないため
- **`sudo pochi uninstall` は、登録を解除したあとで sudoers を外す。** 解除 (`pochi runner remove`) が sudoers の規則で `_pochirunner` に切り替えるため。
  解除に失敗して止まったときも sudoers は残り、やり直せる
- ジョブのログファイル (`/Library/Logs/pochi/runner.<名前>.log`) も `_pochirunner` の持ち物にする。`pochi service install runner/<名前>` を root で
  直接使う場合 (`--dir` で置き場の外を指す場合も) は、ディレクトリを当て直さず、`_pochirunner:_pochirunner` の持ち物で、グループが書けず、
  ほかの人が入れないことを確かめるだけにする。合わなければ止まる。ディレクトリはジョブが書けるので、root が中を辿って `chown -R` すると、
  ジョブが置いたハードリンクの先 (同じボリュームの root のファイル) まで変えてしまう (#90)

## 実機で改めたこと

#66 の実機確認で、上の決定のうち次を改めた (#94)。

- **`/var/pochi` を `_pochi:_pochirunner` 0751 にする。** 決定の 0711 (`_pochirunner` は通り抜けだけ) では、ランナーを登録できなかった。
  actions/runner は、ランナーのディレクトリから `/` までの各ディレクトリを一覧できることを確かめ (`IOUtil.ValidateExecutePermission`)、
  一覧できなければ止まる。`config.sh` のほか、ランナーの起動時とジョブごとにも確かめる。グループ (`_pochirunner`) に一覧を許し、
  ほかの人には通り抜けだけを残す (`sudo` なしの `pochi install` が、ランナーの置き場を調べるため)。
  ジョブから `/var/pochi` の直下の名前 (`home`・`secrets`・`config` など) が見えるようになるが、中は `_pochi` の 0700 のままで読めない。
  既に入っている Mac は、新しい版で `init` をやり直すと、置き場の当て直しで直る
- **`/var/pochi/config` も `pochi init` が作る (#98)。** macOS では、新しいディレクトリは作ったプロセスのグループではなく親のグループを継ぐ。
  `/var/pochi` を `_pochirunner` のグループにしたので、エージェントが同期のときに作る `config` は `_pochi:_pochirunner` になり、上の表とずれた。
  ほかの置き場と同じく `service.Layout.Dirs` に入れ、`_pochi:_pochi` 0700 で先に作る (`pochi doctor` の `data-permissions` も同じ値で見る)。
  `/var/pochi` の直下に足す置き場は、同じく `Dirs` に入れる。既に入っている Mac は `init` をやり直すと `config` 自体は当て直される。
  中 (`revisions/` など) は再帰では当て直さない。0700・0600 で `_pochi` 本人しか入れないので、グループが残っても読める相手は増えない
- **ジョブのホームに `Documents`・`Library` を作る (#105)。** ふつうの macOS のホームにあるフォルダが無いと、ある前提で動く道具が落ちる
  (Processing は `~/Documents/Processing` を作れずに止まった)。`pochi init` (と、置き場を用意する `pochi service install`・`pochi runner setup`) が、
  ジョブのホームを作ったあとで、**無いものだけを `_pochirunner` として** (`sudo -n -u _pochirunner mkdir -p -m 700`) 作る。
  既にあれば、権限が変わっていても、ディレクトリでなくても触らない。`Dirs` には入れず、`service.Layout.RunnerHomeFolders` に分けた
  ([0040](0040-per-runner-job-area.md) で、ランナーごとの作業領域の `home` に移し、`service.Layout.JobAreaDirs` になった。作り方は同じ)
  - 中はジョブの持ち物で、ジョブがいつでも消したり、権限を変えたり、シンボリックリンクに差し替えたりできる。ほかの置き場のように root が `install -d` で
    所有者と権限を当て直すと、リンクの先 (ジョブの外のファイル) まで変えてしまう (#90 と同じ)。ジョブのユーザーとして作れば、
    計画から実行までの間にリンクを置かれても、たどるのはジョブ自身の権限でできることだけになる
  - **`pochi doctor` の `data-permissions` では見ない。** ジョブの振る舞い (消す・権限を変える) で警告が出てしまい、直す手が pochi に無い。
    エージェント (`_pochi`) からは `runner-home` (0700) の中を覗けず、いつも「調べられない」にもなる。消えて困るのはジョブだけで、`init` をやり直せば作り直される
  - ほかのフォルダ (`Library/Caches` など) は足さない。`Library` があれば、道具が下を作れる (Playwright は作れた)
  - `sudo pochi uninstall` はデータの根ごと消すので、中のフォルダも消える

## 実機で確かめたこと

#66 の実機確認 (v0.2.1・Apple シリコンの Mac・本番の organization の非公開の試験用リポジトリ) で、次を確かめた。

- launchd は `UserName=_pochi` の LaunchDaemon に補助グループ `_pochirunner` を与える。エージェントは印と受け口
  (`_pochirunner:_pochirunner` 0660) を読め、リコンサイルとジョブの反映が動く。ACL は要らなかった
- `sudo -u _pochi sudo -n -l -u _pochirunner <pochi> runner-user add` は通る。`_pochirunner` からの `sudo -n -l` は `a password is required` で、何も通らない
- ジョブは `uid=451(_pochirunner)` で動き、`_pochi` のグループを持たない。試験用のワークフローで、ジョブからの次がどれも拒否された:
  秘密鍵を読む・`/var/pochi/config` に入る・`/var/pochi/hooks/job-started.sh` へ書く・`sudo -n <pochi> service install runner/<名前>`。
  `/var/pochi` の直下の名前は見える (上の「実機で改めたこと」の 0751)
- hook が `_pochirunner` として受け口へ書き、ジョブの開始と終了が今までどおり snapshot に出る

## 確かめていないこと

コードと文書から読み取ったもので、実機では確かめていない (#66 の範囲)。

- actions/runner の自己更新 (`bin.<版>` への差し替え) が、`_pochirunner` の持ち物のディレクトリで今までどおり動くこと

## 影響

- ジョブから、App の秘密鍵・設定リポジトリの中身・hook のスクリプト・sudoers の経路が離れる。[0005](0005-security-baseline.md) の「影響」(悪意のあるジョブが読めるのはランナーの認証情報) が、実際に成り立つ
- **残るもの**: ジョブは、ほかのランナーのディレクトリ (認証情報を含む) を読み書きでき、受け口に偽のイベントを書ける (表示が狂うだけ)。プロセスやファイルを残して次のジョブを覗ける。
  これらは JIT・ジョブごとの掃除・VM の範囲 ([0034](0034-defer-jit-runners.md))
  - **登録トークン・削除トークンも、ジョブから取りうる。** `config.sh` はジョブと同じ `_pochirunner` で動き、トークンを argv に載せる (同じユーザーのプロセスからは見える)。
    ジョブは、作ったばかりのランナーのディレクトリの `config.sh` を差し替えることもできる。登録トークンは 1 時間、organization にランナーを登録できる
    (runner group は登録する側が選ぶ)。秘密鍵 (いつでも何度でもトークンを作れ、公開範囲も変えられる) よりは狭いが、
    「ランナーの認証情報」より広い。ジョブが動いている間にランナーを足す・消すときだけ起きる
- ユーザーとグループが 1 つずつ増える。`pochi uninstall` は両方を消す。450〜499 の空きを 2 つ使う
- ジョブの `HOME` が `/var/pochi/home` から `/var/pochi/runner-home` に替わる。ジョブが `~` に残すキャッシュは、エージェントのホームと混ざらなくなる
- エージェントがランナーを足す・消すたびに `sudo -n -u _pochirunner` を 1 回呼ぶ。規則が無い構成 (Homebrew の配下に置いた pochi など) では、
  LaunchDaemon の操作と同じく、ランナーの操作も人の操作待ちになる ([0024](0024-reconcile.md) の `ErrNeedsAdmin`)

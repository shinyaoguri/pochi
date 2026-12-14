# 0025. `pochi init` は root で通して動かし、マシン側の設定は `/var/pochi/machine.json` に持つ

## 状態

採用 (2026-12-04)。経緯は #8。エージェントが LaunchDaemon を登録・解除する経路を sudoers にするかどうかの採否は ADR-0024 (#11) にあり、
ここにはその sudoers の置き場・文面・安全上の前提だけを書く。実機 (macOS) では #66 で確かめた (「実機で確かめたこと」)。**確かめていないことが残っている** (「まだ確かめていないこと」)
決定の「template のリポジトリは、まだ無い」は当時の記述。[`shinyaoguri/pochi-config-template`](https://github.com/shinyaoguri/pochi-config-template) は 2026-12-12 に作った (#9)。A と B を並べる表示はそのまま残す。
ランナー専用のユーザー `_pochirunner` と、`_pochi` から `_pochirunner` への sudoers の規則は [0036](0036-separate-runner-user.md) で足した。
あわせて、sudoers は 6 の段でなく 1 の段で置き、置けなければ init を止めるように改めた (5 の段のランナーの導入が、その規則で `_pochirunner` に切り替えるため。
下の表と「置けなければ警告して先へ進む」は当時の記述)
同じ Mac の init を重ねない鍵と、5 の段で設定を待った後にランナーの一覧を取り直すことは、#122 で足した (「同じ Mac の init を重ねない」)。
「設定リポジトリは人が作り、`pochi init` は確かめて待つ」と検討した案 (c) は、[0038](0038-init-prepares-config-repo-with-admin-gh.md) で改めた。
init は、管理者の gh の認証が使えれば 2 の段で設定リポジトリを作り、`pochi.yaml` を書き、App のインストール先に足す。使えないときは、下の流れ (作り方を表示して待つ) に戻る
利用者が打つ入口は、[0039](0039-setup-as-single-entry.md) で `sudo pochi setup` にした。setup は `pochi init` を段の 1 つとして起こす。init はコマンドとして残る

## 文脈

手での初期設定は、`pochi app create` → `sudo pochi runner setup --key …` → `sudo -u _pochi pochi runner add …` →
`sudo pochi service install …` と、管理者と `_pochi` を行き来する 4 つ以上のコマンドになっていた
([0020](0020-runner-install-and-registration.md))。これを `pochi init` 1 つにまとめる。あわせて、次が決まっていなかった。

- どの organization の、どの App で、どの設定リポジトリを見るかを、マシンのどこに持つか
  ([0015](0015-app-key-storage-and-token-source.md)・[0021](0021-config-sync-and-last-known-good.md) が持ち越していた)
- 管理者権限の要る段 (ユーザー・LaunchDaemon) と、`_pochi` として行う段 (秘密鍵を読む・ランナーを登録する) を、1 つのコマンドの中でどう切り替えるか
- 設定リポジトリを、誰の権限で作るか。template のリポジトリがまだ無いときにどうするか
- マシン ID が organization の中で重ならないことを、いつ・どう確かめるか
- エージェント (`_pochi`) が、リコンサイルで増減したランナーの LaunchDaemon を登録・解除するための sudoers を、どこに・どんな文面で置くか

## 決定

### 段と、やり直し

`sudo pochi init --org <org>` が、次の段を順に行う。どの段も「済んでいるか」を先に確かめるので、途中で止まっても同じコマンドで続きから進む。
行う操作は実行の前に表示し、`sudo` を付けないとき・`--dry-run` のときは表示だけで何も変えない ([0017](0017-launchdaemon-service-layout.md) と同じ)。

| 段 | 誰として | 行うこと | 済んでいるかの判定 |
|---|---|---|---|
| 1 | root | `_pochi` ユーザーと置き場 | `service.PlanSetup` (置き場の `install -d` は毎回当て直す) |
| 2 | root | GitHub App を作り (ブラウザ)、秘密鍵とマシン側の設定を保存する | `machine.json` と秘密鍵の有無 |
| 3 | `_pochi` | マシン ID が、organization のランナー名と重ならないことを確かめる | 毎回確かめる |
| 4 | `_pochi` | 設定リポジトリの `pochi.yaml` を確かめる。無ければ作り方を表示して待つ | 取得して検査が通り、このマシンのものであること |
| 5 | `_pochi` | `pochi.yaml` の `runners` どおりに、足りないランナーを導入して登録する | 置き場の印 ([0020](0020-runner-install-and-registration.md))。4 の段で待った後に読み直す |
| 6 | root | sudoers を置き、エージェントとランナーを LaunchDaemon にする | plist の中身と `launchctl print` |

2 の段は、`machine.json` と秘密鍵の有無で分かれる。

| `machine.json` | 秘密鍵 | 行うこと |
|---|---|---|
| ある | ある | 済み |
| ある | 無い | 止まる。App の設定画面で鍵を発行し直し、`--key <PEM>` を付けてやり直す |
| 無い | (`--app-id` あり) | 既にある App を引き継ぐ。鍵が置き場に無ければ `--key` が要る |
| 無い | ある | 止まる。どの App の鍵か分からないので、`--app-id` を求める |
| 無い | 無い | ブラウザで App を作る ([0016](0016-app-manifest-flow.md)) |

App を作ったときは、秘密鍵を置いた直後に、同じ `KeySaver` の中で `machine.json` を書く。App ID はこのときにしか分からず、
保存の前に止まると、鍵がどの App のものかを失うため。順序は鍵が先 (二度と取れないものを先に置く)。

5 の段は足すだけで、消すことと作り直すことはしない (それはエージェントのリコンサイル — #11)。

### マシン側の設定は `/var/pochi/machine.json`

```json
{
  "version": 1,
  "id": "mac-mini-1",
  "org": "mylab",
  "app": { "id": 123456, "slug": "pochi-mylab-mac-mini-1" },
  "config_repo": { "owner": "mylab", "repo": "pochi-config-mac-mini-1", "branch": "main" }
}
```

- **秘密は入れない。** 秘密鍵は従来どおり `/var/pochi/secrets/app-private-key.pem` ([0015](0015-app-key-storage-and-token-source.md))
- **インストール ID は保存しない。** 起動のたびに App の JWT で `GET /orgs/{org}/installation` を引く (`ghauth.OrgInstallationID`)。
  App を入れ直すと ID が変わり、保存した値は黙って古くなる。引くのは 1 回の API 呼び出しで済む
- 読み書きは `internal/machine` (`Load`・`Save`・`Validate`)。知らないキー・知らない版は、黙って読み飛ばさずに誤りにする
- 取り込んだ `pochi.yaml` の `id` と `github.app_id` が、このマシンのものと合っているかを `Machine.CheckConfig` で確かめる
  ([0021](0021-config-sync-and-last-known-good.md) が持ち越していた、別のマシンの設定リポジトリを誤って指したときの検知)
- `machine.json` があるときは、それが正本。フラグ (`--id`・`--org`・`--app-id`・`--config-repo`・`--config-branch`) が食い違えば、
  作り直さずに止まる。フラグを省けば保存済みの値を使う
- JSON にしたのは、機械が読み書きするファイルで、人が PR で直すものではないから (`pochi.yaml` が YAML なのは人が直すため —
  [0019](0019-yaml-subset-and-config-template.md))。標準ライブラリで往復できる
- `/var/pochi` は `_pochi` の所有 (700) なので、**`machine.json` は `_pochi` が置き換えられる**。root として動く部分は、
  このファイルの値を、特権の要る操作 (plist の中身・`chown` の対象・実行するコマンド) の材料にしない

設定リポジトリの名前の既定は `pochi-config-<マシン ID>`、ブランチは `main`、owner は organization
([0011](0011-independent-machines.md) の「1 台に 1 つ」)。

### root で通して動かし、`_pochi` の段は自分自身を起こし直す

`sudo pochi init` は root として始まり、3〜5 の段だけ、**同じ引数の `pochi init` を `_pochi` として子プロセスで起こす**
(`syscall.Credential` で uid・gid を決める。補助グループは持たせない)。実行しているユーザーが `_pochi` なら、`pochi init` は 3〜5 の段だけを行う。

- pochi は `sudo` を呼ばない ([0017](0017-launchdaemon-service-layout.md))。root から uid を下げるのに `sudo -u` は要らない
- 子プロセスの環境変数と作業ディレクトリは、LaunchDaemon のエージェントに渡すもの (`Layout.AgentJob`) にそろえる。
  管理者のシェルの環境 (`HOME`・`PATH`・プロキシなど) を引き継がない
- 秘密鍵は所有者しか読めない ([0015](0015-app-key-storage-and-token-source.md))。root が保存した鍵は、`_pochi` の段の前に所有者を `_pochi` にする。
  鍵の置き場は `_pochi` が書けるので、この `chown` は、**対象が root の所有で、ほかに名前 (ハードリンク) を持たない通常のファイルであるときだけ**行う
- 6 の段は、ランナーのディレクトリを `chown -R` しない。`_pochi` が自分で作った木で、所有者はそろっている。
  `_pochi` が中身を置ける木を root として再帰的に `chown` すると、ハードリンクを通して無関係なファイルの所有者を変えられる

### 同じ Mac の init を重ねない

段ごとの「済んでいるか」の判定は、ほかの init が同時に動いていないことを前提にしている。重ねて動かすと、両方が終了コード 0 で終わり、
1 台分の設定に対してランナーが 2 台登録された (#122)。後の init が、先の init が 5 の段を終える前の一覧で足りない分を決めるため。
そこで、変える側の実行は、終わるまで flock の鍵を持つ。

| 誰が | 鍵 | 持つ間 |
|---|---|---|
| root (`sudo pochi init`) | `/var/run/pochi-init.lock` (`Layout.InitLockFile`) | 1〜6 の段のすべて。起こした `_pochi` の段を待つ間も持ち続ける |
| `_pochi` の段 (root が起こしたものも、`sudo -u _pochi pochi init` で直接呼んだものも) | `/var/pochi/home/init.lock` (`Layout.InitStageLockFile`) | 3〜5 の段 |

- **鍵は 2 つに分ける。** root は鍵を持ったまま同じコマンドを `_pochi` として起こすので、1 つの鍵では子が取れない。
  子に鍵のファイル記述子を引き継がせる案もあるが、引き継いだことを子が確かめる手立て (環境変数・記述子の番号) が要り、直接呼んだ段との区別も増える。
  2 つに分けても、root どうしは root の鍵で、`_pochi` の段どうし (root が起こしたものと直接呼んだもの) は段の鍵で重ならない
- **root の鍵は `/var/run` に置く。** 置き場 (`/var/pochi`) は 1 の段で作るので、初めての init ではまだ無い。2 の段 (App の作成) より前から要る。
  `/var/run` は root の持ち物で、起動のたびに空になる。鍵が意味を持つのは動いている間だけなので、それでよい。
  `/var/run` は daemon グループも書けるので、鍵のファイルは読み取りだけで開き、切り詰めず、シンボリックリンクをたどらず、
  通常のファイルでなければ止まる (触るのは flock だけで、中身を読み書きしない)
- **段の鍵は `_pochi` のホームに置く。** `_pochi` は `/var/run` に書けない。ホームは 1 の段で作ってあり、`_pochi` しか入れない
- **後から来た方は待たずに止まる** (終了コード 1、何も変えない)。先の init は、ブラウザでの操作や設定リポジトリを 15 分まで待つことがあり、
  後の方が黙って待つと、何を待っているのかが分からない。止まる表示で、先の init が終わってからやり直すよう (止まっているなら Ctrl-C で止めるよう) 案内する
- **鍵は flock なので、プロセスが終われば外れる。** 先の init が異常終了しても鍵は残らず、同じコマンドで続きから進む (ファイルが残っていても妨げない)
- **鍵を取ってから、マシン側の設定を読み直す。** 鍵を取る前に読んだ `machine.json` は、その間に終わった先の init が書いたかもしれない。
  古い内容のまま進むと、App を作り直そうとする
- **計画を見せるだけの実行 (`sudo` なし・`--dry-run`) は鍵を取らない。** 何も変えないので、先の init の邪魔をしない

あわせて、5 の段は **4 の段で設定を待った後に、ランナーの置き場を読み直してから**足りない分を決める。待っている間に、動いている
エージェント (やり直しの init のとき) のリコンサイルがランナーを補っていることがあり、待つ前の一覧で決めると余計に足す。
エージェントと init の 5 の段がまさに同時にランナーを足す競り合いは、この鍵では防がない (エージェントは鍵を見ない)。
足しすぎた分は、エージェントのリコンサイルが設定の数まで減らす。

### 設定リポジトリは人が作り、`pochi init` は確かめて待つ

GitHub App には、organization にリポジトリを作る権限 (`administration: write`) を持たせない。4 の段は、設定リポジトリを使い捨ての
ディレクトリへ 1 回取りに行き ([0021](0021-config-sync-and-last-known-good.md) の `configsync`)、取れなければ理由に合わせて次を表示し、
10 秒ごとに確かめ直す (`--timeout`。既定は 15 分。止めてもやり直せば続きから)。

- 読めない: リポジトリを作る URL (`https://github.com/new?owner=…&name=…&visibility=private`。template があれば
  `&template_owner=…&template_name=…` を付けたものも)、App のインストール先にリポジトリを足す画面、このマシンの `pochi.yaml` の雛形
- このマシンのものでない (template から作った直後は `id` と `github.app_id` が仮の値): 食い違う行 (`id`・`github.app_id`) だけの直し方。
  ほかの行は残すよう添え、雛形は表示しない。ランナーが空の列なら、ランナー 1 つの `runners` を添える。
  読めて検査も通った設定なので、雛形を貼らせるとランナーの `group`・`count`・`labels` が既定に戻ってしまう
  (App を作り直して App ID だけが変わったときに起きた。#223)
- 検査を通らない: 問題の一覧と雛形

雛形は `config.Config.Marshal` で作る (App ID とマシン ID が入った、ランナー 1 つの `pochi.yaml`)。`Parse`・`Validate` を通り、
往復で変わらないことをテストで確かめている。

**template のリポジトリ (`pochi-config-template`) は、まだ無い。** 無くても進められるよう、template から作る道 (A) と、
空のリポジトリに雛形を置く道 (B) を並べて表示する。template の owner と名前は `--template <owner>/<repo>` で差し替えられ、空にすると B だけを表示する。

### マシン ID の重なりは、App を作ったあとで確かめる

organization のランナーの一覧 (`GET /orgs/{org}/actions/runners`) は、認証なしでは読めない。`pochi init` が持てる資格情報は App の
インストールトークンだけなので、確かめられるのは 2 の段のあとになる。`<マシン ID>-<連番>` の形のランナーが organization にあり、
このマシンの置き場に無ければ、止まって後始末 (App と `machine.json` と鍵を消して `--id` を変える) を案内する。
このマシンの以前の登録の残りだと分かっているときは、`--allow-existing-runners` で進める。

App の名前 (`pochi-<org>-<マシン ID>`) は GitHub 全体で一意なので、同じ organization で同じマシン ID を使うと、多くの場合は
App の作成の段で先に失敗する。ランナー名の確認は、`--app-name` で名前を変えた場合と、App を使い回した場合の網。

### sudoers: 置き場・文面・前提

エージェントは `_pochi` として動き、リコンサイルで増減したランナーの LaunchDaemon を登録・解除するには root が要る。
その経路を sudoers にすること自体の採否は ADR-0024 (#11)。ここで決めるのは置き方。

- 置き場は `/etc/sudoers.d/pochi` (root:wheel・0440)。名前に `.` を含めない (sudo は `.` を含む名前の drop-in を読まない)
- 文面は 1 行 (ほかはコメント):

  ```text
  _pochi ALL = (root) NOPASSWD: <pochi の絶対パス> ^service (install|uninstall) runner/[a-z0-9]([a-z0-9-]{0,22}[a-z0-9])?-[1-9][0-9]{0,2}$
  ```

- エージェントが打つ形は `sudo -n <pochi の絶対パス> service install runner/<名前>` と `… service uninstall runner/<名前>` だけ
- 引数は正規表現で縛る。sudoers のワイルドカード `*` は空白もまたぐので、`runner/*` と書くと `--dir` などを足せてしまう。
  引数の正規表現は sudo 1.9.10 以降の機能なので、置く前に `sudo -V` で版を確かめ、古ければ置かない
- **ランナー名の正規表現は、`internal/reconcile` の `RunnerNamePattern` と一致させること。** `internal/service` は
  `internal/reconcile` を import しない (層が逆になる) ので、同じ式を `service.managedRunnerName` に持つ。片方を変えたら、もう片方も変える
- `SETENV`・`env_keep` を足さない。`NOPASSWD: ALL` のような広い規則にしない
- 置く前に、文面を一時ファイル (`/etc/sudoers.d/pochi.tmp`。`.` を含むので sudo は読まない) に書き、`visudo -cf` を通ったものだけを rename で置く。
  壊れた sudoers を置くと、そのマシンで sudo が使えなくなる
- **許すバイナリを `_pochi` が書き換えられないこと**を確かめる: バイナリと、根までのすべてのディレクトリが root の所有で、
  group と other が書けず、シンボリックリンクでない。満たさなければ sudoers を置かず、警告を出して先へ進む
  (初期設定は終わるが、エージェントは LaunchDaemon を増減できない)。Homebrew の `/opt/homebrew/bin` は管理者の所有なので、ここで弾かれる。
  `/usr/local/bin` に root の所有で置く
- 置くのは `pochi init` と `sudo pochi service install agent`、消すのは `sudo pochi service uninstall agent`。同じ内容が置かれていれば何もしない

sudoers が通したあとも、root として動く `pochi service` が自分で確かめる (二段目)。`SUDO_USER` が `_pochi` のときは:

- サブコマンドは `install`・`uninstall` だけ、対象は `runner/<名前>` 1 つだけ、名前は上の正規表現に合うものだけ
- `--bin`・`--dir` などのフラグを受け付けない。ランナーのディレクトリは名前から決まる既定の場所だけ
- `_pochi` ユーザーと置き場の用意 (`PlanSetup`)・再帰的な `chown`/`chmod` (`SecureSteps`) を行わない。行うのは plist の書き込みと、ランナー名から決まるログファイルの用意 (root の所有の置き場の中。[0017](0017-launchdaemon-service-layout.md)) と、`launchctl` だけ
- plist の中身は、ランナー名と `Layout` の定数だけから組み立てる。`_pochi` が書けるファイル (印・`machine.json`・`.runner`) の値を使わない

`SUDO_USER` は sudo 自身が設定し、呼び出した側は偽れない (sudo を通さずに root で動かせる人は、もともと何でもできる)。
入口を別のサブコマンドやフラグに分ける案もあったが、人が打つ `sudo pochi service install runner/<名前>` と同じ形のまま、
誰が sudo したかで絞るほうが、エージェントの打つコマンドと sudoers の規則が 1 つで済む。

## 検討した案

- **(a) GitHub App に `administration: write` を持たせ、`pochi init` が設定リポジトリを作る**: 不採用。マシンに置いた鍵が、
  organization のすべてのリポジトリの設定変更と削除までできるようになる ([0005](0005-security-baseline.md) の最小権限に反する)。
  要るのは最初の 1 回だけなのに、権限は残り続ける
- **(b) 人がブラウザで作り、`pochi init` は確かめて待つ**: 採用。App を作る段ですでにブラウザを使っており、手間は 1 画面増えるだけ
- **(c) 管理者の `gh` や PAT を借りて作る**: 不採用。`gh` への依存と、管理者の広いトークンを root のプロセスが扱うことになる
  (当時の判断。`gh` は [0038](0038-init-prepares-config-repo-with-admin-gh.md) で採った。init の間だけメモリに持ち、使えなければこの流れに戻る)
- **雛形の一式をバイナリに埋め込み、`pochi init` が push する**: 不採用。push には `contents: write` が要る (いまの App は read だけ)。
  `pochi.yaml` 1 枚は `Marshal` で出せるので、埋め込まなくても B の道で始められる。README と CI は `templates/config/` を案内する
- **マシン側の設定を、秘密鍵と同じ `secrets/` に置く・plist の引数や環境変数に持たせる**: 秘密ではないものを秘密の置き場に混ぜない。
  plist に持たせると、変えるたびに LaunchDaemon の入れ直し (root) が要る
- **`pochi init` を管理者として動かし、要るところだけ `sudo` を呼ぶ**: pochi が `sudo` を呼ばない方針 ([0017](0017-launchdaemon-service-layout.md)) を崩す。
  パスワードを求める場所がコマンドの途中に散る
- **sudoers の代わりに、root の小さな常駐プロセスや、WatchPaths を持つ root の LaunchDaemon に頼む**: 採否は ADR-0024 (#11)
- **重なった init の後の方を、鍵が空くまで待たせる** (#122): 不採用。先の init はブラウザや設定リポジトリを長く待つことがあり、
  後の方は理由の分からないまま止まって見える。待たずに止まり、やり直せば済んだ段を飛ばすので、失うものは無い
- **鍵の代わりに、ランナーの登録の直前に organization の一覧を取り直すだけにする**: 不採用。App の作成 (2 の段) の重なりは防げず、
  取り直しから登録までの間 (配布物の取得に数分かかる) にも重なる

## 実機で確かめたこと

#66 の実機確認 (v0.2.1 の配布物・Apple シリコンの Mac・本番の organization) で `sudo pochi init --org <org>` を最後まで通し、次を確かめた。

- `syscall.Credential` で `_pochi` に切り替えた子プロセスが、`/usr/local/bin/pochi` を実行でき、`/var/pochi` を読み書きできる (`_pochi` の段が通った)
- `user.Lookup("_pochi")` が、dscl で作った隠しユーザーを引ける
- 置いた `/etc/sudoers.d/pochi` には `service` と `runner-user` の 2 行があり、ランナー名の正規表現は `RunnerNamePattern` と同じ形になっている。
  その正規表現は、実際の `sudo -n … service install runner/<名前>` に合い、余計な引数 (`--dir /tmp`) を付けたものに合わない
- 5 の段で止まった init (#94) を、直した版で同じコマンドからやり直すと、最後まで進む

## まだ確かめていないこと

実機では、次をまだ確かめていない。

- root で起こした `open` が、ログインしている管理者のブラウザを開けること (開けなくても URL は表示される)
- macOS で、`_pochi` が他人の所有のファイルへハードリンクを張れるか (張れない設定でも、再帰的な `chown` を避ける決定は変えない)

## 影響

- 初期設定は `sudo pochi init --org <org>` の 1 つになる。手での 4 つのコマンド ([0020](0020-runner-install-and-registration.md)) も残る
  → 利用者の手順は `sudo pochi setup` ([0039](0039-setup-as-single-entry.md)) にまとめた。init はその段の 1 つ
- `pochi` のバイナリは `/usr/local/bin` に root の所有で置く。Homebrew で入れたものは、sudoers が置かれない (警告が出る)。
  → 置き方は `sudo ./pochi install` に決めた ([0028](0028-distribution-and-uninstall.md))
- `pochi agent` は、起動時に `machine.Load` でマシン側の設定を読み、`machineTokens` でトークンの取得元を作って、
  設定の同期 (`configsync`) と API の補完 (`jobinfo`) へ渡す。配線は別の PR
  → [0026](0026-agent-wiring.md)。トークンの取得元は起動時ではなく、最初に要るときに作る (鍵が無くても起動する)
- `/var/pochi/hooks` に hook スクリプト、各ランナーの `.env` に job hooks の指定が入る ([0018](0018-job-hook-inbox.md))。
  受け口は `/var/pochi/hooks/inbox` で、ランナーを消すと、そのランナーの受け口のファイルも消す
- マシン ID を変えるには、App・`machine.json`・鍵を消して `pochi init` からやり直す。ID だけを書き換える道は用意しない
  (ランナー名・App の名前・設定リポジトリの名前に入っている)
- アンインストール (`pochi init` の逆) は `sudo pochi uninstall` ([0028](0028-distribution-and-uninstall.md))。`sudo pochi service uninstall agent` も sudoers を消す

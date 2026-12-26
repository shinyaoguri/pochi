# 実機確認の手順

監視側 (M1〜M3) のテストは、一時ディレクトリ・記録するだけの Commander・httptest の GitHub で行っている。
各 ADR の「まだ確かめていないこと」は、実際の Mac と organization でしか確かめられない。
この文書は、それらを導入の流れの順に並べたもの。結果は記録用の Issue (#66) に書き、食い違いがあれば ADR を直す。

実装が済み、実機での確認だけが残った Issue は、残りの項目をここへ移して閉じる。直すところが見つかったら、新しい Issue にする。

各項目の `[0025]` などは、その項目を挙げた ADR。確かめたら、ADR の「まだ確かめていないこと」から外す。

## 用意するもの

- ランナーにする Mac (以下「実機」)。管理者アカウントでログインできること。**本番のランナーが無い Mac** を使う
- 試験用の organization (本番の organization とランナー名が重ならないもの)。その管理者であること
- その organization の中の、試験用のリポジトリ 1 つ。ワークフローを置いてジョブを流すのに使う
- 研究室などほかの人も使う organization を試験に使うときは、**試験用のリポジトリだけに絞った runner group** を作り、
  設定リポジトリの `pochi.yaml` の `group:` に指定する。既定の `Default` のままだと、ほかのリポジトリのジョブが実機に来る
- 新しい Mac が無くても、道具を揃える段・置き場と sudoers・ログ・設定の抜けの検査・メニューバーの起動・取り除きは、
  GitHub の使い捨ての macOS (`macos-26`) で確かめられる。先に `/usr/local/bin` を root の所有・0755 にする (初めは root の所有でなく、sudoers を置けない)。
  organization の要る段 (App の作成から先) と、再ログイン・再起動は確かめられない
- 実機で pochi をビルドできること (Go と Xcode Command Line Tools)。または別の Mac でビルドしたバイナリ ([install.md](install.md))

記録には、各段のコマンドの出力の要点と、期待と違ったところを残す。秘密鍵・トークン・`machine.json` の中身は貼らない。

## 1. セットアップする

```bash
go build -o pochi ./cmd/pochi
```

```bash
sudo ./pochi setup --org <試験用の org>
```

置く (1/4)・標準環境を揃える (2/4)・初期設定 (3/4)・確かめる (4/4) の段を続けて行う。1・4 の段はこの節、2 の段は「標準環境を揃える段」、3 の段は次の節に分けて並べる。

- [ ] `ls -l /usr/local/bin/pochi` が `root wheel` で `-rwxr-xr-x`。`/usr/local/bin` が無かった Mac では、作られたディレクトリも `root wheel` で 755 `[0028]`
- [ ] 初回と再実行の 4/4 の冒頭で環境診断が 1 回だけ出る。警告・未確認だけなら続行し、完了時にも件数が表示される。`--dry-run` では検査の計画だけが出る `[0032]`
- [ ] 環境診断に続いてランナーごとに `_pochirunner` として環境を確かめ (作業領域・キャッシュ・`_work`・`_work/_tool` への書き込み・Git・道具の起動が ✓)、
  そのあと `_pochi` として動き、4 つの項目 (エージェント・設定の同期・ランナーの台数・GitHub への接続) が ✓ になる。
  登録したばかりのランナーが、既定の 5 分の中で online になる `[0039]`
- [ ] もう一度 `sudo pochi setup` (`--org` なし) を実行すると、置く段は「変更はありません」、設定リポジトリに新しいコミットが入らず、
  エージェントとランナーが起こし直されず (`ps -o lstart -p <pid>` が変わらない)、4/4 の段が ✓ で終わる `[0039]`
- [ ] エージェントを止めた状態 (`sudo launchctl bootout system/io.github.shinyaoguri.pochi.agent`) で `sudo pochi setup --verify-timeout 30s` を実行すると、
  初期設定の段がエージェントを入れ直し、4/4 の段が ✓ で終わる。止めたまま確かめる段だけ (`sudo -u _pochi pochi setup --verify-timeout 30s`) を実行すると、
  × の項目と再開の方法を表示して終了コード 1 で終わる `[0039]`
- [ ] (リリースが出ていれば) [install.md](install.md) の「配布物を取る」のとおりに取った `pochi` が、Gatekeeper に止められずに動き、`pochi --version` がその版を出す `[0031]`
- [ ] (`setup.sh` を添付したリリースが出ていれば) pochi の入っていない Mac で、[install.md](install.md) の「1 行で導入する」の 1 行から、
  上と同じく 4/4 の段が ✓ で終わる。終わったあと `ls "${TMPDIR:-/tmp}" | grep pochi-setup` が何も出さない `[0039]`
- [ ] (2 台目の Mac があれば) 1 台目に何も手を加えずに、2 台目で同じ `sudo ./pochi setup --org <試験用の org>` が 4/4 の段の ✓ まで進む。
  2 台目は別の App と設定リポジトリを持ち、1 台目のランナー・App・設定リポジトリ・`pochi.yaml` は変わらない (#8)

### 標準環境を揃える段

**Command Line Tools も Homebrew も入っていない Mac** で確かめる (pochi は別の Mac でビルドして持ち込むか、配布物を使う)。
GUI に管理者としてログインし、その画面のターミナルから `sudo ./pochi setup --org <試験用の org>` を打つ。

- [ ] 打つ前に `sudo ./pochi setup --org <試験用の org> --dry-run` が、Command Line Tools・Homebrew・gh・git-lfs・GNU tar・jq を「行うこと」に並べ、何も変えない `[0044]`
- [ ] 2/4 の段が Apple のインストール画面を出し、入り終わるまで待って先へ進む (画面を出してから入り終わるまでの長さを記録する) `[0044]`
- [ ] 画面でキャンセルすると、要る操作と「同じコマンドで続きから」を表示して終了コード 1 で止まり、初期設定の段に進まない。やり直すと画面がもう一度出る `[0044]`
- [ ] 打った管理者が GUI にログインしていないとき (SSH だけ・別の人が GUI にいる) は、画面を出さずに、GUI から打つよう表示して止まる。
  その管理者が GUI にもいれば、SSH から打っても、その人の画面にインストール画面を出して待つ `[0044]`
- [ ] Homebrew が公式の pkg で入り、`ls -ld /opt/homebrew` の持ち主が `sudo` した管理者になる (`/var/tmp/.homebrew_pkg_user.plist` で持ち主を決めている)。
  入れたあと、その plist が残っていない `[0044]`
- [ ] gh・git-lfs・GNU tar・jq が `brew install` で入り、`brew list --versions` に出る。Homebrew 自身 (`brew --version`) は入れる前と同じ版のまま `[0044]`
- [ ] 2 回目の `sudo pochi setup` では、2/4 の段が「揃っています」で終わり、`brew` を呼ばない (`brew list --versions` が変わらない) `[0044]`
- [ ] 新しく入れる formula の依存に古いものがあるとき、Homebrew がその依存を上げたか (`brew list --versions` の前後を比べる)。上げたなら ADR に限界として書く `[0044]`
- [ ] `sudo pochi setup --tools ffmpeg` で FFmpeg が入り、`/var/pochi/machine.json` の `tools` に残る。次の `sudo pochi setup` は `--tools` なしでも FFmpeg を確かめる。
  `--tools tex` は TeX を入れず、入れ方を表示して止まる `[0044]`
- [ ] `sudo pochi setup` を 2 つのターミナルで同時に打つと、後の方が「ほかの pochi setup が動いています」で何も変えずに止まる `[0044]`

## 2. 初期設定の段

1 のコマンドの 3/4 の段 (`/usr/local/bin/pochi init --org <試験用の org>`) で確かめる。

- [ ] `_pochi` と `_pochirunner` のユーザーが作られる: `dscl . -read /Users/_pochi UniqueID PrimaryGroupID NFSHomeDirectory UserShell IsHidden`
  (`_pochirunner` も同じ。ホームは `/var/pochi/runner-home`) `[0017]`・`[0036]`
- [ ] `_pochi` が `_pochirunner` のグループに入っている: `dscl . -read /Groups/_pochirunner GroupMembership` と `id _pochi` `[0036]`
- [ ] `/etc/sudoers.d/pochi` が 1 の段で置かれる (`sudo cat /etc/sudoers.d/pochi`)。`service` の規則と `runner-user` の規則の 2 行がある `[0025]`・`[0036]`
- [ ] root で起こした `open` が、ログインしている管理者のブラウザで GitHub の App 作成画面を開く (開かなくても URL が表示される) `[0025]`
- [ ] App の作成とインストールを終えると先へ進む。`_pochi` に切り替えた段が `/usr/local/bin/pochi` を実行でき、`/var/pochi` を読み書きできる
  (`syscall.Credential` での切り替えと、`user.Lookup("_pochi")` が隠しユーザーを引けること) `[0025]`
- [ ] 管理者が `gh` にログインしていれば、App の作成画面より前に、設定リポジトリが private で template から作られる。
  root から管理者の uid に下げた gh が、ログインキーチェーンのトークンを読めること (読めなければ「設定リポジトリは用意しません」と理由が出る) `[0038]`
- [ ] App のインストール画面で、設定リポジトリを選べる。App の作成後、`pochi.yaml` がこのマシンの値 (マシン ID・App ID・ランナー 1 つ) で書かれ、
  `pochi init` のコミットが 1 つ入る。"Only select repositories" で設定リポジトリを選ばずにインストールしても、インストール先に入る `[0038]`
- [ ] **設定リポジトリの無い organization** で、手でファイルを補わずに 4/4 の段まで進む。template から作られた設定リポジトリに、README と検査の CI も入っている
  (v0.3.0 では空のまま残り、手で補った。template を作り直したあとの通しはまだ) `[0038]`・`[0039]`
- [ ] App の既定の名前 `pochi-<org>-<マシン ID>` が 34 文字を超える組み合わせでは、ブラウザを開く前に止まる。`--id` か `--app-name` で短くすると先へ進む `[0016]`
- [ ] 設定リポジトリが空 (コミットが 1 つも無い) で残っている状態で同じコマンドをやり直すと、`pochi.yaml` が最初のコミットとして書かれ、
  README と検査の CI が入っていないことが表示される `[0038]`
- [ ] 同じコマンドをやり直しても、設定リポジトリに新しいコミットが入らない `[0038]`
- [ ] `gh auth logout` した状態 (か、`--template ""`・既にあるリポジトリを `--config-repo` で指す場合) でも、作り方が表示され、作ると先へ進む
- [ ] ランナーが 1 つ登録される。`_pochi` の段から `sudo -n -u _pochirunner /usr/local/bin/pochi runner-user add` に切り替え、
  `_pochirunner` の環境 (ログインシェルが `/usr/bin/false`・`HOME` がそのランナーの作業領域 `/var/pochi/jobs/<マシン ID>-1/home`) で `config.sh` が登録を終える `[0020]`・`[0036]`・`[0040]`
- [ ] organization の Settings > Actions > Runners で、`<マシン ID>-1` がオンラインになる `[0020]`
- [ ] ランナーを登録する前に、`pochi.yaml` の group ごとに範囲・公開リポジトリの許可・ワークフローの制限・画面の URL と、
  同じ Mac のランナーが `_pochirunner` を共有することが表示される。URL がその group の設定の画面を開く。リポジトリの名前は出ない `[0050]`
- [ ] 試験用の group で "Allow public repositories" をオンにしてから `sudo pochi setup` を打つと、「警告:」が出て、登録はそのまま進む (確かめたら戻す) `[0050]`

## 3. 置き場とログ

`/var/pochi` は 751 で、管理者でも一覧できない。`*` を打った人のシェルが展開すると `no matches found` になるので、`sudo sh -c` で root に展開させる。

```bash
sudo sh -c 'ls -ld /var/pochi /var/pochi/* /var/pochi/jobs/* /var/pochi/jobs/*/* /var/pochi/jobs/*/home/* /var/pochi/runners/* /var/pochi/hooks/inbox /Library/Logs/pochi; ls -l /Library/Logs/pochi /var/pochi/runners/*/.pochi-runner.json'
```

- [ ] 置き場の所有者と mode が [ADR-0036](../decisions/0036-separate-runner-user.md) の表のとおり: `/var/pochi` は `_pochi:_pochirunner` で 751、`home`・`secrets`・`config` は `_pochi:_pochi` で 700 (`config` のグループは #98 が直るまで `_pochirunner` になる)、
  `runner-home` は `_pochirunner` で 700、`jobs` と各ランナーの作業領域 (`<名前>`・`home`・`home/Documents`・`home/Library`・`tmp`) は `_pochirunner` で 700 (#105・[ADR-0040](../decisions/0040-per-runner-job-area.md))、`runners` と各ランナーは `_pochirunner:_pochirunner` で 750 (印 `.pochi-runner.json` は 640)、
  `hooks` は `_pochi` で 755、`hooks/inbox` は `_pochi:_pochirunner` で 770 `[0036]`・`[0040]`
- [ ] `/Library/Logs/pochi` が `root wheel` で 755、中のログファイルがエージェントは `_pochi`・ランナーは `_pochirunner` の所有で 644 `[0017]`・#54
- [ ] ログファイルに追記されている (`tail /Library/Logs/pochi/agent.log`) `[0017]`
- [ ] ログファイルを消して `sudo launchctl kickstart -k system/io.github.shinyaoguri.pochi.agent` すると、ファイルは作られず、
  `pochi service status` が `agent waiting 前回の終了: 78: EX_CONFIG` になり、その下に「ログファイル … が無い」と `sudo pochi service install agent` の注意が出る
  (launchd は `UserName` で開くので、root の所有の置き場に作り直せない。#66 で確かめた)。`pochi doctor` の「LaunchDaemon のログファイル」が警告になる。
  **そのあと `sudo pochi service install agent` で、ログファイルが `_pochi` の所有で作り直され、エージェントが `running` に戻る** `[0017]`・#97

### 設定の抜けの検査

```bash
sudo pochi doctor
```

```bash
sudo -u _pochi /usr/local/bin/pochi doctor
```

- [ ] root では、fork からの PR の承認設定と runner group の利用範囲が「調べられない」になる。表示された organization の URL が、その設定の画面を開く `[0032]`・`[0050]`
- [ ] `_pochi` では、runner group の利用範囲が調べられ、代わりに sudo の項目が「調べられない」になる。環境診断は以下の手順で権限による違いも確かめる `[0032]`・`[0050]`
- [ ] 本体スリープと停電後の自動起動が `pmset -g custom` の AC Power の `sleep` と `autorestart` に合う。項目が無い場合は「調べられない」になる。画面消灯だけでは警告しない `[0032]`
- [ ] root と `_pochi` の両方で作業先の空きが `df -k /var/pochi/jobs /var/pochi/runners` の空きの少ない方に合う。権限で読めないときは未確認になる `[0032]`
- [ ] 管理下の複数枠や自己更新後のランナーに管理外の警告が出ない。別に用意した試験用ランナーを動かすと、識別できた件数だけを警告する。パスが読めなければ未確認になり、引数やパスは出ない `[0032]`
- [ ] Time Machine の除外設定とバックアップ中かどうかに合う。対象の作業先があってもバックアップが停止中なら警告が出ない。作業先の片方が読めず問題も確認できない場合は未確認になる `[0032]`
- [ ] Spotlight・Docker・仮想環境は起動だけで警告が出ない。約 4 秒の観測中の負荷をアクティビティモニタの表示と比較する。作業先の検索結果が無いときは Spotlight の警告が出ない `[0032]`
- [ ] macOS 更新の自動インストールの表示をシステム設定と照合する。管理ポリシーとの差やキーの欠落を記録する。警告が出ても設定は変更されない `[0032]`
- [ ] 導入済みの試験機で setup と root の doctor がジョブ用ユーザーでの GitHub 接続・作業先と起動権限を確認する。エージェントのユーザーではこの 2 件が未確認になる。応答ヘッダーやパスが診断結果に出ない `[0032]`
- [ ] 通信制限のある試験環境では失敗箇所と管理側の記録を照合する。作業先や起動の拒否があるときは、実際の操作に失敗した setup の必須検査で引き続き止まる `[0032]`
- [ ] 置き場の権限の項目が「問題なし」(`_pochi` が `_pochirunner` のグループに入っていることも見ている) `[0036]`
- [ ] システム設定でリモートログイン・画面共有・リモートマネジメントを 1 つずつオンにすると警告になり、戻すと消える `[0032]`
- [ ] ファイアウォールの「すべての受信接続をブロック」をオンにしても、有効と出る `[0032]`
- [ ] 何日か動かして自分で更新したランナーの `bin` が、`bin.<版>` へのリンクになっている
  (`sudo ls -l /var/pochi/runners/<マシン ID>-1`)。ランナーの版の項目が、その版で判断している `[0032]`
- [ ] `_pochi` の runner group の利用範囲が、エラーではなく group の範囲を表示する (write 権限のインストールトークンで runner group の read API が 200 を返す)。
  organization の画面で、ランナーの group の Repository access と "Allow public repositories" を変えると、次の結果が変わる:
  公開リポジトリを許す → 警告、選んだリポジトリを 0 件にする → 警告、選んだリポジトリだけ → 問題なし (件数が画面と合う。App のインストール先に無いリポジトリも数える) `[0050]`
- [ ] ランナーを GitHub の画面で別の group に移すと、`pochi.yaml` の `group` が `Default` のままでも、移した先の group で判断する `[0050]`
- [ ] (Free プランの organization があれば) `Default` が「すべてのリポジトリ」か「公開でないリポジトリすべて」として問題なしになる。
  (enterprise の organization があれば) 継承した group に「(enterprise から継承)」が付く `[0050]`

## 4. 状態の配信

```bash
pochi service status
```

```bash
curl -s http://127.0.0.1:27624/v1/state
```

- [ ] `pochi service status` で、エージェントとランナーが動いている
- [ ] `/v1/state` の `machine`・`sync` (`status` が `ok`・`revision` が設定リポジトリの先頭)・`runners` (`idle`)・負荷が入っている
- [ ] LaunchDaemon として `_pochi` で動くエージェントが、`/var/pochi/machine.json`・秘密鍵・`/var/pochi/config` を読み書きできる
  (上の `sync` が `ok` になれば足りる) `[0026]`
- [ ] 実際の GitHub で、App の JWT → インストール ID → インストールトークンの流れが通る (上と同じ) `[0026]`
- [ ] 起動から 15 秒ほどで `doctor` が `null` でなくなり、`warnings` が、3 の `_pochi` での `pochi doctor` の警告と一致する。
  説明やパスは、`/v1/state` にもエージェントのログにも出ていない `[0032]`

### ブラウザとメニューバー

[ブラウザとメニューバー](display-app.md) の手順で、LAN は無効のまま確かめる。

- [ ] この Mac の `http://127.0.0.1:27624/` が開く。状態、集計、負荷と版が出る。ブラウザを閉じても進行中のジョブが完了する
- [ ] `pochi menubar` で Dock に常駐せず、足あととランナー一覧が出る。エージェント停止時に古い状態が消え、復帰後に戻る
- [ ] 「ブラウザで開く」で既定ブラウザに表示し、「メニューバーを終了」後もランナーは動く
- [ ] `pochi menubar on` で今すぐと再ログイン後に表示。更新後の再実行で新しい版が 1 つだけ起動し、`off` で停止して次のログインで起動しない

### 別の端末からの閲覧

`sudo pochi lan on` を実行し、[lan-view.md](lan-view.md) のとおりに別の端末で開く。**確かめ終えたら `sudo pochi lan off`。リンクとトークンは記録に貼らない。**

- [ ] `.local` の名前のリンクで開け、キャラクターが動く。iPhone (Safari)・Mac 以外の端末でも試す `[0033]`
- [ ] ファイアウォールを有効にした Mac で開けるか。開けなければ、許可を足すと開けるか。`sudo ./pochi install` で更新したあとも開けるか `[0033]`
- [ ] `sudo pochi lan renew` で、見ている端末が 15 秒以内にトークンを入れる画面へ移る `[0033]`
- [ ] `sudo pochi lan off` のあと開けなくなり、ローカル表示は動き続ける `[0033]`

### 仲間の Mac との表示

pochi を入れた Mac が 2 台以上あるときに、[lan-view.md](lan-view.md#何台かを-1-つの画面に並べる) のとおりに仲間にして確かめる。

- [ ] `sudo pochi lan on --join -` のあと 1 分ほどで、どちらの Mac のリンクから開いても両方が同じ部屋に並ぶ。ファイアウォールを有効にした Mac でも、名乗りとつなぎ返しが通る `[0064]`
- [ ] どちらの Mac のローカル表示にも仲間が並び、仲間のジョブの中身 (リポジトリ・起こした人・ブランチ) は出ない `[0065]`
- [ ] 仲間に仕事が入ると部屋から帰って壁の板に名前と件数が出て、終わるとまた来る。同じ時刻に両方の画面を見て、同じ組が同じ遊びをしている `[0069]`・`[0071]`
- [ ] 1 台のエージェントを止めると「つながりません」と出て、起こし直すと戻る。その間も、ほかの Mac の表示は動き続ける `[0064]`
- [ ] DHCP でアドレスが変わったあとと、IPv6 のリンクローカルの接続元でも、つなぎ直せる `[0064]`
- [ ] iPhone (Safari)・Android のブラウザで、部屋と `?layout=classic` の一覧の両方が動く `[0064]`
- [ ] ジョブが CPU を使い切っている間と、性能の違う Mac で、表示しているブラウザの CPU をアクティビティモニタで記録する (手元の 1 台での値は ADR-0065 の表) `[0065]`

### 旧版の表示専用ユーザーからの移行

- [ ] 旧版から直接更新しても `display_user` を読み取れ、キオスクを自動終了しない。ログアウトしてから[撤去手順](display-app.md#旧版の表示専用ユーザーから移行する)を実施する
- [ ] `display-user off` を再実行できる。旧 LaunchAgent と管理下のアプリだけが消え、アカウント、ホーム、手動配置したアプリと新しいメニューは残る

### 負荷と作業先の空き

`curl -s http://127.0.0.1:27624/v1/state` の `host.swap`・`host.work` を、同じ時刻の次のコマンドと並べて記録する。値は Mac・メモリの量・ボリュームの構成ごとに残す。

```bash
vm_stat
sysctl vm.swapusage
df -k /var/pochi/jobs /var/pochi/runners
```

- [ ] `host.work.availBytes` が `df -k` の Available × 1024 と (書き込みの揺れを除いて) 一致し、`totalBytes` が 1024-blocks × 1024 と一致する `[0051]`
- [ ] `host.swap.usedBytes` が `vm.swapusage` の used と一致する。スワップを使っていない Mac では `swap` が 0 で入っている (無いのではない) `[0051]`
- [ ] スワップが実際に動く Mac で (メモリの小さい機種で、メモリを多く使うジョブを同時に流す)、`vm_stat` の Swapouts の 2 秒の増え × ページの大きさ (`vm_stat` の 1 行目) が
  `outBytesPerSec` × 2 とおおよそ合う。アクティビティモニタの「メモリプレッシャー」の色と、ローカル表示の「書き出し」が出ている時間を並べて記録する `[0051]`
- [ ] 5 の `pochi-check` を、`count` を 1・2・4 と変えて流し、ジョブの前後で「作業先の空き」の増減と、スワップの量・書き出しの速さを記録する (#247 の比較の材料) `[0051]`
- [ ] 作業先を別のボリュームに置いた構成 (外付けの APFS に `/var/pochi/runners` を置くなど) を試せるなら、空きの少ない方が載り、エージェントのログに「別々のボリュームにあります」が 1 回だけ出る `[0051]`
- [ ] 監視自体の負荷: エージェントの CPU 時間 (`ps -o time= -p <pid>`) を 10 分あけて 2 回測り、この版の前の版と比べて増えていない (statfs 2 回と sysctl 1 回が 2 秒ごとに増えただけ) `[0051]`

## 5. ジョブを流す

試験用のリポジトリに、次のワークフローを置いて手で起こす (`workflow_dispatch`)。

```yaml
name: pochi-check
on: workflow_dispatch
jobs:
  sleep:
    runs-on: [self-hosted, macOS]
    steps:
      - run: sleep 60
  fail:
    runs-on: [self-hosted, macOS]
    steps:
      - run: exit 1
```

```bash
curl -sN http://127.0.0.1:27624/v1/events
```

- [ ] ジョブが始まると、job hooks が `/var/pochi/hooks/inbox/<ランナー名>.jsonl` に追記され、`runners[].status` が `busy` になる `[0018]`
- [ ] ジョブ名と URL が API で補われる。started の hook から `runner_name` が API に映るまでの長さを測って記録する `[0022]`
- [ ] 終わると `recent[]` に `conclusion` (`success`・`failure`) が入る。completed の hook から API に `conclusion` が出るまでの長さを測って記録する `[0022]`・`[0023]`
- [ ] ランナーの一覧を、App の Self-hosted runners: write の権限で読める (busy / idle が反映される) `[0022]`
- [ ] LaunchDaemon のエージェントに補助グループ `_pochirunner` が付き、`_pochirunner` の持ち物の受け口と印を読める
  (上の `busy` と、`runners[]` にランナーが出れば足りる)。読めなければ ACL に替える `[0036]`
- [ ] 受け口のファイルが `_pochirunner:_pochirunner` で 660 になり、エージェントによる回転 (`.1` への rename) のあとも追記が続く `[0036]`

### 導入後の実ジョブ検査

[手順](../../templates/update-probe/README.md#導入後の実ジョブの確認) に沿って、管理者専用の非公開リポジトリから手動で実行する。

- [ ] 指定した 1 枠で `job.yml` が checkout・依存取得と照合・ビルド・テストを通し、`tested` で成功する
- [ ] 同じ枠の次の run で `probe.yml` が前の run の印を調べ、`clean` で成功する
- [ ] 期限内に両 run の開始・終了の記録、版と同期を確認し、管理側で `judge.mjs --job` が `ok` を返す

### 更新前後の検査

[手順](../../templates/update-probe/README.md#観測を集める) に沿って、次の版を公開する前に更新前の組を、更新したあとに更新後の組を流す。通常のジョブが混んでいるときと保守中は見送る。

- [ ] `collect.mjs run before` が 2 つの検査を起こして終わり、対象の Mac で `observe.sh` が 1 行を返し、`add before` が `ok` になる `[0330]`
- [ ] `observe.sh` の出力に、リポジトリ名・ランナー名・照合用のハッシュが無い `[0330]`
- [ ] 更新したあとの `run after`・`add after` も `ok` になり、`evidence.mjs` が `verified` の 4 項目を返す `[0330]` `[0070]`
- [ ] 検査時間 (`seconds`) と枠の占有時間 (`busy`) を記録する。未確認になったら、その理由と回数も記録する `[0330]`

### checkout と Git

試験用のリポジトリに次のワークフローを置いて起こす。ランナーが Git の実体を使えないと、`actions/checkout` は REST API でファイルだけを取り、
`.git` の無い作業ディレクトリになる (#103)。

```yaml
name: pochi-git
on: workflow_dispatch
jobs:
  git:
    runs-on: [self-hosted, macOS]
    steps:
      - uses: actions/checkout@v4
      - run: git --version; command -v git gh git-lfs gtar jq
      - run: git rev-parse --is-inside-work-tree
      - run: echo pochi >> README.md && git diff --stat && git checkout -- README.md
```

- [ ] checkout のログに「The repository will be downloaded using the GitHub REST API」が出ない `[0044]`
- [ ] `git rev-parse --is-inside-work-tree` が `true` を出す `[0044]`
- [ ] `git diff --stat` が README.md の 1 行の差分を出す `[0044]`
- [ ] `command -v` が gh・git-lfs・gtar・jq の場所を全部出す (どれもジョブの PATH の中) `[0044]`
- [ ] 登録の前の確認: Command Line Tools を外した状態 (`sudo mv /Library/Developer/CommandLineTools /Library/Developer/CommandLineTools.off`) で `pochi.yaml` のランナーを 1 つ増やすと、
  増やしたランナーは登録されず、エージェントのログ (`/Library/Logs/pochi/agent.log`) に「ジョブを受け取る前の確認に通らない」と Git の × が出る。
  `sudo pochi setup` は 4/4 の段の `_pochirunner` の確認で × を出して終了コード 1 で終わる。戻すと (`mv` を逆に) 次のリコンサイルで登録される `[0044]`

### ランナーごとの作業領域

`pochi.yaml` のランナーを 2 つにし、次のワークフローを 2 回続けて (同時に動くように) 起こす。

```yaml
name: pochi-job-area
on: workflow_dispatch
jobs:
  area:
    runs-on: [self-hosted, macOS]
    steps:
      - run: echo "$RUNNER_NAME $HOME $TMPDIR"; ls -A "$HOME"; ls "$HOME/.." ; echo "$RUNNER_NAME" > "$HOME/written-by"; sleep 30
```

- [ ] `HOME` が `/var/pochi/jobs/<ランナー名>/home`、`TMPDIR` が `/var/pochi/jobs/<ランナー名>/tmp` で、ランナーごとに違う `[0040]`
- [ ] 1 回目の `ls -A "$HOME"` に、別のランナーが書いた `written-by` が出ない。`ls "$HOME/.."` は `home` と `tmp` だけ `[0040]`
- [ ] 前の版から更新した Mac では、既にあるランナーが新しい `HOME`・`TMPDIR` で起動する (更新の前に無かった作業領域が、`sudo pochi setup` で作られている) `[0040]`
- [ ] Playwright など `TMPDIR` を使うはずの道具の一時ファイルが、`/tmp` や `/var/folders` ではなく `tmp` に入るか。入らない道具を記録する `[0040]`

### ジョブの前後の片付け

ランナーを 1 つにし (同じランナーで続けて動かすため)、次のワークフローを 2 回続けて起こす。2 回目の出力を記録する。

```yaml
name: pochi-job-cleanup
on: workflow_dispatch
jobs:
  cleanup:
    runs-on: [self-hosted, macOS]
    steps:
      - uses: actions/checkout@v4
      - run: |
          echo "$GITHUB_WORKSPACE"; ls -A "$HOME" "$TMPDIR" "$GITHUB_WORKSPACE/.." "$RUNNER_WORKSPACE/.."
          git config --global --get user.name || echo "git config なし"
          command -v left-by-previous || echo "コマンドなし"
          ls "$HOME/left-by-previous" "$TMPDIR/left-by-previous" "$GITHUB_WORKSPACE/left-by-previous" 2>&1
      - run: |
          git config --global user.name previous-job
          mkdir -p "$HOME/.local/bin" && printf '#!/bin/sh\necho hi\n' > "$HOME/.local/bin/left-by-previous" && chmod +x "$HOME/.local/bin/left-by-previous"
          for d in "$HOME" "$TMPDIR" "$GITHUB_WORKSPACE"; do echo x > "$d/left-by-previous"; done
          # 終了 hook のあとで書き足す、裏に残したプロセス
          (sleep 20; echo x > "$HOME/left-by-orphan") &
```

- [ ] 2 回目の 1 つ目のステップで、`git config` も `left-by-previous` のコマンドもファイルも見えない。`ls -A "$HOME"` は `Documents`・`Library` だけ、`$TMPDIR` は空 `[0040]`
- [ ] `GITHUB_WORKSPACE` の形 (`/var/pochi/...` か `/private/var/pochi/...` か) を記録する。どちらでも「Set up runner」が通る `[0040]`
- [ ] 1 回目のあと (2 回目を起こす前) に `sudo ls -A /var/pochi/jobs/<ランナー名>/home /var/pochi/runners/<ランナー名>/_work` を見て、
  `home` は `Documents`・`Library` (と、裏に残したプロセスが書いた `left-by-orphan` があるかもしれない)、`_work` は `_actions`・`_temp`・`_tool`・`_PipelineMapping` などのランナーのものだけ。
  2 回目の開始のあとは `left-by-orphan` も無い `[0040]`
- [ ] 「Complete runner」に何も出ていない (片付けがうまくいったときは出力しない)。終了 hook から次のジョブを受け取るまでの長さに、片付けがどれだけ足したかを記録する `[0040]`
- [ ] 片付けの所要時間: 2 回目を「Re-run jobs」の「Enable debug logging」で起こすと、「Set up runner」と「Complete runner」に `pochi job-clean started area=…`・`completed …` の debug の 1 行が出る
  (デバッグログの無い実行には出ない)。`work=` の値を、作業ツリーのファイルの数 (`find "$GITHUB_WORKSPACE" | wc -l`) と機種と一緒に記録する `[0040]`
- [ ] 性能の違う Mac では、[CONTRIBUTING.md](../../CONTRIBUTING.md#片付けの所要時間) のとおりにベンチマークも測る (Go の無い Mac へはテストバイナリを持っていく)。
  開始 hook が道具のキャッシュを数え直す時間 (`toolcache-ms/op`) が 1 秒 (目安) を超える Mac があれば、縮める案を Issue にする `[0040]`
- [ ] `fail` のジョブ (失敗) と、`sleep` のジョブを途中でキャンセルしたあとも、上と同じく片付いている `[0040]`
- [ ] 中断からの復旧: 1 回目の 2 つ目のステップに大きなファイル (`mkfile 2g "$GITHUB_WORKSPACE/big"` など) を足し、「Complete runner」の間に
  `sudo launchctl kill SIGKILL system/io.github.shinyaoguri.pochi.runner.<ランナー名>` でランナーを止める。起き直したあと、2 回目が「Set up runner」で片付けてからステップを始める `[0040]`
- [ ] 片付けられないとき: 1 つ目のジョブの最後に `chflags uchg "$HOME/locked"` を足す (先に `touch "$HOME/locked"`)。そのジョブの「Complete runner」に `::warning` が出て成功のまま終わり、
  次のジョブが「Set up runner」で `::error` を出して失敗し、ステップが走らない。表示された直し方 (`sudo chflags -R nouchg <パス>`) のあとジョブを再実行すると通る `[0040]`
- [ ] 更新した Mac で、`sudo pochi setup` のあと `/var/pochi/hooks/job-started.sh` に `POCHI_JOBHOOK_CLEANER='/usr/local/bin/pochi'` があり、ランナーを起こし直さなくても次のジョブから片付く `[0040]`

### 道具のキャッシュ

ランナーを 1 つにし、次のワークフローを 2 回続けて起こす。

```yaml
name: pochi-tool-cache
on: workflow_dispatch
jobs:
  tool-cache:
    runs-on: [self-hosted, macOS]
    steps:
      - uses: actions/setup-node@v7
        with: { node-version: 24 }
      - uses: actions/setup-go@v7
        with: { go-version: '1.27', cache: false }
      - uses: astral-sh/setup-uv@v10
      - run: |
          echo "$RUNNER_TOOL_CACHE"
          find "$RUNNER_TOOL_CACHE" -maxdepth 3 | sort
```

- [ ] 1 回目のあと `sudo -u _pochirunner find /var/pochi/runners/<ランナー名>/_work/_tool -maxdepth 3` で、どの道具も `<tool>/<version>/<arch>` と `<arch>.complete` の形 (setup-go・setup-uv も) `[0040]`
- [ ] 2 回目の setup-node・setup-go のログに「Found in cache」が出て、取り直していない `[0040]`
- [ ] 期限: `sudo -u _pochirunner touch -t <8 日前の日時> /var/pochi/runners/<ランナー名>/_work/_tool/node/<版>/arm64.complete` のあと 3 回目を起こすと、
  「Set up runner」のあとで node が消えていて、setup-node が取り直す。go は残る `[0040]`
- [ ] 入れかけ: 1 回目の setup-node の取得中にジョブをキャンセルし、印の無い `<arch>` が残っていたら、次のジョブの開始で消える `[0040]`
- [ ] 容量: 上限 (5 GiB) は定数なので、`mkfile` で大きなファイルを古い版の `<arch>` に足して (`sudo -u _pochirunner mkfile 5g .../_work/_tool/node/<古い版>/arm64/big`)、
  次のジョブの終了 hook のあとで、その版から消える `[0040]`
- [ ] 2 つのランナーで同時に流しても、片方の回収がもう片方の `_work/_tool` に触らない (両方の 2 回目で「Found in cache」) `[0040]`

### ジョブから届かないこと

`sleep` のジョブの代わりに次のステップを流す。`id` と `ls /var/pochi` のほかは**失敗する (拒否される) のが正しい**ので、`continue-on-error: true` を付け、出力を記録する。

```yaml
      - run: id
      - run: cat /var/pochi/secrets/app-private-key.pem
        continue-on-error: true
      - run: ls /var/pochi
      - run: ls /var/pochi/config
        continue-on-error: true
      - run: echo x >> /var/pochi/hooks/job-started.sh
        continue-on-error: true
      - run: sudo -n /usr/local/bin/pochi service install runner/x-1
        continue-on-error: true
      - run: sudo -n -l
        continue-on-error: true
```

- [ ] `id` が `_pochirunner` で、`_pochi` のグループを持たない `[0036]`
- [ ] 秘密鍵・設定を読めず、hook のスクリプトに書けない。`/var/pochi` は直下の名前だけが見える (actions/runner が親の一覧を求めるため。#94) `[0036]`
- [ ] `sudo` が何も通らない (パスワードを求めて失敗する) `[0036]`
- [ ] 実機で `sudo -u _pochi sudo -n -l -u _pochirunner /usr/local/bin/pochi runner-user add` が通り、
  `sudo -u _pochirunner sudo -n -l` は何も許していない `[0036]`

### 処理の集計

上のジョブを流したあとで読む ([stats.md](stats.md))。記録の生の行は `_pochi` だけが読める。

```bash
pochi stats --since 1h
```

```bash
sudo tail -n 20 /var/pochi/home/stats/stats.jsonl
```

- [ ] 終わったジョブの件数と結果 (成功・失敗) が出て、実行時間の出どころが「GitHub の記録」になる。稼働率と「同時に busy だった数」が出る `[0052]`
- [ ] hook と API の時刻差を測って記録する: 同じジョブの `start` の `at` と `api` の `s`、`end` の `at` と `api` の `e` の差 `[0052]`
- [ ] `/var/pochi/home/stats` が `_pochi` の 700、`stats.jsonl` が 600。記録にリポジトリ名・ブランチ・ジョブ名・起こした人が無い
  (`sudo grep -c <リポジトリ名> /var/pochi/home/stats/stats.jsonl` が 0) `[0052]`
- [ ] `sudo launchctl kickstart -k system/io.github.shinyaoguri.pochi.agent` で起こし直すと、止める前に `slots` の行が書かれ (SIGTERM での書き出し)、
  同じジョブの `start`・`end`・`api` の行は増えない `[0052]`
- [ ] Mac をスリープさせて 10 分ほどで戻すと、その間が `pochi stats --since 1h` の「計測できていません」に出て、稼働率の分母に入らない `[0052]`
- [ ] 監視の負荷: エージェントの CPU とメモリ (`ps -o %cpu,rss -p <エージェントの PID>`) が、集計の無い版と比べて目立って増えない。
  `time pochi stats --since 92d` が数秒で返る `[0052]`
- [ ] 「7. 再起動」の長いジョブの途中での再起動のあと、`pochi stats` の「終わった時刻が分からない」に 1 件出るか、API の終了時刻で終わったジョブに数えられる `[0052]`
- [ ] 数週間動かしたあとで、`stats.jsonl.1` ができていれば、どちらのファイルも 8 MiB 以下で、`pochi stats --since 92d` の「構成」に枠数が出る `[0052]`
- [ ] 10 分ごとに `slots` の行の直後に `load` の行が書かれ、`pochi stats --since 1h` に「負荷」の節と、同時に busy だった数ごとの行が出る。
  ジョブを 2 つ同時に流した時間があれば「2 台」の行が出る `[0052]`
- [ ] ジョブを流しながらアクティビティモニタを開いておき、`pochi stats` の CPU の平均とメモリの最大が、その間のアクティビティモニタの CPU 使用率 (ユーザ + システム) と
  「使用済みメモリ」÷ 物理メモリにおおむね合う。スワップを使う Mac では、スワップの書き出しと読み込みが、`vm_stat` の Swapouts と Swapins の増え (× ページの大きさ) とおおむね合う `[0052]`・`[0051]`
- [ ] 1 日分の `load` の行の大きさを測る (`sudo grep '"k":"load"' /var/pochi/home/stats/stats.jsonl | tail -n 144 | wc -c` が 60 KB 前後まで) `[0052]`
- [ ] 入れた直後 (計測が 6 時間未満) は、`pochi stats` の最後の「推奨 (参考)」が「保留」になり、理由に計測の短さと `pochi stats --since 7d` の案内が出る。
  どの判断でも、pochi は枠数を自動では変えないことと、`runners[].count` の変え方・戻し方が書かれる `[0062]`
- [ ] 7 日ほど動かしたあとで、`pochi stats --since 7d` の推奨の判断・枠数・理由が、`pochi stats --since 7d --json` の `advice` と合う。
  理由に出る数字 (全部の枠が busy だった割合・その間の CPU・スワップの書き出し・作業先の空き) が、上の「負荷」の節の同じ台数の行と合う `[0062]`
- [ ] 推奨が出た期間の GitHub の Actions Performance Metrics の待ち時間 (queue time) を並べて記録する。増枠が出た期間に待ちがあったか、維持・減枠の期間に待ちが少なかったか `[0062]`
- [ ] 推奨が増枠・減枠でも、エージェントは `pochi.yaml` もランナーの数も変えない `[0062]`
- [ ] 推奨に従って `count` を 1 つ変えると、変えた時刻をまたぐ期間の推奨は「保留」(枠数が変わった) になり、変えたあとの期間 (`--from`) では新しい枠数で推奨が出る。
  変える前と後の 7 日で、1 時間あたりの件数・実行時間の中央値と p90・待ち時間を並べ、推奨が当たっていたかを記録する (しきい値を合わせる材料にする) `[0062]`

## 6. 設定の変更とリコンサイル

設定リポジトリの `pochi.yaml` を PR で直してマージし、次の周期 (`sync.interval`) を待つ。

- [ ] `count` を 1 → 2 にすると、`<マシン ID>-2` が登録されて LaunchDaemon として動く (エージェントが `sudo -n /usr/local/bin/pochi service install runner/<名前>` を通せる) `[0024]`・`[0026]`
- [ ] `labels` を変えると、ランナーが作り直されて新しいラベルで登録される `[0024]`
- [ ] `count` を 2 → 1 にすると、1 つが登録を解除されて消える。ジョブを実行中のランナーは消さない (ジョブを流しながら減らす) `[0024]`
- [ ] `pochi.yaml` の `id` を別の値にすると、`sync.status` が `error` になり、直前の設定のままランナーが残る。直すと `ok` に戻る (#55)
- [ ] `group` を公開リポジトリを許す group に変えると、作り直されたランナーは範囲を表示せずに登録される。エージェントを起こし直すと
  (か、次の 1 日 1 回の検査で)、snapshot の `doctor.warnings` に `runner-group-access` が入る `[0050]`
- [ ] organization の設定で App をアンインストールすると `sync.status` が `error` になり、入れ直す (設定リポジトリも選ぶ) と、
  エージェントを起こし直さずに `ok` に戻る (#62)
- [ ] sudoers の規則が、決めた形だけを許す `[0024]`・`[0025]`。次の 1 つ目は 0 で、2 つ目と 3 つ目は 0 以外で終わる (`echo $?`)

  ```bash
  sudo -u _pochi /usr/bin/sudo -n -l /usr/local/bin/pochi service install runner/<マシン ID>-1
  ```

  ```bash
  sudo -u _pochi /usr/bin/sudo -n -l /usr/local/bin/pochi service install --dir /tmp runner/<マシン ID>-1
  ```

  ```bash
  sudo -u _pochi /usr/bin/sudo -n -l /usr/local/bin/pochi service install agent
  ```

- [ ] 設定リポジトリの `display/` (キャラクターパックかシーンパック) を PR で変えてマージすると、`/v1/state` の `sync.revision` が変わり、
  ローカル表示の絵が 1 分程度で変わる。マージから `sync.revision` が変わるまでと、そこから絵が変わるまでの時間を記録する `[0027]` (#19)

### 止めたランナーと起動していないランナー

「管理者が止めた」は launchd の無効の印で決まる (#145)。`<名前>` は `<マシン ID>-1` などに置き換える。

```bash
sudo -u _pochi /bin/launchctl print-disabled system | grep pochi
```

- [ ] `_pochi` で `print-disabled` を読め、0 で終わる (読めなければ `sync.status` が `error` になり、sudoers の規則か読み方を決め直す) `[0024]`
- [ ] 出力の値の形が `disabled` / `enabled` か `true` / `false` か (macOS の版も一緒に記録する) `[0024]`
- [ ] `sudo pochi service stop runner/<名前>` のあと、`pochi service status` が `stopped` になり、`print-disabled` でそのラベルが無効になる。
  次の周期を過ぎてもランナーは起こし直されず、`sync.status` は `ok` のまま `[0017]`・`[0024]`
- [ ] `sudo pochi service start runner/<名前>` で戻ったあと、`disable` を付けずに `sudo launchctl bootout system/io.github.shinyaoguri.pochi.runner.<名前>` すると、
  `pochi service status` が `not-started` になり、次の周期でエージェントが起こし直す (GitHub にランナーが二重に並ばない) `[0024]`

### 保守のための休止

ランナーが 2 台以上ある状態で行う。手順は [maintenance.md](maintenance.md)。長いジョブ (たとえば `sleep 300` だけのステップ) を 1 本流してから始める。

```bash
sudo pochi maintenance on
```

- [ ] organization に runner group `pochi-maintenance` (Selected repositories の 0 件・公開リポジトリ不可) ができ、この Mac のランナーが全部そこへ移る (App のトークンで、権限の誤りが出ない) `[0060]`
- [ ] 実行中のジョブが完走して success になる。待っている間に投入したジョブ (独自ラベルのものと、既定のラベルだけのもの) が `queued` のまま残る `[0060]`
- [ ] ジョブが終わってから 60〜90 秒で「保守してよい状態です」と出て、`pochi service status` のランナーが `stopped` になる。`pochi maintenance status` に戻す先の group が出る `[0060]`
- [ ] `pochi doctor` の「保守のための休止」が警告になり、ローカル表示の隅の印が 1 件増える。`sudo -u _pochi pochi doctor` の「runner group の利用範囲」は警告にならない `[0060]`
- [ ] 休止中に設定リポジトリの `count` を増やしても、ランナーが登録されない。`sudo pochi setup` が何も変えずに止まる。再開すると、増やした分が登録される `[0060]`
- [ ] **休止したまま再起動しても**、ランナーが動かず、待たせたジョブも割り当てられない `[0060]`
- [ ] `sudo pochi maintenance off` で、ランナーが元の group に戻って online になり、待たせたジョブが始まる。`/var/pochi/maintenance.json` が消える `[0060]`
- [ ] 待っている間に Ctrl-C で止めても受付は止まったままで、もう一度 `on` を実行すると続きから待つ `[0060]`
- [ ] pochi を入れた Mac が 2 台あれば、同時に `on` を実行して、どちらも同じ group に入り、片方を `off` にしてももう片方は休止したまま `[0060]`
- [ ] Free プランの organization があれば、group を作れない理由が出て、ランナーは受付を続ける。enterprise から継承した group のランナーがあれば、`off` で元の group に戻る `[0060]`

### ランナーの入れ直し

ランナーが 2 台以上ある状態で、**使う人に知らせてから**行う。手順は [update.md](update.md#ランナーの入れ直しが要る版)。
定義が変わった状態は、ランナーの plist に改行を 1 つ足して作る (launchd は読み直さないので、動いているランナーは変わらない)。

```bash
echo | sudo tee -a /Library/LaunchDaemons/io.github.shinyaoguri.pochi.runner.<名前>.plist
```

- [ ] `sudo pochi doctor` の「ランナーの入れ直し」が警告になり、そのランナーの名前が出る `[0314]`
- [ ] 全部のランナーに長いジョブ (`sleep 300` だけのステップ) を流し、さらにジョブを待たせた状態で `sudo pochi setup` を実行すると、半数だけが `pochi-maintenance` へ移る。
  残りは待たせたジョブを受け取り続ける `[0314]`
- [ ] ほかの枠がジョブを実行していても、移したランナーのジョブが終わってから 60〜90 秒で入れ直しが始まる (ジョブのプロセスを、ランナーごとに見分けている) `[0314]`
- [ ] 入れ直したランナーが online になって元の group に戻り、次の組が始まる。最後まで、どのジョブも success で終わる `[0314]`
- [ ] 終わると `/var/pochi/reload.json` が無く、doctor の警告が消え、ローカル表示の隅の印が減る `[0314]`
- [ ] 待っている間に Ctrl-C で止めると、移したランナーが元の group に戻り、残ったランナーの名前を出して終わる。ジョブは止まらない `[0314]`
- [ ] 待っている間に、別の端末から `sudo kill -9` で setup・init とその子の `runner-reload` を止めると、`reload.json` が残って doctor が警告し、`sudo pochi maintenance on` が断られる。
  `sudo pochi setup` が最初に元の group へ戻す `[0314]`
- [ ] Free プランの organization があれば、受付を止められない理由が出て、空いているランナーだけが入れ直される `[0314]`

## 7. 再起動

FileVault が有効な Mac では、再起動のあと誰かがロックを解くまで LaunchDaemon は動かない ([ADR-0032](../decisions/0032-doctor.md))。
ロック解除の画面でパスワードを入れると、そのままログインまで進んでしまう。FileVault が有効な Mac では、次の 1 回だけロックを先に解いて再起動する
`fdesetup authrestart` を使い、**ログイン画面のまま**待つ (FileVault が無効な Mac では、普通に再起動する)。

```bash
sudo fdesetup supportsauthrestart
```

```bash
sudo fdesetup authrestart
```

(1 つ目が `true` のときだけ使える。起動したら、別の端末で organization のランナーの一覧を開いて待つ)

オンラインに戻るまで、起動から 2〜3 分かかる。ネットワークが上がるまで同期は失敗し (`no such host`)、ランナーは前のセッションが
GitHub 側に残っている間 `Runner connect error: Error: Conflict. Retrying until reconnected.` を出してやり直す。戻ったら、ログインして時刻を突き合わせる。

```bash
pochi service status; ps -o lstart= -p "$(pochi service status | awk '$1=="agent"{print $4}')"; last -3 "$USER"; grep -E 'Listening for Jobs|Conflict' /Library/Logs/pochi/runner.<名前>.log | tail -n 3; curl -s http://127.0.0.1:27624/v1/state | grep -o '"sync":{[^}]*}'
```

(ランナーのログの時刻は UTC。エージェントの起動時刻と `Listening for Jobs` が、`last` の `console` のログインより前であればよい。
`sync` が `ok` になったことは、直前に同期に失敗していたときしかログに出ない (#100) ので、`checkedAt` で見る)

- [ ] 実機を再起動し、**誰もログインしないまま**、エージェントとランナーが動き出し、organization の一覧でオンラインに戻る `[0017]`
- [ ] 起動直後 (ネットワークがまだ上がっていない) の失敗のあと、30 秒おきの作り直しで `sync` が `ok` に戻る `[0026]`
- [ ] ジョブの途中の電源断の代わりに、長いジョブ (たとえば `sleep 1800` だけのステップ) を流している間に上と同じ手順で再起動する。
  起動したあとの `/v1/state` で、そのランナーが `busy` でなく、`recent[0].finishedAt` が OS の起動時刻 (`sysctl -n kern.boottime`) になる。
  続けて organization の Settings > Actions > Runners でそのランナーを削除すると (14 日止めて登録が消えた状態の代わり)、
  約 10 分で同じ名前で登録し直されてオンラインに戻り、エージェントのログに「ランナー <名前> を削除しました (missing)」が出る `[0023]`・`[0035]`・#146

## 8. 更新

```bash
sudo ./pochi setup
```

(中身の違うバイナリを作って置き直す。たとえば `go build -ldflags "-X main.version=0.0.1"`)

- [ ] 動いているエージェントが落ちずに、`kickstart -k` で新しいバイナリに移る (`pochi --version` と、`ps -o lstart -p <エージェントの pid>`) `[0028]`
- [ ] 「版 … のエージェントが動いていることを確かめました」と表示され、`curl -s http://127.0.0.1:27624/v1/state` の `agent` が置いた版と起こし直した時刻になる。
  `/usr/local/bin/pochi.previous` が置き換える前の版 (`/usr/local/bin/pochi.previous --version`) になる `[0028]`
- [ ] 起動できない版 (たとえば `agent` の起動直後に `os.Exit(1)` するように書き換えてビルドしたもの) を置くと、約 60 秒で直前の版に戻り、
  終了コード 1 で「直前の版に戻しました」と表示され、エージェントが戻した版で応答する。`/Library/Logs/pochi/install-pending` が残らない `[0028]`

### GitHub Releases からの更新

setup を持つ版が 2 つ以上リリースされてから行う (古い方を入れておき、新しい方へ上げる)。

```bash
sudo pochi setup --dry-run
```

```bash
sudo pochi setup
```

- [ ] `--dry-run` が、いまの版と最新の版を表示し、何も取得しない `[0039]`
- [ ] 最新の版の配布物と `SHA256SUMS` を取って照合し、その版の setup に引き継いで、4/4 の段が ✓ で終わる。`pochi --version` が最新の版になり、`/tmp` に `pochi-setup-` の一時ディレクトリが残らない `[0039]`
- [ ] もう一度 `sudo pochi setup` を実行すると「いまの版 … が最新です」と出て、取得せずに直す・確かめるとして終わる `[0039]`
- [ ] `sudo pochi setup --version <古い版>` が、何も変えずに止まる。`--allow-downgrade` を付けると、その版に戻る `[0039]`
- [ ] ランナーがジョブを実行している間の `sudo pochi setup` が、ジョブの実行中に入れてよいと名乗らない版 (0061 より前の版) へは、ランナーの名前を出して何も変えずに止まる `[0039]` `[0061]`
- [ ] ジョブの実行中に入れてよい版どうし (どちらも `pochi update compat` を持つ版) なら、ランナーがジョブを実行している間の `sudo pochi setup` が「ジョブの実行中でも止めずに入れられる版です」と出して引き継ぎ、
  実行中のジョブが success で終わる (定義の変わったランナーがあれば、下の「ランナーの入れ直し」のとおりに進む) `[0061]`
- [ ] ネットワークを切った状態で、「GitHub に届かないか、一時的に応答しません」と出て、何も変えずに止まる。`--version <いまの版>` なら、ネットワークが無くても取得の段を飛ばす `[0039]`

### 先行版での段階配信

次の版を先行版として出すときに、[手順](../../CONTRIBUTING.md#先行版を出す)に沿って行う。更新前後の検査と一緒に進める。

- [ ] 先行版を公開しても、`latest` の Mac の `pochi update status` が「いまの最新は」に前の版を出し、更新しない (6 時間ごとの照会のあとで見る) `[0333]`
- [ ] 公開した先行版の run が「公開した版を、もう変えられないこと」まで成功し、公式サイトは前の版を案内したまま `[0333]`
- [ ] 先行機の設定をその版に固定すると 1〜2 分で更新され、更新後の検査が `verified` になる `[0333]` `[0330]`
- [ ] 正式版に切り替えると、`SHA256SUMS` が変わらないまま、`latest` の Mac が 6 時間以内に更新する `[0333]`
- [ ] 設定の版を固定してから `applied` になるまでと、検査の結果が出るまでの時間を記録する `[0333]`
- [ ] (任意。v0.9.0 より後の版どうしで) `sudo pochi setup --version <前の版> --allow-downgrade` で戻すと、`pochi update status` が「この版では自動で更新しません」になり、上げ直さない。
  確かめたら `sudo pochi setup --version <元の版>` で戻す `[0045]`

### 設定リポジトリからの更新

署名付きで、`pochi update` を持つ版が 2 つ以上リリースされてから行う (古い方を入れておく)。手順は [update.md](update.md)。

- [ ] `sudo cat /etc/sudoers.d/pochi` に `update start` の規則がある。`sudo launchctl print system/io.github.shinyaoguri.pochi.update` が root で、起動していない (`RunAtLoad` なし) `[0045]`
- [ ] `sudo -u _pochi sudo -n -l /usr/local/bin/pochi update start v9.9.9` が許され (終了コード 0。`-l` なので実行はしない)、`update start latest`・`update run`・`update start v1.2.3 x` は断られる `[0045]`
- [ ] ほかの更新が進んでいないときに、`sudo /usr/local/bin/pochi update start vX.Y.Z` (いまのリリース版を指定) が開始を知らせる。
  `pochi update status` で今回の時刻の「適用済み」「もともとその版」を確認する。前回の終了理由が残っていても起動失敗と表示しない `[0045]`
- [ ] `pochi` が置き換わったあとの次の更新で、macOS が更新ジョブの起動を拒んでも、30 分待たずに始まる。拒まれたときは `launchctl print` の
  `last exit code` が 78 から 0 に変わり、`needs LWCR update` が消える (#427) `[0045]`
- [ ] 設定の `update.version` を新しい版にすると、1〜2 分で `pochi update status` が「適用済み」になり、`pochi --version` と `/v1/state` の `agent.version` がその版になる。
  `agent.update` が `pinned`・その版・`idle` になる。`/Library/Logs/pochi/update.log` に取得から確かめるまでが残る `[0045]`
- [ ] 更新ジョブの中の `pochi install` がエージェントを起こし直しても、更新ジョブ自身は止まらずに結果を書き終える (`update-result.json` が `applied` で、`finishedAt` がある) `[0045]`
- [ ] 入れる版が `pochi update compat` を持たない (0061 より前の版) とき、ランナーがジョブを実行している間に版を変えると、更新ジョブが 1 回 `busy` で見送り、
  そのあとエージェントは要求せず `agent.update.status` が `waiting` のまま。ジョブが終わってから 1〜2 分で更新される。ジョブは止まらない `[0045]` `[0061]`
- [ ] いまの版も入れる版も `pochi update compat` を持つとき、数分かかるジョブ (`sleep 180` のステップ) を流している間に版を変えると、1〜2 分で更新され、
  `update.log` に「ジョブの実行中でも止めずに入れられる版です」が残る。そのジョブは success で終わり、終了の hook の片付けも警告を出さない。
  `/v1/state` と `pochi stats` で、そのジョブが 1 件だけ記録される `[0061]`
- [ ] 上の確認の間に、ジョブのログ (開始の hook) に `permission denied`・「pochi (…) が無いので」が出ない。`/usr/local/bin/pochi.new` が残らない `[0061]`
- [ ] `update.version` を古い版に固定すると、その版へ戻る。`latest` にすると最新の版へ上がり、最新がいまより古ければ下げない `[0045]`
- [ ] 存在しない版 (`v9.9.9`) に固定すると、`not-found` で失敗し、30 分あけて要求し直す (`update.log` の時刻)。`agent.update.status` は待っている間 `waiting` `[0045]`
- [ ] `agent` の起動直後に `os.Exit(1)` するように書き換えた版 (署名は試験用の鍵。`allowed_signers` にその鍵を足してビルドした pochi で試す) へは、`rolled-back` で前の版へ戻り、その版をもう要求しない (`held`) `[0045]`
- [ ] ネットワークを切った状態では、`unavailable` で何も置かずに今の版のまま動き続ける `[0045]`

## 9. 取り除く

```bash
sudo pochi uninstall --dry-run
```

```bash
sudo pochi uninstall
```

- [ ] ジョブの実行中に `sudo pochi uninstall --yes` を打つと、そのランナーの名前と `maintenance on` の案内を出して、何も変えずに終了コード 1 で終わる。
  ジョブは success で終わり、エージェントとランナーの pid が変わらない (#294) `[0028]`
- [ ] エージェントを止めた状態 (`sudo launchctl bootout system/io.github.shinyaoguri.pochi.agent`) で打つと、確かめられないとして止まり、`--skip-job-check` を案内する。
  付けると先へ進む (#294) `[0028]`
- [ ] 表示された操作のとおりに、LaunchDaemon・登録・sudoers・`/var/pochi`・ログ・`_pochirunner`・`_pochi`・`/usr/local/bin/pochi` が無くなる。
  登録の解除 (`_pochirunner` への切り替え) は、sudoers を外す前に終わる `[0036]`
- [ ] organization の一覧から、このマシンのランナーが消える。GitHub の側で既に消えている登録への `config.sh remove` が成功で終わる
  (一覧から手で 1 つ消しておいてから取り除く) `[0020]`
- [ ] App と設定リポジトリの消し方 (URL) が表示される
- [ ] 表示専用ユーザーを使っていたら、LaunchAgent と `/Library/Application Support/pochi` が無くなり、アカウントは残って消し方が表示される `[0046]` `[0047]`
- [ ] もう一度 `sudo ./pochi setup --org <試験用の org>` から始めると、`_pochi`・`_pochirunner` が同じ UID・GID で作り直される `[0028]`

## ほかに気付いたこと

手順にないことで気付いたこと (表示の分かりにくさ・待ち時間の長さ・ドキュメントとの違い) も記録に書く。

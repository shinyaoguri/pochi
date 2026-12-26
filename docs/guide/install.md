# 導入・更新・取り除き

pochi を Mac に入れて、organization のセルフホストランナーにするまでの手順です。
置き場と所有者の決め方は [ADR-0028](../decisions/0028-distribution-and-uninstall.md) にあります。

## 前提

- macOS 13 以上の Apple シリコン (M1 以上) の Mac。Intel の Mac は対象にしていません ([ADR-0037](../decisions/0037-apple-silicon-only.md))。
  ランナーにする Mac ごとに 1 回ずつ行う。CI で確かめているのは macOS 26 だけ
- その Mac で `sudo` を使えるアカウント (macOS の管理者)。導入する人が自分のアカウントでログインし、自分のパスワードで `sudo` します。
  `sudo` を使えないアカウントなら、この Mac の管理者に導入を依頼してください
- ランナーを登録する organization の管理者 (GitHub App を作ってインストールする)
- [GitHub CLI (`gh`)](https://cli.github.com/) は、前もって入れなくてかまいません。setup の標準環境の段が、ジョブの道具として入れます。
  入れられないと (Homebrew の持ち主が別の人・`brew install gh` の失敗)、標準環境の段で止まり、初期設定へは進みません。表示された操作で入れてからやり直します
- (推奨) その管理者として、`gh` にログインしていること (`gh auth login`)。ログインは任意で、init が設定リポジトリを作り、`pochi.yaml` を書くのに使います。
  ログインしていなくても導入できます (設定リポジトリを手で用意する流れになります。[設定リポジトリ](#設定リポジトリ))。ログインせずに始めても、gh が入ったあとで `gh auth login` してから setup をやり直せば、init が作ります

## 1. pochi を用意する

ふつうは「1 行で導入する」の 1 行で、この節と「2. セットアップする」をまとめて済ませます。手で配布物を取るか、手元でビルドすることもできます。
[Releases](https://github.com/shinyaoguri/pochi/releases) に版が 1 つも無い間は、配布物はまだありません。「手元でビルドする」へ進んでください。

### 1 行で導入する

ターミナルで次の 1 行を実行します。`<org>` はランナーを登録する organization です。
取得用スクリプトをいまのディレクトリに `pochi-setup.sh` として取ってから動かすので、書き込めるディレクトリ (ホームなど) で実行します。
取れなかったとき・転送が途中で切れたときは、何も動かさずに `curl` のエラーで止まります。

`setup.sh` は v0.2.1 までのリリースには添付していません。`curl: (22) The requested URL returned error: 404` で止まったら、
[最新のリリース](https://github.com/shinyaoguri/pochi/releases/latest) のノートのリンクから、その版のタグの導入の手順に従ってください。

```bash
curl -fsSL -o pochi-setup.sh https://github.com/shinyaoguri/pochi/releases/latest/download/setup.sh && sh pochi-setup.sh --org <org>
```

リリースに添付した取得用スクリプト `setup.sh` が、次を順に行います ([ADR-0039](../decisions/0039-setup-as-single-entry.md))。

1. macOS 13 以上の Apple シリコンの Mac であることを確かめます。macOS 以外・Intel の Mac・それより古い macOS では、何も取らずに止まります
2. `setup.sh` と同じリリースの `pochi-macos-arm64.tar.gz` と `SHA256SUMS` を一時ディレクトリに取り、チェックサムを照合します。
   取れない・合わないときは、何も置かずに止まります
3. 取り出した pochi で `sudo pochi setup --org <org> --version <その版>` を行います。`sudo` は、いまログインしているアカウントのパスワードを聞きます。
   `sudo` で認証できなければ (このアカウントで `sudo` を使えない・パスワードの誤り・パスワードを聞く端末が無い)、`sudo` のエラーと終了コードのまま、
   次にすることを示して止まります (何も置きません)。
   ここからの進み方と表示は「2. セットアップする」と同じです。終わると一時ディレクトリは消えます

`sh pochi-setup.sh` のあとに書いた引数は、そのまま `pochi setup` に渡ります (`--app-id`・`--key` なども同じ。`pochi setup --help`)。
1 行の終了コードは、取れなかったときは `curl` の、取れたあとは `setup.sh` のもの (`sudo` で認証できなければ `sudo` の、認証のあとは `pochi setup` のもの) です。
途中で止まったときは、表示に従って直してから、同じ 1 行をやり直します。置く段まで済んでいれば、表示された `sudo pochi setup` のコマンドでも続きから進みます
(初期設定が済むまでは organization も選んだものも残っていないので、表示には `--org` などの元の引数が付きます)。
取った `pochi-setup.sh` は、終わったら消してかまいません (やり直すときは同じ 1 行が取り直します)。

特定の版を入れるときは、URL の `latest/download` を `download/v0.4.0` の形に替えます。`setup.sh` は自分と同じリリースの版だけを取ります。
`setup.sh` が添付されていない古いリリースは、次の「配布物を取る」のとおりに用意します。

### 配布物を取る

1 行で導入しないときは、配布物を手で取ります。

このページは main の版で、次のリリースに合わせて書き換わります。配布物の名前が、公開中の版と違うことがあります。
公開中の版を入れるときは、[最新のリリース](https://github.com/shinyaoguri/pochi/releases/latest) で版 (`v0.2.1` の形) を確かめ、その版のタグの導入の手順
(`https://github.com/shinyaoguri/pochi/blob/<版>/docs/guide/install.md`。リリースノートにもリンクがあります) に従ってください。
タグのページでこれを読んでいるなら、このまま進めます。

空のディレクトリで行います。

```bash
curl -fLO https://github.com/shinyaoguri/pochi/releases/latest/download/pochi-macos-arm64.tar.gz
```

```bash
curl -fLO https://github.com/shinyaoguri/pochi/releases/latest/download/SHA256SUMS
```

チェックサムを確かめます。`pochi-macos-arm64.tar.gz: OK` と出なければ、使わずに取り直します。

```bash
shasum -a 256 --ignore-missing -c SHA256SUMS
```

```bash
tar -xzf pochi-macos-arm64.tar.gz
```

```bash
./pochi --version
```

特定の版を取るときは、URL の `latest/download` を `download/v0.1.0` の形に替えます。

配布物には Apple の公証がありません ([ADR-0031](../decisions/0031-release-by-tag-and-github-releases.md))。`curl` で取れば止められませんが、
ブラウザや AirDrop で受け取ったファイルには quarantine の印が付き、展開した `pochi` も Gatekeeper に止められます。
チェックサムを確かめたうえで、`xattr -d com.apple.quarantine ./pochi` で印を外します。

### 手元でビルドする

Go (`go.mod` の `go` の版以上) と Xcode Command Line Tools (`xcode-select --install`) が要ります。負荷の取得に cgo を使うので、macOS の上でビルドします。
Command Line Tools が無いとビルド自体は通りますが、負荷を取れない pochi になり、`sudo ./pochi setup` が何も変えずに止めます。

```bash
git clone https://github.com/shinyaoguri/pochi.git
```

```bash
cd pochi && go build -o pochi ./cmd/pochi
```

ブラウザ表示はこのビルドで使えます。メニューバーも含めるときは、リポジトリの中で Swift 6.2 以上を使って次のようにビルドします。

```bash
./scripts/build-menubar.sh && go build -tags pochi_menubar -o pochi ./cmd/pochi
```

できるのは、ビルドした Mac の CPU と macOS 用です。別の Mac に入れるときは、その Mac でビルドするか、配布物を使います。

## 2. セットアップする

用意した pochi (`./pochi`) で、次を実行します。

```bash
sudo ./pochi setup --org <org>
```

次の 4 つの段を続けて行います ([ADR-0039](../decisions/0039-setup-as-single-entry.md))。どの段も、済んでいれば何もしません。
途中で止まっても、表示に従って直してから同じコマンドをやり直せば続きから進みます。sudo を付けずに実行すると、行う操作を表示するだけです。

1. **置く**: pochi を `/usr/local/bin/pochi` に root の所有で置きます
2. **標準環境を揃える**: ジョブが当てにしてよい道具 (Command Line Tools・Homebrew・gh・git-lfs・GNU tar・jq) のうち、無いものだけを入れます
   ([ランナーの標準環境](../design/runner-environment.md#セットアップが揃えるもの)・[ADR-0044](../decisions/0044-runner-environment-provisioning.md))。
   入っているものは版も設定も変えません。揃わなければ、要る操作を表示して止まります (初期設定には進みません)
3. **初期設定**: 置いた pochi で、この Mac 専用の GitHub App の作成 (ブラウザで 2 画面)、設定リポジトリの用意、
   `_pochi` (エージェント) と `_pochirunner` (ジョブ) のユーザー・ランナー・LaunchDaemon までを行います
4. **確かめる**: まず電源・作業先・管理外のランナー・バックアップ・索引作成・仮想環境の負荷・macOS 更新の設定と、ジョブ用ユーザーの GitHub への HTTPS 接続・作業先と起動ファイルの権限を[環境診断](doctor.md#ランナーの環境診断)で調べます (最長 15 秒)。
   警告や未確認があっても続行し、完了時に件数を表示します。そのあとランナーごとにジョブのユーザーで作業先への書き込み、Git、道具の起動を確かめます。
   最後にエージェントの応答、設定の同期、設定どおりの台数のランナーが GitHub に接続した (online) ことを、最長 5 分待って確かめます

終わると、確かめた項目が並びます。

```text
  ✓ エージェント: 版 0.3.0 が応答している
  ✓ 設定の同期: リビジョン 1a2b3c4
  ✓ ランナーの台数: 設定どおり 1 台
  ✓ GitHub への接続: 1/1 台が online
```

5 分待ってもそろわない項目は × で、理由と一緒に表示され、終了コード 1 で終わります (セットアップは終わっていません)。
表示に従って、`pochi service status`・`/Library/Logs/pochi/` のログ・organization のランナーの一覧を見て直し、同じコマンドをやり直します。
待つ時間は `--verify-timeout 10m` の形で変えられます。

pochi を `/usr/local/bin` に root の所有で置くのは、ランナーの導入とエージェントによる増減に使う sudo の許可 (`/etc/sudoers.d/pochi`) が、
pochi が root の所有で、途中のディレクトリも管理者以外が書けない場所にあるときにだけ置けるためです。
Homebrew (`/opt/homebrew/bin`) や `go install` で入れた pochi では、初期設定が何も変えずに止まります。
`/usr/local/bin` そのものの所有者や権限が変えられているとき (管理者の所有・グループが書ける) と、sudo が 1.9.10 より古いときも止まります。
これらは pochi を置き直しても直りません。pochi は共有のディレクトリを変えないので、表示された対象のパスと確かめる条件に従い、この Mac の管理者が直すかを決めます。

同じ Mac で setup や init が動いている間に重ねて実行すると、後から実行した方は何もせずに止まります。

導入後、キャラクターはこの Mac で [ブラウザを開く](http://127.0.0.1:27624/)と見られます。
[メニューバーの足あと](display-app.md)も使う場合は、ログイン中のユーザーで `pochi menubar on` を実行します。

### 標準環境を揃える段

- **Command Line Tools**: 無ければ、sudo した管理者の画面に Apple のインストール画面を出します。「インストール」を押して使用許諾に同意すると、入り終わるのを待って (最長 30 分。`--clt-timeout 1h` の形で変えられる) 次へ進みます。
  画面を出せるのは、sudo した管理者が GUI にログインしているときだけです。SSH から実行したときや、別の人がログインしているときは、画面を出さずに止まります。
  GUI のターミナルで同じコマンドをやり直してください。画面を閉じたとき・時間切れ・Ctrl-C のときも、同じコマンドで続きから進みます
- **Homebrew**: 無ければ、Homebrew の公式の pkg を取り、Homebrew のチームの署名と Apple の公証を確かめてから入れます。持ち主は sudo した管理者になります
- **gh・git-lfs・GNU tar・jq**: 無いものだけを、Homebrew の持ち主として `brew install` します (root では動かしません)。Homebrew を別の管理者が入れていたときは、
  その人が打つコマンドを表示して止まります
- **選ぶ道具**: `--tools ffmpeg,google-chrome` の形で、「管理者が選択」の道具 (`xcode`・`ffmpeg`・`google-chrome`・`tex`) を足せます。選んだものはマシン側の設定に残り、
  次からは省けます (`--tools=` で外す)。Xcode と TeX は大きく、ライセンスの同意も要るので pochi は入れません。選ぶと、管理者が入れるまで setup が止まり、入れ方を表示します

何を入れるかは pochi の中の表で決まっていて、設定リポジトリやワークフローに書かれたものは読みません。
初期設定の段の詳しい動きは `pochi init --help`・[ADR-0025](../decisions/0025-init-and-machine-settings.md)・[ADR-0038](../decisions/0038-init-prepares-config-repo-with-admin-gh.md)。

### GitHub App の作成

初期設定の段は、ブラウザを開く前に、対象の organization・App の名前・求める権限 (Self-hosted runners (organization): Read and write・Actions: Read-only・Contents: Read-only) を表示します。
作成とインストールは、**この Mac のブラウザ**で、organization の owner (か、owner から GitHub App の管理を任された人) のアカウントで行います。
作成のあと、ブラウザがこの Mac の pochi に戻ってくるためです。owner でなければ、作成画面が開かないか、インストールが owner の承認待ちになることがあります。
そのときは owner に、この Mac のブラウザでログインして操作してもらいます。

GitHub の「Confirm access」が出たら、パスキーなどで本人確認をすると続きに進みます。

1. **作成**: 名前は pochi が入れてあるので、作り先の organization を確かめて緑のボタンを押します

   ![GitHub App の作成画面。名前の欄に pochi-example-org-my-mac が入っていて、その下に「Create GitHub App for example-org」のボタンがある](https://i.gyazo.com/b80f3e8cf9561883358583e076ba0c4e.png)

2. **インストール**: 続けて開く画面で、読ませるリポジトリを選びます ([App をインストールするリポジトリ](#app-をインストールするリポジトリ))

待つのは `--timeout` (既定 15 分) までです。作成を見届けられないまま期限が切れたときは、`https://github.com/organizations/<org>/settings/apps` で同じ名前の App ができているかを確かめます。

- 無ければ、同じコマンドをやり直します (済んだ段は飛ばし、App の作成から続けます)
- あれば、秘密鍵が pochi に届いていません。App の設定画面で秘密鍵を発行し直してインストールし、`--app-id <App ID> --key <PEM>` を付けてやり直すか、App を削除してやり直します

作成のあとでインストールが済まなかったとき (owner の承認待ちを含む) は、インストールの URL が表示されます。インストールが済んでから同じコマンドをやり直すと、App を作り直さずに続きから進みます。

### 設定リポジトリ

`gh` 本体は標準環境の段が入れるので、初期設定の段 (init) に進んだときには入っています。
そのうえで管理者が `gh` にログインしていれば、init は sudo した管理者の認証 (`gh auth token`) を使って、次を行います。
認証は init の間だけ使い、どこにも保存しません。

1. App を作る前に、organization に private な設定リポジトリ (既定の名前は `pochi-config-<マシン ID>`) を、
   template ([`shinyaoguri/pochi-config-template`](https://github.com/shinyaoguri/pochi-config-template)) から作ります。既にあれば、そのまま使います
2. App を作ったら、その App ID とマシン ID を入れた `pochi.yaml` を書きます。template の仮の値 (`id: my-mac`・`app_id: 1`) のままなら、その値だけを書き換えます。
   既にこの Mac の設定になっていれば書かず、別のマシンの設定なら書き換えません
3. App を "Only select repositories" でインストールしていれば、設定リポジトリをインストール先に入れます

`gh` にログインしていない (単独の `pochi init` で gh が無いときも)・作れなかったときは、その理由を表示して、作り方を表示する流れに戻ります。
作れなかった理由は、GitHub の応答 (403 など) だけでは 1 つに決まりません。organization でリポジトリを作る権限が無い・gh のトークンの scope が足りない・
organization の SAML SSO でトークンが承認されていない、などの候補が表示されるので、直せるものがあれば直してやり直します。

自分で作れるときは、表示に従ってブラウザで作り、表示された `pochi.yaml` を置き、App のインストール先に足します。
自分で作れないときは、organization の owner など作れる人に、表示された次の内容を頼みます。トークンや秘密鍵を渡す必要はありません。

- organization と、リポジトリの名前 (private。template から作ってよい)
- 見るブランチと、その直下に置く `pochi.yaml` (表示された内容)
- App のインストール先にそのリポジトリを足すこと (表示されたインストールの設定画面)

init は、用意されるのを `--timeout` (既定 15 分) まで、10 秒ごとに確かめながら待ちます。待っている間に用意されれば、そのまま続きから進みます。
時間切れや Ctrl-C で止まったときは、用意してから (頼んだときは用意されてから) 同じコマンドをやり直すと、済んだ段は飛ばして続きから進みます。
`--timeout` は、setup の最後の確認で待つ時間 (`--verify-timeout`) とは別です。

同じ名前のリポジトリがあるのに管理者の認証で読めないときは、init は止まります。アクセス権を確かめるか、`--config-repo <名前>` で別の名前を指してやり直してください。

### App をインストールするリポジトリ

App のインストール画面では、"All repositories" でなく **"Only select repositories"** を選び、次だけを入れます。

- この Mac の設定リポジトリ (必須。init が App より先に作るので、一覧から選べます。選び忘れても、管理者の認証が使えれば init が足します)
- ジョブ名・URL・結果を画面に出したい、このランナーを使うリポジトリ (任意。入れないと、そのジョブは誰の・どのリポジトリかだけが出ます)

![リポジトリの選択欄。「Only select repositories」が選ばれ、example-org/pochi-config-my-mac だけが入っている](https://i.gyazo.com/67e271ceb3a9e430178bbfde37c7236a.png)

設定リポジトリを手で作る流れになったときは、作ったあとで、init が表示するインストールの設定画面
(`https://github.com/organizations/<org>/settings/installations/<番号>`) で、インストール先に足してください。
足すまで、init は設定リポジトリを読めずに待ちます (`--timeout` まで)。待っている間に足せば、そのまま続きから進みます。

App の権限 (Contents: read・Actions: read) は、インストールしたすべてのリポジトリに効きます。秘密鍵はこの Mac のエージェント (`_pochi`) だけが読め、
ジョブ (`_pochirunner`) からは読めませんが ([ADR-0036](../decisions/0036-separate-runner-user.md))、鍵が漏れたときに読まれる範囲を狭めるため、要るものだけにします。

ランナーの構成は、設定リポジトリの `pochi.yaml` を PR で直すと、エージェントが取り込んで揃えます。

organization のリポジトリのジョブをこの Mac で流すまで (runner group・`runs-on`・入れておく道具) は [using-runners.md](using-runners.md)。

導入した枠で checkout からビルド・テスト、片付けまでを試すには、管理者が [実ジョブで確認する](doctor.md#実ジョブで確認する) 手順を実行します。セットアップからは自動で投入しません。

ほかの端末のブラウザからも様子を見たいときは [lan-view.md](lan-view.md) (既定では見せません)。

## 直す・確かめる

導入済みの Mac では、`--org` を省いて同じ入口を使います。済んでいる段は飛ばし、足りないものを補ってから、最後の確認をやり直します。

```bash
sudo pochi setup
```

## 更新する

導入済みの Mac では、直すときと同じコマンドで、[Releases](https://github.com/shinyaoguri/pochi/releases) の最新の版へ更新します。いまの版は `pochi --version` で見られます。
設定リポジトリの `pochi.yaml` に版を書いて、Mac ごとに自動で更新させることもできます ([設定リポジトリで更新する](update.md))。

```bash
sudo pochi setup
```

最初に、GitHub Releases の最新の版といまの版を比べます ([ADR-0039](../decisions/0039-setup-as-single-entry.md))。

- 同じ版なら、取得はせず、直す・確かめるとして働きます
- 違う版なら、その版の配布物と `SHA256SUMS`・その署名 (`SHA256SUMS.sig`) を取り、署名を pochi に埋め込んだ公開鍵で確かめてから照合し、その版の `pochi setup` に引き継ぎます ([ADR-0045](../decisions/0045-managed-update.md))。置く・初期設定・確かめるは、引き継いだ新しい版が行います
- 版を決めるときは `--version v0.4.0` の形で渡します。いまより古い版へは、`--allow-downgrade` を付けたときだけ移ります
- 初期設定は、ランナーの LaunchDaemon の定義が変わると、ランナーを起こし直します。実行中のジョブを止めないよう、[半数ずつ受付を止めて完走を待ちます](update.md#ランナーの入れ直しが要る版)
  - 違う版へ移るときは、配布物を取って確かめたあとで、その版がジョブの実行中に入れてよい版かを聞きます ([ADR-0061](../decisions/0061-update-during-jobs.md))。
    入れてよい版なら、ジョブを実行中のランナーがあってもそのまま引き継ぎます。入れてよいと名乗らない版は、ジョブを実行中のランナーがあれば、何も変えずに止まります
  - 受付を止められない organization (Free プランなど) と `--wait 0` では、待たずに、起こし直す直前に確かめます。ジョブを実行中か、
    実行中かが分からない (エージェントが応答しない) ランナーは起こし直さず、エージェントとほかのランナーだけを進めて、起こし直さなかったランナーの名前を出して終了コード 1 で終わります。
    ジョブが終わってから `sudo pochi setup` をやり直します (済んだ段は飛ばします)
- `sudo pochi setup --dry-run` で、適用する版を確かめられます (取得はしません)

取得や照合に失敗したときは、動いている版と設定を変えずに止まり、理由で見分けられるように表示します。

| 表示 | 意味と、次にすること |
|---|---|
| GitHub に届かないか、一時的に応答しません | ネットワークか GitHub の一時的な障害 (API の回数制限を含む)。時間をおいてやり直します。いまの版のまま直すなら `--version` にいまの版を渡します (GitHub から取りません) |
| 求めた版のリリースか配布物がありません | `--version` の版が無いか、この Mac 向けの配布物が無い古いリリースです。Releases で版を確かめます |
| 取得した配布物を確かめられません | `SHA256SUMS` と合わない (転送の破損か取り違え) か、署名が無い・pochi の信頼する鍵のものではない。やり直しても同じなら、リリースを確かめます。署名の無いリリースへは移れません |
| この Mac で起動できません | 取り出した pochi が動かない。GitHub の障害ではないので、表示された理由を確かめます |

置く段では、置き換える前の版を `/usr/local/bin/pochi.previous` に残し、エージェントを新しいバイナリで起こし直して、新しい版が動き始めたことを確かめます (最長 60 秒待ちます)。
新しい版が動かなかったときは、直前の版に自動で戻してエージェントを起こし直し、終了コード 1 で終わります。
表示される理由とログ (`/Library/Logs/pochi/` のエージェントのログ) で原因を確かめ、直してからもう一度 `sudo pochi setup` を実行します。

手元でビルドした pochi ([手元でビルドする](#手元でビルドする)) は、`--version` を付けなければ GitHub から取らずに、その pochi を置きます。ビルドし直した pochi で `sudo ./pochi setup` を実行します。

v0.2.1 までの pochi には setup がありません。それらの版から初めて上げるときは、「1. pochi を用意する」の 1 行 (`--org` には導入したときの organization) を実行するか、
新しい版を手で用意して `sudo ./pochi setup` を実行します。

戻すのにも失敗したとき (初めて置いた版で直前の版が無いときを含む) や、途中で止まったときは、表示に従って直してから同じコマンドをやり直します。
バイナリは置き終わっていても、起こし直しから続けます。更新の途中であることは `/Library/Logs/pochi/install-pending` が残っていることで分かります。

v0.1.0 で入れた Mac は、ジョブを `_pochi` で動かしていました。新しい版はジョブを `_pochirunner` で動かすので
([ADR-0036](../decisions/0036-separate-runner-user.md))、置き直すだけでは移れません (新しい版の `sudo ./pochi setup` は何も変えずに止まります)。
**いま入っている v0.1.0 の** `sudo pochi uninstall` で取り除いてから、新しい版で「2. セットアップする」をやり直します。GitHub App と設定リポジトリはそのまま使えます
(`sudo ./pochi setup --org <org> --app-id <App ID> --key <秘密鍵>`。秘密鍵は App の設定画面で発行し直せます)。

## 段を個別に行う

setup の段は、それぞれ単独のコマンドとしても使えます。ふだんは setup を使い、調べるときや一部だけやり直すときに使います。

- `sudo ./pochi install`: 置く段だけ (`pochi install --help`)
- `sudo pochi setup --dry-run`: 標準環境の段で何を入れるかを確かめる (何も変えない)
- `sudo pochi init --org <org>`: 初期設定の段だけ。`/usr/local/bin/pochi` で実行します (`pochi init --help`)。
  標準環境の段を通らないので、gh を入れません。gh が無い・ログインしていないときは、設定リポジトリを手で用意する流れになります
- `sudo -u _pochi pochi setup`: 確かめる段だけ

## 取り除く

メニューの自動起動を使っていた人は、各自が先に `pochi menubar off` を実行します。
手動起動したメニューは「メニューバーを終了」で止めます。管理者による取り除きでは各ユーザーのホームに触れません。

```bash
sudo pochi uninstall
```

エージェントとランナーの LaunchDaemon を外し、ランナーの GitHub への登録を解除してから、sudo の許可・
`/var/pochi` (ランナー・秘密鍵・設定の写し)・`/Library/Logs/pochi`・`_pochirunner` と `_pochi` のユーザー・`/usr/local/bin/pochi` (と更新の前に残した `pochi.previous`) を消します。
行う操作を表示して `[y/N]` で確かめます (`--dry-run` で表示だけ)。

- ランナーの LaunchDaemon を外すと、実行中のジョブは途中で止まります。そのため、確かめる前に、ジョブを実行中のランナーがあるかをエージェントに問い合わせ、
  あれば何も変えずに止まります。ジョブが流れ続ける Mac では、先に `sudo pochi maintenance on` ([休止](maintenance.md)) で受付を止め、完走を確かめてから取り除きます
- エージェントが動いていないなどで確かめられないときも止まります。承知のうえで進むなら `--skip-job-check` を付けます (実行中のジョブは止まります)
- GitHub に届かないなどで登録を解除できないときは、何も消さずに止まります。登録を残して進むなら `--keep-registrations` を付け、
  残った登録は organization の Settings > Actions > Runners から消します
- GitHub App と設定リポジトリは消しません。最後に消し方 (URL) を表示します
- [休止](maintenance.md)を使ったことがあれば、organization に runner group `pochi-maintenance` が残ります。ほかの Mac が使っていなければ、Settings > Actions > Runner groups から消せます
- 表示専用ユーザー ([display-app.md](display-app.md)) を使っていたら、ログインのたびに表示アプリを起こす LaunchAgent を外します。
  アカウント `pochi-display` はホームごと消すことになるので消さず、消し方を表示します

## ログと様子

- エージェントとランナーの標準出力: `/Library/Logs/pochi/agent.log`・`/Library/Logs/pochi/runner.<名前>.log` (sudo なしで読める)。
  中身を空にしたいときも、ファイルは消さない (`: > ファイル` で空にする)。launchd はログファイルを作り直さないので、消すとエージェントやランナーが起動しなくなる。
  消えてしまったら、`pochi service status` に注意が出る。`sudo pochi service install agent` (ランナーは `runner/<名前>`) で作り直し、起こし直す
- LaunchDaemon の状態: `pochi service status`
- 再起動や道具の更新の前に、ジョブを終わらせてからランナーを止める: `sudo pochi maintenance on` ([maintenance.md](maintenance.md))
- 設定の抜け (ディスクの暗号化・共有サービス・置き場の権限など): `sudo pochi doctor` ([doctor.md](doctor.md))

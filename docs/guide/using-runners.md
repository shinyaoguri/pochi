# ランナーを使い始める

[install.md](install.md) で初期設定を終え、`pochi service status` でランナーが動いているところから、
organization のリポジトリのジョブをこの Mac で流すまでの手順です。

## 1. runner group を選ぶ

ランナーは、設定リポジトリの `pochi.yaml` の `runners[].group` に書いた runner group に登録されます。
省略すると `Default` で、**organization のすべてのリポジトリのジョブ**がこの Mac に来ます。

どのリポジトリに使わせるかは、organization の Settings > Actions > Runner groups で、その group の Repository access で決めます。

- organization が自分たち (研究室など) だけのものなら、"All repositories" でかまいません
- ほかの人も使う organization なら、使わせるリポジトリだけを選んだ group を作り、`pochi.yaml` の `group:` に書きます

どちらでも、**"Allow public repositories" はオフのままにします** (既定でオフ)。public リポジトリでは、外の人が fork から出した PR が、この Mac でコードを動かせるためです。

`sudo pochi setup` は、ランナーを登録する前に、使う group ごとに範囲 (すべてのリポジトリ・公開でないリポジトリすべて・選んだリポジトリ N 件)・公開リポジトリを許すか・
ワークフローの制限と、その group の設定の画面の URL を表示します。公開リポジトリを許す group と、選んだリポジトリが 0 件の group は「警告:」と出ますが、登録は止めません。
運用中に group の設定が変わったときは、`pochi doctor` の「runner group の利用範囲」(id は `runner-group-access`) が警告します ([doctor.md](doctor.md)・[ADR-0050](../decisions/0050-runner-group-access.md))。

runner group の一覧にある `pochi-maintenance` は、[保守の前の休止](maintenance.md)と[ランナーの入れ直し](update.md#ランナーの入れ直しが要る版)に使うものです。リポジトリを足さず、`pochi.yaml` の `group:` にも書きません。

**同じ Mac のランナーは、group が違っても、ジョブを同じユーザー (`_pochirunner`) で動かします** ([ADR-0036](../decisions/0036-separate-runner-user.md))。
group を分けても、同じ Mac のジョブどうしは隔てられないので、1 台の Mac には互いに信頼できるリポジトリのジョブだけを流します。

`group` を変えると、エージェントがランナーを作り直します (実行中のジョブが終わって idle になるのを待ってから。[config-repo.md](../design/config-repo.md))。

## 2. ワークフローから使う

ジョブの `runs-on` に、このランナーのラベルを書きます。ラベルは、actions/runner が付ける既定のもの
(`self-hosted`・`macOS`・`ARM64`) と、`pochi.yaml` の `runners[].labels` に書いたものです。

```yaml
jobs:
  test:
    runs-on: [self-hosted, macOS, ARM64]
```

書いたラベルをすべて持つランナーにだけジョブが来ます。`labels` を変えたときも、エージェントは idle になるのを待ってランナーを作り直します。

ランナーの数 (`runners[].count`) だけジョブが並んで動きます。1 つなら、matrix のジョブも 1 つずつ順に流れます。
メモリの少ない Mac で数を増やすときは、ブラウザを使う E2E テストなどが並んでも足りるかを見て決めます。

## 3. fork からの PR を動かさない

private リポジトリの Settings > Actions > General の **"Run workflows from fork pull requests" を有効にしません**。
有効にすると、リポジトリを fork できる人が、PR を出すだけでこの Mac でコードを動かせます。
`pochi doctor` の `fork-pr-approval` は、この設定を調べられないので、確かめる画面の URL を案内するだけです ([doctor.md](doctor.md))。

## 4. App をインストールするリポジトリを足す

このランナーを使うリポジトリを、この Mac の GitHub App のインストール先に足すと、画面にジョブ名・URL・結果が出ます。
足さなくてもジョブは流れますが、誰の・どのリポジトリのジョブかだけが出ます。足し方と、足しすぎない理由は [install.md の「App をインストールするリポジトリ」](install.md#app-をインストールするリポジトリ)。

## 5. Mac に道具を入れておく

ジョブは隠しユーザー `_pochirunner` で動き、`sudo` はできません ([ADR-0036](../decisions/0036-separate-runner-user.md))。
ジョブが使う道具は、ジョブの前に Mac に入っている必要があります。

何を Mac に入れ、何をワークフローに任せるかは、[ランナーの標準環境](../design/runner-environment.md) の表にまとめてあります
(GitHub 公式の macOS ランナーとの比較と、「標準で提供」「管理者が選択」「ワークフローで準備」「非対応」の分類)。
「標準で提供」のもの (Command Line Tools・Homebrew・gh・git-lfs・GNU tar・jq) は、`sudo pochi setup` が無いものだけを入れます
([install.md の「標準環境を揃える段」](install.md#標準環境を揃える段))。「管理者が選択」のもの (FFmpeg・Chrome など) は `sudo pochi setup --tools ffmpeg` の形で選びます。主なものは次のとおりです。

- **Xcode Command Line Tools** (setup が Apple のインストール画面を出す。画面にログインした状態で行う)。無いと、`git`・`python3`・`clang`・`make` がジョブから使えず、
  `actions/checkout` は REST API で取るので `.git` がありません (`git diff` やコミットの SHA を git から取る処理が動かない)。
  `sudo pochi doctor` の「Xcode Command Line Tools」の項目 (id は `command-line-tools`) が、入っていないことを知らせます ([doctor.md](doctor.md))
- **Homebrew と、その道具**。ジョブの `PATH` には `/opt/homebrew/bin` が入っているので、`brew install` したものはジョブから使えます
- そのほか、ワークフローが前提にしているもの (TeX など)。`PATH` に無い場所に入るものは、ワークフローで `$GITHUB_PATH` に足します

pochi は、ランナーを登録する前と `sudo pochi setup` の最後に、ジョブと同じユーザー・`HOME`・`PATH`・`TMPDIR` で、作業領域とキャッシュに書き込めること・
Git で一時リポジトリの差分を取れること・「標準で提供」と選んだ道具が起動できることを確かめます。どれかが通らないランナーは登録せず、setup は失敗で終わります
([ADR-0044](../decisions/0044-runner-environment-provisioning.md))。そのほかの道具を手で入れたら、ジョブと同じユーザーで動くかを確かめます。

```bash
sudo -u _pochirunner -H git --version
```

ジョブの `HOME` はランナーごとの `/var/pochi/jobs/<ランナー名>/home`、一時ファイルの置き場 (`TMPDIR`) は `/var/pochi/jobs/<ランナー名>/tmp` です
([ADR-0040](../decisions/0040-per-runner-job-area.md))。同じ Mac のほかのランナーのジョブとは共有しません。
ふつうのホームと違い、最初はランナーを足したときに作る `Documents`・`Library` のほかには何もありません。上の `sudo -u _pochirunner -H` が使う
`/var/pochi/runner-home` は `_pochirunner` のアカウントのホームで、ジョブには渡しません。
`HOME` を見ずに macOS の `NSHomeDirectory()` でホームを決める道具 (Java の `user.home`・Swift や Objective-C で書いた道具) にも、
同じ作業領域を返すよう、`CFFIXED_USER_HOME` を渡しています。

ジョブが終わるたびに (成功・失敗・キャンセルのどれでも)、pochi が job hooks で片付けます。次のジョブの最初のステップの前にも、もう一度確かめます。

| 場所 | ジョブをまたいで |
|---|---|
| ジョブの `HOME` (`~/.gitconfig`・`~/.local/bin` に入れたコマンド・`~/.npm`・`Library` の中身など) | 残らない。毎回 `Documents`・`Library` だけの状態から始まる |
| `TMPDIR` | 残らない |
| 作業ディレクトリ (`actions/checkout` の取得先・ビルドの成果物・`node_modules`・仮想環境) | 残らない |
| `_work/_tool` (`actions/setup-node` などが入れる道具のキャッシュ) | 入れてから 7 日まで、ランナー 1 つにつき 5 GiB まで残る (下の「道具のキャッシュ」) |
| Homebrew などで Mac に入れた道具 | 残る (管理者が入れたもの) |

Playwright のブラウザのように `HOME` に入るものは、ジョブのたびに取り直しになります。
片付けられないもの (`chflags uchg` で消せなくしたファイルなど) が残ると、そのランナーのジョブは「Set up runner」で失敗します。
ログに原因と直し方が出るので、この Mac の管理者が直してからジョブを再実行してください ([ADR-0040](../decisions/0040-per-runner-job-area.md))。

### 道具のキャッシュ

`actions/setup-node`・`actions/setup-go`・`astral-sh/setup-uv` などが入れる道具は、ランナーごとの `_work/_tool` に残り、次のジョブが同じ版を取り直さずに使います。
前のジョブが入れたものでも、ワークフローが setup-* に版を書かなければ `PATH` には入りません。
pochi はジョブの前後に、入れてから 7 日を過ぎたものと、5 GiB を超えた分 (古いものから) を消します ([ADR-0040](../decisions/0040-per-runner-job-area.md))。
npm・pip・Go のパッケージのキャッシュは手元に残らないので、ジョブをまたいで使うときは `actions/cache` か setup-* の `cache:` を書いてください。

- 範囲で指定した版 (`node-version: 24`) は、手元にある版を最大 7 日使います。新しいパッチをすぐ使いたいときは `check-latest: true` を付けます
- そのジョブで手元のキャッシュを使いたくないときは、最初のステップで `find "$RUNNER_TOOL_CACHE" -mindepth 1 -delete` を流します (そのランナーの分だけが消えます)。
  ワークフローの `env:` で `RUNNER_TOOL_CACHE` を変えても、ランナーが上書きするので効きません
- この Mac の管理者がランナーのキャッシュを空にするときは、次のようにします

```bash
sudo -u _pochirunner find /var/pochi/runners/<ランナー名>/_work/_tool -mindepth 1 -delete
```

前の版から更新した Mac では、これまでのジョブが `/var/pochi/runner-home` に残したもの (`~/.npm`・`Library/Caches` など) がそのまま残っています。
pochi はもう使わず、自動では消しません。中身を確かめてから、要らなければ消してください。

```bash
sudo ls -A /var/pochi/runner-home
```

## 6. ubuntu-latest から移すときの注意

GitHub ホストの `ubuntu-latest` で動いていたワークフローを、そのまま `runs-on` だけ替えても動かないことがあります。
GitHub ホストの macOS (`macos-latest` など) から移すときも、公式イメージにある道具と sudo を当てにした書き方は動きません。
道具ごとの扱いと移す例は [ランナーの標準環境](../design/runner-environment.md) にあります。

### 移す前に診断する

`runs-on` を替える前に、移すリポジトリで `pochi doctor --workflows` を実行すると、足りない道具と動かない処理の見込みが分かります
(`pochi` が入っていれば、ランナーの Mac でなくても、macOS でなくても動きます)。

```bash
cd 移すリポジトリ
pochi doctor --workflows
```

`.github/workflows/` のすべてのジョブを、`runs-on` を pochi のラベルに替えるものとして、ステップの `uses`・`with`・`run` と、
そこから辿れるローカルのシェルスクリプトと複合アクション (`./` で始まる `uses`) を読み、[ランナーの標準環境](../design/runner-environment.md) に照らします。
ワークフローもスクリプトも実行せず、何も変えません。出すのはファイル・行・ステップと、コマンドやアクションの名前だけで、`run` の中身や `with` の値は出しません。
この Mac に何が入っているかは調べないので、結果は見込みです (「管理者が選択」の道具は、管理者に確かめます。ランナーの Mac で打てるなら、下の `--this-mac` で探せます)。
根拠は [ADR-0042](../decisions/0042-workflow-static-diagnosis.md)。

| 表示 | 意味 |
|---|---|
| 非対応 | pochi のランナーでは動かない (コンテナ・sudo・apt-get・ジョブの中の `brew install`・`actions/setup-python` など)。道具の不足とは別で、書き換えるか GitHub ホストで動かす |
| 用意が要る | 管理者が Mac に入れるもの (「管理者が選択」) か、ワークフローで用意するもの (`setup-node` など) が、前のステップに無い |
| 要確認 | 静的には決めきれない (外部のアクションの中身・式や変数で決まるコマンド・見つからないスクリプト・表に無いコマンド・読めない YAML)。中身を見て判断する |
| 問題なし | 標準環境で動く見込み (「標準で提供」の道具や、前のステップで用意したもの) |
| macOS では動かない | `if: runner.os == 'Linux'` などで、pochi のランナー (macOS・ARM64) では外れるステップ。数えない |

`→` に対処が出ます。たとえば、次のワークフローを診断すると、

```yaml
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          lfs: true
      - name: 依存を入れる
        run: |
          sudo apt-get update
          sudo apt-get install -y ffmpeg
          npm ci
      - name: サムネイル
        run: ./scripts/thumbs.sh
  e2e:
    runs-on: ubuntu-latest
    container: mcr.microsoft.com/playwright:v1.58.0
    steps:
      - uses: actions/checkout@v7
      - run: npx playwright test
```

`scripts/thumbs.sh` は、中で `ffmpeg` を呼ぶシェルスクリプトです。結果は次のとおりです (冒頭の説明と末尾の「分からないこと」は省いた)。

```text
.github/workflows/ci.yml
  ジョブ test (3 行目。runs-on: ubuntu-latest — いまは GitHub ホスト。3 ステップ)
    [非対応] sudo [sudo]
        ジョブ (_pochirunner) は sudo できない
        .github/workflows/ci.yml:11 ステップ 2「依存を入れる」
        .github/workflows/ci.yml:12 ステップ 2「依存を入れる」
        → sudo の要る準備は管理者が先に済ませる。Linux でだけ要るなら if: runner.os == 'Linux' を付ける
    [非対応] apt-get [apt]
        apt は Linux のもの
        .github/workflows/ci.yml:11 ステップ 2「依存を入れる」
        .github/workflows/ci.yml:12 ステップ 2「依存を入れる」
        → 管理者が Homebrew で入れておき、このステップに if: runner.os == 'Linux' を付ける
    [用意が要る] npm [nodejs]
        Node.js (ワークフローで準備)。前に用意するステップが無い
        .github/workflows/ci.yml:13 ステップ 2「依存を入れる」
        → 前に actions/setup-node を置く
    [用意が要る] ffmpeg [ffmpeg]
        FFmpeg (管理者が選択)。この Mac に入っているかを管理者に確かめる
        scripts/thumbs.sh:4 (ステップ 3「サムネイル」 から)
        → 管理者が brew install ffmpeg で入れておく (ジョブの中の brew install は動かない)。使う前に ffmpeg -version で確かめるステップを置く
    [問題なし] actions/checkout@v7 [command-line-tools]
        Xcode Command Line Tools (git・clang・make・python3) を使う (標準で提供。いまは管理者が入れておく)
        .github/workflows/ci.yml:6 ステップ 1
    [問題なし] actions/checkout@v7 (lfs: true) [git-lfs]
        Git LFS を使う (標準で提供。いまは管理者が入れておく)
        .github/workflows/ci.yml:6 ステップ 1
    [問題なし] scripts/thumbs.sh
        スクリプトを読み、中のコマンドも診断した
        .github/workflows/ci.yml:15 ステップ 3「サムネイル」
  ジョブ e2e (16 行目。runs-on: ubuntu-latest — いまは GitHub ホスト。2 ステップ)
    [非対応] container: [containers]
        container: は Linux のランナーだけの機能
        .github/workflows/ci.yml:18
        → このジョブは GitHub ホストの Linux で動かす (runs-on を ubuntu-latest のままにする)
    [用意が要る] npx [nodejs]
        Node.js (ワークフローで準備)。前に用意するステップが無い
        .github/workflows/ci.yml:21 ステップ 2
        → 前に actions/setup-node を置く
    [問題なし] actions/checkout@v7 [command-line-tools]
        Xcode Command Line Tools (git・clang・make・python3) を使う (標準で提供。いまは管理者が入れておく)
        .github/workflows/ci.yml:20 ステップ 1

1 ファイル・2 ジョブ・5 ステップを調べました。非対応 3 件、用意が要る 3 件、要確認 0 件、問題なし 4 件
```

この例なら、`test` は `apt-get` のステップに `if: runner.os == 'Linux'` を付け、`actions/setup-node` を足し、管理者が FFmpeg を入れれば移せます。
`e2e` は GitHub ホストに残します。

静的な診断なので、外部のアクションの中で使う道具、`${{ }}` や変数で決まるもの、ジョブの中で取ってくる道具は分かりません (「要確認」になります)。
問題が見つかっても終了コードは 0 で、`.github/workflows/` が無いときだけ 1 です。

#### この Mac に入っているかも見る

ランナーの Mac で `--this-mac` を付けると、「標準で提供」「管理者が選択」の道具の実行ファイルが、この Mac のジョブの `PATH`
(`/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`) にあるかも探します。`stat` で探すだけで、実行はせず (`--version` も起こしません)、sudo も要りません。

```bash
cd 移すリポジトリ
pochi doctor --workflows --this-mac
```

`[用意が要る]` などの判定 (見込み) はそのままで、その下に「この Mac (実測)」の行が付きます。

| 実測 | 意味 |
|---|---|
| ある | 項目の実行ファイルがすべて見つかった。TeX (`/Library/TeX/texbin`) や Chrome のように、ジョブの `PATH` の外にあるものは「(ジョブの `PATH` の外)」と添える (ワークフローで `$GITHUB_PATH` に足すか、絶対パスで呼ぶ) |
| 無い | 見つからないものがある。「標準で提供」のものなら、管理者が `sudo pochi setup` で揃える |
| 調べられない | 権限が無いなどで、探しきれない場所があった。ある・無いとは言い切らない |

冒頭に、調べた Mac の名前・ジョブの `PATH`・時刻が出ます。結果はその Mac のその時点のもので、ほかの Mac には当てはまりません。
探すのは打った人の権限で、ジョブ (`_pochirunner`) の権限ではありません。版や、実際に動くかは分かりません。
ジョブと同じユーザーで道具を起動して確かめるのは `sudo pochi setup` の確かめる段です。

上の例を、FFmpeg を入れ、Git LFS を入れていない Mac で診断すると、`test` のジョブに次の行が付きます (抜粋)。

```text
    [用意が要る] ffmpeg [ffmpeg]
        FFmpeg (管理者が選択)。この Mac に入っているかを管理者に確かめる
        scripts/thumbs.sh:4 (ステップ 3「サムネイル」 から)
        この Mac (実測): ある — /opt/homebrew/bin/ffmpeg・/opt/homebrew/bin/ffprobe
        → 管理者が brew install ffmpeg で入れておく (ジョブの中の brew install は動かない)。使う前に ffmpeg -version で確かめるステップを置く
    [問題なし] actions/checkout@v7 [command-line-tools]
        Xcode Command Line Tools (git・clang・make・python3) を使う (標準で提供。いまは管理者が入れておく)
        .github/workflows/ci.yml:6 ステップ 1
        この Mac (実測): ある — /usr/bin/git・/usr/bin/clang・/usr/bin/make
    [問題なし] actions/checkout@v7 (lfs: true) [git-lfs]
        Git LFS を使う (標準で提供。いまは管理者が入れておく)
        .github/workflows/ci.yml:6 ステップ 1
        この Mac (実測): 無い — git-lfs が見つからない。標準で提供のものなので、管理者が sudo pochi setup で揃える
```

末尾の集計の下に「この Mac (実測) では、道具 N 項目のうち、ある N 項目・無い N 項目・調べられない N 項目でした」が出ます。
`--this-mac` は macOS でだけ使え、`--workflows` と一緒に付けます。

| ubuntu-latest では | この Mac では |
|---|---|
| `container:`・`services:` が使える | 使えない (Linux のランナーだけの機能)。`container:` は、ランナーが Linux のときだけ付ける形にするか、Mac で直接動かす |
| `sudo apt-get install …` で道具を入れる | 使えない。Homebrew で Mac に先に入れておき、ステップに `if: runner.os == 'Linux'` を付ける |
| `actions/setup-python` が使える | 使えない (macOS では `sudo installer` で入れるため)。`astral-sh/setup-uv` で Python を入れるなど、ユーザーの権限で入るものを使う |
| `gh`・Node.js・`ffmpeg`・`git-lfs`・GNU tar・Chrome などが最初からある | 入れたものしか無い。`cloudflare/wrangler-action` は Node.js を、`actions/upload-pages-artifact` は GNU tar (`gtar`) を、`actions/checkout` の `lfs: true` は `git-lfs` を使う |
| ジョブごとに新しいマシン | 作業ディレクトリと `HOME`・`TMPDIR` は、ジョブのたびに片付ける。ただしマシンは同じで、Homebrew で入れた道具・`_work/_tool` (7 日・5 GiB まで)・`/var/folders` の一時ディレクトリなどは残る。ジョブの間で Unix のユーザーも同じ。secrets を使うデプロイのジョブを移すかは、そのことを踏まえて決める |

`actions/setup-node`・Playwright のブラウザの取得 (`npx playwright install`) は、そのまま動きます (ブラウザはジョブの `HOME` の `Library/Caches` に入るので、ジョブのたびに取ります)。
時間に頼るテストは、遅い Mac で落ちることがあります。

## 7. GitHub ホストとの切り替えを 1 か所にする

ワークフローの `runs-on` を organization の変数で決める形にしておくと、変数を作る・消すだけで、すべてのリポジトリをこの Mac と GitHub ホストの間で切り替えられます。

```yaml
runs-on: ${{ vars.RUNS_ON && fromJSON(vars.RUNS_ON) || 'ubuntu-latest' }}
```

organization の Settings > Secrets and variables > Actions > Variables に、`RUNS_ON` を `["self-hosted","macOS","ARM64"]` で作ります。
変数の名前は例で、organization で 1 つに決めます。GitHub Free の organization では、private リポジトリから organization の変数を読めません (リポジトリごとの変数にします)。

- ステップは両方の OS で動く形にします (`runner.os` で分ける)
- この Mac が止まっても、**GitHub ホストへ自動では切り替わりません**。変数を消して戻します。GitHub ホストのランナーの枠を使い切っているときは、戻しても動きません

設定リポジトリの検査 (`validate`) も、同じように変数 `POCHI_VALIDATE_RUNS_ON` でこの Mac に切り替えられます。
ただし、この Mac のランナーが動いていないあいだは、設定の PR を検査できなくなります。この Mac が壊れているときだけでなく、
**取り除いて作り直すときや修復するときも**同じです。`pochi setup` は `pochi.yaml` が直るのを待ってからランナーを登録するので、
`pochi.yaml` を直す PR の検査は、まだ登録されていないこの Mac のランナーを待ったまま始まりません。
`validate` を必須のチェックにしていると、その PR をマージできず、この Mac を復旧できなくなります。
既定は GitHub ホストのままにし、切り替えは枠が無いあいだだけにします。`validate` を必須のチェックにするなら、切り替えずに GitHub ホストのランナーで検査します
(雛形の [README の「検査を動かすランナー」](../../templates/config/README.md#検査を動かすランナー))。

## 8. 使う人への案内

ランナーを使う人 (organization のメンバー) には、`runs-on` の書き方・入っている道具 ([ランナーの標準環境](../design/runner-environment.md) と、管理者が選んで入れたもの)・使えないもの (上の 6) を伝えます。
organization のメンバーだけに見せるなら、`.github-private` リポジトリの `profile/README.md` (organization のページにメンバーにだけ出る) が置き場になります。

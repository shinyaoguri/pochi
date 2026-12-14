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
ジョブが使う道具は、管理者が先に Mac に入れておきます。

何を Mac に入れ、何をワークフローに任せるかは、[ランナーの標準環境](../design/runner-environment.md) の表にまとめてあります
(GitHub 公式の macOS ランナーとの比較と、「標準で提供」「管理者が選択」「ワークフローで準備」「非対応」の分類)。
「標準で提供」のもの (Command Line Tools・Homebrew・gh・git-lfs・GNU tar・jq) は、どの Mac にも入れておきます。主なものは次のとおりです。

- **Xcode Command Line Tools** (`xcode-select --install`。画面にログインした状態で行う)。無いと、`git`・`python3`・`clang`・`make` がジョブから使えず、
  `actions/checkout` は REST API で取るので `.git` がありません (`git diff` やコミットの SHA を git から取る処理が動かない)。
  `sudo pochi doctor` の「Xcode Command Line Tools」の項目 (id は `command-line-tools`) が、入っていないことを知らせます ([doctor.md](doctor.md))
- **Homebrew と、その道具**。ジョブの `PATH` には `/opt/homebrew/bin` が入っているので、`brew install` したものはジョブから使えます
- そのほか、ワークフローが前提にしているもの (TeX など)。`PATH` に無い場所に入るものは、ワークフローで `$GITHUB_PATH` に足します

入れたら、ジョブと同じユーザーで動くかを確かめます。

```bash
sudo -u _pochirunner -H git --version
```

ジョブの `HOME` はランナーごとの `/var/pochi/jobs/<ランナー名>/home`、一時ファイルの置き場 (`TMPDIR`) は `/var/pochi/jobs/<ランナー名>/tmp` です
([ADR-0040](../decisions/0040-per-runner-job-area.md))。同じ Mac のほかのランナーのジョブとは共有しません。
ふつうのホームと違い、最初はランナーを足したときに作る `Documents`・`Library` のほかには何もありません。上の `sudo -u _pochirunner -H` が使う
`/var/pochi/runner-home` は `_pochirunner` のアカウントのホームで、ジョブには渡しません。

ジョブが終わるたびに (成功・失敗・キャンセルのどれでも)、pochi が job hooks で片付けます。次のジョブの最初のステップの前にも、もう一度確かめます。

| 場所 | ジョブをまたいで |
|---|---|
| ジョブの `HOME` (`~/.gitconfig`・`~/.local/bin` に入れたコマンド・`~/.npm`・`Library` の中身など) | 残らない。毎回 `Documents`・`Library` だけの状態から始まる |
| `TMPDIR` | 残らない |
| 作業ディレクトリ (`actions/checkout` の取得先・ビルドの成果物・`node_modules`・仮想環境) | 残らない |
| `_work/_tool` (`actions/setup-node` などが入れる道具のキャッシュ) | まだ残る (容量と期限で回収するのは #135 で進めている) |
| Homebrew などで Mac に入れた道具 | 残る (管理者が入れたもの) |

Playwright のブラウザのように `HOME` に入るものは、ジョブのたびに取り直しになります。
片付けられないもの (`chflags uchg` で消せなくしたファイルなど) が残ると、そのランナーのジョブは「Set up runner」で失敗します。
ログに原因と直し方が出るので、この Mac の管理者が直してからジョブを再実行してください ([ADR-0040](../decisions/0040-per-runner-job-area.md))。

前の版から更新した Mac では、これまでのジョブが `/var/pochi/runner-home` に残したもの (`~/.npm`・`Library/Caches` など) がそのまま残っています。
pochi はもう使わず、自動では消しません。中身を確かめてから、要らなければ消してください。

```bash
sudo ls -A /var/pochi/runner-home
```

## 6. ubuntu-latest から移すときの注意

GitHub ホストの `ubuntu-latest` で動いていたワークフローを、そのまま `runs-on` だけ替えても動かないことがあります。
GitHub ホストの macOS (`macos-latest` など) から移すときも、公式イメージにある道具と sudo を当てにした書き方は動きません。
道具ごとの扱いと移す例は [ランナーの標準環境](../design/runner-environment.md) にあります。

| ubuntu-latest では | この Mac では |
|---|---|
| `container:`・`services:` が使える | 使えない (Linux のランナーだけの機能)。`container:` は、ランナーが Linux のときだけ付ける形にするか、Mac で直接動かす |
| `sudo apt-get install …` で道具を入れる | 使えない。Homebrew で Mac に先に入れておき、ステップに `if: runner.os == 'Linux'` を付ける |
| `actions/setup-python` が使える | 使えない (macOS では `sudo installer` で入れるため)。`astral-sh/setup-uv` で Python を入れるなど、ユーザーの権限で入るものを使う |
| `gh`・Node.js・`ffmpeg`・`git-lfs`・GNU tar・Chrome などが最初からある | 入れたものしか無い。`cloudflare/wrangler-action` は Node.js を、`actions/upload-pages-artifact` は GNU tar (`gtar`) を、`actions/checkout` の `lfs: true` は `git-lfs` を使う |
| ジョブごとに新しいマシン | 作業ディレクトリと `HOME`・`TMPDIR` は、ジョブのたびに片付ける。ただしマシンは同じで、Homebrew で入れた道具・`_work/_tool`・`/var/folders` の一時ディレクトリなどは残る。ジョブの間で Unix のユーザーも同じ。secrets を使うデプロイのジョブを移すかは、そのことを踏まえて決める |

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
ただし、この Mac が壊れているときに、直す設定の PR を検査できなくなります。既定は GitHub ホストのままにし、枠が無いときにだけ使います
(雛形の [README の「検査を動かすランナー」](../../templates/config/README.md#検査を動かすランナー))。

## 8. 使う人への案内

ランナーを使う人 (organization のメンバー) には、`runs-on` の書き方・入っている道具 ([ランナーの標準環境](../design/runner-environment.md) と、管理者が選んで入れたもの)・使えないもの (上の 6) を伝えます。
organization のメンバーだけに見せるなら、`.github-private` リポジトリの `profile/README.md` (organization のページにメンバーにだけ出る) が置き場になります。

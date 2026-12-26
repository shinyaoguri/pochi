# ランナーの標準環境

既存の CI を pochi に移す人が、`runs-on` を替えるだけで動く範囲と、ワークフローや管理者が用意するものを、ジョブを流す前に判断できるようにする。
#102・#103 では、Git や GNU tar が無いことに実際のジョブを流してから気付いた。方針は [ADR-0041](../decisions/0041-runner-standard-environment.md)。

この表の項目は `internal/runnerenv` の定義と一致させる (ID・分類・順。`go test ./internal/runnerenv/` が確かめる)。
セットアップ (`pochi setup`。[ADR-0044](../decisions/0044-runner-environment-provisioning.md)) と、移す前のワークフローの診断 (`pochi doctor --workflows`。[ADR-0042](../decisions/0042-workflow-static-diagnosis.md)) は、この定義を使う。使う人向けの手順は [using-runners.md](../guide/using-runners.md)。

## 比べたもの

| | 版 | 出どころ |
|---|---|---|
| GitHub 公式の macOS ランナー | macOS 26 arm64、イメージ版 `20261130.0538.1` (macOS 26.7.2)。runner-images の 5f196f0 (2026-12-04) | [macos-26-arm64-Readme.md](https://github.com/actions/runner-images/blob/main/images/macos/macos-26-arm64-Readme.md)。個別のジョブで使われたものは、実行ログの「Set up job」の [Included Software](https://docs.github.com/en/actions/concepts/runners/github-hosted-runners#runner-images) |
| 素の Mac | Apple シリコン、macOS 26 以降 ([0037](../decisions/0037-apple-silicon-only.md))。Command Line Tools も Homebrew も入れていない | macOS に付いてくるもの |
| pochi のジョブ | 素の Mac に pochi を入れ、管理者が道具を入れたあと。ジョブは `_pochirunner` で動く | [0036](../decisions/0036-separate-runner-user.md)・[0040](../decisions/0040-per-runner-job-area.md)・`internal/service` の `RunnerJob` |

公式イメージの道具の名前 (版は落とす) は [runner-environment/official-tools.txt](runner-environment/official-tools.txt) に記録してあり、週次の freshness が取り直して比べる
(「[公式イメージが変わったとき](#公式イメージが変わったとき)」)。

## 道具より先に違うところ

| | 公式の macOS ランナー | pochi のジョブ |
|---|---|---|
| CPU | arm64 | arm64 (Intel の Mac は対象外) |
| OS の版 | イメージの版で決まる (macOS 15・26 を選べる) | その Mac の版。管理者が上げる |
| マシン | ジョブごとに新しい VM | 常駐。作業ディレクトリと `HOME`・`TMPDIR` は同じランナーのジョブをまたいで残る (ほかのランナーとは分かれている。片付けは #135) |
| ユーザーと権限 | `runner`。パスワード無しで `sudo` できる | `_pochirunner`。`sudo` できない。Homebrew (`/opt/homebrew`) は管理者の持ち物で、ジョブからは書けない |
| `HOME` | `/Users/runner` | `/var/pochi/jobs/<ランナー名>/home` (最初は `Documents`・`Library` だけ)。`NSHomeDirectory()` と Java の `user.home` も同じ場所 (`CFFIXED_USER_HOME`。#240) |
| `PATH` | イメージが用意する多くの場所 | `/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin` だけ。ほかの場所の道具は、ワークフローで `$GITHUB_PATH` に足す |
| コンテナ | 使えない (macOS のランナーにも Docker は無い) | 使えない |

## 分類

| 分類 | 意味 | ワークフローを書く人から見て |
|---|---|---|
| 標準で提供 | pochi が揃えるもの。`sudo pochi setup` が、無いものだけを入れる ([揃え方](#セットアップが揃えるもの))。`pochi doctor` は Command Line Tools だけを確かめる | あるものとして使ってよい |
| 管理者が選択 | 用途で要否が分かれる・大きい・入れるのに管理者の権限やライセンスの同意が要るもの。管理者が `sudo pochi setup --tools` で選ぶと setup が揃え、選ばなければ入れない | その Mac に入っているかを管理者に確かめる。無いときに止まるよう、使う前に確かめるステップを置く |
| ワークフローで準備 | ジョブごとに版を指定して入れるもの。sudo 無しで、ジョブの `HOME` か tool cache (`<ランナーのディレクトリ>/_work/_tool`) に入る。`HOME` はジョブのたびに消え、tool cache は入れてから 7 日・5 GiB まで残る ([0040](../decisions/0040-per-runner-job-area.md)) | ワークフローに入れるステップを書く |
| 非対応 | pochi のランナーでは動かないもの | GitHub ホストで動かすか、書き換える |

分類は、使う頻度・入れたときの大きさ・更新の手間・ライセンス・版を並べる必要・管理者の権限の要否で決める ([ADR-0041](../decisions/0041-runner-standard-environment.md))。
「確認方法」の `job` は、ジョブと同じユーザーと `PATH` で動かす次の略 (`HOME` はジョブの作業領域でなく `_pochirunner` のアカウントのホームになるが、入っているかを見るには足りる)。

```bash
job() { sudo -u _pochirunner -H env PATH=/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin "$@"; }
```

### 標準で提供

| ID | 項目 | 公式イメージ | 素の Mac | 根拠 | 確認方法 |
|---|---|---|---|---|---|
| `command-line-tools` | Xcode Command Line Tools (git・clang・make・python3) | あり (Git 2.56.1・Clang 21) | 無い。`/usr/bin/git` などは、呼ぶと導入を促すだけの代わりのもの | 無いと `actions/checkout` は git を使えず REST API で取り、`.git` が無くなる (#103)。ほとんどのジョブが要る | `job git --version`・`job clang --version`。`sudo pochi doctor` の `command-line-tools` |
| `homebrew` | Homebrew | あり | 無い | ほかの道具を入れる手段。ジョブの `PATH` は `/opt/homebrew/bin` を含む | `job brew --version` |
| `gh` | GitHub CLI | あり | 無い | リリース・PR・API の操作に、ワークフローがよく使う (#102) | `job gh --version` |
| `git-lfs` | Git LFS | あり | 無い | `actions/checkout` の `lfs: true` が使う (#102)。小さい | `job git-lfs --version` |
| `gnu-tar` | GNU tar | あり (`gtar`) | 無い (`tar` は bsdtar) | `actions/upload-pages-artifact` などが `gtar` を使う (#102)。小さい | `job gtar --version` |
| `jq` | jq | あり (1.8) | あり (`/usr/bin/jq`、1.7.1-apple。macOS 15 から) | ワークフローの JSON の処理によく使う。素の Mac にもあるので、新しい版が要らなければ入れなくてよい | `job jq --version` |

### 管理者が選択

| ID | 項目 | 公式イメージ | 素の Mac | 根拠 | 確認方法 |
|---|---|---|---|---|---|
| `xcode` | Xcode | あり (26.0.1〜26.6 を並べて置く) | 無い | 数十 GB あり、ライセンスの同意 (`sudo xcodebuild -license accept`) と初回の準備 (`sudo xcodebuild -runFirstLaunch`) に管理者の権限が要る。iOS・macOS のアプリを作るジョブだけが要る。複数の版を置いたときは、ワークフローで `DEVELOPER_DIR` を指して選ぶ (`sudo xcode-select -s` やそれを使うアクションは動かない) | `job xcodebuild -version` |
| `ffmpeg` | FFmpeg | **無い** | 無い | 動画を扱うジョブだけが要る。公式イメージにも無いので、GitHub ホストで動いていたワークフローはジョブの中で `brew install` していることが多く、pochi ではそれが動かない (`brew-install-in-job`) | `job ffmpeg -version` |
| `google-chrome` | Google Chrome | あり (Chrome・ChromeDriver・Edge・Firefox も) | 無い (Safari だけ) | ブラウザを動かすテストだけが要る。自動で更新される。Playwright のブラウザで足りるなら、そちら (`playwright-browsers`) を使う。`safaridriver` は有効にするのに `sudo safaridriver --enable` が要るので、使うならこれも管理者が行う | `job "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --version` |
| `tex` | TeX (MacTeX・BasicTeX) | **無い** | 無い | 数 GB あり、入れるのに管理者の権限が要る。文書を組むジョブだけが要る。`/Library/TeX/texbin` はジョブの `PATH` に無いので、ワークフローで `$GITHUB_PATH` に足す | `job /Library/TeX/texbin/latexmk -v` |
| `other-sdks` | そのほかの SDK・CLI (Java・.NET・Ruby・Rust・Android SDK・クラウドの CLI・CocoaPods・fastlane など) | あり | 無い (Ruby・Perl は古いものがある) | 公式イメージは広く入れているが、使うのは一部のジョブ。版の選び方 (`setup-java`・`rustup` など、ユーザーの権限で入るもの) を先に検討し、それで済まないものを管理者が入れる。版ごとの扱いは未確認 | 道具ごと (`job java -version` など) |

### ワークフローで準備

| ID | 項目 | 公式イメージ | 素の Mac | 根拠 | 確認方法 |
|---|---|---|---|---|---|
| `nodejs` | Node.js | あり (24 が `PATH` に、22・24 が tool cache に) | 無い | `actions/setup-node` で版を指定して入れる。tool cache に入るので sudo は要らない (using-runners.md で確かめた)。公式イメージは `node` があるので、`setup-node` を書かずに `npm` を呼ぶワークフローがあり、pochi ではそこで止まる (#102)。そのときは `setup-node` のステップを足す | ワークフローで `setup-node` の後に `node --version` |
| `go` | Go | tool cache にあり (1.25〜1.27) | 無い | `actions/setup-go` で版を指定する。`setup-node` と同じく tool cache に入る (実機では未確認) | ワークフローで `setup-go` の後に `go version` |
| `python` | Python | あり (3.15 が `PATH` に、3.11〜3.15 が tool cache に) | Command Line Tools の `python3` (3.9) | `actions/setup-python` は macOS では sudo の installer を使うので動かない (`setup-python`)。`astral-sh/setup-uv` で uv を入れ、`uv python install` や `uv run` で版を選ぶ。Command Line Tools の `python3` は古いので、版を当てにしない | ワークフローで `setup-uv` の後に `uv run python --version` |
| `playwright-browsers` | Playwright のブラウザ | 無い (Chrome などはある) | 無い | `npx playwright install` でジョブの `HOME` の `Library/Caches` に入る (ランナーごと)。`--with-deps` は Linux の依存を sudo で入れるためのもので、付けない | ワークフローで `npx playwright install chromium` |
| `project-deps` | プロジェクト固有の依存 | — | — | `npm ci`・`uv sync`・`go mod download` など、リポジトリが宣言するものは毎回ワークフローで入れる。キャッシュは `actions/cache` か各 `setup-*` の `cache:` を使う。Mac に直接入れない (ほかのリポジトリのジョブと版がぶつかる) | — |

### 非対応

| ID | 項目 | 公式イメージ | 素の Mac | 根拠 | 確認方法 |
|---|---|---|---|---|---|
| `containers` | コンテナ (`container:`・`services:`・Docker) | 無い | 無い | `container:`・`services:` は Linux のランナーだけの機能。Linux のコンテナが要るジョブは GitHub ホストの Linux で動かす (Apple Container は見送り。[ADR-0139](../decisions/0139-defer-apple-container.md)) | — |
| `sudo` | 管理者権限 (`sudo`) | パスワード無しで使える | — | ジョブには sudo を与えない ([0036](../decisions/0036-separate-runner-user.md))。sudo が要る準備は管理者が先に済ませる | `job sudo -n true` が失敗する |
| `apt` | apt-get | 無い (Linux のもの) | 無い | ubuntu のランナーから移すときに残りやすい。`if: runner.os == 'Linux'` を付けるか、管理者が Homebrew で入れておく | — |
| `brew-install-in-job` | ジョブの中での `brew install` | 動く (`runner` が Homebrew の持ち主) | — | pochi では Homebrew は管理者の持ち物で、ジョブから書けない。要るものは管理者が入れる (この表の「管理者が選択」) | — |
| `setup-python` | actions/setup-python | 動く | — | macOS では Python を sudo の installer で入れる (using-runners.md の 6)。代わりに `astral-sh/setup-uv` を使う (`python`) | — |

## セットアップが揃えるもの

`sudo pochi setup` は、「標準で提供」の項目と、`--tools` で選んだ「管理者が選択」の項目のうち、ジョブの `PATH` に無いものだけを、次の手段で入れる
([ADR-0044](../decisions/0044-runner-environment-provisioning.md))。入っているものは、出どころを問わず使い、版も設定も変えない。
この表は `internal/runnerenv` の `Provision` と一致させる (`go test ./internal/runnerenv/` が確かめる)。

| ID | 揃え方 | Homebrew の名前 |
|---|---|---|
| `command-line-tools` | `clt` (sudo した管理者の画面に Apple のインストール画面を出し、入るのを待つ) | |
| `homebrew` | `homebrew-pkg` (公式の署名付き pkg。署名者を確かめてから入れ、持ち主は sudo した管理者) | |
| `gh` | `brew` | `gh` |
| `git-lfs` | `brew` | `git-lfs` |
| `gnu-tar` | `brew` | `gnu-tar` |
| `jq` | `brew` (macOS 15 以降は `/usr/bin/jq` があるので入れない) | `jq` |
| `xcode` | `manual` (pochi は入れない。選ぶと、入るまで setup を完了にしない) | |
| `ffmpeg` | `brew` | `ffmpeg` |
| `google-chrome` | `brew-cask` | `google-chrome` |
| `tex` | `manual` | |

`brew` と `brew-cask` は、Homebrew の持ち主 (sudo した管理者) として動かし、root では動かさない。Homebrew の持ち主が別の管理者なら、その人が打つコマンドを示して止まる。

揃えたあと、ランナーを登録する前と setup の最後に、ジョブのユーザー (`_pochirunner`) とジョブの `HOME`・`PATH`・`TMPDIR` で、
「標準で提供」と選んだ項目の実行ファイル (`internal/runnerenv` の `Commands`。上の表の「確認方法」と同じもの) が起動できることを確かめる。通らないランナーは登録しない。

## Node.js・Python・Go を事前に入れるか

- **JavaScript のアクション** (`uses:` で使うもの) は、actions/runner が同梱する Node.js で動くので、Mac に Node.js は要らない
- **ステップで `node`・`npm`・`npx` を呼ぶ**なら、前に `actions/setup-node` を置く。公式イメージでは書かなくても動いていたので、移すときに足りないことが多い
- **Python** は `astral-sh/setup-uv` で入れる。ワークフローを書き換えられず、`python3` の新しい版を `PATH` に置く必要があるときだけ、管理者が Homebrew で入れる (そのときは全リポジトリのジョブで同じ版になる)
- **Go** は `actions/setup-go` で入れる。事前に入れる理由は無い

例 (GitHub ホストの macOS で動いていたワークフローを移す):

```yaml
jobs:
  build:
    runs-on: [self-hosted, macOS, ARM64]
    steps:
      - uses: actions/checkout@v7          # Command Line Tools があれば .git ができる
      - uses: actions/setup-node@v7        # 公式イメージでは無くても動いていた
        with: { node-version: 24, cache: npm }
      - uses: astral-sh/setup-uv@v10       # actions/setup-python の代わり
      - run: npm ci && uv sync
      - run: ffmpeg -version               # 管理者が入れたかを先に確かめる。brew install はしない
```

## 公式イメージが変わったとき

週次の freshness ([freshness.yml](../../.github/workflows/freshness.yml)) が、公式の一覧から道具の名前を取り出し
(`scripts/runner-image-tools.mjs`)、[記録](runner-environment/official-tools.txt) と比べる。版だけの更新は拾わず、道具が増えた・減ったときに、label:freshness の Issue に差分を書く。

差分を受けたら、次の順で決める。

1. 増えた・減った道具が、ワークフローの前提を変えるかを見る (たとえば公式イメージから消えた道具は、GitHub ホストのワークフローも自前で入れ始める)
2. 変えるなら、上の分類の基準で 4 つのどれかに当て、表と `internal/runnerenv` の `Items` に足す・直す。ID は一度決めたら変えない
3. 記録 (`official-tools.txt`) を取り直した一覧に置き換える。前提を変えない増減でも、記録だけは更新する
4. 1〜3 を同じ PR にし、分類を変えたときは ADR-0041 の表も直す

比べる相手 (いまは macOS 26 arm64) を新しい版に替えるときは、この文書の「比べたもの」と freshness の URL を一緒に替え、表を見直す。

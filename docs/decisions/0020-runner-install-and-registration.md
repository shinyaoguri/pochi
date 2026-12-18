# 0020. ランナーは `_pochi` として導入・登録し、pochi が作ったディレクトリに印を置く

## 状態

採用 (2026-12-04)。[0015](0015-app-key-storage-and-token-source.md) が「決めていない」としたインストール ID の持ち方と、
[0017](0017-launchdaemon-service-layout.md) が「中身は #6」としたランナーのディレクトリの中身・作り方を決める。経緯は #6。
「すべて `_pochi` として行う」は [0036](0036-separate-runner-user.md) で改めた (ディレクトリを触る操作は `_pochirunner`、トークンの取得は `_pochi`)

実機での確認 (実際の organization への登録と削除、2 インスタンス) は、この ADR を書いた時点では済んでおらず、
#66 で確かめた (下の「実機で確かめたこと」)。推測のまま残っているものは「実機で確かめていないこと」に並べる。

## 文脈

公式のランナー (actions/runner) を、1 台に複数インスタンスでも手作業なしで導入・登録・削除できるようにする (#6)。
対応するのは org 単位だけ ([0010](0010-org-runners-only-in-v1.md))。決めることは次のとおり。

- 配布物をどこから取り、チェックサムを何と比べるか
- 誰の権限で導入・登録するか。秘密鍵とランナーのディレクトリは `_pochi` だけが読め ([0017](0017-launchdaemon-service-layout.md))、
  `ghauth.LoadPrivateKey` は所有者が実行ユーザーでない鍵を読まず ([0015](0015-app-key-storage-and-token-source.md))、`config.sh` は root での実行を拒む
- インストール ID をどこから得るか (`pochi.yaml` にあるのは App ID だけ)
- pochi が作ったランナーを、手で登録したランナーとどう見分けるか
- 連番の決め方と、途中で失敗したときの収束のさせ方

## 決定

### 配布物は GitHub Releases API から取り、asset の `digest` で確かめる

- 最新版は `GET https://api.github.com/repos/actions/runner/releases/latest` で調べる。配布物は
  `actions-runner-<osx-arm64|osx-x64>-<版>.tar.gz` (`osx-x64` は [0037](0037-apple-silicon-only.md) で扱わなくなった) で、取得元は asset の `browser_download_url`、
  チェックサムは同じ asset の `digest` (`sha256:<16 進>`)、大きさは `size` から取る
- **`digest` が無い・SHA-256 でない asset は使わない。** 取得した中身の大きさと SHA-256 が合わなければ `ErrChecksum` にして捨てる
- どちらのリクエストにも**認証を付けない**。公開リポジトリの情報であり、配布物の配信元は GitHub の API ではないので、
  インストールトークンを要らない相手へ送らない ([0015](0015-app-key-storage-and-token-source.md) の「どのリクエストに載せるかは呼ぶ側に見える形で残す」)。
  認証なしの API は 1 時間に 60 回までだが、呼ぶのはランナーを足すときだけなので足りる
- 取得した配布物は `<ランナーの置き場>/.cache/` に残す (100 MB を超えるので、2 つ目以降のインスタンスで取り直さない)。
  残っているファイルも使う前に毎回 SHA-256 を確かめ、古い版の配布物は消す
- 配布物の取得には、**何も届かないまま待つ長さ** (既定 60 秒。`Manager.DownloadIdleTimeout`) の期限を掛ける。
  応答ヘッダーを待つ間から掛かり、本文が届くたびに延びる。過ぎたら打ち切って `ErrDownloadStalled` を返し、
  途中まで書いた一時ファイル (`.download-*`) を消す。全体の上限は置かない (遅い回線でも、届き続けていれば取り終えられる)。
  構成の反映は直列なので、止まった取得を打ち切らないと、次の構成変更にも進めなくなる (#147)。
  打ち切ったあとのやり直しは、失敗した周期として [0024](0024-reconcile.md) の間隔の延長に乗る
- エージェントが `_pochirunner` として起こした `pochi runner-user` (と、それを起こした sudo) を止めるときは、
  SIGKILL ではなく SIGTERM を送る (sudo は子へ中継する)。`runner-user` は SIGINT と SIGTERM で取得を取り消し、
  一時ファイルを片付けて終わる。10 秒 (`WaitDelay`) のうちに終わらなければ SIGKILL で打ち切り、出力も閉じて戻る
- 展開は標準ライブラリ (`archive/tar`) で行い、次の項目があれば止める: 絶対パス、`..` で外を指す名前、
  展開先の外を指すシンボリックリンク・ハードリンク、通常のファイル・ディレクトリ・リンク以外、既にある名前への上書き。
  書き込みは `os.Root` 越しに行い、名前の検査をすり抜けた経路も OS への呼び出しの段で止める。
  権限は所有者の分だけを写す (group と other には何も与えない)

チェックサムと配布物は、どちらも GitHub から TLS 越しに届く。この検査が守るのは取得の途中での破損と、
配信元 (asset の CDN) の中身が API の言う中身と違う場合で、GitHub のリリースそのものが差し替えられた場合は守れない。

### 導入・登録・削除は `_pochi` として行い、管理者権限は使わない

**`internal/runner` の操作 (取得・展開・`config.sh`・ディレクトリの削除) は、すべて `_pochi` の権限で動かす。**

| 案 | 評価 |
|---|---|
| `_pochi` として動かす (`sudo -u _pochi pochi runner add`) | 鍵を読め、ランナーのディレクトリを書け、`config.sh` を root でなく実行できる。**エージェント (`_pochi` の LaunchDaemon) がリコンサイルで同じ関数をそのまま呼べる**。`ghauth` の所有者の検査を緩めずに済む |
| root で動かし、`config.sh` だけ `_pochi` に落とす | 1 コマンドで LaunchDaemon の登録まで進められるが、root が `_pochi` の鍵を読めるよう所有者の検査を緩める必要があり、取得・展開 (ネットワークから来た tar の処理) を root で行うことになる。エージェントからは使えないので、同じ処理に経路が 2 つできる |

- CLI は `pochi runner add | remove | list` を `_pochi` として実行させる。ほかのユーザー (管理者・root) で実行したら、
  行う操作 (`config.sh` の呼び出しはトークンを伏せてそのまま) を表示して、`sudo -u _pochi` を付けて実行し直すよう伝える。
  `--dry-run` は `_pochi` でも表示だけで終わる。**pochi が自分で sudo を呼ばない**のは [0017](0017-launchdaemon-service-layout.md) と同じ
- 管理者権限が要るのは前後の 2 か所だけで、どちらも [0017](0017-launchdaemon-service-layout.md) の「計画として見せてから実行する」に従う
  - 前: `sudo pochi runner setup [--key <秘密鍵>]`。`_pochi` と置き場を用意し (`service.Manager.PlanSetup`)、
    `pochi app create` が管理者の所有で保存した秘密鍵を `/var/pochi/secrets/app-private-key.pem` へ `_pochi` の所有・600 で写す。
    置き場に既に鍵があれば上書きしない。写したあとの元の鍵は、管理者が消す
  - 後: `sudo pochi service install runner/<名前>` (起動)、`sudo pochi service uninstall runner/<名前>` (削除の前に止める)
- `config.sh` に渡す環境変数は、LaunchDaemon に渡すもの (`service.Layout.RunnerJob` の `HOME`・`USER`・`LOGNAME`・`PATH`) にそろえ、
  呼んだプロセスの環境は引き継がない。`config.sh` は実行時の `PATH` をランナーのディレクトリの `.path` に写し取ってジョブの `PATH` に使うので、
  `sudo -u _pochi` を打った管理者のシェルの環境が混ざると、LaunchDaemon として動くときと食い違う。
  このため `internal/runner` は、作業ディレクトリと環境変数を明示して渡す自前の `Commander` を持つ (`service.Commander` は argv だけ)
- 登録・登録解除のトークンは `config.sh` の `--token` で渡す (公式に文書化された渡し方)。実行している数秒の間、同じマシンのほかのユーザーから
  `ps` で見える。トークンは 1 時間で失効し、できるのはその organization へのランナーの登録・解除だけなので、
  [0005](0005-security-baseline.md) の範囲で受け入れる。表示・エラー・印にはトークンを出さない

### インストール ID は保存せず、App の JWT で引く

- `ghauth.OrgInstallationID(ctx, cfg, org)` が、App の JWT で `GET /orgs/{org}/installation` を呼んで ID を返す。
  応答の `app_id` が自分の App ID と合うことも確かめる。App が organization にインストールされていなければ `ghauth.ErrNotInstalled`
- [0016](0016-app-manifest-flow.md) が決めたとおり、インストール ID は設定リポジトリにもマシンにも保存しない。
  秘密ではないが、インストールし直すと変わる値で、App の JWT があればいつでも引き直せる。保存すると「保存した値が古い」という状態が増える
- 使う側は、起動のたびに (CLI ならコマンドのたびに) `OrgInstallationID` → `NewAppTokenSource` の順で `TokenSource` を作る。
  `pochi.yaml` の `runners[].scope` に複数の organization が書かれていれば、organization ごとに作る

### 名前は `<マシン ID>-<連番>` で、空いている最小の連番を使う

- ランナー名・ディレクトリ名・LaunchDaemon の名前を同じにする (`/var/pochi/runners/<マシン ID>-<連番>/`)
- 連番は 1 から数え、**その名前のディレクトリが無い最小の番号**を使う (上限は 999)。印の有無にかかわらず、既にある名前には重ねない。
  確かめるのと作るのを `mkdir` 1 回で済ませるので、並行して実行しても同じ名前を 2 度使わない
- `config.sh` には `--unattended --url https://github.com/<org> --token … --name … --runnergroup … --replace [--labels a,b]` を渡す。
  **`--replace` を付ける**のは、GitHub の側に同じ名前の登録だけが残っていても (前回の失敗や、ディレクトリを手で消した跡) 登録し直せるようにするため。
  名前にマシン ID が入り、マシン ID は organization の中で重ならない約束 ([0011](0011-independent-machines.md)) なので、同じ名前の登録はこのマシンのものとみなす
- runner group は省略すると `Default`。ラベルは追加の分だけを渡し、ランナーが自分で付ける既定のラベル (`self-hosted`・`macOS`・`ARM64` など) は残す
- 指定 (マシン ID・scope・group・labels) は、`internal/config` の `Validate` と同じ規則で確かめる (規則の正本を 1 つに保つ)
- ランナー自身の自動更新は止めない (`--disableupdate` を付けない)

### 印はランナーのディレクトリの中の `.pochi-runner.json`

pochi が作ったランナーのディレクトリには、印のファイルを置く。**印のあるディレクトリだけを pochi のランナーとして扱い、無いものには触れない。**

```json
{
  "version": 1,
  "name": "mac-mini-1-1",
  "machine_id": "mac-mini-1",
  "scope": "org:mylab",
  "group": "lab-default",
  "labels": ["macos", "gpu"],
  "runner_version": "2.338.2",
  "registered": true
}
```

| 案 | 評価 |
|---|---|
| ディレクトリの中のファイル | GitHub に問い合わせずに、このマシンの pochi のランナーと、その scope・group・labels が分かる。消す対象 (ディレクトリ) と印が一緒に動く |
| GitHub の側のラベル (`pochi` など) | 画面で見分けられるが、ワークフローの `runs-on` から指せるラベルが増え、設定の `labels` と実際のラベルが食い違う。手で同じラベルを付けたランナーを pochi のものと誤る。一覧に API が要る |
| ランナー名の形 (`<マシン ID>-<連番>`) だけで見分ける | 印が要らないが、手で同じ形の名前を付けたランナーを消してしまう |

- リコンサイル (#11) は `runner.Manager.List` で印を読み、設定の `runners[]` と比べる。印の `scope`・`group`・`labels` は登録したときの値で、
  GitHub の画面で手で変えられた分は反映しない (設定が正本で、食い違いは作り直しで直す)
- 印は展開のあと・`config.sh` の前に `registered: false` で置き、登録が済んだら `true` に書き換える。
  途中で止まった作りかけも pochi のものだと分かり、`pochi runner remove` で片付けられる
- 印が壊れている・版が知らない・`name` がディレクトリ名と違うときは、飛ばさずに誤りにする (pochi のランナーを黙って見落とさず、別のランナーの登録を消さない)
- **ランナーのディレクトリへ pochi が足すものは、`internal/runner` の `provision` 1 か所で置く。** いまは印だけで、
  job hooks のスクリプトと `.env` ([0007](0007-job-status-from-runner-hooks.md)・#12) もここで置く。
  `config.sh` (が呼ぶ `env.sh`) は既にある `.env` に足りない行を足すだけなので、`config.sh` の前に置いてよい

### 失敗したときの収束

- 登録トークンは、配布物を取りに行く前に取得する (権限の不足が、100 MB を超える取得の前に分かる)
- `Add` が途中で失敗したら、作ったディレクトリを消す。GitHub の側に登録だけが残った場合は、次の `Add` が同じ名前 (空いた最小の連番) を `--replace` で登録し直す
- `Remove` は `config.sh remove --token <remove-token>` で登録を解除してから、ディレクトリを消す。解除に失敗したらディレクトリを残す (原因を直してやり直せる)。
  `registered: false` の作りかけは、GitHub に問い合わせずにディレクトリだけを消す
- `pochi runner remove` は、LaunchDaemon が登録されたままのランナーを消さない (`launchctl print` と plist の有無で確かめる。読むだけなので `_pochi` でもできる)。
  動いたまま消すと、launchd が無くなったディレクトリの `run.sh` を起こし続ける

### 却下した案

- **`ghauth` の所有者の検査を緩めて root でも鍵を読めるようにする**: 上の表のとおり。`_pochi` として動かせば要らない
- **インストール ID を `pochi.yaml` に書く**: [0016](0016-app-manifest-flow.md) で却下済み。`pochi app create` が受け取る値は確かめていない
- **チェックサムをリリースノートの本文から取る**: 本文にも `<!-- BEGIN SHA osx-arm64 -->…<!-- END SHA osx-arm64 -->` の形で載っているが、
  人が読む文章の中の値で、形が約束されていない。API の `digest` は項目として返る
- **配布物を保存せず、毎回取得する**: `count: 2` で同じ 100 MB 超を 2 回取ることになる
- **登録トークンを環境変数 (`ACTIONS_RUNNER_INPUT_TOKEN`) で渡す**: `ps` に出ないが、ランナーのソースにあるだけで、公式の文書には見当たらない。
  公式に文書化されたものだけに依存する ([overview.md](../design/overview.md#設計の方針))
- **`pochi runner add` に `--count` を付ける**: 1 回で 1 インスタンスにし、数を揃えるのはリコンサイル (#11) に任せる。手では必要な回数だけ実行する

## 実機で確かめたこと

#66 の実機確認 (v0.2.1・Apple シリコンの Mac・本番の organization) で、次を確かめた。
ディレクトリを触る操作は、[0036](0036-separate-runner-user.md) のとおり `_pochirunner` として動かしている。

- `sudo -u _pochi` で、ログインシェルが `/usr/bin/false` のユーザーとして pochi を実行できる (`sudo -u _pochi pochi doctor`)
- 上の環境変数だけを渡した `config.sh` が、ジョブのユーザーのホーム (`/var/pochi/runner-home`。0036 で `_pochi` のホームから移した) で登録を終える。
  ただし 0036 で決めた `/var/pochi` の mode では、actions/runner がランナーのディレクトリから `/` までを一覧できずに止まった
  (#94。0036 の「実機で改めたこと」)
- GitHub の側に同じ名前の登録が無いとき、`--replace` を付けた登録は新規に登録する (`pochi init` の 1 つ目と、count を 1 → 2 にしたときの 2 つ目)
- `pochi runner add` の直後の `pochi service install runner/<名前>` で、ランナーが organization の一覧で Idle になる。同じ Mac に 2 つのインスタンスを並べて動かせる
- count を 2 → 1 にすると、`-2` の LaunchDaemon を外してから登録を削除した (エージェントのログに両方が出た)

## 実機で確かめていないこと

[2026-12-14 の取り除き](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7696321514) では、ランナー 2 台とも登録解除とディレクトリの削除に成功した。
うち 1 台は GitHub 側で先に登録を消したとの報告があるが、解除直前の一覧の記録は無い。
登録が既に無いときの `config.sh remove` の分岐 (「Does not exist. Skipping」) を通ったかは未確認。

## 影響

- 手での手順は 4 つのコマンドになる: `sudo pochi runner setup --key …` → `sudo -u _pochi pochi runner add …` → `sudo pochi service install runner/<名前>`、
  外すときは `sudo pochi service uninstall runner/<名前>` → `sudo -u _pochi pochi runner remove …`。1 つにまとめるのは `pochi init` (#8) の仕事
  → 入れる側は `sudo pochi init` にまとめた ([0025](0025-init-and-machine-settings.md))
- `sudo -u _pochi` で実行するので、`pochi` のバイナリは `_pochi` から読めて実行できる場所に置く (`/opt/homebrew/bin`・`/usr/local/bin` など。
  管理者のホームの下に置くと、ホームの権限によっては実行できない)
- エージェントは `_pochi` なので、ランナーの導入・登録・削除は自分でできる。できないのは LaunchDaemon の登録と解除で、
  この部分は、sudoers が許した `pochi service install|uninstall runner/<名前>` を `sudo -n` で呼ぶことにした ([0024](0024-reconcile.md))
- `Remove` は、動いているランナーを止めない。呼ぶ側 (CLI・リコンサイル) が、LaunchDaemon を外してから呼ぶ
- GitHub の側に登録があるのにディレクトリが無いランナー (ディレクトリを手で消した跡) は、pochi からは見えない。
  同じ名前を次に使うときに `--replace` で置き換わるが、使わなければ offline の登録として残る。API での掃除は入れていない
- ランナーが壊れていて `config.sh remove` が失敗し続けると、`Remove` では片付けられない。そのときは GitHub の画面で登録を消し、ディレクトリを手で消す
- 配布物の置き場 (`.cache`) とランナーのディレクトリは、ランナー 1 インスタンスあたり数百 MB を使う
- job hooks の配置 (#12) は入っていない。`provision` に足す

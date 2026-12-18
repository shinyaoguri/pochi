# 0028. 配布はバイナリ 1 つ。`pochi install` が自分を `/usr/local/bin` に置き、`pochi uninstall` が取り除く

## 状態

採用 (2026-12-11)。#57
導入・更新の手順は、[0039](0039-setup-as-single-entry.md) で `sudo pochi setup` にまとめた。`pochi install` は setup の段として残る。
設定リポジトリからの自動更新 ([0045](0045-managed-update.md)) は、root の更新ジョブが取り出した版の `pochi install` を起こす。`install` は更新ジョブの LaunchDaemon もエージェントと一緒に置く
置き場の pochi を `install -S` で写すのをやめ、隣の一時ファイルに権限まで付けてから `mv` で名前を付け替えるようにした ([0061](0061-update-during-jobs.md)。`install -S` は名前を付け替えてから権限を付けるので、その間に job hooks が起こせない)

## 文脈

エージェントがランナーの LaunchDaemon を自分で登録・解除するには `/etc/sudoers.d/pochi` が要る ([0024](0024-reconcile.md)・[0025](0025-init-and-machine-settings.md))。
sudoers を置くのは、pochi のバイナリと、根までのすべてのディレクトリが root の所有で、管理者以外が書けないときだけ
(`service.CheckSudoersBinary`)。Homebrew の `/opt/homebrew/bin` は導入した管理者の所有なので、そこに入れた pochi では sudoers が置かれず、
設定を変えるたびに人が `sudo pochi service install runner/<名前>` を打つことになる。

ここまで、pochi をどこへどう置くかは決まっておらず、README にも導入の手順が無かった。
実機で通して確かめる前に、次を決める。

- 何を配り、どこへ、どの所有者で置くか。更新はどうするか
- `pochi init` の逆 (アンインストール) を 1 つのコマンドにするか (#52 の持ち越し)

## 決定

### 配るのはバイナリ 1 つ。置くのは pochi 自身

- 置き場は `/usr/local/bin/pochi` (`service.Layout.BinPath`)。所有者は `root:wheel`、権限は 755
- **`sudo ./pochi install`** で、いま動いている pochi が自分自身をそこへ写す。同じ内容が置かれていれば何もしない
  - 写すのは `install -S -o root -g wheel -m 755` (一時ファイルに書いてから rename する)。動いているエージェントが開いているバイナリを壊さない
  - `/usr/local/bin` が無ければ `root:wheel 755` で作る。**あるときは所有者を変えない** (Intel の Mac の Homebrew は `/usr/local/bin` を管理者の所有で使っている。
    その Mac では sudoers の条件を満たさないので、`pochi init` が警告を出して sudoers を置かずに進む)
- **更新も同じコマンド**で行う。エージェントが LaunchDaemon として入っていれば、置いたあとに
  `pochi service install agent` と同じ計画を置いた場所のバイナリで作り直し (plist と sudoers が別の場所を指していれば直す)、
  plist が変わらなければ `launchctl kickstart -k` で起こし直す。ランナーは actions/runner なので、pochi の更新では起こし直さない
- **置いてから起こし直すまでに止まっても、同じコマンドのやり直しで続きを行う** (#121)。エージェントが入っていれば、バイナリを置く前に
  更新中の印 `/Library/Logs/pochi/install-pending` (`LogDir` の下) を残し、起こし直した版が動いていると確かめてから消す (下の「更新の確かめと戻し」)。
  やり直しでは、バイナリが同じ内容でも印があれば起こし直しからやり直す。印が無く同じ内容なら何もしない
  (正常な再実行のたびに起こし直さない。人が止めたエージェントも起こさない)
  - 印を `LogDir` に置くのは、pochi のものだけが入る置き場のうち root の所有で隠しユーザーが書けないのがここだけだから。
    root が書く印の名前を、`_pochi` やジョブがシンボリックリンクへ差し替えられない (`DataDir` は `_pochi` の所有)。
    管理者が sudo なしで見られることと、`pochi uninstall` が置き場ごと消すことも都合がよい
  - plist の置き場を読めないときは、エージェントが入っていないと見なさずに止まる (見なすと、置いたバイナリで起こし直さずに終わる)
- **更新の確かめと戻し** (#124)。エージェントが入っていれば、次のようにする
  - 置き換える前に、いまの `BinPath` を隣の `/usr/local/bin/pochi.previous` (`Layout.PreviousBinPath`) へ `install -S -o root -g wheel -m 755` で写す (1 世代だけ)。
    root が実行するものなので、`BinPath` と同じく管理者以外が書けない置き場に置く。`/var/pochi` は `_pochi` の持ち物なので使わない
    (差し替えられると、戻したときに root として実行されてしまう)。印だけが残った再開 (バイナリは置き終わっている) では写さない (残してある直前の版を上書きしない)
  - 起こし直したら (bootstrap か kickstart をしたら)、状態の配信 (`127.0.0.1:27624/v1/state`) を 1 秒ごとに読み、
    `agent.version` が置いた版で、`agent.startedAt` が起こし直す前の時刻以降になるまで最長 60 秒待つ ([state-protocol.md](../design/state-protocol.md))。
    起動時刻も見るのは、古いプロセスの応答を成功にしないためと、手元のビルドは版がどれも `0.0.0` で版だけでは見分けられないため
  - 起こし直しか確かめが失敗したら、`pochi.previous` を `BinPath` へ戻し、**戻したバイナリ自身に** `pochi service install agent` を実行させて
    plist と sudoers をその版の形で作り直し、`kickstart -k` で起こし直して同じように確かめる。新しい版は、古い版の書式を知らなくてよい。
    戻す前に、`pochi.previous` が sudoers で許すバイナリと同じ検査 (`CheckSudoersBinary`) を通ることを確かめる。
    #124 より前の版は状態に `agent` を載せないので、戻した版は応答があれば動いているとする
  - **戻せても、更新は失敗なので終了コード 1** にする。失敗の理由・戻した結果・動いている版・ログの場所を表示する。戻せたら印を消す
    (次に新しい版で `pochi install` すれば、もう一度更新を試みる)。直前の版が無い (初めて置いたとき) か、戻すのも失敗したら、
    印を残して終了コード 1 にし、同じコマンドのやり直しで起こし直しから続けられることを表示する
  - 配布物の取得と検証、GitHub の一時障害との区別は、取得そのものを作る #126 で扱う
- **旧版に戻せない移行は、`pochi install` では行わない。** そういう移行 (置き場やマシン側の設定の書き換え) が要るときは `pochi init` で行い、
  `install` は古い置き方を見つけたら何も変えずに止まる (ランナーの置き場をユーザーで分けたときの `legacyRunnersDir` がこの形)。
  こうしておけば、`install` の失敗はいつでも直前の版へ戻せる。移行を前もって見つける仕組み (置き場の版を記録するなど) は、最初にそういう移行が要るときに作る
- それまでは GitHub Releases に配布物を置かない。手元で `go build ./cmd/pochi` したものを入れる (cgo を使うので macOS の上でビルドする)。
  リリースの仕組み (版の正本・配布物・チェックサム) は別に決める → [0031](0031-release-by-tag-and-github-releases.md) で決めた

### `sudo pochi uninstall` で、`pochi init` と `pochi install` の逆を行う

順は、止める → GitHub の登録を解く → 消す。

1. エージェントの LaunchDaemon と sudoers を外す。先に外すのは、外している間にリコンサイルがランナーを戻さないようにするため
2. ランナーの LaunchDaemon を外す (plist が置かれている pochi のサービスすべて)
3. 置き場のランナーのうち登録済みのものを、`_pochi` として `pochi runner remove --app-id <App ID> <名前>...` で GitHub から外す。
   App の ID は `machine.json` から読む
4. `/var/pochi` (ランナー・秘密鍵・設定の写し)・`/Library/Logs/pochi`・`_pochi` ユーザーとグループ・`/usr/local/bin/pochi` と `pochi.previous` を消す

- 消したものは戻せないので、行う操作をすべて表示してから `[y/N]` で確かめる。`--yes` で確かめずに進む。`--dry-run` は表示だけ
- **ジョブを実行中のランナーがあれば、確かめる前に、何も変えずに止まる** (#294)。LaunchDaemon の入ったランナーについて、`pochi init` がランナーを入れ直す前と同じ判定
  (設定の同期がランナーを外すときの判定をエージェントに問い合わせる。#248) を使い、分からないだけなら最長 30 秒問い合わせ直す。
  busy か、確かめられなければ止めて、`pochi maintenance on` ([0060](0060-maintenance-drain.md)) を案内する。
  エージェントが動かない環境を取り除くために、問い合わせずに進む `--skip-job-check` を持つ。LaunchDaemon の入ったランナーが無ければ問い合わせない
- **3 が失敗したら、4 を行わずに止める。** 秘密鍵とランナーのディレクトリが残るので、直して同じコマンドをやり直せる。
  GitHub に届かない・鍵が無いなど、解除をあきらめるときは `--keep-registrations` で 3 を飛ばし、最後に残った登録と消し方を表示する
- 登録済みのランナーがあるのに `machine.json` が無ければ (App の ID が分からない)、何もせずに止めて `--keep-registrations` を案内する
- バイナリは、`BinPath` と `PreviousBinPath` にある root の所有の通常のファイルだけを消す (同じ場所に別の手段で入れたものには触れない)
- 丸ごと消す置き場 (`DataDir`・`LogDir`) は、正規化済みの絶対パスで 2 階層以上のものだけを受け付ける (`Layout` の取り違えへの備え)。
  `rm -R` はシンボリックリンクをたどらないので、`_pochi` が中に置いたリンクの先は消さない
- **GitHub App と設定リポジトリは消さない。** App の削除は organization の管理者の操作で、設定リポジトリは pochi の持ち物ではない
  ([0025](0025-init-and-machine-settings.md) の「設定リポジトリは人が作る」)。消し方 (URL) を最後に表示する

## 検討した案

- **pkg (`/usr/local/bin` へ入れるインストーラ)**: 不採用。Developer ID の署名と公証が無いと、ブラウザで取った pkg は Gatekeeper に止められる。
  署名の仕組みを持つまでは、手元でビルドしたバイナリか curl で取ったバイナリ (quarantine の印が付かない) のほうが通しやすい。
  pkg にしても置く場所と所有者は同じなので、配布の形を後で pkg に替えてもこの ADR の置き場は変わらない
- **Homebrew の formula**: 不採用。置き場が管理者の所有になり、sudoers の条件を満たさない
- **`go install` で入れる**: 不採用。`$GOPATH/bin` は利用者の所有で、sudoers の条件を満たさない
- **シェルスクリプト (`install.sh`) で写す**: 不採用。pochi のバイナリが既に root で動く操作 (`Commander` を通した計画と実行) を持っているので、
  同じ見せ方 (計画を表示してから実行) で書ける。スクリプトを足すと、検査と表示が 2 か所に分かれる
- **アンインストールで GitHub App も消す**: 不採用。App の削除には、マシンに置いた鍵の権限 (Contents・Actions の read、Self-hosted runners の write) を超える
  organization の管理者の操作が要る

## 実機で確かめたこと

2026-12-14 に Apple シリコンの Mac で手元のビルド (`4c6ebee`) を使った。

- [更新](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7696105781) で、エージェントが新しい版で応答し、`pochi.previous` に v0.2.1 が残った。
  起動直後に終了する版を置くと、約 60 秒後に直前の版に戻り、エージェントが応答した。`install-pending` は残らなかった
- [取り除き](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7696321514) では、ランナー 2 台の登録を解除してから sudoers を外した。
  LaunchDaemon・置き場・ログ・専用ユーザーとグループ・バイナリの削除も確かめた
- [作り直し](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7696858136) で、`_pochi` と `_pochirunner` はそれぞれ元の UID・GID を使い直し、
  `/usr/local/bin/pochi` は `root:wheel` の 755 になった。親の `/usr/local/bin` は既にあった

## まだ確かめていないこと

- [0061](0061-update-during-jobs.md) の `mv` による置き換えの最中も、ジョブの開始 hook が失敗しないこと
- `/usr/local/bin` が無い Apple シリコンの Mac で、作った置き場が `CheckSudoersBinary` を通ること (`/usr/local` は root の所有のはず)
- 実機で、ジョブの実行中の `pochi uninstall` が何も変えずに止まり、エージェントが止まっているときは `--skip-job-check` で進めること (#294)

## 影響

- 導入は「ビルドする → `sudo ./pochi install` → `sudo pochi init --org <org>`」の 3 手になる。手順は [docs/guide/install.md](../guide/install.md)
  → 配布物を用意したあとは `sudo ./pochi setup --org <org>` の 1 手にした ([0039](0039-setup-as-single-entry.md))
- [0025](0025-init-and-machine-settings.md) の「影響」の 2 つ (配布のしかたを決めるときに `/usr/local/bin` に root の所有で置く・アンインストールが 1 つのコマンドになっていない) が解ける
- `/usr/local/bin` を管理者の所有で使っている Mac (Intel の Mac の Homebrew) では、`pochi install` しても sudoers は置かれない。
  → [0037](0037-apple-silicon-only.md) で Intel の Mac を対象から外したので、起きなくなった。
  その Mac では、設定を変えるたびに `sudo pochi service install runner/<名前>` を手で打つ

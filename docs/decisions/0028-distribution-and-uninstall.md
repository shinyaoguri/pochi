# 0028. 配布はバイナリ 1 つ。`pochi install` が自分を `/usr/local/bin` に置き、`pochi uninstall` が取り除く

## 状態

採用 (2026-12-11)。#57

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
  更新中の印 `/Library/Logs/pochi/install-pending` (`LogDir` の下) を残し、起こし直し (plist が変わったときは登録) が済んでから消す。
  やり直しでは、バイナリが同じ内容でも印があれば起こし直しからやり直す。印が無く同じ内容なら何もしない
  (正常な再実行のたびに起こし直さない。人が止めたエージェントも起こさない)
  - 印を `LogDir` に置くのは、pochi のものだけが入る置き場のうち root の所有で隠しユーザーが書けないのがここだけだから。
    root が書く印の名前を、`_pochi` やジョブがシンボリックリンクへ差し替えられない (`DataDir` は `_pochi` の所有)。
    管理者が sudo なしで見られることと、`pochi uninstall` が置き場ごと消すことも都合がよい
  - plist の置き場を読めないときは、エージェントが入っていないと見なさずに止まる (見なすと、置いたバイナリで起こし直さずに終わる)
  - 新しい版が起動して応答できるかの確かめと、だめなときに前の版へ戻すことは、ここでは行わない (#124)
- それまでは GitHub Releases に配布物を置かない。手元で `go build ./cmd/pochi` したものを入れる (cgo を使うので macOS の上でビルドする)。
  リリースの仕組み (版の正本・配布物・チェックサム) は別に決める → [0031](0031-release-by-tag-and-github-releases.md) で決めた

### `sudo pochi uninstall` で、`pochi init` と `pochi install` の逆を行う

順は、止める → GitHub の登録を解く → 消す。

1. エージェントの LaunchDaemon と sudoers を外す。先に外すのは、外している間にリコンサイルがランナーを戻さないようにするため
2. ランナーの LaunchDaemon を外す (plist が置かれている pochi のサービスすべて)
3. 置き場のランナーのうち登録済みのものを、`_pochi` として `pochi runner remove --app-id <App ID> <名前>...` で GitHub から外す。
   App の ID は `machine.json` から読む
4. `/var/pochi` (ランナー・秘密鍵・設定の写し)・`/Library/Logs/pochi`・`_pochi` ユーザーとグループ・`/usr/local/bin/pochi` を消す

- 消したものは戻せないので、行う操作をすべて表示してから `[y/N]` で確かめる。`--yes` で確かめずに進む。`--dry-run` は表示だけ
- **3 が失敗したら、4 を行わずに止める。** 秘密鍵とランナーのディレクトリが残るので、直して同じコマンドをやり直せる。
  GitHub に届かない・鍵が無いなど、解除をあきらめるときは `--keep-registrations` で 3 を飛ばし、最後に残った登録と消し方を表示する
- 登録済みのランナーがあるのに `machine.json` が無ければ (App の ID が分からない)、何もせずに止めて `--keep-registrations` を案内する
- バイナリは、`BinPath` にある root の所有の通常のファイルだけを消す (同じ場所に別の手段で入れたものには触れない)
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

## まだ確かめていないこと

- 実機で `install -S` が、動いているエージェントのバイナリを置き換えても、エージェントが落ちずに `kickstart -k` で新しいバイナリへ移ること
- `/usr/local/bin` が無い Apple シリコンの Mac で、作った置き場が `CheckSudoersBinary` を通ること (`/usr/local` は root の所有のはず)
- `dscl . -delete` で `_pochi` を消したあと、同じ UID・GID を次の `pochi init` が使い直せること

## 影響

- 導入は「ビルドする → `sudo ./pochi install` → `sudo pochi init --org <org>`」の 3 手になる。手順は [docs/guide/install.md](../guide/install.md)
- [0025](0025-init-and-machine-settings.md) の「影響」の 2 つ (配布のしかたを決めるときに `/usr/local/bin` に root の所有で置く・アンインストールが 1 つのコマンドになっていない) が解ける
- `/usr/local/bin` を管理者の所有で使っている Mac (Intel の Mac の Homebrew) では、`pochi install` しても sudoers は置かれない。
  → [0037](0037-apple-silicon-only.md) で Intel の Mac を対象から外したので、起きなくなった。
  その Mac では、設定を変えるたびに `sudo pochi service install runner/<名前>` を手で打つ

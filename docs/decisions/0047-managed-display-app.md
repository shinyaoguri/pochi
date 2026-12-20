# 0047. 表示専用ユーザーを使う Mac でだけ、pochi が本体と同じ版の表示アプリを pochi の置き場に置き、本体の更新に合わせて入れ替える

> [0386](0386-standalone-menubar.md) で一部変更。旧アプリの配布と自動更新を終了。

## 状態

採用 (2026-12-14)。#220。[0046](0046-display-user-kiosk.md) の「pochi.app は置かない」と LaunchAgent の起動先を改める。
[0045](0045-managed-update.md) が範囲外にした表示アプリの更新を、本体の更新の後段として決める。
実機での確かめは「まだ確かめていないこと」に残す

## 文脈

表示アプリ (`pochi.app`) は、人が配布物を取って `/Applications` に置き、更新も人が置き換える ([display-app.md](../guide/display-app.md))。
pochi 本体は `pochi setup` が取得・照合して置き ([0039](0039-setup-as-single-entry.md))、設定リポジトリで選んだ版へエージェントが更新する ([0045](0045-managed-update.md))。

表示専用ユーザー ([0046](0046-display-user-kiosk.md)) を使う Mac では、表示アプリがその Mac の常時表示の要になる。
いまの `pochi display-user on` は `.app` があるか (と Info.plist の `PochiKioskUser`) を確かめるだけで、本体だけが更新されて `.app` が古いまま残ると、
新しい表示の機能が届かない。手元に保守の人がいない Mac ほど、この食い違いに気付きにくい。

一方で、`.app` はログインしたユーザーのセッションで動き、`/Applications` は管理者なら誰でも書ける。人が置いたもの・手元でビルドしたものもある。
次を決める。

- どの Mac に置くか。表示を使わない Mac をどう扱うか
- どこに置き、誰が置くか。人が置いたものとどう分けるか
- 版をどう選ぶか。いつ置き、本体の自動更新に含めるか
- 動いている `.app` と、ログイン中のユーザーをどう扱うか。置けなかったときにどうするか

前提として、リリースの配布物には `pochi-app-macos-arm64.zip` がすでにあり、署名した `SHA256SUMS` にも行がある ([0045](0045-managed-update.md))。
`.app` の Info.plist の `CFBundleShortVersionString` はリリースの版になる (`scripts/build-app.sh --version`)。

## 決定

### 置くのは、表示専用ユーザーを使う Mac だけ

- 対象は、マシン側の設定 (`machine.json`) の `display_user` が `true` の Mac。`sudo pochi display-user on` で使うことにした Mac で、新しい設定は足さない
- **それ以外の Mac では、pochi は表示アプリを置かない・消さない・入れ替えない。** 普段使いのユーザーで表示アプリを使う Mac は、これまでどおり人が `/Applications` に置いて更新する
- キオスクにしない Mac も pochi に揃えさせたいとわかったら、明示して有効にする設定を後から足す (この ADR の置き場と取り方をそのまま使える)

### 置き場は root の所有の pochi の置き場。人が置いたものには触らない

`/Library/Application Support/pochi/pochi.app` に置く (`service.Layout.DisplayApp`)。

| 場所 | 所有と権限 |
|---|---|
| `/Library/Application Support/pochi` | root:wheel・755 |
| `pochi.app` の中 | root:wheel。ディレクトリと実行ファイルは 755、ほかは 644 |

- `/Applications/pochi.app` は人の持ち物として扱い、pochi は読みも書きもしない。同じ Mac に両方あってもよい
- 表示専用ユーザーの LaunchAgent は、この置き場の実行ファイル (`Contents/MacOS/PochiDisplay`) を直に指す。launchd が起こすので `/Applications` にある必要はない
- root の所有にするのは、`pochi-display` (管理者でない) にも `_pochi` にも書き換えさせないため。`/var/pochi` (`_pochi` の持ち物) には置かない。
  `_pochi` が書けると、ログイン画面の先で動くコードを `_pochi` が差し替えられる

### 版は本体に揃え、署名した SHA256SUMS で確かめる

- 置く版は、**置き場の pochi 本体 (`/usr/local/bin/pochi`) と同じ版**。表示アプリ用の版の指定は作らない
- `internal/dist` が `pochi-app-macos-arm64.zip` を扱う。`SHA256SUMS` を署名で確かめ、zip をその行と照合してから展開する。**本体と同じく、確かめられなければ何も置かない**
- 展開は標準ライブラリの `archive/zip` を `os.Root` の上で行う。中身はちょうど `pochi.app/` の下の通常ファイルとディレクトリだけで、リンクなどほかの種類があれば `ErrBroken`。
  大きさの上限を持つ。`ditto` を使わないのは、取り出しを Linux でもテストするため
- 展開したあと、置く前に確かめる: `codesign --verify --strict --deep` が通る・Info.plist のバンドル ID が `io.github.shinyaoguri.pochi.display`・
  `CFBundleShortVersionString` が求めた版・`PochiKioskUser` が `true`。合わなければ何も置かない
- **手元でビルドした pochi (`0.0.0` など) は取りに行かない** ([0039](0039-setup-as-single-entry.md)・[0045](0045-managed-update.md) と同じ)。
  置き場に表示アプリがあれば版を比べずにそのまま使い、無ければ止まって、`app/build/pochi.app` を置く手順を示す

### 置く時機

| いつ | 誰が | 何をする |
|---|---|---|
| `sudo pochi display-user on` | root | 無いか版が違えば取って置く。いまの「無ければ止まる」を置き換える。ネットワークを使う |
| `sudo pochi setup` (表示専用ユーザーの段) | root | `display-user on` を起こし直すので、上と同じ |
| 自動更新 (`pochi update run`) で本体を「適用済み」にしたあと | root の更新ジョブ | 置いた版の `pochi display-user refresh` を起こす |

- `pochi display-user refresh` は隠しサブコマンドで、root でだけ動き、**対話しない・アカウントを作らない**。`display_user` が `true` で、
  pochi の印のある管理者でないアカウントがあるときだけ、表示アプリと LaunchAgent の plist を置き場の版に揃える。それ以外は何もせずに 0 で終わる。
  更新ジョブには端末が無いので、パスワードを聞く `display-user on` は呼ばない
- 置き方は、更新ジョブを起こした古い版ではなく、**置いた新しい版のコード**が決める (`/usr/local/bin/pochi display-user refresh` を子プロセスで起こす)
- sudoers の規則は増やさない。root で動くのは `display-user on`・`setup`・更新ジョブだけ

### 入れ替えと、動いている表示アプリ

- 置き場と同じボリュームの、root だけが入れる一時ディレクトリ (`/Library/Application Support/pochi/.staging-*`。700) に取得・展開して確かめ、
  いまの `pochi.app` を退け、新しいものを rename で置いてから、退けたものを消す。確かめる前には、いまの `pochi.app` に触らない
- `pochi-display` がログイン中で LaunchAgent が読み込まれていれば、入れ替えたあとに起こし直す
  (`launchctl kickstart -k gui/<uid>/<ラベル>`。plist も変えたときは `bootout` してから `bootstrap` で読み込み直す)。全画面は 10 秒ほど途切れる
- ほかのユーザーのセッションは対象外。pochi の置き場の表示アプリを起こすのは、`pochi-display` のセッションの LaunchAgent だけ
  (ほかのユーザーのセッションでは、アプリが何もせずに終わる。[0046](0046-display-user-kiosk.md))

### 置けなかったとき

- **表示アプリを置けなくても、本体の更新は戻さない**。監視とジョブのほうが要で、表示のために止めない。
  `update-result.json` の結果は本体のものだけのまま ([0045](0045-managed-update.md) の表は変えない)。表示アプリの失敗は更新ジョブのログ (`update.log`) に残す
- 食い違いは `pochi doctor` の項目 `display-app-version` で警告する: `display_user` が `true` なのに、置き場に表示アプリが無いか、版が本体と違う
  (本体が手元のビルドなら版は比べない)。`pochi display-user status` にも、置いた表示アプリの版と本体の版を出す。直すのは `sudo pochi setup`
- 置けなかった版を、エージェントが自分で何度も置き直すことはしない (要求は本体の版が変わるときだけ。[0045](0045-managed-update.md))

### 解除とアンインストール

`sudo pochi display-user off` と `sudo pochi uninstall` は、LaunchAgent とあわせて置き場の表示アプリ (と `/Library/Application Support/pochi`) を消す。
リリースから取り直せるので、アカウント ([0046](0046-display-user-kiosk.md)) と違って残さない。`/Applications/pochi.app` には触らない。

## 検討した案

| 案 | 評価 |
|---|---|
| キオスクにしない Mac にも、明示のオプトイン (`sudo pochi display-app on` など) を最初から足す | 使う場面がまだ無い。この ADR の形のまま後から足せる |
| `/Applications/pochi.app` がリリース版なら、どの Mac でも入れ替える | 人が置いたものを黙って書き換える。印の無いものには触らない ([0046](0046-display-user-kiosk.md)) と合わない |
| すべての Mac に置く | 表示を使わない Mac に、頼んでいないアプリが増える |
| `/Applications/pochi.app` に置く (Issue の最初の案) | 人が置いたもの・手元のビルドと取り合いになる。印を付けようにも、中を変えると署名が壊れる |
| 表示アプリの版を `pochi.yaml` に足す | 本体とずれる組み合わせを増やすだけで、選びたい場面が無い |
| 表示アプリを置けなければ、本体の更新も戻す | 表示のために監視とジョブを古い版に留める |
| エージェント (`_pochi`) が取得して置く | ログイン画面の先で動くコードを `_pochi` に書かせることになる。取得と確かめは root が自分で行う ([0045](0045-managed-update.md) と同じ理由) |
| 本体と表示アプリを 1 つの配布物にまとめる | `setup.sh` と `internal/dist` の取り出しが変わり、表示を使わない Mac にも配る |
| zip の展開に `ditto` を使う | Linux の CI で取り出しをテストできない。`.app` にはリンクも拡張属性も要らない |
| 更新ジョブが古い版のコードのまま表示アプリを置く | 表示アプリの置き方を変えた版に移るとき、古い置き方が残る |

## まだ確かめていないこと

実機で確かめる。手順は `docs/guide/real-machine-check.md` に残す。

- 更新ジョブ (launchd の root) と `sudo` した root が、macOS の「アプリ管理」(App Management) の保護に止められずに、置き場の `.app` を入れ替えられること
- 版ごとに ad-hoc 署名が変わっても、loginwindow へのログアウトの依頼 (オートメーションの許可) が通り続けること
- 入れ替えたあとの起こし直しで、10 秒ほどで全画面に戻ること。plist を変えたときの `bootout`・`bootstrap` が、ログイン中のセッションで通ること
- `curl` 以外で取った (`quarantine` の印の無い) ad-hoc 署名の `.app` を、launchd から起こせること

## 影響

- 表示専用ユーザーを使う Mac では、表示アプリの取得と更新を人がしなくてよくなる。本体を更新すれば、表示アプリも同じ版になる
- `pochi display-user on` がネットワークを使うようになり、取得の失敗 (GitHub に届かない・署名が合わない) で止まることがある
- 表示専用ユーザーの LaunchAgent の起動先が `/Applications/pochi.app` から `/Library/Application Support/pochi/pochi.app` に変わる。
  置き直しは `sudo pochi setup` (か更新ジョブ) が行う
- 表示アプリと同じバンドル ID の `.app` が、同じ Mac に 2 つあることがある (人が `/Applications` に置いたものと、pochi の置き場のもの)
- `pochi doctor` に項目 `display-app-version` が増える ([0032](0032-doctor.md) の表)

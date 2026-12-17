# 表示アプリ

ランナーにした Mac のメニューバーに、ランナーの状態を示す足あとが出ます。キャラクターを全画面で表示することもできます。
作り方の根拠は [ADR-0029](../decisions/0029-display-app-shell.md) にあります。

## メニューバーだけで使う

この Mac に[表示アプリを入れて](#入れる)開き、Esc で全画面を閉じます。足あとのメニューで「起動したら全画面で表示」をオフ、
「ログイン時に起動」をオンにすると、次のログインからは足あとだけが出ます。アプリを終了してもランナーは動き続けます。

| 足あとの色と印 | この Mac のランナー |
|---|---|
| 緑の ✓ | 全台が待機中 |
| 青の ▶ | 1 台以上がジョブを実行中 |
| オレンジの ! | 一部が GitHub に未接続 |
| 赤の × | 全台が GitHub に未接続 |
| グレーの ? | 未確認のランナーがある、0 台、またはエージェントから状態を取得できない |

複数の状態が混ざると、未接続、未確認、実行中の順に優先して表示します。足あとにポインタを合わせると台数が分かり、
クリックすると各ランナーの名前と状態が分かります。メニューでは実行中は青、待機中は緑、未接続は赤、未確認はグレーで表示します。
足あとがオレンジのときは、メニューで赤い「未接続」のランナーを確認してください。グレーのときはメニューで理由を確認できます。
アプリは約 5 秒ごとに状態を取得します。GitHub の接続状況がエージェントに反映されるまで、通常は最長 1 分ほどかかります。
プロセス自体の起動はターミナルで `pochi service status` を実行して確認できます。

## 今日と今週のジョブを見る

標準の画面の左下に、この Mac の全ランナーで完了したジョブを並べます。「今日」は今日の 0 時から、「今週」は月曜の 0 時からで、今週には今日も含みます。
この Mac の時刻を使い、5 分ごとと日付が変わったときに更新します。

- 横棒は完了したジョブの結果の割合です。色は下の行の印と対応します。「その他」と「結果不明」は該当するジョブがあるときだけ出ます
- 「中央値」はジョブの実行時間で、測れたものが 5 件未満なら「—」です。「稼働率」は接続中のランナーがジョブを実行していた時間の割合で、計算できなければ「—」です
- 記録がないときや、計測できず完了も確認できないときは「記録なし」「未計測」と出ます。「一部未計測」は記録を始める前や観測できなかった時間を含みます

[pochi stats](stats.md) と同じ集計を使います。別の端末からの閲覧、切断中、集計を取得できないとき (古いエージェントなど) はパネルが出ません。
`display.json` で `layers` を指定している場合は、配列に `{ "use": "stats" }` を追加すると表示できます。

## Mac 全体の負荷を見る

標準の画面では、右下に全コアを合わせた CPU 使用率と、使用中のメモリ / 物理メモリの総量 (GiB) が出ます。
ジョブ以外のアプリや macOS の分も含みます。古いエージェントからメモリの総量が届かないときは使用率 (%) を出します。

折れ線は左が 60 秒前、右が現在です。下端が 0%、上端が 100% で、メモリは上端が物理メモリの総量です。
画面を開いてから履歴がたまり、計測前やエージェントとの切断中はパネルが消えます。再接続すると、切れていた区間は空白になります。

メモリの行には、スワップを使っている間はその量 (「スワップ 1.5 GiB」) を、スワップへ書き出している間はその速さ (「書き出し 4.0 MiB/s」) を添えます。
macOS は空いたメモリをキャッシュや圧縮に使うので、使用量が多いだけでは足りないとは限りません。書き出しが続くなら、同時に動かすジョブを減らす目安になります。

「作業先の空き」は、ジョブの作業先 (`/var/pochi/jobs` と `/var/pochi/runners`) があるボリュームに、いま書ける量です (`df` の Available と同じ)。
右には、画面にためた最も古い時点 (最大 60 秒前) からの増減を出します。同じボリュームの他のファイルやスワップでも減ります。
エージェントが値を確かめられないとき (古いエージェント・取得に失敗し続けているとき) は、その行や添え書きを出しません。0 や余裕ありの意味ではありません
([ADR-0051](../decisions/0051-swap-and-work-volume.md))。

`display.json` に自分で `layers` を書いている場合は、表示したいときに `{ "use": "usage" }` を配列に追加します。

## 前提

- macOS 15 以上
- 状態を出すには、その Mac で `pochi agent` が動いていること ([install.md](install.md))。止まっている間も、つながっていない様子を描き続けます

## 入れる

配布物を取るか、手元でビルドして、`/Applications` に置きます。
[Releases](https://github.com/shinyaoguri/pochi/releases) に版が 1 つも無い間は、配布物はまだありません。「手元でビルドする」へ進んでください。

### 配布物を取る

このページは main の版で、次のリリースに合わせて書き換わります。配布物の名前が、公開中の版と違うことがあります。
公開中の版を入れるときは、[最新のリリース](https://github.com/shinyaoguri/pochi/releases/latest) で版 (`v0.2.1` の形) を確かめ、その版のタグの表示アプリの手順
(`https://github.com/shinyaoguri/pochi/blob/<版>/docs/guide/display-app.md`) に従ってください。
タグのページでこれを読んでいるなら、このまま進めます。

Apple シリコンの Mac 用です。空のディレクトリで行います。

```bash
curl -fLO https://github.com/shinyaoguri/pochi/releases/latest/download/pochi-app-macos-arm64.zip
```

```bash
curl -fLO https://github.com/shinyaoguri/pochi/releases/latest/download/SHA256SUMS
```

チェックサムを確かめます。`pochi-app-macos-arm64.zip: OK` と出なければ、使わずに取り直します。

```bash
shasum -a 256 --ignore-missing -c SHA256SUMS
```

```bash
ditto -x -k pochi-app-macos-arm64.zip /Applications
```

### 手元でビルドする

Xcode Command Line Tools (Swift 6.2 以上) が要ります。リポジトリの中で行います。

```bash
./scripts/build-app.sh
```

`app/build/pochi.app` ができます (ビルドした Mac の CPU 用)。

```bash
ditto app/build/pochi.app /Applications/pochi.app
```

### 開く

```bash
open /Applications/pochi.app
```

開くと全画面表示が始まります。**Esc で終わります** (アプリはメニューバーに残ります)。

Apple の公証が無いので、ブラウザや AirDrop で受け取ったものは Gatekeeper に止められます。`curl` で取るか、
チェックサムを確かめて `/Applications` に置いたあとに `xattr -dr com.apple.quarantine /Applications/pochi.app` で印を外します。

## メニュー

メニューバーの足あとのアイコンから選びます。

| 項目 | 内容 |
|---|---|
| 全画面表示を開始 / 終了 | 起動中のアプリをもう一度開いても始まる |
| 表示するディスプレイ | 「自動」は主ディスプレイ。選んだものが外れている間は主ディスプレイに出し、つなぎ直すと戻る |
| 起動したら全画面で表示 | 既定でオン |
| ログイン時に起動 | 既定でオフ。オンにすると、システム設定の「ログイン項目」に載る |

常時表示にするには、「ログイン時に起動」をオンにし、その Mac を自動ログインにします。
全画面の間は、ディスプレイのスリープを止めます (`pmset -g assertions` に `pochi full-screen display` と出ます)。

## メニューに無い設定

`defaults write io.github.shinyaoguri.pochi.display <名前> <値>` で変え、全画面表示を始め直すと効きます。
メニューバーに反映するにはアプリを起動し直します。消すときは `defaults delete` です。

| 名前 | 内容 |
|---|---|
| `agentURL` | 状態を読むエージェント。既定は `http://127.0.0.1:27624` |
| `rendererURL` | 同梱のものの代わりに読み込む renderer の URL (http か https)。エージェントの `--allow-origin` でそのオリジンを許可する |
| `mock` | エージェントにつながず、モックの筋書きを流す (`demo` など)。足あとはグレーの ? になり、メニューにモック表示中と出る |

起動引数でも渡せます (その起動の間だけ効く)。

```bash
open /Applications/pochi.app --args -mock demo
```

## 表示専用ユーザーで常時表示する

ランナーの Mac を誰でも触れる場所に置くときは、管理者でない表示専用ユーザー `pochi-display` のセッションでだけ、
閉じられない全画面にできます ([ADR-0046](../decisions/0046-display-user-kiosk.md))。ほかのユーザーでは、ここまでの動き (Esc で終わる) のままです。

### 使う

この Mac を `pochi setup` で導入してから行います。表示アプリを自分で置く必要はありません。

```bash
sudo pochi display-user on
```

次のことを行います ([ADR-0047](../decisions/0047-managed-display-app.md))。

- 表示アプリを、この pochi と同じ版のリリースから取り、署名と `SHA256SUMS` で確かめて `/Library/Application Support/pochi/pochi.app` に置きます
  (root の所有で、`pochi-display` には書き換えられません)。「入れる」で `/Applications` に置いたものには触りません
- 管理者でないアカウント `pochi-display` を作ります (パスワードを聞かれます。pochi は受け取りも保存もしません)
- ログインのたびに表示アプリを起こす LaunchAgent (`/Library/LaunchAgents/io.github.shinyaoguri.pochi.display-user.plist`) を置きます

`--dry-run` を付けると、行う操作を表示するだけです (取得もしません)。もう一度打っても、済んでいるものは変えません。`sudo pochi setup` も、使っている間は同じ段を確かめ直します。
手元でビルドした pochi は表示アプリを取りに行きません。`./scripts/build-app.sh` で作った `app/build/pochi.app` を、
`sudo mkdir -p "/Library/Application Support/pochi" && sudo ditto app/build/pochi.app "/Library/Application Support/pochi/pochi.app"` で置いてから打ちます。

- 同じ名前の、pochi が作っていないアカウントがあれば、何も変えずに止まります
- 誰を自動ログインにするかは変えません。起動したら表示させたいときは、システム設定の「ユーザとグループ」で `pochi-display` を自動ログインにします
  (FileVault が有効な Mac では、macOS が自動ログインを使わせません。起動のたびに誰かがロックを解除してから `pochi-display` でログインします)
- 様子は `pochi display-user status` で見られます (置いた表示アプリと pochi の版も出ます)

### 表示アプリの更新

表示専用ユーザーの表示アプリは、pochi 本体と同じ版に揃います。人が入れ替える必要はありません。

- `sudo pochi setup` で本体の版を変えると、表示アプリも同じ版を取り直して置きます
- 設定リポジトリで選んだ版へ本体が自動で更新されると ([update.md](update.md))、そのあとで表示アプリも同じ版に揃えます
- `pochi-display` がログイン中なら、入れ替えたあとに表示アプリを起こし直します (全画面が 10 秒ほど途切れます)
- 表示アプリを置けなくても、本体の更新は戻しません。揃っていなければ `pochi doctor` の「表示専用ユーザーの表示アプリの版」が警告になり (`pochi display-user status` でも版の違いが分かります)、`sudo pochi setup` で揃えます

### 専用ユーザーのセッションでの動き

専用ユーザーのセッションでは、次のように動きます。

- ログインすると、アプリを開かなくても全画面表示が始まります。落ちても 10 秒ほどで戻ります
- Esc・⌘Q・⌘Tab・⌥⌘Esc ではデスクトップに戻りません。メニューバーの足あとのアイコンも出ません
- 保守のときは Esc を押し、管理者の名前とパスワードを入れると、このセッションからログアウトします。取り消すと全画面に戻ります。
  ジョブと監視はログアウトしても続きます
- 画面のロック (⌃⌘Q) と、ロック画面からほかのユーザーへの切り替えは止められません (ADR-0046 の「macOS で止められないもの」)

### やめる

```bash
sudo pochi display-user off
```

LaunchAgent を外し (`pochi-display` がログイン中なら、その表示アプリも止めます)、pochi が置いた表示アプリ (`/Library/Application Support/pochi`) を消し、マシン側の設定を戻します。
アカウントはホームごと消すことになるので消しません。要らなければ `sudo sysadminctl -deleteUser pochi-display` で消します。
`sudo pochi uninstall` も LaunchAgent と pochi が置いた表示アプリを外し、アカウントは残します。

### 落ち続けるとき

表示アプリが起動直後に落ち続けると、launchd が 10 秒おきに起こし直す間、`pochi-display` のデスクトップが見えます
(管理者ではないので、管理者の操作はできません)。ほかのユーザーでログインするか SSH から `sudo pochi display-user off` で止め、
`log show` (「うまくいかないとき」) で理由を確かめます。

## 更新する・取り除く

ここは「入れる」で自分で置いた表示アプリの手順です (表示専用ユーザーの表示アプリは「表示アプリの更新」)。更新は、メニューの「pochi を終了」で終わらせ、`/Applications/pochi.app` を捨ててから、「入れる」のとおりに新しい版を置きます。
取り除くときは「ログイン時に起動」をオフにしてから終わらせ、`/Applications/pochi.app` を捨てます。

## うまくいかないとき

全画面を始めた・終えた理由と、読み込みの失敗は記録に残ります。

```bash
log show --last 1h --predicate 'subsystem == "io.github.shinyaoguri.pochi.display"'
```

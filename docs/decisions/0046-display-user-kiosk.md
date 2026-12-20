# 0046. 表示専用ユーザー `pochi-display` のセッションでだけ、閉じられない全画面にする

> [0386](0386-standalone-menubar.md) で一部変更。専用ユーザーの新規提供を終了。旧設定の撤去手順だけを残す。

## 状態

採用 (2026-12-14)。#136。[0005](0005-security-baseline.md) の採らない対策「表示専用のユーザーを分ける」「キオスクの厳しいロック」を、
専用ユーザーのセッションに限って改める。[0029](0029-display-app-shell.md) の「終了は Esc」は、ほかのユーザーではそのまま。
アプリの側 (キオスクの動き) と、アカウント・LaunchAgent を置く側 (`pochi display-user`) は別の PR で入れる。
「pochi.app は置かない」と LaunchAgent の起動先は [0047](0047-managed-display-app.md) で改めた。
実機での確かめは「まだ確かめていないこと」に残す

## 文脈

ランナーの Mac は研究室の誰でも触れる場所に置く。管理者がログアウトしたあともキャラクターを出し続けたいが、表示アプリは
ログイン中のユーザーの権限で動き、Esc で全画面を終えればそのユーザーのデスクトップを操作できる。普段使いのユーザーを自動ログインにして
全画面を出す (0005 の想定) と、そのデスクトップ (と、そのユーザーの持ち物) が誰にでも開ける。

ジョブと監視は LaunchDaemon (`_pochi`・`_pochirunner`) なので、誰がログインしているかに依らずに動く。表示だけがログインに依る。

## 決定

### 専用ユーザーは、管理者でない `pochi-display`。パスワードは pochi が見ない

- `sudo pochi display-user on` で作る。オプトインで、表示を使わない Mac では何もしない。マシン側の設定 (`machine.json` の `display_user`) に残し、
  `pochi setup` の再実行は同じ段をやり直す (修復)。`pochi lan on|off` と同じ形
- アカウントは `sysadminctl -addUser pochi-display -fullName "pochi display" -password -` で作る。パスワードは sysadminctl が端末で聞き、
  pochi は受け取らない・保存しない。管理者にはしない
- 作ったアカウントには pochi の印 (`Comment` 属性) を付ける。**印の無い同名のアカウントがあれば、何も変えずに止まる**。管理者のグループに入っていても止まる。
  `dscl . -create` は無いレコードを作ってしまうので、印を付ける前に `id -u` でアカウントができたことを確かめる (sysadminctl は失敗しても 0 で終わることがある)
- 自動ログインと FileVault の設定は変えない。誰を自動ログインにするかは、その Mac を置いた人が決める

### 起動と復帰は、全ユーザー向けの LaunchAgent。アプリがユーザーを見分ける

`/Library/LaunchAgents/io.github.shinyaoguri.pochi.display-user.plist` (root:wheel・644) を置く。

| キー | 値 | 理由 |
|---|---|---|
| `ProgramArguments` | `/Library/Application Support/pochi/pochi.app/Contents/MacOS/PochiDisplay --kiosk-user pochi-display` | pochi が置いた表示アプリ ([0047](0047-managed-display-app.md))。はじめは `/Applications/pochi.app` を指していた |
| `LimitLoadToSessionType` | `Aqua` | ログイン画面と SSH のセッションでは動かさない |
| `RunAtLoad` | true | ログインのたびに、人の操作なしで始める |
| `KeepAlive` | `{SuccessfulExit: false}` | 異常終了 (クラッシュ・強制終了) だけ起こし直す |
| `ThrottleInterval` | 10 | 起動に失敗し続けても、10 秒に 1 回に抑える |

- `/Library/LaunchAgents` のものは、どのユーザーのログインでも読み込まれる。アプリは `--kiosk-user` の名前とログイン中のユーザーの短い名前を
  **大文字小文字まで** 比べ、違えば何も出さずに 0 で終わる (KeepAlive は起こし直さない)。値が無いときも 0 で終わる
  (0 以外だと、すべてのユーザーのセッションで起こし直され続ける)
- 専用ユーザーのホームの `~/Library/LaunchAgents` には置かない。本人が消せるため
- ログアウトでは gui のドメインごと止まるので、起こし直さない。ジョブと監視は続く

### 専用ユーザーのセッションでのアプリ

- 起動の設定に関わらず全画面で始め、メニューバーの項目を出さない
- 前面にある間の `presentationOptions` は、Dock とメニューバーを隠すのに加えて、アプリの切り替え (⌘Tab)・強制終了のパネル (⌥⌘Esc)・
  電源ボタンのパネルとログアウトのメニュー・⌘H・Apple メニューを止める。これらは前面にある間だけ効くので、ほかのアプリが前に出たら取り返す
- アプリの終了の要求 (⌘Q・AppleScript の quit など) は取り消す。ただしログアウト・再起動・電源断の途中 (`NSWorkspace.willPowerOff` の後) は通す。
  取り消すとログアウトを妨げる
- **保守の出口は Esc**。管理者の名前とパスワード (Authorization Services の `system.privilege.admin`) を求め、通れば loginwindow にログアウトを頼む
  (kAEReallyLogOut)。デスクトップには戻さない。認証の間は全画面のウィンドウをふつうの重なり順に下げ、認証の画面を隠さない
- `.app` の Info.plist の `PochiKioskUser` が、この動きを知る版の印。`pochi display-user on` はこれが無い `.app` では止まる

### pochi.app は置かない (0047 で改めた)

はじめは、`pochi display-user on` は `/Applications/pochi.app` を置かず、あるか (と印) を確かめるだけにしていた。
[0047](0047-managed-display-app.md) で、表示専用ユーザーを使う Mac では、pochi が本体と同じ版の表示アプリを
`/Library/Application Support/pochi/pochi.app` に置き、本体の更新に合わせて入れ替えることにした。

### 解除とアンインストールでは、アカウントを消さない

`sudo pochi display-user off` は、ログイン中ならその LaunchAgent を止め、plist を消し、マシン側の設定を戻す。`sudo pochi uninstall` も plist を消す。
アカウントはホームごと消すことになり取り返せないので、どちらも消さずに消し方 (`sysadminctl -deleteUser pochi-display`) を示す。

## 検討した案

| 案 | 評価 |
|---|---|
| 普段使いのユーザーを自動ログインにする (0005 のまま) | デスクトップとそのユーザーの持ち物が、Esc 1 つで誰にでも開ける |
| 専用ユーザーのホームに LaunchAgent を置く | 本人が消せる。全ユーザー向けの場所に置いてアプリが見分けるほうが、守りが pochi の側に残る |
| ログイン項目 (`SMAppService`) で起こす | 異常終了から戻らない。登録もそのユーザーが人の操作で入れる |
| 管理者の認証で全画面を終えてデスクトップへ戻す | 認証のあと、専用ユーザーのデスクトップが開いたまま残りうる。ログアウトなら次の人はログイン画面から始まる |
| パスワードを pochi が作って保存する | 秘密の置き場が増える。自動ログイン (`/etc/kcpassword`) を pochi が書くことにもなる |
| アプリの切り替えも止めない (Dock とメニューバーを隠すだけ) | ⌘Tab でほかのアプリへ移れ、#136 の完了条件を満たさない |

## macOS で止められないもの (分かっている限界)

`presentationOptions` は前面にある間だけ効き、次のものは止めない。専用ユーザーは管理者でないので、たどり着いても管理者の操作はできない。

- 画面のロック (⌃⌘Q) と、ファストユーザスイッチ (ロック画面からほかのユーザーでログインできる)
- 電源ボタンの長押し (強制的な電源断)。ジョブも止まる
- アクセシビリティのショートカット (VoiceOver・ズームなど) と、通知センター・Spotlight などシステムの UI
- `.app` が起動直後に落ち続ける場合。launchd は 10 秒おきに起こし直すが、その間は専用ユーザーのデスクトップが見える

## まだ確かめていないこと

実機の専用ユーザーで確かめる。手順は `docs/guide/real-machine-check.md` に残す。

- 初回と再ログインで、人の操作なしに全画面が始まること
- ⌘Tab・⌥⌘Esc・⌘Q・電源ボタンのパネルが効かないこと。前面の取り戻しが、システムの UI と食い違わないこと
- Esc で認証の画面が全画面の前に出て、通ればログアウトし、取り消せば全画面に戻ること。loginwindow への Apple Event に、オートメーションの許可が要るか
- `kill -9` で落としたとき、10 秒以内に戻ること。ログアウトの後に起こし直さないこと
- ほかのユーザーのログインで、何も出ないこと

## 影響

- 表示アプリに、起動引数 `--kiosk-user` と Info.plist の `PochiKioskUser` が増える。ふつうの起動の動きは変わらない
- 0005 の「採らない対策」の 2 つは、専用ユーザーのセッションでは採ることになる。ほかのユーザーの使い勝手は変えない

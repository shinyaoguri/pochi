# 0379. 署名したアプリのネイティブ画面から導入する

## 状態と文脈

#379。実装、実機検証待ち。親は #376。[0377](0377-app-setup.md) の呼び出し側を決める。
[0031](0031-release-by-tag-and-github-releases.md) の表示専用ビルドには管理操作を加えない。
通常ユーザーのアプリは人が更新し、キオスクのアプリだけを本体が更新する [0047](0047-managed-display-app.md) の区別を維持する。

## 決定

- 署名した導入版を `/Applications/pochi.app` で開いたときに限り、SwiftUI で初回導入を案内する。
  CLI とデータの置き場を調べ、両方ある場合は従来の表示へ進む。メニューからも再試行できる。
  中断の印と表示方法だけをユーザーの設定に残す。専用セッション、モック、renderer は導入を起動しない。
- [SMAppService](https://developer.apple.com/documentation/servicemanagement/smappservice) で導入用 LaunchDaemon を登録する。
  既存のエージェント、更新ジョブ、ランナーの LaunchDaemon はアプリから独立したままにする。
  アプリは操作ごとに管理者の承認を求める。ヘルパーも Authorization Services で権利を確認し、
  接続元がコンソールの管理者本人のときだけ進める。双方で XPC の相手の Developer ID、チームと識別子を検査する。
  通常の応答後に導入用の登録を外す。拒否や異常終了で残った場合の復帰は実機で確認する。
- ヘルパーは同梱の Go 本体を読み、ヘルパーのビルド時に固定したダイジェストと一致した内容を root 専用の一時領域に写す。
  呼び出しの選択肢は初回導入と表示の設定だけ。任意のパス、引数列、環境変数は受けない。
  管理者の名前は OS から取得し、`launchctl asuser` でそのセッションに入る。標準環境と gh は既存の Go 側で管理者の権限に下げる。
- 未認証なら一度抜け、本人が「GitHub にログイン」を押したときに限り [gh のブラウザ認証](https://cli.github.com/manual/gh_auth_login) を使う。
  gh が一時コードをクリップボードにコピーする。管理者のトークンや秘密鍵は XPC に流さない。
- 常時表示はランナーの確認後にだけ始める。`app-display` は導入した本体と組織が一致することを確かめる。
  CLI は従来のまま sysadminctl が端末でパスワードを聞く。アプリではシステム設定の「ユーザとグループ」で
  本人が標準ユーザーを新規作成する。既存の同名ユーザーがいないときだけ、一時的なフルネームを発行して
  root のホームに記録する。その名前、短い名前、権限、UID、レコードの同一性を確かめて
  [0046](0046-display-user-kiosk.md) の印を付ける。その後は既存の `display-user on` で設定する。
  アカウントのパスワードをアプリが保持したり、自動ログインを有効にしたりしない。

## 配布と影響

- 署名環境で `scripts/build-release.sh X.Y.Z` に `POCHI_TEAM_ID`、`POCHI_DEVELOPER_ID`（Developer ID Application の署名 ID）、
  `POCHI_NOTARY_PROFILE`（事前に登録済みのキーチェーンプロファイル名）を渡すと、Apple への公証申請を伴う。
  同じ署名済みの Go 本体を CLI の tarball とアプリに使い、公証後にチケットを付けてから zip とチェックサムを作る。
  [Apple の公証手順](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution/)に従う。
- 3 つの設定が無いときは従来の表示専用ビルド。中途半端な指定なら失敗する。現在の GitHub Actions 配布環境では表示専用が既定。
  公開の案内を切り替えるのは署名環境を整え、[実機確認](../guide/real-machine-check.md) と対応版の公開が済んだあと。
- 開発用の画面確認は `open -n -g app/build/pochi.app --args -windowed YES -setupPreview YES`。
  プレビューで導入や認証は実行できない。

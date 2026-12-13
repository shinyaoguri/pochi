# 表示アプリ

ランナーにした Mac の画面に、キャラクターを全画面で出すアプリです。メニューバーに常駐します。
作り方の根拠は [ADR-0029](../decisions/0029-display-app-shell.md) にあります。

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

`defaults write io.github.shinyaoguri.pochi.display <名前> <値>` で変え、全画面表示を始め直すと効きます。消すときは `defaults delete` です。

| 名前 | 内容 |
|---|---|
| `agentURL` | 状態を読むエージェント。既定は `http://127.0.0.1:27624` |
| `rendererURL` | 同梱のものの代わりに読み込む renderer の URL (http か https)。エージェントの `--allow-origin` でそのオリジンを許可する |
| `mock` | エージェントにつながず、モックの筋書きを流す (`demo` など) |

起動引数でも渡せます (その起動の間だけ効く)。

```bash
open /Applications/pochi.app --args -mock demo
```

## 更新する・取り除く

更新は、メニューの「pochi を終了」で終わらせ、`/Applications/pochi.app` を捨ててから、「入れる」のとおりに新しい版を置きます。
取り除くときは「ログイン時に起動」をオフにしてから終わらせ、`/Applications/pochi.app` を捨てます。

## うまくいかないとき

全画面を始めた・終えた理由と、読み込みの失敗は記録に残ります。

```bash
log show --last 1h --predicate 'subsystem == "io.github.shinyaoguri.pochi.display"'
```

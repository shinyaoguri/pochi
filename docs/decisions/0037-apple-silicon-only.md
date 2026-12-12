# 0037. 対象を Apple シリコン (M1 以上) の Mac に絞る

## 状態

採用 (2026-12-13)。[0028](0028-distribution-and-uninstall.md)・[0029](0029-display-app-shell.md)・[0031](0031-release-by-tag-and-github-releases.md)・
[0036](0036-separate-runner-user.md) が前提にしていた「Apple シリコンと Intel の両方」を改める。経緯は #88

## 文脈

- [0036](0036-separate-runner-user.md) の実装で、`sudo pochi init` は sudoers を置けなければ止まるようになった。sudoers を置くには、バイナリから `/` までが
  root の所有でなければならない。Intel の Mac の Homebrew は `/usr/local/bin` を管理者の所有で使うので、`sudo ./pochi install` で置いた
  `/usr/local/bin/pochi` では init が止まり、導入できない (#88)
- 配布物は universal (arm64・x86_64) で、`lipo` でまとめたあとの署名のし直し、x86_64 の側の確認 (Rosetta) が要る。それでも Intel の実機では
  1 度も確かめていない (0029・0031 の「まだ確かめていないこと」)。CI も `macos-26` (arm64) だけで回している
- ランナーにする研究室の Mac は Apple シリコンだけ。Intel の Mac を足す予定は無い

## 決定

pochi が対象にするのは、**Apple シリコン (M1 以上) の Mac (darwin/arm64) だけ**にする。

- **配布物は arm64 だけ。** 名前は `pochi-macos-arm64.tar.gz`・`pochi-app-macos-arm64.zip` にする。`lipo` と、x86_64 の側のための署名のし直しをやめる
  (arm64 にはリンカが ad-hoc 署名を付ける。`.app` はこれまでどおり `codesign --sign -` で包み直す)。`scripts/build-app.sh` は、どの Mac でビルドしても arm64 で作る
- **`pochi install` と `pochi init` は、arm64 でなければ何も変えずに止める。** 手元で `GOARCH=amd64` にしてビルドしたものも、Intel の Mac で動かしたものも同じ。
  init で止めるのは、install を通らずに置いた pochi から init を始めても、#88 と同じ所で止まるより前に分かるようにするため
- **ランナーは `osx-arm64` の配布物だけを取る** (`internal/runner` の `DefaultPlatform`)
- 手順書から Intel の Mac の場合分け (Homebrew の `/usr/local/bin`・`X64` のラベル) を外す

`service.Layout.BinPath` は `/usr/local/bin/pochi` のままにする。Apple シリコンの Mac の Homebrew は `/opt/homebrew` を使い、`/usr/local/bin` は
root の所有のまま (無ければ install が作る) なので、#88 の条件は起きない。

## 検討した案

- **`BinPath` を Homebrew が触らない場所 (`/usr/local/libexec/pochi/pochi` など) に移し、Intel も対象に残す** (#88 の 1 つ目の手): 不採用。
  置き場・sudoers・LaunchDaemon の plist・手順書・古い置き方からの移し替えが要り、それでも Intel の実機で確かめる手段が無い
- **universal の配布物は残し、Intel では init だけ止める**: 不採用。動かないものを配ることになり、配布物の名前も実態と合わない

## 影響

- 次のリリースから配布物の名前が変わる。`releases/latest/download/pochi-macos-universal.tar.gz` を使う手順は、次のリリースのあとは 404 になる
  (手順書は新しい名前に直す。出した v0.2.x の配布物はそのまま残る)
- Apple シリコンの Mac の上でも、Rosetta で x86_64 の pochi を動かすことはできなくなる (配らないので、自分でビルドしない限り起きない)
- 0028 の「`/usr/local/bin` を管理者の所有で使っている Mac」の影響と、0029・0031 の「Intel の Mac での動き」は、確かめる必要が無くなった

# 導入・更新・取り除き

pochi を Mac に入れて、organization のセルフホストランナーにするまでの手順です。
置き場と所有者の決め方は [ADR-0028](../decisions/0028-distribution-and-uninstall.md) にあります。

## 前提

- macOS (Apple シリコンか Intel)。ランナーにする Mac ごとに 1 回ずつ行う
- その Mac の管理者アカウント (`sudo` を使う)
- ランナーを登録する organization の管理者 (GitHub App を作ってインストールする)
- ビルドする Mac に、Go (`go.mod` の `go` の版以上) と Xcode Command Line Tools (`xcode-select --install`)。
  負荷の取得に cgo を使うので、macOS の上でビルドする

## 1. ビルドする

```bash
git clone https://github.com/shinyaoguri/pochi.git
```

```bash
cd pochi && go build -o pochi ./cmd/pochi
```

別の Mac でビルドして写すときは、ランナーにする Mac の CPU (`uname -m` が `arm64` か `x86_64`) に合わせて
`GOARCH=arm64` か `GOARCH=amd64` を付ける。ブラウザや AirDrop で受け取ったファイルには quarantine の印が付き、
署名の無いバイナリは Gatekeeper に止められる。`scp` で写すか、`xattr -d com.apple.quarantine ./pochi` で印を外す。

## 2. 置く

```bash
sudo ./pochi install
```

`/usr/local/bin/pochi` に root の所有で置きます。sudo を付けずに実行すると、行う操作を表示するだけです。

エージェントがランナーの LaunchDaemon を自分で増減するための sudo の許可 (`/etc/sudoers.d/pochi`) は、
pochi が root の所有で、途中のディレクトリも管理者以外が書けない場所にあるときにだけ置かれます。
Homebrew (`/opt/homebrew/bin`) や `go install` で入れた pochi では置かれません。

## 3. 初期設定する

```bash
sudo pochi init --org <org>
```

この Mac 専用の GitHub App の作成 (ブラウザで 2 画面)、設定リポジトリの用意 (作り方が表示される)、
`_pochi` ユーザー・ランナー・LaunchDaemon までを続けて行います。途中で止まっても、同じコマンドをやり直せば続きから進みます。
詳しくは `pochi init --help` と [ADR-0025](../decisions/0025-init-and-machine-settings.md)。

終わったら、状態を確かめます。

```bash
pochi service status
```

```bash
curl -s http://127.0.0.1:27624/v1/state
```

ランナーの構成は、設定リポジトリの `pochi.yaml` を PR で直すと、エージェントが取り込んで揃えます。

## 更新する

新しい版をビルドして、同じコマンドで置き直します。エージェントは新しいバイナリで起こし直されます。

```bash
sudo ./pochi install
```

## 取り除く

```bash
sudo pochi uninstall
```

エージェントとランナーの LaunchDaemon・sudo の許可を外し、ランナーの GitHub への登録を解除してから、
`/var/pochi` (ランナー・秘密鍵・設定の写し)・`/Library/Logs/pochi`・`_pochi` ユーザー・`/usr/local/bin/pochi` を消します。
行う操作を表示して `[y/N]` で確かめます (`--dry-run` で表示だけ)。

- GitHub に届かないなどで登録を解除できないときは、何も消さずに止まります。登録を残して進むなら `--keep-registrations` を付け、
  残った登録は organization の Settings > Actions > Runners から消します
- GitHub App と設定リポジトリは消しません。最後に消し方 (URL) を表示します

## ログと様子

- エージェントとランナーの標準出力: `/Library/Logs/pochi/agent.log`・`/Library/Logs/pochi/runner.<名前>.log` (sudo なしで読める)
- LaunchDaemon の状態: `pochi service status`

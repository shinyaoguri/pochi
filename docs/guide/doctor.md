# 設定の抜けを調べる

ランナーにした Mac で、気付いておきたい設定の抜けを調べます。調べるだけで、何も変えません。
調べ方の根拠は [ADR-0032](../decisions/0032-doctor.md) にあります。

```bash
pochi doctor
```

pochi の置き場や秘密鍵は管理者権限が無いと見えません。すべて調べるには sudo を付けます。

```bash
sudo pochi doctor
```

既存のワークフローを pochi のランナーへ移す前の診断 (`pochi doctor --workflows`) は、この Mac ではなくリポジトリを調べるもので、
[ランナーを使い始める](using-runners.md#移す前に診断する) で説明しています。ランナーの Mac で `--this-mac` を付けると、
ワークフローが使う道具がこの Mac のジョブの `PATH` にあるかも探します。

## 結果の読み方

| 表示 | 意味 |
|---|---|
| 問題なし | 確かめて、問題が無かった |
| 警告 | 直したほうがよい。`→` に直し方が出る |
| 調べられない | 権限が足りない・まだ `pochi init` していないなどで、分からなかった。`→` に調べ方が出る |

警告があっても終了コードは 0 です。ランナーもエージェントも止めません。

## 画面の印

エージェント (`pochi agent`) も、起動時と 1 日 1 回、同じ検査をします。警告があると、表示アプリの隅に「設定の確認 2 件 `pochi doctor`」のような小さな印が出ます。

- 印に出るのは件数だけ。中身は、その Mac で `sudo pochi doctor` を実行して見る (エージェントは置き場や秘密鍵も調べられるので、sudo なしだと件数が合わないことがある)
- 「調べられない」は数えない
- 直したあと、印は次の検査まで残る。すぐ消すにはエージェントを起こし直す: `sudo launchctl kickstart -k system/io.github.shinyaoguri.pochi.agent`
- 承知のうえで残している警告 (下の FileVault や SSH) でも、印は出続ける。印を出したくなければ、設定リポジトリの `display/display.json` に `layers` を書き、
  `doctor` の行を入れない ([レイヤー](../design/character-pack.md#レイヤー))。印はどの警告のものもまとめて消える
- `pochi init` の前と、`--config-dir` を付けたエージェントでは調べない

## 項目

| 項目 | 補足 |
|---|---|
| FileVault | 無効だと、GitHub App の秘密鍵が暗号化されずにディスクに載る。**有効にすると、再起動のあと誰かがロックを解くまでランナーは動かない**。無人で再起動させたい Mac では、承知のうえで無効のままにしてもよい。計画した再起動なら、有効のまま `sudo fdesetup authrestart` で、ログインなしの復帰を保てる |
| リモートログイン (SSH)・画面共有 | 手入れに使っているなら、警告のままでよい |
| ファイアウォール | pochi は既定では外からの接続を受けないので、有効にしても困らない。[別の端末に見せる](lan-view.md)ときは、pochi への接続を許す必要がある |
| Xcode Command Line Tools | 入っていないと、ジョブから git・python3・clang を使えない。`actions/checkout` は git の代わりに REST API で取るので、作業ツリーに `.git` が無く、`git diff` などを使うワークフローが動かない。GitHub Releases の配布物で pochi を入れた Mac には入っていないことがある。`sudo pochi setup` を実行するか、管理者が `xcode-select --install` を実行する (どちらもインストーラーの画面が出るので、画面にログインしている必要がある)。入れたあと、ランナーを起こし直す必要は無い |
| pochi の置き場・秘密鍵・エージェントに許した sudo | `pochi init` が用意したときのままかを調べる |
| LaunchDaemon のログファイル | `/Library/Logs/pochi/` のログファイルが消えると、launchd は作り直さず、エージェントやランナーが起動しなくなる。表示された `sudo pochi service install agent` (ランナーは `runner/<名前>`) で作り直す。エージェント自身のログが消えたときはエージェントが動かないので、画面の印には出ない (`pochi service status` でも分かる) |
| ランナーの版 | ランナーは自分で更新するので、新しい版が出てから 10 日は警告にせず「調べられない」にする。警告になったら、更新が止まっている |
| 設定で選んだ pochi の版 | 設定リポジトリの `update.version` で選んだ版への更新が、自動ではやり直さない理由 (署名・照合が合わない、起動できずに戻した、など) で止まっていると警告になる。`pochi update status` で理由を確かめ、[設定リポジトリで更新する](update.md#失敗したとき) の表に従う。エージェントが動いていないときは「調べられない」になる |
| 表示専用ユーザーの表示アプリの版 | [表示専用ユーザー](display-app.md#表示専用ユーザーで常時表示する)を使う Mac で、pochi が置いた表示アプリが無いか、pochi と版が違うと警告になる。本体の更新のあとで表示アプリを置けなかったときに起きる。`sudo pochi setup` で揃える。手元でビルドした pochi では版を比べない |
| fork からの PR の承認設定 | pochi からは読めないので、いつも「調べられない」になる。表示された URL を organization の管理者が開いて確かめる |
| runner group の利用範囲 | この Mac のランナーがいま入っている runner group (GitHub の画面で移したら、移した先) が、公開リポジトリのジョブも受け取る設定か、選んだリポジトリが 0 件 (ジョブが来ない) だと警告になる。選んだリポジトリだけと、公開でないリポジトリすべては問題なし ([ランナーを使い始める](using-runners.md#1-runner-group-を選ぶ))。GitHub App の秘密鍵で問い合わせるので、`sudo pochi doctor` (root) では「調べられない」になる。`sudo -u _pochi /usr/local/bin/pochi doctor` で調べる (エージェントも 1 日 1 回調べる)。出すのは件数と設定の画面の URL だけで、リポジトリの名前は出さない ([ADR-0050](../decisions/0050-runner-group-access.md)) |
| 保守のための休止 | `sudo pochi maintenance on` で休止したままだと警告になる。保守が終わっていれば `sudo pochi maintenance off` で戻す ([保守の前にランナーを休止する](maintenance.md)) |

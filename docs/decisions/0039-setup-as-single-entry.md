# 0039. 導入・更新・修復の入口を `pochi setup` 1 つにする

## 状態

採用 (2026-12-14)。経緯は #126。[0028](0028-distribution-and-uninstall.md) の「導入は 3 手」と、
[0025](0025-init-and-machine-settings.md) の「初期設定は `sudo pochi init` の 1 つ」を、利用者の手順としては改める
(`install`・`init` はコマンドとして残す)。決定のうち、配布物の取得と `--version` (#137)、取得用スクリプト (#138) はまだ実装していない。
**実機ではまだ確かめていない** (「まだ確かめていないこと」)

## 文脈

ここまでの手順では、利用者が次を打ち分けていた。

1. 配布物と `SHA256SUMS` を `curl` で取り、`shasum` で確かめ、`tar` で展開する
2. `sudo ./pochi install` で `/usr/local/bin` に置く
3. `sudo pochi init --org <org>` で初期設定する
4. `pochi service status` と GitHub のランナー一覧を見て、動いているかを自分で確かめる

更新は 1 と 2 だけ、途中で止まったときは「どれをやり直せばよいか」を利用者が判断していた。
init は LaunchDaemon の登録で終わるので、ランナーが GitHub に接続したかまでは確かめていない。

各コマンドは #121〜#125 で、やり直しても壊れない・重ねても二重にならない形になった。残るのは、利用者から見た入口の数と、最後の確認である。

## 決定

### 入口は `pochi setup`

**初回・更新・修復で、利用者が打つのは同じ `sudo pochi setup` にする。** setup は次の段を順に行い、
どの段も、済んでいれば何もしない (判定は各コマンドが持っているものに任せ、setup は新しい判定を持たない)。

1. **置く**: `pochi install` と同じ。自分を `/usr/local/bin/pochi` に置く。同じ内容なら何もしない。導入済みなら、エージェントを起こし直して版を確かめ、だめなら直前の版に戻す (#124)
2. **初期設定**: 置いた `/usr/local/bin/pochi init` を root の子プロセスとして起こす。展開したディレクトリの `./pochi` のままでは、
   init が `_pochi` の段を起こすバイナリと、sudoers に書くバイナリが、root の所有の置き場を指さないため
3. **確かめる**: `_pochi` に切り替えて、同じ `pochi setup` を起こす (init と同じ形)。期限 (既定 5 分) までに、次がそろうのを待つ
   - エージェントが応答し、版が置いた版と同じ
   - 設定の同期が `ok` で、エージェントが見ているリビジョンが last-known-good と同じ
   - last-known-good の設定のうち、この Mac の organization のランナーの台数 (`count` の合計) と、この Mac に登録済みのランナーの台数が同じ。ランナー 0 台の設定も扱う
   - それらのランナーが、GitHub で `online` (ジョブ中でもよい)

   確かめられなければ、確かめられた項目・未確認の項目と最後に見た理由・同じコマンドでやり直せることを表示して、終了コード 1 で終える。成功扱いにしない

`--org` は、マシン側の設定 (`/var/pochi/machine.json`) が無いときだけ要る。あれば読み、違う organization を渡されたら何も変えずに止まる。
init のフラグ (`--id`・`--app-id` など) は、そのまま init に渡す。`--dry-run` と、sudo を付けない実行は、置く段と初期設定の段の計画を見せるだけで何も変えない。

**ランナーのオンラインは、エージェントの状態ではなく GitHub で確かめる。** snapshot のランナーは、API の状態がまだ無いときも `idle` と出る
([state-protocol.md](../design/state-protocol.md)。表示は hook で分かる範囲を出すため)。root は App の秘密鍵を読めない ([0015](0015-app-key-storage-and-token-source.md)) ので、
GitHub への問い合わせは `_pochi` の段で行う。

### `install`・`init`・`uninstall` は部品として残す

- `install` と `init` は、setup の段として使い、個別のやり直しや調査にも使えるよう残す。導入ガイドの標準の手順は setup だけにする
- `uninstall` は setup に含めない (取り除くのは別の操作)

### 最初の一手は取得用スクリプト (#138)

pochi がまだ無い Mac では、リリースに添付した `setup.sh` を 1 行で実行する。

```bash
curl -fsSL https://github.com/shinyaoguri/pochi/releases/latest/download/setup.sh | sh -s -- --org <org>
```

スクリプトは、同じリリースの配布物と `SHA256SUMS` を取って確かめ、一時ディレクトリに展開して、展開した pochi の `sudo ./pochi setup` を呼ぶ。
**限界**: チェックサムは同じ配布元から取るので、転送の破損や取り違えは防げるが、リリースそのものの差し替えは防げない。
配布物の署名は、設定リポジトリからの自動更新 (#118) とあわせて決める。

### 版の選び方 (#137)

- 導入済みの Mac で `sudo pochi setup` を打つと、GitHub Releases の最新の版を取って確かめ、その版の setup に引き継ぐ。`--version vX.Y.Z` で版を固定できる
- 今より古い版へは、`--allow-downgrade` が無ければ止まる
- 自動で移れない旧構成 (いまの `legacyLayoutError`) は、何かを変える前に見つけて止まる
- 取得・検証に失敗したら、動いている版と設定を変えない

#137 が入るまでは、導入済みの Mac の `sudo pochi setup` は修復 (init のやり直しと確認) として働き、更新は新しい配布物の `sudo ./pochi setup` で行う。

## 検討した案

- **install と init を setup に置き換えて取り除く**: 不採用。コマンドの使い分けは無くなるが、個別のやり直しと調査の手段が減り、互換の扱いも要る。
  利用者の手順を 1 つにする目的は、ガイドの手順を setup だけにすれば果たせる
- **確かめる段を root で行い、snapshot のランナーの状態を見る**: 不採用。snapshot はオンラインを確かめた状態と、まだ分からない状態を区別しない
- **常に版を明示させる**: 不採用。打ち間違いで意図しない更新は防げるが、利用者がリリースのページで版を調べる手間が残る。古い版へ下げるときだけ確かめる
- **Homebrew の tap で配る**: 不採用。Homebrew の置き場の pochi では sudoers を置けない ([0028](0028-distribution-and-uninstall.md))。
  取得用に使うとしても、`setup.sh` と同じことを Homebrew への依存つきで行うだけになる

## まだ確かめていないこと

- 新しい Mac で `sudo ./pochi setup --org <org>` を最後まで通し、2 回目の実行で何も変わらない (App・リポジトリ・ランナーが増えず、エージェントが起こし直されない) こと
- 登録したばかりのランナーが、既定の期限 (5 分) の中で GitHub に `online` と出ること

## 影響

- 導入・更新・修復の手順は `sudo ./pochi setup --org <org>` (導入済みなら `sudo pochi setup`) になる。手順は [docs/guide/install.md](../guide/install.md)
- 初期設定が終わったあと、ランナーが GitHub に接続したことまで確かめるようになる。接続できない状態 (App の権限の不足・ネットワーク) が、導入の時点で分かる
- `internal/configsync` に、last-known-good を読むだけの `LoadCurrent` を足した。`internal/runner` は、ランナーの一覧で GitHub の状態 (`online`・`busy`) も返す

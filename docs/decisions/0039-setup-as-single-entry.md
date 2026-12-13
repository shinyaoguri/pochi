# 0039. 導入・更新・修復の入口を `pochi setup` 1 つにする

## 状態

採用 (2026-12-14)。経緯は #126。[0028](0028-distribution-and-uninstall.md) の「導入は 3 手」と、
[0025](0025-init-and-machine-settings.md) の「初期設定は `sudo pochi init` の 1 つ」を、利用者の手順としては改める
(`install`・`init` はコマンドとして残す)。配布物の取得と `--version` は #137 で、取得用スクリプトは #138 で入れた。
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

- 雛形は `scripts/setup.sh` で、`scripts/build-release.sh` が版を埋め込んで配布物に入れる (`SHA256SUMS` にも載せる)。
  取得元はその版のリリースに固定されるので、`releases/latest/download/setup.sh` は最新の版を、`releases/download/vX.Y.Z/setup.sh` はその版を入れる
- 利用者が `--version` を渡さなければ、`--version v<その版>` を足して `pochi setup` に渡す。足さないと、古い版の `setup.sh` で取った pochi が、
  0 の段で最新の版へ引き継いでしまう。渡していれば足さず、`pochi setup` の判定 (下げる確認など) に任せる
- 何かを取る前に、macOS 以外と Intel の Mac を止める (Rosetta の端末は `hw.optional.arm64` で Apple シリコンと分かる)。
  取得・照合・展開のどれかに失敗したら、sudo を呼ばずに止まる。本体を関数にして最後の行で呼び、途中までしか届かなかったスクリプトは動かさない
**限界**: チェックサムは同じ配布元から取るので、転送の破損や取り違えは防げるが、リリースそのものの差し替えは防げない。
配布物の署名は、設定リポジトリからの自動更新 (#118) とあわせて決める。

### 版の選び方 (#137)

- 導入済みの Mac で `sudo pochi setup` を打つと、GitHub Releases の最新の版を取って確かめ、その版の setup に引き継ぐ。`--version vX.Y.Z` で版を固定できる
- 今より古い版へは、`--allow-downgrade` が無ければ止まる
- 自動で移れない旧構成 (いまの `legacyLayoutError`) は、何かを変える前に見つけて止まる
- 取得・検証に失敗したら、動いている版と設定を変えない

細部は次のとおり (setup の 1/3 の前の「0. 版を確かめる」の段。`cmd/pochi/setup_fetch.go`、取得と検証は `internal/dist`)。

- **同じ版なら何もしない**: 適用する版が自分の版と同じなら、取得せずに 1/3 からを行う (直す・確かめる)。
  `--version` に今の版を渡せば GitHub に問い合わせもしないので、GitHub に届かないときに今の版のまま直す道として案内する
- **手元でビルドした pochi は取りに行かない**: 版が `X.Y.Z` の形でない (`0.0.0`・Go がコミットから作る版) なら、`--version` が無ければ取得せずにその pochi を置く。
  ソースからビルドして入れる使い方 ([docs/guide/install.md](../guide/install.md)) を壊さないため
- **引き継ぎは、その版の `pochi setup` に `--version <その版>` を付けて起こす**: 受け取ったフラグはそのまま渡す。引き継いだ版は「自分と同じ版」になるので、もう一度取りに行かない。
  置く・初期設定・確かめる、と更新の失敗で直前の版に戻す処理 (#124) は、引き継いだ新しい版が行う。setup の版ごとの違いを、古い版が知らなくてよい
- **取得と検証**: 認証を付けない Releases API でリリースを調べ、asset の `pochi-macos-arm64.tar.gz` と `SHA256SUMS` を root だけが読める一時ディレクトリへ取る。
  `SHA256SUMS` の行と大きさを照合してから展開し、`pochi` (通常のファイル) だけを取り出す。取り出したものが求めた版を名乗り (`--version`)、`setup` を持つことを確かめてから引き継ぐ。
  v0.2.1 までのリリースは配布物の名前が違い (`universal`)、setup も無いので、そこへは setup では移れない (版を比べて止まるかどうかを先に伝え、そのあとで配布物が無いと伝える)
- **ジョブを実行中のランナーがあれば移らない**: 新しい版の init は、LaunchDaemon の定義が変わったランナーを入れ直す (ジョブが止まる)。
  エージェントの状態でランナーが `busy` なら、名前を出して何も変えずに止まる。エージェントが応答しないときは、確かめられなかったと表示して進む (壊れたエージェントを直す更新を妨げない)
- **失敗は、次にすることで分けて伝える**: GitHub に届かない・5xx・回数制限 (403・429) は「時間をおいてやり直す」、版や配布物が無いときは「Releases で版を確かめる」、
  照合が合わないときは「転送の破損か取り違え」、取り出した pochi が起動できないときは「この Mac で起動できない」(GitHub の障害ではない)
- `--dry-run` と sudo なしの実行は、適用する版を表示するだけで取得しない。続きの計画は、引き継いだ版でなければ正しく出せないため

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
- pochi の無い新しい Mac で、取得用スクリプトの 1 行 (`curl … | sh -s -- --org <org>`) から最後まで通ること (`sudo` のパスワードを端末から聞けることを含む)
- 実際のリリースからの更新 (setup を持つ版が 2 つ以上リリースされてから): 最新への引き継ぎ・同じ版の再実行・古い版への確認・ジョブ中の停止・ネットワークの無いとき

## 影響

- 導入・更新・修復の手順は `sudo ./pochi setup --org <org>` (導入済みなら `sudo pochi setup`) になる。手順は [docs/guide/install.md](../guide/install.md)
- 初期設定が終わったあと、ランナーが GitHub に接続したことまで確かめるようになる。接続できない状態 (App の権限の不足・ネットワーク) が、導入の時点で分かる
- 導入済みの Mac の更新は `sudo pochi setup` だけになる。新しい配布物を手で取って展開する必要は、setup を持たない v0.2.1 以前から上げるときだけ残る
- pochi 自身の配布物を取って確かめる `internal/dist` を足した。`internal/runner` の actions/runner の取得と書き方はそろえたが、互いに import しない
- `internal/configsync` に、last-known-good を読むだけの `LoadCurrent` を足した。`internal/runner` は、ランナーの一覧で GitHub の状態 (`online`・`busy`) も返す

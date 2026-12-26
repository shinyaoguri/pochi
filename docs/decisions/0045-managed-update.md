# 0045. pochi 本体の更新は、設定リポジトリで版を選び、署名を確かめた公式リリースだけを root の更新ジョブが入れる

## 状態

採用 (2026-12-14)。経緯は #118。[0039](0039-setup-as-single-entry.md) が「設定リポジトリからの自動更新 (#118) とあわせて決める」とした配布物の署名もここで決める。
[0017](0017-launchdaemon-service-layout.md) の「`root` を指定した定義は plist にする前に弾く」に、更新ジョブの 1 つだけの例外を足す。
公開版 v0.3.0 と v0.4.0 の間での自動更新は #66 で確かめた。

署名と公開のジョブ (と、リリースのほかのジョブ) が使う Action を、完全なコミット SHA で固定することを [0054](0054-pin-workflow-dependencies.md) で足した

公開した配布物とタグを変えられなくすること (Immutable releases) を [0058](0058-immutable-releases.md) で足した。署名と、その確かめ方は変わらない

ジョブの実行中に入れてよいと名乗る版 (`pochi update compat`) は、ランナーが空くのを待たずに入れることを [0061](0061-update-during-jobs.md) で決めた。
下の「busy でない」「busy を確かめ直す」は、入れてよいと名乗らない版に限る

## 文脈

pochi 本体 (CLI とエージェント) を新しい版にするには、各 Mac で管理者が `sudo pochi setup` を打つ ([0039](0039-setup-as-single-entry.md))。
複数の Mac を持つ管理者は、修正版を出すたびに Mac を回ることになる。まず 1 台で試し、問題が無ければほかの Mac にも同じ版を、という進め方もしにくい。

設定リポジトリは Mac ごとに 1 つあり ([0011](0011-independent-machines.md))、`pochi.yaml` はエージェントが自動で同期している ([0021](0021-config-sync-and-last-known-good.md))。
ここに「この Mac に適用する版」を書ければ、管理者はリポジトリへの PR だけで、選んだ Mac から順に更新できる。

一方で、置き換えるのは root の所有の `/usr/local/bin/pochi` で、sudoers が許すバイナリでもある ([0028](0028-distribution-and-uninstall.md))。
エージェントは `_pochi` で動き、root の操作は sudoers が許した決まったコマンドしか呼べない ([0024](0024-reconcile.md)・[0025](0025-init-and-machine-settings.md))。
次を決める。

- 誰が、どうやって root のバイナリの置き換えを起こすか。**設定リポジトリに書き込めるだけで、任意のコードを root として動かせてはならない**
- 何を信頼して取得するか。いまは同じ Release の `SHA256SUMS` との照合だけで、Release ごと差し替えられると防げない ([0031](0031-release-by-tag-and-github-releases.md)・[0039](0039-setup-as-single-entry.md) の「限界」)。
  自動更新では人が介在しないので、差し替えはそのまま全台の root での実行になる
- `pochi.yaml` の書式 (版の固定・安定版への追従・手動)
- 実行中のジョブを止めないこと、同じ版を何度も適用し続けないこと
- 取得や検証に失敗したとき・更新した版が起動できないときにどう戻すか、適用中の版と失敗の理由をどこで見るか
- `pochi install` だけでは済まない (手動の移行が要る) 版をどう扱うか

表示アプリと同梱の renderer の更新は扱わない (`.app` はログインしたユーザーの側で動き、権限の形がまったく違う。別の Issue にする)。
表示専用ユーザーを使う Mac の表示アプリは、[0047](0047-managed-display-app.md) で、更新ジョブが本体を置いたあとに揃えることにした。
actions/runner の自己更新 (公式の仕組み) とも切り分ける。

## 決定

### 全体の流れ

```
pochi.yaml (設定リポジトリ)
  └─ update.version ─▶ エージェント (_pochi): 適用する版を決める・busy でない・待ち時間が過ぎた
                         └─ sudo -n /usr/local/bin/pochi update start vX.Y.Z   … sudoers が許すのはこの形だけ
                              └─ root: 版の書式を確かめ、要求を書いて、更新ジョブを kickstart し、開始記録を確かめる
                                   └─ 更新ジョブ (root の LaunchDaemon): 公式リリースを取得 → 照合 → 署名の確認
                                        → busy を確かめ直す → 取り出した版の `pochi install` (確かめと戻しは #124 のまま)
                                        → 結果を /Library/Logs/pochi/update-result.json に書く
```

設定リポジトリ (と、乗っ取られた `_pochi`) にできるのは、**署名された公式リリースのうち、どの版を選ぶか**だけになる。URL も、ファイルも、コマンドも渡せない。

### 取得元は固定し、`SHA256SUMS` に ed25519 の署名を付ける

- 取得元は `shinyaoguri/pochi` の GitHub Releases に固定する (`internal/dist` の `Repo`)。設定・フラグ・環境変数では変えられない
- リリースのワークフローは、`SHA256SUMS` に OpenSSH の署名 (`ssh-keygen -Y sign -n pochi-release`、鍵は ed25519) を付け、`SHA256SUMS.sig` として同じ Release に置く
- pochi は、信頼する公開鍵の一覧 (`allowed_signers` の書式) をバイナリに埋め込み、`SHA256SUMS.sig` を確かめてから `SHA256SUMS` の行を使う。
  検証は Go の標準ライブラリ (`crypto/ed25519` と SSHSIG の書式の読み取り) で書き、依存は増やさない。名前空間 (`pochi-release`) の違う署名は受け付けない
- **署名を確かめられなければ、何も置かない** (署名が無い・壊れている・知らない鍵・名前空間が違う)。`ErrBroken` として「転送の破損か取り違え」と同じ扱いにする
- 自動更新だけでなく、導入済みの Mac の `pochi setup` が別の版を取るとき ([0039](0039-setup-as-single-entry.md) の 0 の段) も同じ検証を通す。
  署名の無いリリース (v0.2.1 まで) には、もともと setup で移れない (配布物の名前が違う) ので、失うものは無い
- **最初の導入 (`setup.sh`) は署名を確かめない。** `setup.sh` 自身も同じ Release から取るので、そこに鍵を持たせても差し替えには効かない。
  最初の 1 回は、これまでどおり GitHub と TLS を信頼する。署名が守るのは、入れたあとの更新 (手動の setup と自動更新)
- 秘密鍵は GitHub の environment `release` (main からだけ使える) の secret に置き、使うのはリリースの `sign` ジョブだけにする。
  `build` は常に使い捨ての鍵で署名し、`scripts/verify-release.sh` で検証する。`dry_run` では `sign` と `publish` を飛ばす
- 公開時は `sign` で署名し直し、`publish` で埋め込む公開鍵の一覧を使って署名を確かめる。秘密鍵が無い場合も、一覧と食い違う場合も公開前に止まる
- **鍵の入れ替え**: 一覧には複数の鍵を書ける。新しい鍵を足した版を出し、それが行き渡ってから署名を新しい鍵に替え、古い鍵を外す。
  秘密鍵が漏れたら、その鍵を外した版を手で (`sudo pochi setup --version …`) 入れる。漏れた鍵で署名された版は、外した版からは入らない

### root の更新はエージェントが起こし、sudoers で絞った 1 コマンドで更新ジョブに渡す

**エージェント**が適用する版を決め (下の「エージェントの判断」)、次の 1 つだけを `sudo -n` で呼ぶ。

```
_pochi ALL = (root) NOPASSWD: /usr/local/bin/pochi ^update start v[0-9]+\.[0-9]+\.[0-9]+$
```

- 引数は正規表現で縛る (既存の規則と同じく sudo 1.9.10 以降。古い sudo では何も許さない側に倒れる)。sudoers の文面は `internal/service/sudoers.go` が持ち、`pochi install`・`pochi init` が置き直す
- `update start` は、版の書式を確かめ直し、要求 (`/Library/Logs/pochi/update-request`) を書き、更新ジョブを `launchctl kickstart` する。取得は更新ジョブに任せ、開始だけを確かめる
- 更新ジョブは常設の LaunchDaemon `io.github.shinyaoguri.pochi.update` で、`RunAtLoad`・`KeepAlive` を付けず、`kickstart` されたときだけ `pochi update run` を 1 回動かす。
  動いている間の `kickstart` は何もしないので、更新が重ならない
- エージェントの子プロセスにしないのは、更新の途中でエージェントを起こし直す (`kickstart -k`) と、launchd がエージェントのプロセスグループを止め、
  sudo で起こした子も道連れになるため。更新ジョブは launchd が持つので、エージェントの起こし直しの影響を受けない。標準出力は `/Library/Logs/pochi/update.log`
- **更新ジョブは root で動く** ([0017](0017-launchdaemon-service-layout.md) の「root を指定した定義は弾く」の、この 1 つだけの例外)。
  plist の中身は固定 (`ProgramArguments` は `[BinPath, "update", "run"]`) で、`_pochi` から渡るのは要求の版の文字列だけ。
  要求・結果・ログを置く `/Library/Logs/pochi` は root の所有なので ([0028](0028-distribution-and-uninstall.md) の印と同じ理由)、`_pochi` もジョブも差し替えられない。
  要求は通常のファイルだけを読み (リンクをたどらない)、大きさの上限と版の書式を確かめてから使う
- 更新ジョブの LaunchDaemon は、エージェントと一緒に `pochi install`・`pochi init` が置き、`pochi uninstall` が外す。
  **更新ジョブの中から起こした `pochi install` は、更新ジョブ自身の LaunchDaemon を入れ直さない** (入れ直すと、動いている自分を launchd が止める)。
  定義が変わった版では、次に人が `sudo pochi setup` を打ったときに入れ直す。だから更新ジョブの定義は小さく保ち、めったに変えない

### 更新ジョブ (`pochi update run`) が行うこと

1. 要求を読む。結果のファイルに「実行中」を書く
2. 要求の版がいまの版と同じなら、何もせず「適用済み」で終える
3. `internal/dist` で、その版のリリースを調べ、配布物・`SHA256SUMS`・`SHA256SUMS.sig` を root だけが読める一時ディレクトリへ取り、署名・照合・展開を行う
4. 取り出した pochi が求めた版を名乗ること、`update` を持つこと (`pochi update --help`) を確かめる。
   **`update` を持たない版へは移らない**: 移ると、その Mac は自動更新で戻れなくなる (自動更新を持つ最初の版より古い版を固定したとき)
5. 取り出した版の `pochi install --dry-run` を動かす。止まれば (旧構成など、`install` では済まない移行が要る) 何も置かずに「手動の移行が要る」で終える
6. エージェントの状態 (`/v1/state`) を読み直し、`busy` のランナーがあるか、状態を読めなければ、何も置かずに「見送り」で終える
   (ジョブの実行中に入れてよいと名乗る版は確かめない。[0061](0061-update-during-jobs.md))
7. 取り出した版の `pochi install` を動かす。置く・エージェントを起こし直す・起動を確かめる・だめなら `pochi.previous` へ戻す、は #124 の仕組みのまま ([0028](0028-distribution-and-uninstall.md) の「更新の確かめと戻し」)
8. `install` が成功し、`/usr/local/bin/pochi` が求めた版を名乗れば「適用済み」。`install` が失敗し、元の版に戻っていれば「戻した」。
   更新中の印 (`install-pending`) が残っていれば「人手が要る」(戻すのも失敗した。エージェントが止まっていることがある)

ランナーの LaunchDaemon には触らない (`install` の範囲)。ランナーは actions/runner で、pochi の更新では起こし直さない ([0028](0028-distribution-and-uninstall.md))。

### 結果は 1 つのファイルに残し、エージェントと人が読む

`/Library/Logs/pochi/update-result.json` (root・644)。誰でも sudo なしで読める。

| 項目 | 中身 |
|---|---|
| `target` | 要求された版 |
| `from` | 更新ジョブが始まったときの版 |
| `outcome` | `running` / `applied` / `deferred` / `failed` |
| `reason` | `failed`・`deferred` の種類 (下の表)。それ以外では空 |
| `detail` | 人が読む 1 行 (最後のエラー)。秘密は含まない |
| `attempts` | 同じ `target` で続けて失敗・見送りになった回数 |
| `requestedAt` | 読んだ要求の時刻 (RFC 3339)。旧版の結果には無い |
| `startedAt`・`finishedAt` | RFC 3339 |

| `reason` | いつ | エージェントはその版をもう一度要求するか |
|---|---|---|
| `unavailable` | GitHub に届かない・5xx・回数制限 | 待ち時間を伸ばしてやり直す |
| `not-found` | その版のリリースか配布物が無い (固定した版がまだ出ていない) | 待ち時間を伸ばしてやり直す |
| `broken` | 署名・照合が合わない、取り出したものが版を名乗らない | **しない** |
| `unsupported` | 取り出した版が `update` を持たない・この Mac で起動できない | **しない** |
| `needs-setup` | `install --dry-run` が止まった (手動の移行が要る) | **しない** |
| `rolled-back` | 置いた版が起動せず、直前の版に戻した | **しない** |
| `stuck` | 戻すのにも失敗し、更新中の印が残った | **しない** |
| `busy` (`deferred`) | 置き換える直前に busy のランナーがあった・状態を読めなかった | ランナーが空いてから |

「しない」は、`target` が変わる (設定で別の版を選ぶ) か、エージェントの版が変わる (人が `sudo pochi setup` を打った) までの間。

### エージェントの判断

エージェントは 1 分ごとに、last-known-good の設定・状態モデル・結果のファイルから、要求するかを決める。判断は純粋な関数にし、テストで網羅する。

- 適用する版: `update.version` が無いか `manual` なら無し。`vX.Y.Z` ならその版。`latest` なら GitHub Releases の最新 (prerelease と下書きを除く)
- `latest` は 6 時間ごとに照会する。待機中に公開先が変わることがあるため、前の照会結果で要求できると判断したときも、その周期に 1 回照会し、取得した版で判断し直す (#329)。
  成功から次の定期照会までは 6 時間。照会に失敗したら前の候補を捨て、30 分後に照会し直す。それまでは `unknown` とし、要求しない。
  確認はエージェントが要求を出すまで。更新ジョブは指定されたタグから取得するので、その後で `latest` を変えても開始済みの更新は取り消せない
- 次のどれかなら要求しない
  - 適用する版が無い・いまの版と同じ
  - `latest` で、最新がいまの版より古い (下げない)
  - 手元でビルドした版 (`0.0.0` など。[0039](0039-setup-as-single-entry.md) と同じく、取りに行かない)
  - ランナーのどれかが `busy` で、同じ `target` が `busy` で見送られている ([0061](0061-update-during-jobs.md)。見送られていなければ要求し、更新ジョブが見分ける)
  - 結果のファイルで、同じ `target` が「しない」の失敗になっている
  - 結果のファイルで、同じ `target` が「適用済み」なのに、それより古い版が動いている (人が手で戻した。[追記](#追記-2026-12-26333--手で前の版に戻したら同じ版へ上げ直さない))
  - 同じ `target` の `unavailable`・`not-found` の待ち時間の中 (30 分から倍にして 6 時間まで)
  - 要求してから 5 分以内 (更新ジョブがまだ結果を書いていない)。`running` のまま 1 時間たったものは、止まったと見なして `unavailable` と同じに扱う
- 固定した版がいまより古ければ、要求する (悪い版から戻す道)。`update` を持たない版なら、更新ジョブが `unsupported` で止める
- 設定の同期が `error` でも、last-known-good の設定で判断する (壊れた設定の PR が更新を止めない)

### 更新ジョブが要求を読んだことを確かめる (#372)

実機で `kickstart` が成功しても、macOS の起動制約により更新ジョブが開始記録を書く前に終了した。
再試行が成功した際にも、起動途中の `launchctl print` に前回の `OS_REASON_CODESIGNING` が残っていた。
そこで `update start` は最長 5 秒、100 ミリ秒ごとに結果を読み、版と要求時刻が一致し、開始時刻のある記録を待つ。
完了済みでも開始を確認できる。旧版の結果を読む `status` とエージェントは、要求時刻の項目が無いときだけ従来の開始時刻との比較を使う。

確認できず、更新ジョブが起動に失敗して止まっていれば (`job state = spawn failed`)、launchd の登録を作り直し (`bootout`・`bootstrap`)、
同じ要求のまま 1 回だけ起こして、もう一度最長 5 秒待つ (#404・#427)。

- 実機 (macOS 27.3) では、`pochi` を置き換えたあとの最初の起動が `Launch Constraint Violation` で拒まれる。launchd が前の版の指紋を覚えているためとみられる (指紋の値は見ていない)。
  v0.10.0 までは `kickstart` だけをし直し、それで通っていた。v0.11.0 への更新では、制約の取り直しが `Unable to get updated LWCR … No such process` で失敗し、
  30 分後の再試行も同じだった。手で登録し直すと 1 回で始まった。取り直しに失敗する理由は分かっていない
- この失敗では `OS_REASON_CODESIGNING` が残らないので、理由では見分けず、起動に失敗したことだけを見る
- 登録を外すと動いているジョブも止まる。更新ジョブと同じ鍵を握ってから外し、握れなければ外さない
- 登録が外れたままなら (前回の `bootstrap` が失敗した)、同じように登録する。管理者が止めたもの (無効の印) と、状態を読めないものには触らない

更新ジョブは自分の LaunchDaemon を入れ直さないので、登録を作り直さなければ、起動できないまま次の更新が進まなくなる。

それでも確認できなければ `start` は失敗で返す。前回の終了理由は診断の補助に限り、開始の判定には使わない。遅れて更新ジョブが始まる可能性があるので、結果は更新ジョブだけが書く。
エージェントは要求失敗時の既存の待ち時間 (30 分) を使い、その間は要求ファイルだけで更新中と扱わない。遅れて届いた結果は次の判断に使う。

### `pochi.yaml` の書式

```yaml
update:
  version: v0.3.1   # この版に固定する。古い版も選べる
# version: latest   # GitHub Releases の最新に追従する。古い版へは下げない
# version: manual   # 自動では変えない。update を書かないのと同じ
```

| 項目 | 必須 | 型 | 制約と既定値 |
|---|---|---|---|
| `update` | | マップ | 省略すると手動 |
| `update.version` | ○ (`update` を書くなら) | 文字列 | `manual`・`latest`・`vX.Y.Z` (`v` を付けた SemVer の 3 桁) のどれか |

- **既定は手動。** 新しい版が公開されても、`update` を書いていない Mac は変わらない
- 版は Mac ごとの設定リポジトリに書くので、1 台で試してからほかの Mac の設定を同じ版にする、という進め方になる
- `update` を知らない古いエージェントは、知らないキーを誤りにし、設定全体を last-known-good のままにする (`sync.status` が `error`)。
  **先にその Mac を、自動更新を持つ版へ手で (`sudo pochi setup`) 上げてから書く**。設定リポジトリの雛形には注釈として書き、値は入れない

### 適用中の版と失敗の理由を見られるようにする

- snapshot の `agent` に `update` を足す (v1 への追加。JSON Schema の `required` に入れない。[state-protocol.md](../design/state-protocol.md) の互換性)。
  適用する版・最後の結果・`reason` を載せ、`detail` は載せない (別の端末にも配るため)。renderer は使わなくてよい
- `pochi update status` は、エージェントの状態と結果のファイルを読んで表示する。sudo は要らない
- `pochi doctor` の項目 `update-held` (「設定で選んだ版に、しない失敗で届いていない」) で警告する (#214。[0032](0032-doctor.md) の表)。エージェントの `agent.update` を読み、`status` が `held` で、`last` が同じ版の `failed` なら警告

### 手動の移行が要る版

[0028](0028-distribution-and-uninstall.md) の「旧版に戻せない移行は `pochi install` では行わず、`install` は古い置き方を見つけたら何も変えずに止まる」をそのまま使う。

- そういう版を出すときは、その版の `install` (と `--dry-run`) が旧構成を見つけて止まるようにする。自動更新は 5 の段で止まり、`needs-setup` として残る
- 管理者は、`pochi update status` か doctor で気付き、その Mac で `sudo pochi setup` を打つ。リリースノートにも書く
- `install` が sudoers・エージェントの plist を置き直すのはこれまでどおりで、移行には当たらない (新しい規則も `install` で届く)

### 追記 (2026-12-26、#333) — 手で前の版に戻したら、同じ版へ上げ直さない

新しい版が設定を同期できないときは、人が `sudo pochi setup --version <前の版> --allow-downgrade` で戻す。
エージェントは起動してすぐ、設定の同期を待たずに、手元に残った last-known-good で判断する。そこには戻す前の版が書かれているので、
先に設定リポジトリを直しておいても、戻した直後に不良版をもう一度要求していた。

同じ `target` が適用済みで、いまの版がそれより古ければ、`held` にして要求しない。

- 適用した版より古い版が動くのは、人が `--allow-downgrade` を付けたときだけ。設定の版より、この Mac で人が選んだ版を優先する
- 起動後の最初の同期を待つ案は採らない。同期が失敗し続けると、結局は残った設定で判断することになる
- 設定で別の版を選ぶか、`latest` がさらに新しい版を指せば、要求に戻る。いまの版のほうが新しいとき (人が手で上げた) は、これまでどおり固定した版へ戻す
- 判断するのは戻した先の版のエージェントなので、この動きを持たない v0.9.0 以前へ戻すときは効かない。人が手で入れた不良版も、適用済みの結果が無いので対象にならない

## 検討した案

- **root の常駐タイマーが、設定を自分で読んで更新する**: 不採用。sudoers は増えないが、root が `_pochi` の持ち物の設定全体 (`/var/pochi/config`) を解釈することになり、
  busy の判断や待ち時間がエージェントと二重になる。版の文字列だけを sudoers の正規表現と Go で 2 回確かめる形のほうが、root に入る値が小さい
- **エージェントが sudo で `pochi setup --version …` を呼ぶ**: 不採用。setup は初期設定と標準環境の段 (管理者として brew を動かす) まで行い、自動で動かすには広すぎる。
  しかもエージェントの子プロセスになるので、エージェントを起こし直した時点で止まる
- **`update start` が setsid で切り離した子を残す**: 不採用。launchd が切り離した子をどう扱うかは文書化されていない。LaunchDaemon なら、動いているかを `launchctl print` で、出力をログで見られる
- **エージェントが取得と照合まで済ませ、root には置くだけをさせる**: 不採用。root が `_pochi` の書いたファイルを置くことになり、`_pochi` が乗っ取られると任意のバイナリを root にできる。取得と検証は root が自分で行う
- **通知だけにして、人が `sudo pochi setup` を打つ**: 不採用。Mac を回る手間が残り、Issue の目的を果たさない
- **署名なし (チェックサムだけ)**: 不採用。自動更新では、Release の差し替え (`contents: write` のトークンの漏洩など) が人の目を通らずに全台の root 実行になる
- **artifact attestation (Sigstore)**: 不採用。検証に Fulcio の証明書の鎖・透明性ログ・TUF の一式か、`gh` が要る。依存を持たない方針 (AGENTS.md) と合わない
- **minisign**: 不採用。書式は単純だが、署名する CI と確かめるスクリプトに minisign を入れることになる。`ssh-keygen` は macOS にも ubuntu のランナーにも入っている
- **設定リポジトリに SHA-256 も書かせる**: 不採用。`latest` に追従できず、版を上げるたびに管理者がハッシュを写すことになる
- **Mac の側 (machine.json) でも自動更新を有効にさせる**: 不採用。設定リポジトリは Mac ごとで、書けるのはその Mac の管理者だけ。選べるのが署名済みの公式リリースに限られるので、二重の有効化は手間だけ増える
- **更新したあと、設定の同期が通るまで見届けて戻す**: 見送り。`install` の確かめ (版と起動時刻) を越える条件は、版ごとに意味が変わる。
  同期できない版を入れてしまったら、その Mac で `sudo pochi setup --version <前の版> --allow-downgrade` を打つ (手順に書く)
- **表示アプリも同じ仕組みで更新する**: 別にする。`.app` はログインしたユーザーの持ち物で、root の更新ジョブが触るべきものではない。
  ただし表示専用ユーザーを使う Mac では、pochi の置き場に置いた表示アプリを、本体を置いたあとに同じ版へ揃える ([0047](0047-managed-display-app.md))

## 実機で確かめたこと

[v0.3.0 と v0.4.0 の間の更新](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7796029343) で次を確かめた。

- 古い版・新しい版への固定と `latest` への追従が通った。エージェントを起こし直しても更新ジョブは最後まで動き、結果は `applied` になった
- 両方向ともジョブの終了を待って適用し、ランナーを起こし直さなかった。どちらも [0061](0061-update-during-jobs.md) より前の版
- 存在しない版では `not-found` で現在の版を保ち、31 分後に再び要求した

署名については [v0.3.0 の公開後](https://github.com/shinyaoguri/pochi/issues/138#issuecomment-7700016139) に、配布した `SHA256SUMS.sig` を埋め込みと同じ公開鍵で検証できた。

[v0.5.0 の通信断試験](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7843691602) では、管理者が通信を切る前と後に `sudo pochi update start v9.9.9` で更新を要求した。
[通信できたとき](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7843386307) は HTTP 404 で `not-found`、名前解決に失敗したときは `unavailable` となり、どちらも v0.5.0 を保った。
通信復旧後、エージェントは `latest` の対象を v0.5.0 と確認して `idle` になった。手動で要求した版の失敗は最後の結果として残った。

起動しない版からの巻き戻しは、GitHub の使い捨ての macOS 26.7.3 (`macos-26`) で確かめた (2026-12-26、[#405](https://github.com/shinyaoguri/pochi/pull/405) を含む main からのビルド)。
試験用の鍵を埋め込んだ 0.90.1 から、同じ鍵で署名し、`agent` だけが起動直後に終わる 0.90.2 へ、エージェント自身に要求させた。

- 要求から 82 秒で `rolled-back` になり、置き場の版・SHA-256・応答するエージェントの版が 0.90.1 に戻った。エージェントが応答しなかったのは約 70 秒。`install-pending` と `pochi.new` は残らなかった
- `agent.update.status` は `held` になり、10 分待っても 0.90.2 を要求し直さなかった
- organization とランナーは無く、設定は last-known-good として手で置いた。#404 の起動制約の拒否はこの環境では起きなかった

起動制約で拒まれたときの起こし直しは、Mac mini (M2、macOS 27.3) の v0.9.0 で確かめた (2026-12-26、#404)。
v0.8.1 から置き換えた約 40 秒後に同じ版をもう一度要求すると、最初の起動は拒まれ、起こし直しで更新ジョブが始まった。
同じ日に v0.9.0 → v0.10.0 → v0.9.0 → v0.10.0 と続けて入れ替え、3 回とも 1 回目の要求で適用された ([0333](0333-candidate-release.md#確かめたこと))。

v0.10.0 → v0.11.0 では始まらなかった (2026-12-26、#427)。起動制約で拒まれたあと、起こし直しも 30 分後の再試行も `Unable to get updated LWCR` で失敗し、
手で登録し直すと 1 回で始まって 15 秒で適用された。ランナーの PID は変わらなかった。

登録し直しは v0.11.1 で確かめた (2026-12-27)。同じ Mac で更新ジョブの登録を `launchctl bootout` で外し、同じ版を要求すると、1 回の `update start` が登録し直して始めた。
登録はあるが起動に失敗して止まっている場合は、使い捨ての macOS 26 で確かめた ([#427](https://github.com/shinyaoguri/pochi/issues/427))。
v0.11.0 → v0.11.1 の更新と、置き換えた直後の同じ版の要求は、拒まれずに 1 回で始まった。

手で前の版に戻したときの `held` は、同じ Mac で確かめた (2026-12-27)。設定を v0.11.0 に固定したまま
`sudo pochi setup --version v0.10.0 --allow-downgrade` で戻すと、3 分たっても v0.10.0 のままで、`pochi update status` は「この版では自動で更新しません」と出た。
そのあと `sudo pochi setup --version v0.11.0` で戻した。設定を同期できない状態では試していない。

## まだ確かめていないこと

- 起動制約で実際に拒まれた更新ジョブが、登録し直しで始まること。v0.11.1 にしてからは拒否が起きていない (#427)
- 最新の版が現在の版より古いときに `latest` で版を下げないこと
- ランナーがジョブを受けている Mac で、起動しない版から巻き戻したあともジョブを受け続けること

## 影響

- 管理者は、Mac ごとの設定リポジトリの `pochi.yaml` に `update.version` を書くだけで、その Mac の pochi を更新できる。手順は [update.md](../guide/update.md)
- sudoers の規則が 1 つ増える (`update start`)。root で動く LaunchDaemon が 1 つ増える (更新ジョブ)
- リリースに `SHA256SUMS.sig` が増え、署名の鍵の管理 (作る・secret に置く・入れ替える) が要る。鍵が無いとリリースが止まる
- 導入済みの Mac の `pochi setup` も、署名を確かめられない版へは移らなくなる
- 手動の移行が要る版は、`install` が止まるように作ることが、自動更新の前提になる

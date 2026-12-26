# 0139. Apple Container の Linux ランナーは見送る。ログインなしで起動はできるが、ランナーのジョブからは届かない

## 状態

採用 (2026-12-26)。#139 で決めた手順 (未ログインでの起動と通信だけを先に確かめ、通らなければ保留にして、理由をここに残す) による。

## 文脈

[Apple Container](https://github.com/apple/container) を使えば、Apple シリコンの Mac で、ジョブごとに捨てる Linux ARM64 の環境を作れる。
一次検証 (2026-12-14。1.7.1・macOS 27.2.1・ログイン中) では、次を確かめた。

- `--rm` で終わったコンテナの跡は、正常終了・異常終了・強制停止のどれでも、次のコンテナに残らない。2 つ同時に動かしても混ざらない
- イメージを取得済みなら、起動から終了まで約 0.7 秒 (1 CPU・512 MiB)
- pochi の `go-linux` と同じ検査が、ゲストの中ですべて通る

残る問題は、誰もログインしていない Mac で使えるか。pochi のランナーは `_pochirunner` の LaunchDaemon で、
GUI のログインを前提にしない ([0017](0017-launchdaemon-service-layout.md)・[0036](0036-separate-runner-user.md))。
Apple Container の CLI は、`launchctl managername` の値で API サーバーの登録先を決め、そこへ XPC でつなぐ。

## 確かめたこと (2026-12-26)

使い捨ての macOS 26.7.3 (GitHub の `macos-26` ランナー) に 1.8.0 を入れ、`_pochirunner` と同じ形の、一度もログインしない利用者を作って試した。
仮想化の使えない環境なので、コンテナの起動そのものは見ていない。API サーバーの起動と通信だけを見た。

| 起動のしかた | `managername` | 結果 |
|---|---|---|
| 利用者の LaunchDaemon から `container system start` (いまのランナーと同じ条件) | `System` | 失敗。`XPC connection error: Connection invalid` |
| root が `launchctl asuser <uid> sudo -u <利用者>` を挟んで `container system start` | `Background` | 成功。`user/<uid>` に登録され、`status`・`ls` とイメージの取得が通る |
| 上で起動したあと、利用者の LaunchDaemon から `container status`・`ls`・`run` | `System` | **失敗。** API サーバーが見えず、`Connection invalid` |
| 上で起動したあと、ジョブの側も root の `launchctl asuser` で包む | `Background` | 届く |

**ログインなしで起動はできるが、いまのランナーのジョブからは使えない。** LaunchDaemon のプロセスは system の領域で相手を探すので、`user/<uid>` のサービスは見えない。

## 決定

**Apple Container の Linux ランナーは見送る。** Linux のジョブは、これまでどおり GitHub ホストのランナーで動かす。

使うには、次のどちらかで構成を変えることになり、得られるものに見合わない。

- **ジョブのたびに root が `asuser` で包む**: ジョブから root の操作を呼ぶ道が要る。`_pochirunner` には何の sudo も許さない決まり ([0036](0036-separate-runner-user.md)) を崩す
- **ランナーを `user/<uid>` の領域へ移す**: 起動のたびに root で動いて領域を作る LaunchDaemon が増え、
  エージェントの起動・停止・状態の確認 ([0024](0024-reconcile.md)) と sudoers の規則も、すべて作り直しになる

## 見直すとき

次のどちらかが起きたら、見直す。

- Apple Container が、LaunchDaemon (system の領域) から動く形に対応する
  (関連: [apple/container#1514](https://github.com/apple/container/issues/1514)・[#2008](https://github.com/apple/container/issues/2008))
- Linux のジョブを自分の Mac で動かす必要が、上の構成の変更に見合うほど大きくなる

見直すときは、上の表を新しい版で取り直してから、#139 の残り (実ジョブの受け渡し・異常系と容量の管理・互換性と負荷) へ進む。

## 影響

- pochi のコードと構成は変わらない。[ランナーの標準環境](../design/runner-environment.md) の「コンテナは無い」もそのまま
- 実機 (macOS 27) では、この 4 通りを試していない。登録先の決め方は 1.8.0 のソースでも同じだが、OS の側の違いは見ていない

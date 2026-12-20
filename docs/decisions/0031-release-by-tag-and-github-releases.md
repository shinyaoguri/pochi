# 0031. 版の正本は git のタグにし、人が起こすワークフローが universal binary を GitHub Releases に置く

> [0386](0386-standalone-menubar.md) で一部変更。表示アプリ ZIP の配布を終了し、メニューを CLI に同梱。

## 状態

採用 (2026-12-12)。[0028](0028-distribution-and-uninstall.md) が「別に決める」としたリリースの仕組みと、[0029](0029-display-app-shell.md) が #65 に預けた
`.app` の署名と公証の扱いを決める。[0019](0019-yaml-subset-and-config-template.md) の「版を固定したバイナリの取得に替える」は取りやめる。経緯は #65・#36

GitHub Actions での実行結果は「GitHub で確かめたこと」にまとめた。

`SHA256SUMS` に ed25519 の署名 (`SHA256SUMS.sig`) を付けることを [0045](0045-managed-update.md) で足した (コードの署名は ad-hoc のまま)

リリースのワークフローが使う Action を、完全なコミット SHA で固定することを [0054](0054-pin-workflow-dependencies.md) で足した

配布物を universal にすることは [0037](0037-apple-silicon-only.md) で改め、arm64 だけにした (`pochi-macos-arm64.tar.gz`・`pochi-app-macos-arm64.zip`)

`publish` が公開の直前にも出してよいコミットかを確かめ直すことと、下書きを id で指し、その実行が作ったものだけを片付けることを #272 で足した (「publish の確かめ直しと片付け」)

「出した版は打ち直さない」を GitHub の側でも強制すること (Immutable releases) を [0058](0058-immutable-releases.md) で足した

## 文脈

[0028](0028-distribution-and-uninstall.md) で、配るのはバイナリ 1 つにし、`sudo ./pochi install` で置くと決めた。いまは手元でビルドするしかなく、
ランナーにする Mac ごとに Go と Xcode Command Line Tools が要る。ビルド済みの配布物を置くために、次を決める。

- 版をどこに持つか。`main.version` は `0.0.0` のままで、どのビルドかを `pochi --version` から見分けられない
- 何を、どう作って、どこに置くか。途中で失敗したときに半端なものを見せないこと
- 変更履歴。手で書く `CHANGELOG.md` は更新が止まっていて (#36)、同じ内容は squash merge の PR タイトルとして main に残っている

## 決定

### 版の正本は git のタグ `v0.x.y` (SemVer)。リポジトリのファイルは変えない

- 次の版は、いちばん新しい `vX.Y.Z` のタグと、起こすときに選ぶ桁 (minor / patch) から `scripts/release.mjs` が決める。最初は `v0.1.0`
- リリースのための PR もコミットも作らない。版は、組み立てるときにバイナリ (`-ldflags "-X main.version=…"`) と `.app` の `Info.plist` へ入れる
- 上書きされていなければ、Go がバイナリに埋めた版 (`debug.ReadBuildInfo`) を名乗る。`go install …@v0.1.0` ならタグの版、
  リポジトリの中での `go build` ならコミットから作った版 (`0.0.0-<日時>-<コミット>`) になる
- 暦による版にはしない。Go modules はメジャー版 2 以上でモジュールパスに `/v2` を求めるので、`v2026.…` のタグは、
  設定リポジトリの CI が使う `go install github.com/shinyaoguri/pochi/cmd/pochi@latest` で解決できない
- **出した版は打ち直さない。** Go のモジュールプロキシが版の中身を覚え続けるので、同じタグで中身を変えると食い違う。壊れていたら次の patch を出す

### 人が `workflow_dispatch` で起こす

`.github/workflows/release.yml` は 3 つのジョブに分け、書き込みの権限は最後だけに渡す。

| ジョブ | 行うこと | 権限 |
|---|---|---|
| `plan` | main の先端で CI が通っていることを確かめ、版とノートを決める | 読み取り |
| `build` (`macos-26`) | 配布物を作り (`scripts/build-release.sh`)、展開して確かめる (`scripts/verify-release.sh`) | 読み取り |
| `publish` | 下書きの Release に載せ、取り直して比べてから公開する。`dry_run` では動かない | `contents: write` |

- **タグは GitHub が公開と同時に作る。** 先にタグを打たないので、途中で失敗しても、タグだけ・配布物の欠けた Release だけが残ることは無い。失敗したら下書きは消す
- 1 本ずつ走る (`concurrency`)。`publish` は版を計算し直し、計画と違えば止まる (失敗したジョブだけを、別のリリースが出たあとでやり直したときの手当て)
- `dry_run` が既定。main でないブランチからも試せる (出してよい条件は警告だけになる)

### publish の確かめ直しと片付け (#272 で追記)

ビルドの間に main が進んだときや、`publish` だけをやり直したときは、版が変わらなければ計算し直しても気付けず、古いコミットを出しうる。
Release の照会の失敗を「まだ無い」と見なしたり、下書きをタグの名前で指して、作れなかったときに同じ名前のほかの下書きを消したりもしうる
(定義を読んで見つけた経路で、起きたのを見たわけではない)。判断と GitHub への読み書きは `scripts/release-github.mjs` に移し、テストで場面を再現する。

- **公開の直前に確かめ直す。** `plan` と同じ判断 (main の上で、main の先端で、そのコミットへの main の push で `ci.yml` が `completed/success`) を、
  下書きを作る前と、公開する API を呼ぶ直前に行う。`publish` には CI を読むための `actions: read` だけを足す
- **照会できないことは「無い」でも「通った」でもない。** `gh api` は HTTP のエラーで 0 以外を返すので、標準エラーの `(HTTP 404)` だけを「無い」とし、
  それ以外の失敗 (網の不調・権限) では止まる。同じタグの Release は、タグで引く API が下書きを返さないので、一覧 (下書きを含む) から探す
- **下書きは id で指す。** 下書きはタグがまだ無いので、同じ名前のものがいくつもありうる。作成の応答の id を、配布物を載せる前に `$RUNNER_TEMP` の記録へ書き、
  載せる・取り直して比べる・公開する・消すは、どれもその id に対して行う
- **消すのは、記録の id がまだ同じタグの下書きのときだけ。** 記録が無い (作る前に止まった・作れたか分からない)・公開済み・照会できない、のどれでも消さずに理由をログに出す。
  残った下書きがあると次の実行は作る前に止まるので、人が確かめて消す

### 配布物は、universal binary と `.app` と `SHA256SUMS`

| ファイル | 中身 |
|---|---|
| `pochi-macos-universal.tar.gz` | `pochi` 1 つ (arm64・x86_64) |
| `pochi-app-macos-universal.zip` | 表示アプリ `pochi.app` (arm64・x86_64) |
| `SHA256SUMS` | 上の 2 つの SHA-256 |

- ファイル名に版を入れない。`releases/latest/download/<ファイル名>` がいつも最新を指し、手順を版ごとに書き換えずに済む
- バイナリを tar に入れるのは、実行の許可を残すため (そのまま置くと `chmod` が要る)
- **macOS の下限をフラグで渡す** (`pochi` は 13.0、`.app` は 15.0)。渡さないと、cgo を使うバイナリはビルドした Mac の版が下限になり、
  `macos-26` で作ったものが古い macOS で動かなくなる。13.0 は Go 1.27 が対応する下限
- `SHA256SUMS` は、取得の途中で壊れたものや取り違えに気付くためのもの。同じ Release に置くので、Release ごと差し替えられた場合は守れない

### 署名は ad-hoc のまま。Developer ID の署名と公証は見送る

- リンカが ad-hoc 署名を付けるのは arm64 だけなので、`lipo` でまとめたあとに `codesign --sign -` で署名し直す。
  しないと x86_64 の側に署名が無く、`codesign --verify` が通らない
- `curl` で取ったファイルには quarantine の印が付かないので、Gatekeeper には止められない。手順は `curl` を使う形で書き、ブラウザで取った場合は印の外し方を案内する
- Developer ID には Apple Developer Program (有償) の証明書と、それを CI の secrets に置くことが要る。いまの使い手は手順どおりに `curl` で入れられる人なので、見合わない

次のどれかになったら見直す。

- ターミナルを使わない人に `.app` を配る
- 表示アプリが、署名の主体を確かめる macOS の仕組み (通知・キーチェーンの共有・画面収録の許可など) を使う。ad-hoc 署名は作り直すたびに別のアプリとして扱われる
- ad-hoc 署名の `.app` では、更新のたびに「ログイン時に起動」の登録が外れると分かった ([0029](0029-display-app-shell.md) の「まだ確かめていないこと」)
- macOS が、印の無い ad-hoc 署名のバイナリも止めるようになった

### 変更履歴はリリースノートにする

前のタグから今回までの main のコミットの件名 (= PR タイトル) を、type ごとに並べる。手で書く `CHANGELOG.md` はやめ、Releases への案内だけを残す。
PR タイトルは CI の `pr-policy` が形を検査しているので、そのまま材料にできる。

## 検討した案

- **release-please**: 不採用。リリースのたびに版と CHANGELOG を書き換える PR が 1 本増える。版の正本がファイルとタグの 2 か所になる
- **タグの push をきっかけにする**: 不採用。配布物が揃う前にタグが見え、ビルドに失敗するとタグだけが残る。打ち間違えた版も取り消せない
- **main に入るたびに出す**: 不採用。`pochi install` は人が打つので、版が増えても届かない。区切りは人が決める
- **GitHub の自動生成のノート**: 不採用。PR のラベルで分けるので、PR タイトルの type とは別にラベルを付け続けることになる
- **CPU ごとに別の配布物**: 不採用。手順が `uname -m` で分かれる。まとめても tar.gz で 10 MB に届かない
- **artifact attestation (ビルドの出所の証明)**: 見送り。Release の差し替えにも気付けるが、確かめる側に `gh` が要る。使い手が増えたら足す

## GitHub で確かめたこと

- [v0.3.0 の試行](https://github.com/shinyaoguri/pochi/issues/138#issuecomment-7699899836) で `setup.sh` を含む配布物を検査し、
  [公開後](https://github.com/shinyaoguri/pochi/issues/138#issuecomment-7700016139) にも配布物を取り直して署名とチェックサムを照合した
- v0.5.0 の [試行](https://github.com/shinyaoguri/pochi/actions/runs/50007128648) と [公開](https://github.com/shinyaoguri/pochi/actions/runs/50007593182) で、
  `macos-26` のビルドと検査が通った。公開時は `GITHUB_TOKEN` で下書きを作り、`gh api` で配布物を載せて取り直し、下書きの id を指定して公開し、タグが付いた

## まだ確かめていないこと

- 下限にした古い macOS (13〜) で動くこと (Intel の実機は [0037](0037-apple-silicon-only.md) で対象から外した)。テストを回しているのは `macos-26` (arm64) だけ
- タグを打ったあとの `go install …@latest` が、タグの版を名乗ること
- 公開前に止まったとき、`gh api` でその実行が作った下書きだけを id で削除できること

## 影響

- ランナーにする Mac に Go も Xcode Command Line Tools も要らなくなる。手順は [docs/guide/install.md](../guide/install.md)
- 設定リポジトリの CI は `go install …@latest` のままにする。配布物は macOS 用で、CI は `ubuntu-latest` で動くため。
  最初のリリースからは、`@latest` が main の先端ではなく最新のタグを指すようになる
- リリースノートの材料になるので、PR タイトルは使う人が読む文として書く
- 配布物の名前と `SHA256SUMS` は手順から参照される。変えるときは install.md・display-app.md と一緒に直す

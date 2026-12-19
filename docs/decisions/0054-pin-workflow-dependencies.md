# 0054. ワークフローの Action は完全なコミット SHA で固定し、CI が取る外部ツールは照合してから使う

## 状態

採用 (2026-12-15)。#273。[0031](0031-release-by-tag-and-github-releases.md) のリリースのワークフローと、[0045](0045-managed-update.md) の署名のジョブが使う Action の参照を固定する

**GitHub の上ではまだ確かめていない** (「まだ確かめていないこと」)

## 文脈

リリース (`.github/workflows/release.yml`) は、署名の秘密鍵を `sign` ジョブにだけ、書き込みの権限を `publish` ジョブにだけ渡している ([0031](0031-release-by-tag-and-github-releases.md)・[0045](0045-managed-update.md))。
ところが Action をメジャーのタグ (`actions/checkout@v7` など) で参照していて、タグは動かせる。参照先が変わると、リポジトリに差分が無いまま、鍵や権限と同じジョブで動く中身が変わる。

- `sign` では `actions/checkout`・`actions/download-artifact`・`actions/upload-artifact` が、秘密鍵を読む段と同じジョブで動く。`publish` も同じ顔ぶれで、`contents: write` のトークンと同じジョブで動く
- `build` の配布物は `sign` と `publish` に流れる。`sign` は受け取った配布物を `SHA256SUMS` で照合するが、`SHA256SUMS` も `build` が作るので、`build` の Action (`actions/setup-go` など) が書き換わると、署名される中身ごと変わる
- [GitHub の推奨](https://docs.github.com/en/actions/reference/security/secure-use) は、Action を完全なコミット SHA で固定すること (不変な参照はこれだけ)。
  ただし fork にだけあるコミットも、元のリポジトリの名前と SHA で参照できる。SHA が公式のリポジトリのリリースのタグを指すことも確かめないと、固定の意味が薄い
- CI の `lint` ジョブは、actionlint の取得用スクリプト (`download-actionlint.bash`) を raw.githubusercontent.com から取ってその場で実行し、そのスクリプトが取った実行ファイルを動かしていた。
  URL はタグで書いていたが、スクリプトも実行ファイルも照合していない
- Dependabot (github-actions) は、`uses: owner/repo@<SHA> # vX.Y.Z` の形の参照なら、SHA とコメントの版を一緒に書き換える PR を出す。cooldown (7 日) はこれまでどおり効く

## 決定

### `.github/workflows/` の Action は、すべて完全なコミット SHA で固定する

形は `uses: owner/repo@<40 桁の SHA> # vX.Y.Z`。コメントには、その SHA を指す完全な版のタグを書く (メジャーのタグ `v7` ではなく `v7.0.1`)。

範囲は `release.yml` だけにせず、`.github/workflows/` のすべてのファイルにする。

- `release.yml` の各ジョブが使う Action (`checkout`・`setup-go`・`setup-node`・`upload-artifact`・`download-artifact`) は `ci.yml`・`website.yml` も使い、Dependabot は同じ Action をまとめて書き換える。
  ファイルごとに方針を分けると、同じ Action が SHA とタグで混ざり、検査も「どのファイルが対象か」の表を持つことになる
- 書き込みの権限を持つのは `release.yml` だけではない。`website.yml` の公開は `pages: write`・`id-token: write`、`freshness.yml` は `issues: write` を持つ
- `ci.yml` は ruleset の必須チェックで、main に入るものを決める
- 代わりに Dependabot の PR が増える (メジャーだけでなく minor・patch でも来る)。確認は週次なので、1 つの Action につき多くても週に 1 本

固定しないもの:

- 設定リポジトリの雛形 (`templates/config/.github/workflows/`)。利用者のリポジトリに写されるもので、このリポジトリの Dependabot は追わない (`directory: "/"` が見るのは `.github/workflows/` だけ)。
  SHA で書くと、古い SHA が配られ続ける。固定するかは、利用者が自分のリポジトリの Dependabot と一緒に選ぶ
- 開発規約の共通の核の検査 (`shinyaoguri/claude-plugins/.github/workflows/repo-core.yml@main`。2026-12-19 に追加)。
  同じ持ち主の、main を保護したリポジトリの再利用ワークフローで、固定すると検査を直すたびに全リポジトリの PR が要る。版のタグも無い。
  **PR のときだけ、読み取りだけのトークンで動き、秘密鍵も書き込みの権限も渡さない**ので、上の文脈で挙げた危険 (鍵や権限と同じジョブで中身が変わる) には当たらない。
  検査 (`check-action-pins.mjs`) は、この 1 つの文字列との完全一致でだけ見逃す。別のファイル・別のブランチは今までどおり落ちる
- ローカルの Action (`./…`) と `docker://` (いまは使っていない)。`docker://` を使うときは、digest で固定するかをそのときに決める

### 固定の漏れと食い違いを CI で落とす

`scripts/check-action-pins.mjs` (依存なし) が次を確かめる。

- `uses:` が上の形であること (40 桁の小文字の SHA と、`vX.Y.Z` のコメント)
- 同じリポジトリの Action を、どのファイルでも同じ SHA・同じ版で参照していること
- `--remote` を付けたとき: コメントの版のタグを、Action の公式のリポジトリ (`https://github.com/<owner>/<repo>`) から `git ls-remote` で引き、固定した SHA と一致すること。
  注釈付きのタグは剥がした先 (`^{}`) のコミットと比べる。fork にだけあるコミットや、コメントと違う SHA に気付く。トークンは使わない

形と食い違いは `scripts/test/check-action-pins.test.mjs` がこのリポジトリのワークフローに対して確かめ、CI の `renderer` ジョブ (`node --test 'scripts/test/*.test.mjs'`) で落ちる。
`--remote` は `lint` ジョブで回す。網が要るので、テストには入れない。

actionlint 1.7.12 には、参照がコミット SHA かを調べる規則が無い。

### 更新は Dependabot の PR で、版と変更内容を見てから入れる

- Dependabot は cooldown のあとで PR を出し、SHA とコメントを書き換える。PR の本文に、リリースノートと、前の版からのコミットの一覧が載る
- レビューでは、コメントの版・リリースノート (メジャーなら入力と挙動の変更) を読み、`lint` ジョブ (`--remote`) が通っていることを見る
- 手で足す・上げるときも同じ形で書き、`node scripts/check-action-pins.mjs --remote` を回す。SHA は
  `git ls-remote https://github.com/<owner>/<repo> refs/tags/<版> 'refs/tags/<版>^{}'` で引く (`^{}` の行があればそちら)。
  Action を新しく足すときは、公式の org のリポジトリかを確かめ、PR にその Action を使う理由を書く

### actionlint は、版と SHA-256 をリポジトリに書いて照合してから使う

- `scripts/install-actionlint.sh` が、公式リリースの配布物 (`actionlint_<版>_<OS>_<CPU>.tar.gz`) を取り、スクリプトに書いた SHA-256 と照合してから、実行ファイルだけを取り出す。
  取得に失敗したとき・照合が合わないときは、展開も実行もせずに止まる。取得用スクリプトは使わない
- 照合値は、公式リリースの `actionlint_<版>_checksums.txt` から写す。同じリリースに置かれたファイルなので、写した時点のリリースを信じることになる。
  写したあとでリリースの配布物が差し替えられれば、照合が合わなくなって気付く
- 照合値は、CI の Linux (amd64) と、手元の Apple シリコンの Mac ([0037](0037-apple-silicon-only.md)) の 2 つだけを持つ
- Dependabot はこのファイルを追えない。版はスクリプトの冒頭の手順で人が上げる。新しい版を知らせる仕組みは持たない:
  古い actionlint は、新しい書き方やランナーのラベルを知らずにエラーを出すので、そのとき上げる (検査が黙って緩むことは無い)

### 署名の鍵と公開の権限の範囲は変えない

ワークフローの `permissions`・`environment`・secret の参照には触らない。`lint` ジョブに足した段は、ワークフローの既定 (`contents: read`) のまま、トークンを使わない。

## 検討した案

- **`release.yml` だけを固定する**: 不採用。上の「範囲」のとおり、同じ Action が SHA とタグで混ざり、Dependabot の PR も分かれる
- **メジャーのタグのまま**: 不採用。参照先の変更がリポジトリに残らず、レビューを通らない
- **zizmor (`unpinned-uses`・`impostor-commit`)**: 見送り。同じことを確かめられるが、Python の道具を CI に入れ、それ自体の照合が要る。いまの検査は小さなスクリプトで足りる
- **pinact・ratchet (SHA へ書き換える道具)**: 不採用。固定は 1 回だけで、以後は Dependabot が書き換える
- **actionlint を `go install …@v1.7.12` で入れる**: 不採用。Go のチェックサムデータベースで照合でき、ハッシュを書かずに済むが、`lint` ジョブに Go を入れてビルドすることになり遅い
- **Renovate**: 不採用。Dependabot と二重になる。actionlint の版のためだけに入れるほどではない

## まだ確かめていないこと

- Dependabot が、この形の参照に PR を出し、SHA とコメントを一緒に書き換えること (cooldown のあとで分かる)
- GitHub のランナーの `lint` ジョブで、`git ls-remote` と `scripts/install-actionlint.sh` が通ること

## 影響

- Action を足す・上げるときは、SHA とコメントを書く。書かなければ CI が落ちる
- Dependabot の github-actions の PR が増える
- actionlint の版は人が上げる (手順は `scripts/install-actionlint.sh` の冒頭)。手元で `actionlint` を入れるときも、同じスクリプトが使える

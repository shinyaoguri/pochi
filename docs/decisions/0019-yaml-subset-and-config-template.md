# 0019. `pochi.yaml` は YAML の部分集合を自前で読み、設定リポジトリの雛形は `templates/config/` に置く

## 状態

採用 (2026-12-04)。[0013](0013-monitor-in-go.md) が「#9 で決める」とした YAML の扱いを決める。
[0013](0013-monitor-in-go.md) の表の「YAML の読み込み: 依存が 1 つ要る」は、この決定で置き換える。経緯は #9

## 文脈

設定リポジトリの `pochi.yaml` ([config-repo.md](../design/config-repo.md)) を監視側 (Go) で読む。
Go の標準ライブラリに YAML は無く、監視側は標準ライブラリで足りるものに依存を足さない方針である
([overview.md](../design/overview.md#設計の方針)・[0013](0013-monitor-in-go.md))。

`pochi.yaml` の中身は小さい。スカラー、2 段までのマップ、マップの列 (`runners`)、文字列の列 (`labels`) だけで、
アンカーも複数行の文字列も要らない。一方で、人が PR で手書きするファイルなので、コメントが書けることには価値がある。

| 案 | 良い点 | 悪い点 |
|---|---|---|
| (a) 標準ライブラリだけで、YAML の部分集合を自前で読む | 依存が増えない。行番号つきのエラーを自分で作れる。受け付ける構文を狭く保てる | パーサー (500 行ほど) とそのテストを自分で持つ。YAML として正しいのに pochi が読めない書き方がある |
| (b) YAML ライブラリの依存を足す | YAML の全体が読める。自前のコードが少ない | 監視側で初めての外部依存になり、`_pochi` の権限で動くデーモンに他人のパーサーが入る。長く標準だった `gopkg.in/yaml.v3` は保守が終わっており (GitHub の go-yaml/yaml はアーカイブ済みで、README の先頭に unmaintained と書かれている。最後の push は 2025-04-01。2026-12-04 に確認)、後継のどれを選ぶかと、その追随が続く。アンカーや型の自動判定 (`yes` が真偽値、`012` が 8 進数) など、設定に要らず事故のもとになる機能まで受け付ける |
| (c) 形式を変える (JSON) | 標準ライブラリで全体が読め、読み方に曖昧さが無い。`display/` の JSON とそろう | コメントが書けない (雛形や設定に説明を残せない)。末尾のカンマなど、手書きでつまずきやすい。`encoding/json` は値の行番号を返さないので、「どの行が悪いか」を出すには結局トークンを自分で追う。設計文書と Issue が前提にしてきた `pochi.yaml` を変えることになる |
| (c') 形式を変える (TOML など) | コメントが書ける | 標準ライブラリに無く、(a) か (b) と同じ問題が残る |

## 決定

**(a) `pochi.yaml` は YAML のまま、必要な部分集合だけを標準ライブラリで自前で読む。**

- 読むのは [config-repo.md の「対応する YAML の範囲」](../design/config-repo.md#対応する-yaml-の範囲) に書いた部分集合だけ。
  範囲を変えるときは、その節と `internal/config` のテストを一緒に直す
- **範囲の外の構文は、黙って別の意味に読まずに誤りにする。** pochi が受け付けた `pochi.yaml` は、
  ほかの YAML パーサーで読んでも同じ値になる、という性質を保つ。エディタや GitHub の表示、将来ほかの道具で読むときに食い違わない
- 型はスキーマから決める。YAML の版 (1.1 と 1.2) で読み方が変わる書き方は受け付けない。
  整数は符号も先頭の 0 も無い 10 進数だけ、引用符の無い文字列は YAML が文字列として読む形だけにする
  (`id: 123` や `id: yes` は「引用符で囲む」という誤りにする)
- 表に無いキー・重複したキーは誤りにする
- パーサーは `internal/config` の中に閉じ、ほかの用途 (ワークフローの YAML を読むなど) には使わない。
  YAML の全体が要る用途が出てきたら、そのときに (b) を改めて検討する
  → ワークフローの診断 (#133) で検討し、(b) は採らず、ワークフロー用の別の部分集合のパーサーを `internal/workflowcheck` に持つことにした ([0042](0042-workflow-static-diagnosis.md))

あわせて、設定リポジトリの雛形の置き場を決める。

- **template リポジトリ (`pochi-config-template`) の中身の正本は、このリポジトリの `templates/config/` に置く。**
  スキーマを変える PR で雛形も一緒に直せ、「雛形が `pochi validate` を通る」ことをこのリポジトリのテストで確かめられる
- `templates/` は [0014](0014-repository-layout.md) のレイアウトに足すトップレベルのディレクトリで、Go のファイルは置かない。
  監視側にも表示側にも属さない、設定リポジトリの側の成果物なので `internal/` の外に置く (0014 が JSON Schema を外に置くのと同じ理由)
- 雛形のワークフローは `templates/config/.github/workflows/` にあり、リポジトリ直下の `.github/workflows/` ではないので、
  このリポジトリの CI としては動かない。静的検査 (actionlint) はパスを指定してかける
- template リポジトリへの反映は、当面は手で写す。雛形が変わる頻度を見てから自動化を考える。
  写し忘れは、週次の `freshness.yml` が `scripts/check-template-drift.sh` で template リポジトリと比べて拾い、label:freshness の Issue に起票する (#84)

### `pochi validate` が見る範囲

→ パックの書式と参照も `pochi validate` で見るように変えた ([0030](0030-pack-format-v1.md))。エージェントが解釈しないことは変わらない

- 見るのは `pochi.yaml` のスキーマと、`pochi.yaml` と `display/` 配下の秘密情報らしき文字列だけにする
- #9 の本文にあった「存在しないキャラクターの参照」の検査は入れない。どのキャラクターを使うかは [0012](0012-split-monitor-and-display.md) で
  `pochi.yaml` から `display/display.json` へ移り、監視側は `display/` を解釈しないと決めたため。
  指すパックが無いときは表示側が標準キャラクターで描くので、設定の反映を止める理由にもならない
- `display/` の書式を CI で確かめたくなったら、監視側の `pochi validate` に足すのではなく、表示側の検査として別に作る (M5)

### 却下した案

- **(b) 依存を足す**: 上の表のとおり。読みたいのは 1 つの小さなファイルで、YAML の全体は要らない
- **(c) JSON にする**: 堅さでは最も良いが、コメントが書けないことが、人が PR で直す設定ファイルとしては痛い。
  行番号を出すための自前のコードも結局要る
- **雛形を template リポジトリにだけ置く**: スキーマの変更と雛形の変更が別のリポジトリに割れ、雛形が壊れても気付けない
- **雛形をバイナリに埋め込み、`pochi init` が書き出す**: [0011](0011-independent-machines.md) は設定リポジトリを template から作ると決めており、
  GitHub の template リポジトリのほうが `pochi` を入れる前でも中身を見られる。埋め込みが要るかは #8 で決める
  → 埋め込まない。`pochi init` は `pochi.yaml` 1 枚の雛形を表示する ([0025](0025-init-and-machine-settings.md))

## 影響

- 監視側は外部の依存を持たないままになる。`go.sum` も dependabot の gomod の更新も、まだ発生しない
- YAML として正しくても pochi が読めない書き方がある (先頭の `---`、複数行の文字列、フローマップなど)。
  エラーに「何に対応していないか」を出し、対応する範囲を config-repo.md に書いておく
- スキーマに項目を足すときは、型の読み取り (`internal/config/decode.go`)・検証・config-repo.md の表・雛形を一緒に直す
- (いまは、公開中の最新のリリースのタグを入れる。[0333](0333-candidate-release.md)) 設定リポジトリの CI は、リリースができるまで `go install github.com/shinyaoguri/pochi/cmd/pochi@latest` で `pochi` を入れる。
  リリースの仕組みが入ったら、版を固定したバイナリの取得に替える
  → 替えない。配布物は macOS 用で、CI は `ubuntu-latest` で動く ([0031](0031-release-by-tag-and-github-releases.md))
- template リポジトリを作る作業 (GitHub 上のリポジトリの作成と、`templates/config/` の中身の反映) が残る
  → 2026-12-12 に [`shinyaoguri/pochi-config-template`](https://github.com/shinyaoguri/pochi-config-template) を作り、中身を写した (#9)

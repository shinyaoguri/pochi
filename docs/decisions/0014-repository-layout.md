# 0014. Go のモジュールをルートに置き、表示側はトップレベルの別ディレクトリにする

## 状態

採用 (2026-12-03)。[0012](0012-split-monitor-and-display.md) が「監視側の骨格を作り直すときに決める」とした、
同じリポジトリの中での監視側と表示側の置き方を決める。経緯は #39

## 文脈

[0012](0012-split-monitor-and-display.md) で監視側と表示側を同じリポジトリに置き、ディレクトリを分けると決めた。
[0013](0013-monitor-in-go.md) で監視側は Go になり、表示側 (表示アプリの殻と標準 renderer) は M4 で入る。

Go のモジュールをどこに置くかで、モジュールパスとリリースのタグの形が決まる。

| 置き方 | モジュールパス | リリースのタグ |
|---|---|---|
| ルートに `go.mod` | `github.com/shinyaoguri/pochi` | `v0.1.0` |
| `monitor/go.mod` | `github.com/shinyaoguri/pochi/monitor` | `monitor/v0.1.0` (Go のサブディレクトリのモジュールの規則) |

## 決定

**Go のモジュールはリポジトリのルートに置く。表示側は M4 で、トップレベルの別ディレクトリに入れる。**

```
go.mod                 監視側のモジュール (github.com/shinyaoguri/pochi)
cmd/pochi/             CLI と `pochi agent` (1 つのバイナリ)
internal/protocol/     状態プロトコルの語彙と、snapshot の型 (M3)
internal/host/         CPU・メモリ・熱状態 (darwin だけ cgo)
internal/<関心>/       M1〜M3 で足す監視側のパッケージ
app/                   表示アプリの殻 (M4)
renderer/              標準 renderer (M4。ビルド不要の素の JS)
```

- 監視側のパッケージは `internal/` に置く。表示側は別の言語なので、Go のパッケージを外へ公開する理由が無い
- 状態プロトコルの JSON Schema (0012) は、監視側にも表示側にも属さない契約なので、M3 で `internal/` の外 (トップレベル) に置く
- 表示側のディレクトリに `.go` ファイルは置かない。`go build ./...`・`go test ./...` は Go のパッケージだけを見るので、表示側の中身に影響されない
- `display/` という名前は使わない。設定リポジトリの `display/` (表示側へ渡すファイル) と紛れるため

### 却下した案

- **`monitor/` と `display/` に対称に分ける**: 見た目は 0012 の分け方とそろうが、タグが `monitor/v0.1.0` になり、
  リリースと Homebrew の formula が一段ややこしくなる。`display/` の名前の問題もある
- **別リポジトリに分ける**: 0012 で却下済み

## 影響

- `go install github.com/shinyaoguri/pochi/cmd/pochi@<版>` と、リポジトリ全体の `vX.Y.Z` タグがそのまま使える
- 表示側の CI と dependabot は、M4 で `app/`・`renderer/` を対象に足す
- ルートの `go.mod` がリポジトリ全体を 1 つのモジュールとして扱うので、表示側のディレクトリに Go のファイルを置くと監視側のビルドに混ざる。置かない

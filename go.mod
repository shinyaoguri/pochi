module github.com/shinyaoguri/pochi

// 言語の版は minor までにする。CI (actions/setup-go の go-version-file) はこの minor の最新パッチを入れる。
// 外部の依存は持たない (docs/design/overview.md の「設計の方針」)
go 1.27

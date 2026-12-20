// Package pochi は、標準 renderer (renderer/) の静的ファイルをバイナリに埋め込む。
//
// この Mac の中と別の端末向けに (docs/decisions/0382)、エージェントが中身を解釈せずに配る。
// go:embed は自分より上のディレクトリを読めず、renderer/ に .go ファイルは置かない (docs/decisions/0014) ので、
// このファイルだけをリポジトリの根に置く。
package pochi

import (
	"embed"
	"io/fs"
)

// テスト (renderer/test)・モックの筋書き (renderer/dev)・package.json は、別の端末から見るのに要らないので入れない。
//
//go:embed renderer/index.html renderer/main.js renderer/style.css renderer/peers.html renderer/peers.js renderer/peers.css renderer/runtime renderer/plugins renderer/builtin
var rendererFiles embed.FS

// Renderer は、標準 renderer の静的ファイルを返す。根に index.html がある。
func Renderer() fs.FS {
	files, err := fs.Sub(rendererFiles, "renderer")
	if err != nil {
		panic(err) // 上の go:embed と名前が食い違わない限り起きない
	}
	return files
}

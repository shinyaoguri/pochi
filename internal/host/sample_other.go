//go:build !darwin || !cgo

package host

// Supported は、このビルドで負荷を取れるか。pochi install と pochi init は、取れないビルドを置かない。
const Supported = false

// Read は、darwin 以外か、cgo 無しでビルドした darwin では ErrUnsupported を返す。
//   - darwin 以外: pochi の対象は macOS だけで、これはエージェントのほかの部分を Linux でビルド・テストするためのスタブ
//   - cgo 無しの darwin (CGO_ENABLED=0・C コンパイラが無い): pochi validate のような負荷を取らないコマンドは動かせるようにする。
//     CLT の無い Mac で設定リポジトリの検査を動かすため (#111)
func Read() (Sample, error) {
	return Sample{}, ErrUnsupported
}

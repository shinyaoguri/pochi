//go:build !darwin

package host

// Read は darwin 以外では ErrUnsupported を返す。pochi の対象は macOS だけで、これはエージェントのほかの部分を
// Linux でビルド・テストするためのスタブ。
func Read() (Sample, error) {
	return Sample{}, ErrUnsupported
}

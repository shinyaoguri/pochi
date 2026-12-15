//go:build !darwin

package host

// statVolume は、darwin 以外では ErrUnsupported を返す (pochi の対象は macOS だけ。ほかの部分を Linux でビルド・テストするためのスタブ)。
func statVolume(string) (volumeStat, error) {
	return volumeStat{}, ErrUnsupported
}

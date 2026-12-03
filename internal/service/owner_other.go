//go:build !unix

package service

import "io/fs"

// ownerUID は unix 以外では所有者を取れない。pochi の対象は macOS だけで、これはビルドを通すためのスタブ。
func ownerUID(fs.FileInfo) (int, bool) {
	return 0, false
}

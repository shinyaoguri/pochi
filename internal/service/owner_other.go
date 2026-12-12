//go:build !unix

package service

import "io/fs"

// ownerUID は unix 以外では所有者を取れない。pochi の対象は macOS だけで、これはビルドを通すためのスタブ。
func ownerUID(fs.FileInfo) (int, bool) {
	return 0, false
}

// OwnerUID は unix 以外では所有者を取れないので -1 を返す。
func OwnerUID(fs.FileInfo) int {
	return -1
}

// ownerGID は unix 以外ではグループを取れない。
func ownerGID(fs.FileInfo) (int, bool) {
	return 0, false
}

// linkCount は unix 以外では名前の数を取れない。
func linkCount(fs.FileInfo) (uint64, bool) {
	return 0, false
}

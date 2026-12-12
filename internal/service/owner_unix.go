//go:build unix

package service

import (
	"io/fs"
	"syscall"
)

// ownerUID はファイルの所有者の uid を返す。
func ownerUID(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// OwnerUID はファイルの所有者の uid を返す。取れなければ -1。
func OwnerUID(info fs.FileInfo) int {
	if uid, ok := ownerUID(info); ok {
		return uid
	}
	return -1
}

// ownerGID はファイルのグループの gid を返す。
func ownerGID(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Gid), true
}

// linkCount はファイルの名前 (ハードリンク) の数を返す。
func linkCount(info fs.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Nlink), true
}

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

//go:build unix

package jobclean

import (
	"io/fs"
	"syscall"
)

// deviceOf は info のボリューム (デバイス番号) を返す。
func deviceOf(info fs.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	// Dev は darwin では int32、linux では uint64
	return uint64(st.Dev), true
}

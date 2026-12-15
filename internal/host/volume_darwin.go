//go:build darwin

package host

import (
	"fmt"
	"syscall"
)

// statVolume は path が属するボリュームを statfs で読む。cgo は使わないので、cgo 無しのビルドでも動く。
func statVolume(path string) (volumeStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return volumeStat{}, fmt.Errorf("host: statfs %s: %w", path, err)
	}
	bsize := uint64(st.Bsize)
	return volumeStat{
		id:         st.Fsid.Val,
		availBytes: st.Bavail * bsize,
		totalBytes: st.Blocks * bsize,
	}, nil
}

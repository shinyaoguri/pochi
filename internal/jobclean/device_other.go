//go:build !unix

package jobclean

import "io/fs"

// deviceOf は、ボリュームを調べられない OS では分からないと返す (mount 先の検査を飛ばす)。
func deviceOf(fs.FileInfo) (uint64, bool) {
	return 0, false
}

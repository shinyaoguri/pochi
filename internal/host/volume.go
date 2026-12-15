package host

import (
	"errors"
	"fmt"
)

// WorkSpace は、ジョブの作業先が属するボリュームの空き (docs/decisions/0051)。
type WorkSpace struct {
	// AvailBytes は root 以外のユーザーが書けるバイト数 (statfs の f_bavail × f_bsize)。
	// APFS のパージできる領域は含まない (いま書ける量ではないため)。
	AvailBytes uint64
	// TotalBytes はそのボリュームの大きさ (statfs の f_blocks × f_bsize)。
	TotalBytes uint64
	// Separate は、渡したパスが 1 つのボリュームに収まらなかったこと。値は空きの少ない方のボリュームのもの。
	Separate bool
}

// volumeStat は 1 つのパスの statfs の結果のうち、使うもの。
type volumeStat struct {
	// id はボリュームを見分ける値 (statfs の f_fsid)。
	id         [2]int32
	availBytes uint64
	totalBytes uint64
}

// ReadWorkSpace は、paths のそれぞれが属するボリュームの空きを読み、空きの少ない方を返す。
// ファイルを数えず、パスごとに statfs を 1 回呼ぶだけ。どれか 1 つでも読めなければ誤りを返す (少ない方を決められないため)。
// 読めないビルド (darwin 以外) では ErrUnsupported を返す。
func ReadWorkSpace(paths []string) (WorkSpace, error) {
	return readWorkSpace(paths, statVolume)
}

func readWorkSpace(paths []string, stat func(path string) (volumeStat, error)) (WorkSpace, error) {
	if len(paths) == 0 {
		return WorkSpace{}, errors.New("host: 作業先のパスが無い")
	}
	var out WorkSpace
	var first [2]int32
	for i, path := range paths {
		v, err := stat(path)
		if err != nil {
			return WorkSpace{}, err
		}
		if v.totalBytes == 0 {
			return WorkSpace{}, fmt.Errorf("host: %s のボリュームの大きさが 0 と返った", path)
		}
		if i == 0 {
			first = v.id
			out.AvailBytes, out.TotalBytes = v.availBytes, v.totalBytes
			continue
		}
		if v.id != first {
			out.Separate = true
		}
		if v.availBytes < out.AvailBytes {
			out.AvailBytes, out.TotalBytes = v.availBytes, v.totalBytes
		}
	}
	return out, nil
}

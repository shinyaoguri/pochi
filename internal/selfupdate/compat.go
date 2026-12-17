package selfupdate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Compat は、版が `pochi update compat` で名乗る、ジョブの実行中に入れ替えてよいかの手がかり (docs/decisions/0061)。
// 取り出した版のバイナリに聞く (署名と照合を確かめたあとで)。`update compat` を持たない版は、何も名乗らない版として扱う。
type Compat struct {
	// JobClean は、その版の `pochi job-clean` が受け付ける hook の呼び出しの形 (jobhook.AcceptedContracts)。
	JobClean []int `json:"jobClean"`
}

// ParseCompat は `pochi update compat` の出力を読む。
func ParseCompat(out string) (Compat, error) {
	var c Compat
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&c); err != nil {
		return Compat{}, fmt.Errorf("selfupdate: update compat の出力を読めない: %w", err)
	}
	return c, nil
}

// String は `pochi update compat` が出す 1 行 (改行なし)。
func (c Compat) String() string {
	data, err := json.Marshal(c)
	if err != nil {
		// []int だけの構造体なので起きない
		panic(err)
	}
	return string(data)
}

// SafeDuringJobs は、いま動いている版 cur から、この版 (next) へ、ジョブの実行中に入れ替えてよいかを返す。
// 置いてある hook は cur か、それより前の版が書いたもので、cur の job-clean が受け付けている。next がそれを全部受け付ければ、
// 実行中のジョブの終了の hook が next を呼んでも同じように片付く。cur が何も名乗らなければ (空)、入れ替えない。
func (next Compat) SafeDuringJobs(cur Compat) bool {
	if len(cur.JobClean) == 0 {
		return false
	}
	for _, c := range cur.JobClean {
		if !slices.Contains(next.JobClean, c) {
			return false
		}
	}
	return true
}

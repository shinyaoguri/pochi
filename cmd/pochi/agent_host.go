package main

import (
	"errors"
	"log"
	"strings"

	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/service"
)

// agentWorkPaths は、エージェントが空きを読むジョブの作業先 (docs/decisions/0051): ランナーごとの作業領域 (HOME・TMPDIR) と、
// ランナーのディレクトリ (その下の _work が checkout とビルドの置き場)。中のファイルは数えず、ボリュームの空きだけを読む。
func agentWorkPaths(l service.Layout) []string {
	return []string{l.JobsDir, l.RunnersDir}
}

// agentHostOptions は、負荷の sampler に渡すオプションを作る。ログに書くのは、取れないことと取れるようになったこと
// (本体・スワップ・作業先の空きを別々に)、作業先が別々のボリュームにあること (空きの少ない方を配る) だけで、量は書かない
// (量は snapshot で配る。docs/decisions/0051)。workPaths が空なら作業先を読まない。
func agentHostOptions(logger *log.Logger, hostErrors *repeated, workPaths []string) []host.Option {
	swapErrors := newRepeated(logger, "スワップを取れません: ", "スワップを取れるようになりました")
	workErrors := newRepeated(logger, "ジョブの作業先の空きを取れません: ", "ジョブの作業先の空きを取れるようになりました")
	// 別々のボリュームであることは誤りではないが、変わったときだけ 1 行書く仕組みが同じなので repeated を使う
	volumes := newRepeated(logger, "ジョブの作業先が別々のボリュームにあります。空きの少ない方を配ります: ",
		"ジョブの作業先が 1 つのボリュームに収まりました")
	separate := errors.New(strings.Join(workPaths, "・"))

	opts := []host.Option{
		host.WithOnError(hostErrors.report),
		host.WithOnPart(func(r host.PartReport) {
			switch r.Part {
			case host.PartSwap:
				swapErrors.report(r.Err)
			case host.PartWork:
				workErrors.report(r.Err)
				if r.Err != nil {
					return
				}
				if r.SeparateVolumes {
					volumes.report(separate)
				} else {
					volumes.report(nil)
				}
			}
		}),
	}
	if len(workPaths) > 0 {
		opts = append(opts, host.WithWorkPaths(workPaths...))
	}
	return opts
}

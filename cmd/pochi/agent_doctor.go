package main

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/service"
	"github.com/shinyaoguri/pochi/internal/state"
)

// doctorInterval は、設定の抜けの検査を繰り返す間隔。1 回目は起動時に調べる (docs/decisions/0032)。
const doctorInterval = 24 * time.Hour

// agentDoctor は、エージェントが定期的に回す検査を返す。macOS でなければ nil (調べるものが無い)。
func agentDoctor(goos string, layout service.Layout) func(ctx context.Context) []doctor.Result {
	if goos != "darwin" {
		return nil
	}
	return doctor.New(layout).Run
}

// watchDoctor は、起動時と doctorInterval ごとに check を回し、警告になった項目の id を状態モデルへ写す。ctx が終わると戻る。
//
// 検査は十数秒かかりうるので、自分のゴルーチンで呼ぶ。終わるまでは前の結果 (初回は「まだ調べていない」) のまま配る。
// 説明やパスは、状態にもログにも出さない。
func watchDoctor(ctx context.Context, check func(context.Context) []doctor.Result, clock agentClock, model *state.Model, logger *log.Logger) {
	after := clock.After
	if after == nil {
		after = time.After
	}
	var last []string
	for {
		results := check(ctx)
		if ctx.Err() != nil {
			// 途中で打ち切られた結果は「調べられない」ばかりなので、警告が消えたように見せない
			return
		}
		warnings := doctorWarnings(results)
		model.SetDoctor(&protocol.Doctor{Warnings: warnings})
		switch {
		case slices.Equal(warnings, last):
			// 同じ結果を毎日書かない
		case len(warnings) == 0:
			logger.Print("設定の抜けの検査: 警告はなくなりました")
		default:
			logger.Printf("設定の抜けの検査: 警告 %d 件 (%s)。詳しくは sudo pochi doctor で分かります", len(warnings), strings.Join(warnings, ", "))
		}
		last = warnings
		select {
		case <-ctx.Done():
			return
		case <-after(doctorInterval):
		}
	}
}

// doctorWarnings は、警告になった項目の id を検査の順に返す。調べられなかった項目は数えない。
func doctorWarnings(results []doctor.Result) []string {
	var ids []string
	for _, r := range results {
		if r.Status == doctor.Warning {
			ids = append(ids, string(r.ID))
		}
	}
	return ids
}

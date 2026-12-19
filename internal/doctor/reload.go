package doctor

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"

	"github.com/shinyaoguri/pochi/internal/maintenance"
)

// checkRunnerReload は、ランナーの入れ直し (docs/decisions/0314) が要るままになっていないかを調べる。
//
// 本体の更新はランナーの LaunchDaemon の定義を変えないので、新しい版が定義を変えていれば、setup をやり直すまで
// 古い定義のまま動く。入れ直しの途中で setup が強制的に終わると、受付を止めたままのランナーが残る。
func (c *Checker) checkRunnerReload(context.Context) finding {
	const setup = "sudo pochi setup で入れ直す (実行中のジョブは止めずに、完走を待つ)"
	rec, err := maintenance.Load(c.Layout.ReloadFile)
	switch {
	case errors.Is(err, maintenance.ErrNotPaused):
	case isDenied(err):
		return unknown(hintRoot, "入れ直しの記録を読む権限が無い")
	case err != nil:
		return unknown("sudo pochi setup の案内に従う", "%s", message(err))
	default:
		return warning("sudo pochi setup が動いていなければ、やり直す (止めたままの受付を元に戻し、残りを入れ直す)",
			"%s に始めた入れ直しを終えていない (受付を止めたランナーにはジョブが来ない)", rec.StartedAt.Local().Format("2006-01-02 15:04"))
	}

	list, err := c.Runners.List()
	switch {
	case isDenied(err):
		return unknown(hintRoot, "%s を読む権限が無い", c.Layout.RunnersDir)
	case err != nil:
		return unknown("", "%s", message(err))
	}
	var stale, skipped []string
	checked := 0
	for _, inst := range list {
		if !inst.Registered {
			continue // 登録の途中で止まった作りかけ。動いていない
		}
		job, err := c.Layout.RunnerJob(inst.Name, inst.Dir)
		if err != nil {
			skipped = append(skipped, message(err))
			continue
		}
		want, err := job.Plist()
		if err != nil {
			skipped = append(skipped, message(err))
			continue
		}
		have, err := c.readFile(c.Layout.PlistPath(job.Label))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			skipped = append(skipped, inst.Name+" の LaunchDaemon の定義が無い")
		case err != nil:
			skipped = append(skipped, inst.Name+" の LaunchDaemon の定義を読めない: "+message(err))
		case !bytes.Equal(have, want):
			stale = append(stale, inst.Name)
		default:
			checked++
		}
	}
	switch {
	case len(stale) > 0:
		return warning(setup, "LaunchDaemon が古い定義のまま動いている: %s", strings.Join(stale, "、"))
	case len(skipped) > 0:
		return unknown("sudo pochi setup で直す", "%s", strings.Join(skipped, "、"))
	case checked == 0:
		return unknown(hintInit, "導入済みのランナーが無い")
	}
	return ok("入れ直しの要るランナーは無い")
}

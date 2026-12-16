package doctor

import (
	"context"
	"errors"

	"github.com/shinyaoguri/pochi/internal/maintenance"
)

// checkMaintenance は、保守のために休止したままになっていないかを調べる (docs/decisions/0060)。
// 休止していることは、短くても警告にする。戻し忘れるとこの Mac にジョブが来ないままになり、長さでは保守の最中と見分けられない。
func (c *Checker) checkMaintenance(context.Context) finding {
	const off = "保守が終わったら sudo pochi maintenance off で元に戻す"
	rec, err := maintenance.Load(c.Layout.MaintenanceFile)
	switch {
	case errors.Is(err, maintenance.ErrNotPaused):
		return ok("休止していない")
	case isDenied(err):
		return unknown("sudo を付けて調べる", "休止の記録を読む権限が無い")
	case err != nil:
		return unknown(off, "%s", message(err))
	}
	return warning(off, "%s に始めた休止を終えていない (休止したランナーにはジョブが来ない)", rec.StartedAt.Local().Format("2006-01-02 15:04"))
}

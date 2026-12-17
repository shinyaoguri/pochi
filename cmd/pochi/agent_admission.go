package main

import (
	"log"
	"sync/atomic"
	"time"

	"github.com/shinyaoguri/pochi/internal/admission"
	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/maintenance"
	"github.com/shinyaoguri/pochi/internal/protocol"
)

// observeAdmission は sampler から毎回、その周期だけの値を受け取る。
// 同期した最後の有効な設定を使い、設定の一部しか反映できない間と保守中は試算を休む。
// stats の置き場や集計の成否には依存しない。
func observeAdmission(wire *atomic.Pointer[wiring], local *config.Config, maintenanceFile string, logger *log.Logger) func(time.Time, *protocol.Host) {
	var observer *admission.Observer
	var lower, upper int
	var last admission.Decision
	var logged time.Time
	return func(at time.Time, h *protocol.Host) {
		cfg := local
		if w := wire.Load(); w != nil {
			a := w.adopt()
			if !a.holdRemovals {
				cfg = a.cfg
			}
		}
		enabled := cfg != nil && cfg.Admission.Mode == config.AdmissionObserve
		if enabled && local == nil && maintenanceFile != "" {
			paused, _ := maintenance.Active(maintenanceFile) // 読めない記録も休止中
			enabled = !paused
		}
		if !enabled {
			if observer != nil {
				logger.Print("admission observe 試算を終了")
				observer = nil
			}
			return
		}
		if observer == nil || lower != cfg.Admission.MinCount || upper != cfg.SlotCount() {
			lower, upper = cfg.Admission.MinCount, cfg.SlotCount()
			observer = admission.New(lower, upper)
			logged = time.Time{}
			logger.Printf("admission observe 試算を開始 (下限 %d・上限 %d、実際の受付は変更しません)", lower, upper)
		}
		d, due := observer.Observe(at, admissionLoad(h))
		if !due {
			return
		}
		// 変化がなくても 10 分に 1 行残し、試算していない期間と区別する。
		if d.Target != d.Current || d.Reason != last.Reason || logged.IsZero() || at.Sub(logged) >= 10*time.Minute {
			logger.Printf("admission observe 仮の受付枠 %d → %d (%s)", d.Current, d.Target, d.Reason)
			last, logged = d, at
		}
	}
}

func admissionLoad(h *protocol.Host) admission.Load {
	if h == nil {
		return admission.Load{}
	}
	l := admission.Load{CPU: h.CPU, Mem: h.Mem, Thermal: string(h.Thermal)}
	if h.Swap != nil {
		l.SwapMeasured, l.SwapOut = true, h.Swap.OutBytesPerSec
	}
	if h.Work != nil {
		l.WorkMeasured, l.Free = true, h.Work.AvailBytes
	}
	return l
}

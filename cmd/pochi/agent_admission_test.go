package main

import (
	"bytes"
	"log"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/protocol"
)

// 設定の同期から実際の計測経路を通し、試算が 0 枠でも登録・起動は 2 枠のまま。
func TestAgentAdmissionObserve(t *testing.T) {
	f := newWiredFixture(t)
	cfg := wiredConfig(mylabRunners(2))
	f.gh.push(t, commitSHA("a"), cfg)
	deps := f.deps()
	deps.workPaths = []string{f.layout.RunnersDir}
	deps.samplerOptions = append(deps.samplerOptions, host.WithWorkReader(func([]string) (host.WorkSpace, error) {
		return host.WorkSpace{AvailBytes: 9 << 30, TotalBytes: 100 << 30}, nil
	}))
	a := startAgentWith(t, deps, filepath.Join(f.layout.DataDir, "hooks", "inbox"))
	s := a.events()
	s.until("2 枠を登録", synced(commitSHA("a"), 2))
	if strings.Contains(a.stderr.String(), "admission") {
		t.Fatal(a.stderr.String())
	}
	cfg["pochi.yaml"] += "admission:\n  mode: observe\n"
	f.gh.push(t, commitSHA("b"), cfg)
	s.until("試算だけを有効にする", synced(commitSHA("b"), 2))
	waitLog := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			if strings.Contains(a.stderr.String(), want) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%q が無い: %s", want, a.stderr.String())
	}
	waitLog("admission observe 仮の受付枠 2 → 0")
	f.gh.push(t, commitSHA("c"), wiredConfig(mylabRunners(2)))
	s.until("試算を無効にする", synced(commitSHA("c"), 2))
	waitLog("admission observe 試算を終了")
	a.stopped()
	if len(f.runners.addedSpecs()) != 2 || len(f.runners.removedNames()) != 0 || len(f.services.installedNames()) != 2 || len(f.services.uninstalledNames()) != 0 {
		t.Fatal("試算によって登録・起動を変更した")
	}
	if strings.Count(a.stderr.String(), "2 → 0") != 1 {
		t.Fatal(a.stderr.String())
	}
}

func TestAdmissionLogAndReset(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{Admission: config.Admission{Mode: config.AdmissionObserve, MinCount: 1}, Runners: []config.Runner{{Count: 2}}}
	sample := observeAdmission(&atomic.Pointer[wiring]{}, cfg, "", log.New(&buf, "", 0))
	h := &protocol.Host{Thermal: protocol.ThermalNominal, Swap: &protocol.HostSwap{OutBytesPerSec: 5 << 20}, Work: &protocol.HostWork{AvailBytes: 20 << 30}}
	at := time.Unix(1000, 0)
	tick := func() { sample(at, h); at = at.Add(2 * time.Second) }
	for range 16 {
		tick()
	}
	if !strings.Contains(buf.String(), "2 → 1") {
		t.Fatal(buf.String())
	}
	cfg.Runners[0].Count = 3
	h.Swap.OutBytesPerSec = 0
	for range 301 {
		tick()
	}
	if strings.Count(buf.String(), "3 → 3") != 2 {
		t.Fatal(buf.String())
	}
	cfg.Admission.Mode = config.AdmissionOff
	tick()
	buf.Reset()
	tick()
	if buf.Len() != 0 {
		t.Fatal(buf.String())
	}
}

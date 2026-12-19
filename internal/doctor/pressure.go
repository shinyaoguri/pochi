package doctor

import (
	"context"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
)

// pressure は今回の検査で Mac の逼迫と対象プロセスの負荷が重なり続けたか。
type pressure struct {
	known, spotlight, vm bool
}

// 標本間隔の上限は負荷で受付数を試算する ADR-0063 と同じ。
const (
	sampleInterval = 2 * time.Second
	maxSampleGap   = 3 * time.Second
	busyFraction   = 0.9
	oneCorePercent = 100
	rssFraction    = 0.1
)

func waitSample(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(sampleInterval):
		return nil
	}
}

func checkVM(p pressure) finding {
	const hint = "アクティビティモニタで Docker・仮想マシンと Mac 全体の負荷を確認し、並列数や実行時間帯を見直す"
	if !p.known {
		return unknown(hint, "プロセスと Mac 全体の負荷を続けて測れない")
	}
	if p.vm {
		return warning(hint, "Docker・仮想マシンの負荷と Mac の逼迫が 2 区間続けて重なった")
	}
	return ok("観測中に Docker・仮想マシンの負荷と Mac の逼迫の重なりは続かなかった")
}

// observePressure は 2 区間の両方で条件がそろうときだけ警告する。
// ps の CPU は 1 コアが 100。RSS は共有ページも含むので、メモリ使用率とスワップ書き出しも見る。
func (c *Checker) observePressure(ctx context.Context) pressure {
	prev, err := c.readHost()
	if err != nil {
		return pressure{}
	}
	p := pressure{known: true, vm: true, spotlight: true}
	for range 2 {
		start := c.now()
		if c.waitSample(ctx) != nil {
			return pressure{}
		}
		out, code, err := c.run(ctx, "/bin/ps", "-Aww", "-o", "%cpu=,rss=,comm=")
		if err != nil || code != 0 {
			return pressure{}
		}
		apps, valid := processUsage(out)
		cur, err := c.readHost()
		elapsed := c.now().Round(0).Sub(start.Round(0))
		if !valid || err != nil || elapsed > maxSampleGap || elapsed < 0 || cur.CPU == prev.CPU || cur.Memory.TotalBytes == 0 || cur.Memory.PageSize == 0 {
			return pressure{}
		}
		cpuBusy := host.CPUUsage(prev.CPU, cur.CPU) >= busyFraction
		memBusy := host.MemoryUsage(cur.Memory) >= busyFraction
		if memBusy && (prev.SwapErr != nil || cur.SwapErr != nil || cur.Swap.Outs < prev.Swap.Outs) {
			return pressure{}
		}
		contends := func(u usage) bool {
			return (cpuBusy && u.cpu >= oneCorePercent) || (memBusy && cur.Swap.Outs > prev.Swap.Outs && u.rssKiB >= float64(cur.Memory.TotalBytes)/1024*rssFraction)
		}
		p.vm = p.vm && contends(apps.vm)
		p.spotlight = p.spotlight && contends(apps.spotlight)
		prev = cur
	}
	return p
}

type usage struct{ cpu, rssKiB float64 }
type appUsage struct{ vm, spotlight usage }

// 名前は照合だけに使い、結果には分類ごとの合計だけを残す。comm は引数を含まない。
func processUsage(out string) (appUsage, bool) {
	var apps appUsage
	if out == "" {
		return apps, false
	}
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return appUsage{}, false
		}
		cpu, err := strconv.ParseFloat(fields[0], 64)
		if err != nil || cpu < 0 || math.IsNaN(cpu) || math.IsInf(cpu, 0) {
			return appUsage{}, false
		}
		rss, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return appUsage{}, false
		}
		name := filepath.Base(strings.Join(fields[2:], " "))
		var target *usage
		switch name {
		case "mds", "mds_stores", "mdworker", "mdworker_shared":
			target = &apps.spotlight
		case "com.docker.backend", "com.docker.virtualization", "com.docker.hyperkit", "com.apple.Virtualization.VirtualMachine", "qemu-system-aarch64", "qemu-system-x86_64", "prl_vm_app", "vmware-vmx", "VirtualBoxVM", "VBoxHeadless":
			target = &apps.vm
		default:
			continue
		}
		target.cpu += cpu
		target.rssKiB += float64(rss)
	}
	return apps, true
}

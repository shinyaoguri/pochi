//go:build darwin && cgo

package host

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#include <mach/mach.h>
#include <sys/sysctl.h>
#import <Foundation/Foundation.h>

// mach_host_self() は呼ぶたびに send right を 1 つ増やすので、使い終わったら返す。

static kern_return_t pochi_cpu_ticks(natural_t ticks[CPU_STATE_MAX]) {
	host_t host = mach_host_self();
	host_cpu_load_info_data_t info;
	mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
	kern_return_t kr = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)&info, &count);
	mach_port_deallocate(mach_task_self(), host);
	if (kr != KERN_SUCCESS) {
		return kr;
	}
	for (int i = 0; i < CPU_STATE_MAX; i++) {
		ticks[i] = info.cpu_ticks[i];
	}
	return KERN_SUCCESS;
}

static kern_return_t pochi_vm_info(vm_statistics64_data_t *vm, vm_size_t *page_size) {
	host_t host = mach_host_self();
	mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
	kern_return_t kr = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)vm, &count);
	if (kr == KERN_SUCCESS) {
		kr = host_page_size(host, page_size);
	}
	mach_port_deallocate(mach_task_self(), host);
	return kr;
}

static int pochi_memsize(uint64_t *total) {
	size_t len = sizeof(*total);
	return sysctlbyname("hw.memsize", total, &len, NULL, 0);
}

static int pochi_swapusage(uint64_t *used) {
	struct xsw_usage usage;
	size_t len = sizeof(usage);
	if (sysctlbyname("vm.swapusage", &usage, &len, NULL, 0) != 0) {
		return -1;
	}
	*used = usage.xsu_used;
	return 0;
}

static long pochi_thermal_state(void) {
	@autoreleasepool {
		return (long)[[NSProcessInfo processInfo] thermalState];
	}
}
*/
import "C"

import (
	"errors"
	"fmt"
)

// Supported は、このビルドで負荷を取れるか。
const Supported = true

// Read は CPU・メモリ・熱状態・スワップの生値を 1 回取る。
func Read() (Sample, error) {
	var s Sample

	var ticks [C.CPU_STATE_MAX]C.natural_t
	if kr := C.pochi_cpu_ticks(&ticks[0]); kr != C.KERN_SUCCESS {
		return Sample{}, fmt.Errorf("host: host_statistics(HOST_CPU_LOAD_INFO) が失敗した (kern_return_t %d)", kr)
	}
	s.CPU = CPUTicks{
		User:   uint32(ticks[C.CPU_STATE_USER]),
		System: uint32(ticks[C.CPU_STATE_SYSTEM]),
		Idle:   uint32(ticks[C.CPU_STATE_IDLE]),
		Nice:   uint32(ticks[C.CPU_STATE_NICE]),
	}

	var vm C.vm_statistics64_data_t
	var pageSize C.vm_size_t
	if kr := C.pochi_vm_info(&vm, &pageSize); kr != C.KERN_SUCCESS {
		return Sample{}, fmt.Errorf("host: host_statistics64(HOST_VM_INFO64) が失敗した (kern_return_t %d)", kr)
	}
	var total C.uint64_t
	if rc := C.pochi_memsize(&total); rc != 0 {
		return Sample{}, fmt.Errorf("host: sysctl hw.memsize が失敗した (%d)", rc)
	}
	s.Memory = MemoryCounts{
		TotalBytes: uint64(total),
		PageSize:   uint64(pageSize),
		Internal:   uint64(vm.internal_page_count),
		Purgeable:  uint64(vm.purgeable_count),
		Wired:      uint64(vm.wire_count),
		Compressed: uint64(vm.compressor_page_count),
	}

	// スワップの入出力は上と同じ呼び出しの値。使用量は別の sysctl で、読めなくてもほかの値は使う (docs/decisions/0051)
	s.Swap.Ins = uint64(vm.swapins)
	s.Swap.Outs = uint64(vm.swapouts)
	var used C.uint64_t
	if rc := C.pochi_swapusage(&used); rc != 0 {
		s.SwapErr = errors.New("host: sysctl vm.swapusage が失敗した")
	} else {
		s.Swap.UsedBytes = uint64(used)
	}

	s.ThermalLevel = int(C.pochi_thermal_state())
	return s, nil
}

//go:build darwin && cgo

package host

/*
#include <sys/sysctl.h>
#include <sys/time.h>

static int pochi_boot_time(struct timeval *tv) {
	int mib[2] = {CTL_KERN, KERN_BOOTTIME};
	size_t len = sizeof(*tv);
	return sysctl(mib, 2, tv, &len, NULL, 0);
}
*/
import "C"

import (
	"fmt"
	"time"
)

// BootTime は OS の起動時刻 (sysctl kern.boottime) を返す。
//
// エージェントは、これより前に始まったジョブを、電源断や OS の再起動で終わったものとして片付ける (state.Options.BootTime・#146)。
// エージェントだけを起こし直しても変わらない。
func BootTime() (time.Time, error) {
	var tv C.struct_timeval
	if rc := C.pochi_boot_time(&tv); rc != 0 {
		return time.Time{}, fmt.Errorf("host: sysctl kern.boottime が失敗した (%d)", rc)
	}
	if tv.tv_sec <= 0 {
		return time.Time{}, fmt.Errorf("host: sysctl kern.boottime の値 (%d) が正しくない", tv.tv_sec)
	}
	return time.Unix(int64(tv.tv_sec), int64(tv.tv_usec)*int64(time.Microsecond)), nil
}

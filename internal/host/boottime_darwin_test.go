//go:build darwin && cgo

package host

import (
	"testing"
	"time"
)

// 実機で起動時刻が取れ、過去の時刻であることを確かめる。値そのものは環境次第なので見ない。
func TestBootTimeOnDarwin(t *testing.T) {
	boot, err := BootTime()
	if err != nil {
		t.Fatal(err)
	}
	if boot.IsZero() || !boot.Before(time.Now()) {
		t.Errorf("起動時刻 %v が過去の時刻でない", boot)
	}
}

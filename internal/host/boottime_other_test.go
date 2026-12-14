//go:build !darwin || !cgo

package host

import (
	"errors"
	"testing"
)

func TestBootTimeUnsupported(t *testing.T) {
	boot, err := BootTime()
	if !errors.Is(err, ErrUnsupported) || !boot.IsZero() {
		t.Errorf("BootTime() = %v, %v; want ゼロ値と ErrUnsupported", boot, err)
	}
}

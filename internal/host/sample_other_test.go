//go:build !darwin

package host

import (
	"errors"
	"testing"
)

func TestReadUnsupported(t *testing.T) {
	if _, err := Read(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Read() のエラー = %v, want ErrUnsupported", err)
	}
}

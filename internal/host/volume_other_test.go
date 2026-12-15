//go:build !darwin

package host

import (
	"errors"
	"testing"
)

func TestReadWorkSpaceUnsupported(t *testing.T) {
	if _, err := ReadWorkSpace([]string{t.TempDir()}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("ReadWorkSpace のエラー = %v, want ErrUnsupported", err)
	}
}

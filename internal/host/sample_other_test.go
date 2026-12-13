//go:build !darwin || !cgo

package host

import (
	"context"
	"errors"
	"testing"
)

func TestReadUnsupported(t *testing.T) {
	if Supported {
		t.Error("Supported が true になっている")
	}
	if _, err := Read(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Read() のエラー = %v, want ErrUnsupported", err)
	}
}

// 既定の読み取り (Read) のままなら、Sampler は値なしのまますぐに終わる。
func TestSamplerUnsupported(t *testing.T) {
	s := NewSampler()
	if err := s.Run(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Run() のエラー = %v, want ErrUnsupported", err)
	}
	if h := s.Latest(); h != nil {
		t.Errorf("値なしのはずが %+v になった", *h)
	}
}

//go:build !darwin || !cgo

package host

import "time"

// BootTime は、darwin 以外か、cgo 無しでビルドした darwin では、ゼロ値と ErrUnsupported を返す
// (負荷と同じく、取れないビルド。理由は Read を参照)。エージェントは、起動時刻が無ければ起動より前のジョブを片付けない。
func BootTime() (time.Time, error) {
	return time.Time{}, ErrUnsupported
}

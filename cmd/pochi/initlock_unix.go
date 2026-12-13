//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// lockFile は、path を (無ければ作って) 開き、flock で排他の鍵を取る。待たずに、ほかが持っていれば errInitBusy を返す。
// 鍵はプロセスが終われば (異常終了でも) 外れるので、ファイルが残っても次の実行を妨げない。
//
// 中身は読み書きしない。読み取りだけで開き、切り詰めず、シンボリックリンクはたどらない。置き場にほかの人が名前を
// 置けても (/var/run は daemon グループが書ける)、触るのはその鍵だけで済む。FIFO などで開くのが止まらないよう、
// 待たずに開いてから、通常のファイルかを確かめる。
func lockFile(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return nil, fmt.Errorf("鍵 %s を開けない: %w", path, err)
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("鍵 %s が通常のファイルでない", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errInitBusy
		}
		return nil, fmt.Errorf("鍵 %s を取れない: %w", path, err)
	}
	return func() { f.Close() }, nil
}

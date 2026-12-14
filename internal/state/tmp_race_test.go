package state

import (
	"sync"
	"testing"
)

// 一時的な確認用 (コミットしない): 2 つのゴルーチンが同じ変数を、ロック無しで読み書きする
func TestTmpIntentionalRace(t *testing.T) {
	n := 0
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n++
		}()
	}
	wg.Wait()
	t.Log(n)
}

package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// pochi の置き換え (PlanInstallBinary・PlanRestorePrevious) は、隣の一時ファイルに権限まで付けてから名前を付け替える。
// だから、置き換えの最中に job hooks が pochi を起こしても、古いか新しいかのどちらかが必ず動く (docs/decisions/0061)。
// macOS の `install -S` は名前を付け替えてから権限を付けるので、この試しで permission denied が出た。
// macOS の install と mv を実際に動かすので、darwin でだけ動かす。
func TestPlaceBinaryKeepsBinaryRunnable(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "pochi")
	srcs := make([]string, 2)
	for i, name := range []string{"old", "new"} {
		srcs[i] = filepath.Join(dir, name)
		if err := os.WriteFile(srcs[i], []byte("#!/bin/sh\necho "+name+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{Layout: Layout{BinPath: dst}}
	place := func(src string) error {
		for _, step := range m.placeBinary("pochi を置く", src) {
			// root でなくても試せるよう、持ち主の指定 (-o root・-g wheel) だけを外す
			argv := slices.DeleteFunc(slices.Clone(step.Argv), func(a string) bool { return a == "-o" || a == "-g" || a == "root" || a == "wheel" })
			if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
				t.Errorf("%s: %v: %s", Quote(argv), err, out)
				return err
			}
		}
		return nil
	}
	if place(srcs[0]) != nil {
		t.FailNow()
	}

	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; !stop.Load(); i++ {
			if place(srcs[i%2]) != nil {
				return
			}
		}
	}()
	var runs, failures int
	for range 200 {
		out, err := exec.Command(dst).Output()
		runs++
		if got := strings.TrimSpace(string(out)); err != nil || (got != "old" && got != "new") {
			failures++
			t.Errorf("置き換えの最中に起こした pochi が動かなかった: %q, %v", got, err)
		}
	}
	stop.Store(true)
	wg.Wait()
	if failures > 0 {
		t.Fatalf("%d 回のうち %d 回失敗", runs, failures)
	}
}

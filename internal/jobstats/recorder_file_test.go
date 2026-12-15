package jobstats

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// failingFile は、最初の failures 回の書き込みで行の半分だけを書いて誤りを返す (ENOSPC・電源断の代わり)。
type failingFile struct {
	recordFile
	failures int
}

func (f *failingFile) Write(p []byte) (int, error) {
	if f.failures > 0 {
		f.failures--
		n, _ := f.recordFile.Write(p[:len(p)/2])
		return n, errors.New("書けない (試験)")
	}
	return f.recordFile.Write(p)
}

// countKinds は、記録のファイル path の読める行を種類ごとに数える。
func countKinds(t *testing.T, path string) map[string]int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, rec := range parseRecords(data) {
		n[rec.K]++
	}
	return n
}

// 電源断などで改行の無い書きかけの行が残っていても、起動の記録をその後ろにつなげない (2 行とも読めなくなる)。
func TestOpenTerminatesPartialLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stats")
	if err := os.MkdirAll(dir, DirMode); err != nil {
		t.Fatal(err)
	}
	h := JobHash("mylab/paper", 1, 1)
	content := `{"v":1,"k":"start","t":"2026-12-15T00:01:00Z","r":"mac-1","j":"` + h + `","at":"2026-12-15T00:01:00Z","a":1}` + "\n" +
		`{"v":1,"k":"end","t":"2026-12-15T00:02:00Z","r":"mac-1","j":"` + h + `","at":"2026-12`
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(content), FileMode); err != nil {
		t.Fatal(err)
	}
	now := mins(10)
	if _, err := Open(Options{Dir: dir, Now: func() time.Time { return now }}); err != nil {
		t.Fatal(err)
	}
	if got := countKinds(t, path); got[kindStart] != 1 || got[kindBoot] != 1 {
		t.Errorf("読める行 = %v (書きかけの行に起動の記録がつながった)", got)
	}
}

// 書き込みが途中で失敗したら、次の行を書く前に改行を補う。
func TestWriteAfterPartialWrite(t *testing.T) {
	e := newEnv(t)
	e.rec.f = &failingFile{recordFile: e.rec.f, failures: 1}
	e.hook(true, "mac-1", 1, 1, mins(1))
	e.hook(false, "mac-1", 1, 1, mins(2))
	e.hook(true, "mac-1", 2, 1, mins(3))
	got := countKinds(t, filepath.Join(e.dir, FileName))
	if got[kindStart] != 1 || got[kindEnd] != 1 {
		t.Errorf("読める行 = %v (失敗した行のあとの行も読めなくなった)", got)
	}
	if len(e.logs) != 2 || !strings.Contains(e.logs[1], "書けるようになりました") {
		t.Errorf("ログ = %q (失敗と回復を 1 回ずつ)", e.logs)
	}
	e.logs = nil
}

// 記録の置き場に FIFO があっても、開く・読むところで止まらない (エージェントの起動と hook の処理を詰まらせない)。
func TestFIFOInStatsDir(t *testing.T) {
	within := func(t *testing.T, what string, f func() error) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		select {
		case err := <-done:
			return err
		case <-time.After(3 * time.Second):
			t.Fatalf("%s が FIFO で止まった", what)
			return nil
		}
	}
	for _, name := range []string{FileName, FileName + prevSuffix} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "stats")
			if err := os.MkdirAll(dir, DirMode); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
				t.Fatal(err)
			}
			err := within(t, "Open", func() error { _, err := Open(Options{Dir: dir}); return err })
			if err == nil || !strings.Contains(err.Error(), "通常のファイルでない") {
				t.Errorf("Open = %v", err)
			}
		})
	}

	t.Run("集計", func(t *testing.T) {
		e := newEnv(t)
		if err := syscall.Mkfifo(filepath.Join(e.dir, FileName+prevSuffix), 0o600); err != nil {
			t.Fatal(err)
		}
		err := within(t, "Summarize", func() error { _, err := e.rec.Summarize(mins(0), mins(10)); return err })
		if err == nil {
			t.Error("FIFO を読めたことにした")
		}
		within(t, "Hook", func() error { e.hook(true, "mac-1", 1, 1, mins(1)); return nil })
		if got := countKinds(t, filepath.Join(e.dir, FileName)); got[kindStart] != 1 {
			t.Errorf("集計のあとに記録できない: %v", got)
		}
	})
}

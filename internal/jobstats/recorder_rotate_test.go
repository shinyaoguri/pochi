package jobstats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 世代を回せなかったら、いまのファイルへの追記を続け、直ったら回す。失敗と回復は 1 回ずつ記録する。
func TestRotateFailureKeepsWriting(t *testing.T) {
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "stats"), now: t0}
	e.extra = func(o *Options) { o.MaxFileSize = 3000 }
	e.open(time.Time{})
	// 1 世代前の場所に空でないディレクトリがあると、rename が失敗する
	blocker := filepath.Join(e.dir, FileName+prevSuffix)
	if err := os.MkdirAll(filepath.Join(blocker, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		e.job("mac-1", int64(i+1), 1, mins(i), mins(i).Add(30*time.Second))
	}
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	if got := e.summarize(mins(0), mins(30)); got.Jobs.Completed != 20 {
		t.Errorf("回せない間の記録を捨てた: %+v", got.Jobs)
	}
	e.job("mac-1", 21, 1, mins(21), mins(21).Add(30*time.Second))
	if _, err := os.Stat(blocker); err != nil {
		t.Errorf("直ったあとに世代を回していない: %v", err)
	}
	if got := countKinds(t, filepath.Join(e.dir, FileName)); got[kindEnd] != 1 {
		t.Errorf("回したあとのファイル = %v", got)
	}
	if got := e.summarize(mins(0), mins(30)); got.Jobs.Completed != 21 {
		t.Errorf("回したあと: %+v", got.Jobs)
	}
	if len(e.logs) != 2 || !strings.Contains(e.logs[0], "世代を回せない") || !strings.Contains(e.logs[1], "書けるようになりました") {
		t.Errorf("ログ = %q", e.logs)
	}
	e.logs = nil
}

// ファイルを開き直せなかったら、次に書くときに開き直す。
func TestWriteReopensFile(t *testing.T) {
	e := newEnv(t)
	e.rec.f.Close()
	e.rec.f = nil
	e.hook(true, "mac-1", 1, 1, mins(1))
	if got := countKinds(t, filepath.Join(e.dir, FileName)); got[kindStart] != 1 {
		t.Errorf("開き直して書いていない: %v", got)
	}
}

// 世代を回せずに育ったファイルは、新しいほうの末尾だけを読み、途中から読んだ行は捨てる。
func TestReadTail(t *testing.T) {
	data := "a\nbb\nccc\n"
	for max, want := range map[int64]string{100: data, 9: data, 5: "ccc\n", 4: "ccc\n", 2: ""} {
		got, err := readTail(strings.NewReader(data), int64(len(data)), max)
		if err != nil || string(got) != want {
			t.Errorf("readTail(max %d) = %q, %v, want %q", max, got, err, want)
		}
	}
}

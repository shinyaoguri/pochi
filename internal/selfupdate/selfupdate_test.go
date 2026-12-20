package selfupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRequestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-request")
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	if err := WriteRequest(path, Request{Version: "0.3.1", RequestedAt: at}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRequest(path)
	if err != nil || got.Version != "0.3.1" || !got.RequestedAt.Equal(at) {
		t.Errorf("読み直すと %+v, %v", got, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Errorf("権限 = %v (エージェントと管理者が読めない)", info.Mode())
	}
	for _, bad := range []string{"v0.3.1", "0.3", "0.3.1 --x", "../0.3.1", ""} {
		if err := WriteRequest(path, Request{Version: bad}); err == nil {
			t.Errorf("%q を書けてしまう", bad)
		}
		os.WriteFile(path, []byte(`{"version":"`+bad+`"}`), 0o644)
		if _, err := ReadRequest(path); err == nil {
			t.Errorf("%q を読めてしまう", bad)
		}
	}
}

func TestResultStarted(t *testing.T) {
	at := time.Now()
	req := Request{Version: "0.3.1", RequestedAt: at}
	res := Result{Target: req.Version, StartedAt: at.Add(time.Second)}
	if !res.Started(req) {
		t.Error("要求時刻を持たない旧版の結果を読めない")
	}
	res.RequestedAt = at.Add(-time.Second)
	if res.Started(req) {
		t.Error("前の要求を遅れて処理した結果を今回のものと見なした")
	}
	res.RequestedAt = at
	if !res.Started(req) {
		t.Error("版と要求時刻が一致する結果を見落とした")
	}
	res.Target = "0.3.2"
	if res.Started(req) {
		t.Error("別の版の結果を拾った")
	}
}

// 要求と結果は、通常のファイルだけを、上限までしか読まない (リンクの先を root が読まない)。
func TestReadRejectsUnusualFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	os.WriteFile(target, []byte(`{"version":"0.3.1"}`), 0o644)
	link := filepath.Join(dir, "update-request")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRequest(link); err == nil {
		t.Error("リンクをたどって読んだ")
	}
	big := filepath.Join(dir, "big")
	os.WriteFile(big, []byte(`{"version":"0.3.1","x":"`+strings.Repeat("a", maxFileSize)+`"}`), 0o644)
	if _, err := ReadRequest(big); err == nil {
		t.Error("大きすぎるファイルを読んだ")
	}
	if _, err := ReadRequest(filepath.Join(dir, "none")); !os.IsNotExist(unwrapAll(err)) {
		t.Errorf("無いときの誤り = %v", err)
	}
}

func unwrapAll(err error) error {
	for {
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return err
		}
		err = u.Unwrap()
	}
}

func TestResultRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-result.json")
	if _, ok, err := ReadResult(path); ok || err != nil {
		t.Fatalf("無い結果: %v %v", ok, err)
	}
	want := Result{Target: "0.3.1", From: "0.3.0", Outcome: Failed, Reason: ReasonBroken, Detail: "署名", Attempts: 2,
		StartedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	if err := WriteResult(path, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := ReadResult(path)
	if err != nil || !ok || got != want {
		t.Errorf("読み直すと %+v, %v, %v", got, ok, err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "finishedAt") {
		t.Errorf("終わっていないのに finishedAt を書いた:\n%s", data)
	}
	// 書きかけの一時ファイルを残さない
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("置き場に %d 個ある", len(entries))
	}
}

func TestRetryable(t *testing.T) {
	retry := map[Reason]bool{
		ReasonUnavailable: true, ReasonNotFound: true, ReasonBusy: true,
		ReasonBroken: false, ReasonUnsupported: false, ReasonNeedsSetup: false, ReasonRolledBack: false, ReasonStuck: false,
	}
	for r, want := range retry {
		if r.Retryable() != want {
			t.Errorf("%s.Retryable() = %v", r, !want)
		}
	}
}

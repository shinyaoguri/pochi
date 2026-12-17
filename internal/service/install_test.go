package service

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// placeLines は、src を dst (BinPath) へ置く操作の行。隣の一時ファイルに権限まで付けて書き、名前を付け替える (docs/decisions/0061)。
func placeLines(src, dst string) []string {
	return []string{
		Quote([]string{"/usr/bin/install", "-o", "root", "-g", "wheel", "-m", "755", src, dst + ".new"}),
		Quote([]string{"/bin/mv", "-f", dst + ".new", dst}),
	}
}

func TestPlanInstallBinary(t *testing.T) {
	src := filepath.Join(t.TempDir(), "pochi")
	if err := os.WriteFile(src, []byte("新しい pochi"), 0o755); err != nil {
		t.Fatal(err)
	}
	installLines := func(dst string) []string {
		return placeLines(src, dst)
	}

	t.Run("置き場が無ければ作ってから置く", func(t *testing.T) {
		m := newManager(t, &fakeCommander{})
		m.Layout.BinPath = filepath.Join(t.TempDir(), "usr", "local", "bin", "pochi")
		steps, err := m.PlanInstallBinary(src)
		if err != nil {
			t.Fatal(err)
		}
		want := append([]string{
			Quote([]string{"/usr/bin/install", "-d", "-o", "root", "-g", "wheel", "-m", "755", filepath.Dir(m.Layout.BinPath)}),
		}, installLines(m.Layout.BinPath)...)
		if got := stepLines(steps); !reflect.DeepEqual(got, want) {
			t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
		}
	})

	t.Run("置き場があれば所有者を変えずに置く", func(t *testing.T) {
		m := newManager(t, &fakeCommander{})
		m.Layout.BinPath = filepath.Join(t.TempDir(), "pochi")
		steps, err := m.PlanInstallBinary(src)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := stepLines(steps), installLines(m.Layout.BinPath); !reflect.DeepEqual(got, want) {
			t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
		}
	})

	// 同じ中身でも root の所有でなければ置き直す (テストでは root の所有のファイルを作れないので、置き直す側だけを見る)
	t.Run("同じ中身でも root の所有でなければ置き直す", func(t *testing.T) {
		m := newManager(t, &fakeCommander{})
		m.Layout.BinPath = filepath.Join(t.TempDir(), "pochi")
		if err := os.WriteFile(m.Layout.BinPath, []byte("新しい pochi"), 0o755); err != nil {
			t.Fatal(err)
		}
		steps, err := m.PlanInstallBinary(src)
		if err != nil {
			t.Fatal(err)
		}
		if len(steps) != 2 {
			t.Errorf("操作 = %q、置き直すはず", stepLines(steps))
		}
	})

	t.Run("相対パスは断る", func(t *testing.T) {
		m := newManager(t, &fakeCommander{})
		if _, err := m.PlanInstallBinary("pochi"); err == nil {
			t.Error("相対パスを受け付けた")
		}
	})
}

func TestPlanRestart(t *testing.T) {
	agent := AgentLabel()
	m := newManager(t, &fakeCommander{loaded: map[string]string{agent: ""}})
	steps, err := m.PlanRestart(context.Background(), agent)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stepLines(steps), []string{"/bin/launchctl kickstart -k system/" + agent}; !reflect.DeepEqual(got, want) {
		t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
	}
	// 読み込まれていなければ何もしない
	m = newManager(t, &fakeCommander{})
	if steps, err := m.PlanRestart(context.Background(), agent); err != nil || len(steps) != 0 {
		t.Errorf("読み込まれていないのに操作がある: %q (%v)", stepLines(steps), err)
	}
}

func TestPlanTeardown(t *testing.T) {
	root := t.TempDir()
	newTeardownManager := func(t *testing.T, cmd *fakeCommander) *Manager {
		m := newManager(t, cmd)
		m.Layout.DataDir = filepath.Join(root, "var", "pochi")
		m.Layout.LogDir = filepath.Join(root, "Logs", "pochi")
		m.Layout.BinPath = filepath.Join(root, "bin", "pochi")
		return m
	}

	t.Run("あるものを消す", func(t *testing.T) {
		m := newTeardownManager(t, &fakeCommander{users: "root 0\n_pochi 450\n", groups: "wheel 0\n_pochi 450\n"})
		for _, dir := range []string{m.Layout.DataDir, m.Layout.LogDir, filepath.Dir(m.Layout.BinPath)} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// テストのファイルは root の所有でないので、バイナリは「別の手段で入れたもの」として残す
		if err := os.WriteFile(m.Layout.BinPath, []byte("pochi"), 0o755); err != nil {
			t.Fatal(err)
		}
		steps, err := m.PlanTeardown(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			Quote([]string{"/bin/rm", "-R", "-f", "--", m.Layout.DataDir}),
			Quote([]string{"/bin/rm", "-R", "-f", "--", m.Layout.LogDir}),
			"/usr/bin/dscl . -delete /Users/_pochi",
			"/usr/bin/dscl . -delete /Groups/_pochi",
		}
		if got := stepLines(steps); !reflect.DeepEqual(got, want) {
			t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
		}
	})

	t.Run("何も無ければ何もしない", func(t *testing.T) {
		m := newTeardownManager(t, &fakeCommander{users: "root 0\n", groups: "wheel 0\n"})
		m.Layout.DataDir = filepath.Join(t.TempDir(), "none", "pochi")
		m.Layout.LogDir = filepath.Join(t.TempDir(), "none", "logs")
		m.Layout.BinPath = filepath.Join(t.TempDir(), "none", "bin")
		steps, err := m.PlanTeardown(context.Background())
		if err != nil || len(steps) != 0 {
			t.Errorf("操作 = %q (%v)", stepLines(steps), err)
		}
	})

	t.Run("浅すぎる置き場は断る", func(t *testing.T) {
		for _, bad := range []string{"/", "/var", "var/pochi", "/var/pochi/"} {
			m := newTeardownManager(t, &fakeCommander{})
			m.Layout.DataDir = bad
			if _, err := m.PlanTeardown(context.Background()); err == nil {
				t.Errorf("%q を丸ごと消す計画を作った", bad)
			}
		}
	})
}

// 置き換える前の版は、BinPath に通常のファイルがあるときだけ、root の所有で隣に残す。
func TestPlanKeepPrevious(t *testing.T) {
	m := newManager(t, &fakeCommander{})
	m.Layout.BinPath = filepath.Join(t.TempDir(), "pochi")
	if steps, err := m.PlanKeepPrevious(); err != nil || len(steps) != 0 {
		t.Errorf("初めて置くとき: %q, %v", stepLines(steps), err)
	}
	if err := os.Symlink("/opt/homebrew/bin/pochi", m.Layout.BinPath); err != nil {
		t.Fatal(err)
	}
	if steps, err := m.PlanKeepPrevious(); err != nil || len(steps) != 0 {
		t.Errorf("リンクは残さない: %q, %v", stepLines(steps), err)
	}
	if err := os.Remove(m.Layout.BinPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Layout.BinPath, []byte("古い pochi"), 0o755); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanKeepPrevious()
	want := []string{Quote([]string{"/usr/bin/install", "-S", "-o", "root", "-g", "wheel", "-m", "755", m.Layout.BinPath, m.Layout.BinPath + ".previous"})}
	if err != nil || !reflect.DeepEqual(stepLines(steps), want) {
		t.Errorf("操作 = %q, %v, want %q", stepLines(steps), err, want)
	}
}

// 直前の版は、残っていて、隠しユーザーが書き換えられない (sudoers で許すバイナリと同じ検査を通る) ときだけ戻す。
func TestPlanRestorePrevious(t *testing.T) {
	m := newManager(t, &fakeCommander{})
	m.Layout.BinPath = filepath.Join(t.TempDir(), "pochi")
	var checked []string
	m.CheckBinary = func(bin string) error {
		checked = append(checked, bin)
		return nil
	}
	if steps, err := m.PlanRestorePrevious(); err != nil || len(steps) != 0 {
		t.Errorf("残っていないとき: %q, %v", stepLines(steps), err)
	}
	if err := os.WriteFile(m.Layout.PreviousBinPath(), []byte("古い pochi"), 0o755); err != nil {
		t.Fatal(err)
	}
	steps, err := m.PlanRestorePrevious()
	want := placeLines(m.Layout.PreviousBinPath(), m.Layout.BinPath)
	if err != nil || !reflect.DeepEqual(stepLines(steps), want) {
		t.Errorf("操作 = %q, %v, want %q", stepLines(steps), err, want)
	}
	if !reflect.DeepEqual(checked, []string{m.Layout.PreviousBinPath()}) {
		t.Errorf("確かめたもの = %q", checked)
	}
	m.CheckBinary = func(string) error { return os.ErrPermission }
	if _, err := m.PlanRestorePrevious(); err == nil {
		t.Error("書き換えられうる直前の版を戻そうとした")
	}
	// 既定の検査 (CheckSudoersBinary) は、テストの一時ディレクトリ (root の所有でない) を通さない
	m.CheckBinary = nil
	if _, err := m.PlanRestorePrevious(); err == nil {
		t.Error("root の所有でない直前の版を戻そうとした")
	}
}

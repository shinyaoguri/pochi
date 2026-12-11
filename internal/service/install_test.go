package service

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPlanInstallBinary(t *testing.T) {
	src := filepath.Join(t.TempDir(), "pochi")
	if err := os.WriteFile(src, []byte("新しい pochi"), 0o755); err != nil {
		t.Fatal(err)
	}
	installLine := func(dst string) string {
		return Quote([]string{"/usr/bin/install", "-S", "-o", "root", "-g", "wheel", "-m", "755", src, dst})
	}

	t.Run("置き場が無ければ作ってから置く", func(t *testing.T) {
		m := newManager(t, &fakeCommander{})
		m.Layout.BinPath = filepath.Join(t.TempDir(), "usr", "local", "bin", "pochi")
		steps, err := m.PlanInstallBinary(src)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			Quote([]string{"/usr/bin/install", "-d", "-o", "root", "-g", "wheel", "-m", "755", filepath.Dir(m.Layout.BinPath)}),
			installLine(m.Layout.BinPath),
		}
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
		if got, want := stepLines(steps), []string{installLine(m.Layout.BinPath)}; !reflect.DeepEqual(got, want) {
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
		if len(steps) != 1 {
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

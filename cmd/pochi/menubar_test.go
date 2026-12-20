package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestMenubarUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := run([]string{"menubar", "--help"}, &stdout, &stderr); got != exitOK || !strings.Contains(stdout.String(), "pochi menubar on") {
		t.Fatalf("help: %d %s %s", got, &stdout, &stderr)
	}
	for _, args := range [][]string{{"menubar", "other"}, {"menubar", "on", "extra"}} {
		if run(args, &stdout, &stderr) != exitUsage {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestMenubarLogin(t *testing.T) {
	home := t.TempDir()
	name := filepath.Join(home, "Library", "LaunchAgents", menubarLabel+".plist")
	var calls []string
	var fail string
	registered, stopping := false, false
	login := func(on bool) error {
		return menubarLogin(home, 501, "/usr/local/bin/pochi", on, func(args ...string) error {
			calls = append(calls, strings.Join(args, " "))
			if fail == args[0] {
				return errors.New("launchctl failed")
			}
			switch args[0] {
			case "print":
				if stopping {
					stopping, registered = false, false
					return nil // bootout が返った時点ではまだ登録が見える
				}
				if !registered {
					return os.ErrNotExist
				}
			case "bootstrap":
				if registered {
					return errors.New("Bootstrap failed: 5")
				}
				registered = true
			case "bootout":
				stopping = true
			}
			return nil
		})
	}
	check := func(want ...string) {
		t.Helper()
		if !slices.Equal(calls, want) {
			t.Fatalf("launchctl = %q, want %q", calls, want)
		}
		calls = nil
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(login(false))
	check()
	registered = true
	if login(true) == nil {
		t.Fatal("同名のサービスを上書きした")
	}
	registered = false
	calls = nil
	must(login(true))
	bootstrap := "bootstrap gui/501 " + name
	printJob := "print gui/501/" + menubarLabel
	bootout := "bootout gui/501/" + menubarLabel
	check(printJob, bootstrap)
	data, err := os.ReadFile(name)
	must(err)
	if !strings.Contains(string(data), "<string>/usr/local/bin/pochi</string><string>menubar</string>") || strings.Contains(string(data), "KeepAlive") {
		t.Fatalf("plist = %s", data)
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("/usr/bin/plutil", "-lint", name).CombinedOutput(); err != nil {
			t.Fatalf("plist: %v %s", err, out)
		}
	}
	must(login(true))
	check(printJob, bootout, printJob, printJob, bootstrap)
	for _, fail = range []string{"print", "bootout"} {
		if login(false) == nil {
			t.Fatalf("ignored failure of %s", fail)
		}
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
		calls = nil
	}
	fail = ""
	must(login(false))
	check(printJob, bootout, printJob, printJob)
	must(login(false))
	check()
	fail = "bootstrap"
	if login(true) == nil {
		t.Fatal("bootstrap error ignored")
	}
	check(printJob, bootstrap)
	fail = ""
	must(login(true))
	check(printJob, bootstrap)
	must(os.WriteFile(name, []byte("unrelated"), 0600))
	for _, on := range []bool{true, false} {
		if login(on) == nil {
			t.Fatal("unrelated plist accepted")
		}
		check()
	}
	data, err = os.ReadFile(name)
	if err != nil || string(data) != "unrelated" {
		t.Fatal("unrelated plist changed")
	}
	must(os.Remove(name))
	must(os.Symlink(filepath.Join(home, "missing"), name))
	if login(true) == nil || login(false) == nil {
		t.Fatal("symlink accepted")
	}
	check()
}

func TestMenubarPrivilegeAndPlatform(t *testing.T) {
	for _, mode := range []string{"on", "off", ""} {
		if err := menubar(mode, "darwin", 0, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "sudo") {
			t.Fatal("root accepted")
		}
		if err := menubar(mode, "linux", 501, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "macOS") {
			t.Fatal("Linux accepted")
		}
	}
}

func TestStartMenubar(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	var out bytes.Buffer
	for _, mode := range []string{"", "--version"} {
		if err := startMenubar(context.Background(), "#!/bin/sh\necho \"$@\"\n", mode, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out.String()); got != strings.TrimSpace(version+" "+mode) {
			t.Fatalf("args = %s", got)
		}
		out.Reset()
	}
	if err := startMenubar(context.Background(), "invalid", "", &out, io.Discard); err == nil {
		t.Fatal("corrupt binary accepted")
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
		t.Fatalf("temp files = %v, err = %v", files, err)
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/machine"
)

func TestAppSetup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*setupFixture, *appSetup)
		want   string
		calls  int
	}{
		{"fresh", nil, "check install environment github verify done", 3},
		{"needs login", func(_ *setupFixture, a *appSetup) { a.authenticated = func(context.Context) bool { return false } }, "check install environment login", 1},
		{"other binary", func(_ *setupFixture, a *appSetup) { a.compatible = func() bool { return false } }, "check conflict", 0},
		{"not root", func(f *setupFixture, _ *appSetup) { f.deps.euid = 501 }, "check denied", 0},
		{"busy", func(f *setupFixture, _ *appSetup) { f.lockErr = errInitBusy }, "check busy", 0},
		{"other org", func(f *setupFixture, _ *appSetup) { f.savedErr = nil; f.saved = machine.Machine{Org: "other"} }, "check invalid", 0},
		{"private error", func(f *setupFixture, _ *appSetup) { f.envErr = errors.New("sensitive") }, "check install environment failed", 1},
		{"init failed", func(f *setupFixture, _ *appSetup) { f.runErr = errors.New("sensitive") }, "check install environment github failed", 2},
		{"offline", func(f *setupFixture, _ *appSetup) { f.asErr = errors.New("sensitive") }, "check install environment github verify failed", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSetupFixture()
			f.deps.fetch.version = "1.2.3"
			a := &appSetup{compatible: func() bool { return true }, authenticated: func(context.Context) bool { return true }}
			if tc.change != nil {
				tc.change(f, a)
			}
			var out bytes.Buffer
			code := appSetupMain(context.Background(), f.deps, a, []string{"mylab"}, &out)
			if (code == exitOK) != (tc.name == "fresh") || strings.Join(strings.Fields(out.String()), " ") != tc.want || len(f.calls) != tc.calls {
				t.Fatalf("code=%d events=%q calls=%v", code, out.String(), f.calls)
			}
			if tc.name == "fresh" && (!f.released || !slices.Equal(f.calls, []string{"install", "run /usr/local/bin/pochi init --org mylab", "as _pochi /usr/local/bin/pochi setup --verify-timeout 5m0s"})) {
				t.Fatal(f.calls)
			}
		})
	}
}

func TestAppSetupRejectsArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"x", "--key", "file"}, {"a/b"}, {""}} {
		f := newSetupFixture()
		if appSetupMain(context.Background(), f.deps, &appSetup{}, args, io.Discard) == exitOK || len(f.calls) != 0 {
			t.Fatal(args)
		}
	}
}

func TestAppSetupExistingBinary(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "pochi")
	if !appCanInstall(dst, dst) {
		t.Fatal("fresh")
	}
	if err := os.WriteFile(dst, []byte("different"), 0755); err != nil {
		t.Fatal(err)
	}
	if appCanInstall(os.Args[0], dst) {
		t.Fatal("would replace another build")
	}
	if err := os.Symlink(dst, dst+".link"); err != nil {
		t.Fatal(err)
	}
	if appCanInstall(dst, dst+".link") {
		t.Fatal("followed link")
	}
}

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/service"
)

// appSetup は署名済みヘルパーからの初回導入専用。CLI の出力や子プロセスのエラーは
// 画面に転送せず、固定の段名と最終結果だけを 1 行ずつ渡す (ADR-0377)。
type appSetup struct {
	compatible    func() bool
	authenticated func(context.Context) bool
	out           io.Writer
	last          string
}

func (a *appSetup) event(name string) {
	if a != nil {
		a.last = name
		fmt.Fprintln(a.out, name)
	}
}

// アプリからの再試行では本体の交換をしない。版の表示が同じでも内容が違えば止める。
func appCanInstall(src, dst string) bool {
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return true
	} else if err != nil {
		return false
	}
	m := service.Manager{Layout: service.Layout{BinPath: dst}}
	steps, err := m.PlanInstallBinary(src)
	return err == nil && len(steps) == 0
}

func runAppSetup(ctx context.Context, deps setupDeps, args []string, out io.Writer) int {
	a := &appSetup{
		compatible: func() bool {
			src, err := deps.executable()
			return err == nil && appCanInstall(src, deps.layout.BinPath)
		},
		authenticated: func(ctx context.Context) bool {
			_, err := newAdminTokenSource().token(ctx)
			return err == nil
		},
	}
	return appSetupMain(ctx, deps, a, args, out)
}

func appSetupMain(ctx context.Context, deps setupDeps, a *appSetup, args []string, out io.Writer) int {
	a.out = out
	a.event("check")
	if deps.euid != 0 {
		a.event("denied")
		return exitError
	}
	if len(args) != 1 {
		a.event("invalid")
		return exitUsage
	}
	if _, ok := config.Scope("org:" + args[0]).Org(); !ok {
		a.event("invalid")
		return exitUsage
	}
	flags := []string{"--org", args[0]}
	if dist.IsRelease(deps.fetch.version) {
		flags = append(flags, "--version", "v"+deps.fetch.version)
	}
	deps.app = a
	code := setupMain(ctx, deps, flags, io.Discard, io.Discard)
	switch {
	case code == exitOK:
		a.event("done")
	case a.last == "conflict" || a.last == "login" || a.last == "busy" || a.last == "invalid":
	// 操作待ちの理由を上書きしない。
	default:
		a.event("failed")
	}
	return code
}

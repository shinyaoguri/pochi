package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"

	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/service"
)

// doctorDeps は `pochi doctor` がマシンに触るところ。テストで差し替える。
type doctorDeps struct {
	goos string
	// run はすべての項目を調べる。
	run func(ctx context.Context) []doctor.Result
}

// runDoctor は `pochi doctor` の入口。
func runDoctor(args []string, stdout, stderr io.Writer) int {
	deps := doctorDeps{goos: runtime.GOOS, run: doctor.New(service.DefaultLayout()).Run}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return doctorMain(ctx, deps, args, stdout, stderr)
}

const doctorUsage = `pochi doctor — この Mac の設定の抜けを調べる

使い方:
  pochi doctor

FileVault・共有サービス・ファイアウォール・pochi の置き場と秘密鍵の権限・エージェントに許した sudo・ランナーの版を調べる。
調べるだけで、何も変えない。警告があっても終了コードは 0。

管理者権限が要る項目は「調べられない」と出る。すべて調べるには sudo pochi doctor を実行する。
`

// doctorLabels は結果の表示名。
var doctorLabels = map[doctor.Status]string{
	doctor.OK:      "問題なし",
	doctor.Warning: "警告",
	doctor.Unknown: "調べられない",
}

func doctorMain(ctx context.Context, deps doctorDeps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pochi doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, doctorUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+doctorUsage)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi doctor: 引数は取りません\n\n%s", doctorUsage)
		return exitUsage
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi doctor: macOS でだけ使えます")
		return exitError
	}

	results := deps.run(ctx)
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "pochi doctor: 中断しました")
		return exitError
	}
	count := map[doctor.Status]int{}
	for _, r := range results {
		count[r.Status]++
		fmt.Fprintf(stdout, "[%s] %s\n    %s\n", doctorLabels[r.Status], r.Title, r.Detail)
		if r.Hint != "" {
			fmt.Fprintf(stdout, "    → %s\n", r.Hint)
		}
	}
	fmt.Fprintf(stdout, "\n警告 %d 件、調べられない %d 件、問題なし %d 件\n",
		count[doctor.Warning], count[doctor.Unknown], count[doctor.OK])
	return exitOK
}

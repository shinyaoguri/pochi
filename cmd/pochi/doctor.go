package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"github.com/shinyaoguri/pochi/internal/doctor"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// doctorDeps は `pochi doctor` がマシンに触るところ。テストで差し替える。
type doctorDeps struct {
	goos string
	// run はすべての項目を調べる。
	run func(ctx context.Context) []doctor.Result
	// thisMac は `--workflows --this-mac` で道具を探す口 (#170)。
	thisMac func() thisMac
}

// runDoctor は `pochi doctor` の入口。
func runDoctor(args []string, stdout, stderr io.Writer) int {
	layout := service.DefaultLayout()
	c := newDoctor(layout)
	enableJobChecks(c, os.Geteuid(), execAs(layout))
	deps := doctorDeps{goos: runtime.GOOS, run: c.Run, thisMac: realThisMac}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return doctorMain(ctx, deps, args, stdout, stderr)
}

const doctorUsage = `pochi doctor — この Mac の設定の抜けを調べる

使い方:
  pochi doctor
  pochi doctor --workflows [--this-mac] [<リポジトリ>]

FileVault・共有サービス・ファイアウォール・pochi の置き場と秘密鍵の権限・エージェントに許した sudo・ランナーの版・設定で選んだ pochi の版・runner group の利用範囲を調べる。
電源・作業先・管理外ランナー・Time Machine・Spotlight・仮想環境の負荷・macOS 更新の設定も調べる。
root で実行するとジョブ用ユーザーで GitHub への HTTPS と作業先・起動ファイルの権限を確認する。
調べるだけで、何も変えない。警告があっても終了コードは 0。

管理者権限が要る項目は「調べられない」と出る。管理者権限での確認には sudo pochi doctor を実行する。
runner group の利用範囲は GitHub App の秘密鍵で問い合わせるので、sudo -u _pochi pochi doctor でだけ調べられる。

--workflows を付けると、この Mac ではなく、リポジトリ (既定はいまのディレクトリ) の .github/workflows を
pochi のランナーへ移す前に静的に診断する。ランナーの標準環境に照らした見込みで、ワークフローもスクリプトも実行しない。
macOS 以外でも動く。問題が見つかっても終了コードは 0、ワークフローが無ければ 1。

--this-mac を付けると、「標準で提供」「管理者が選択」の道具の実行ファイルが、この Mac のジョブの PATH にあるかも探し、
見込みとは別の行 (「この Mac (実測)」) に出す。stat で探すだけで、実行はせず、sudo も要らない。ランナーの Mac で打つ。macOS でだけ使える。
`

// newDoctor は、この Mac を調べる doctor.Checker を作る。pochi 本体の更新の項目は、エージェントの状態の配信
// (/v1/state の agent.update) を読む (sudo は要らない)。エージェントの定期検査も、自分の配信を同じように読む。
func newDoctor(layout service.Layout) *doctor.Checker {
	c := doctor.New(layout)
	c.Version = version
	c.Update = agentUpdateAt("http://" + defaultListen + "/v1/state")
	c.OpenGitHub = doctorGitHub(layout, "")
	return c
}

// enableJobChecks は root で動く setup と doctor だけに、ジョブ用ユーザーでの確認を渡す。
// execAs で補助グループも切り替え、起動元のプロキシ・認証情報・環境変数を渡さない。
func enableJobChecks(c *doctor.Checker, euid int, runAs func(context.Context, string, []string, io.Writer, io.Writer) error) {
	if euid == 0 {
		c.RunAsJob = func(ctx context.Context, argv []string) (string, int, error) {
			var out bytes.Buffer
			err := runAs(ctx, c.Layout.RunnerUser, argv, &out, io.Discard)
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return "", exit.ExitCode(), nil
			}
			return out.String(), 0, err
		}
	}
}

// doctorGitHub は、runner group の利用範囲の項目 (docs/decisions/0050) が organization を読む口を開く関数を返す。
// トークンの取得元はエージェントと同じ machineTokens で作る。秘密鍵は所有者 (エージェントのユーザー) しか使えないので、
// ほかのユーザーでは誤りになり、項目は「調べられない」になる。apiBaseURL は空なら GitHub。
func doctorGitHub(layout service.Layout, apiBaseURL string) func(ctx context.Context, m machine.Machine) (doctor.GitHub, error) {
	keyPath := filepath.Join(layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
	return func(ctx context.Context, m machine.Machine) (doctor.GitHub, error) {
		tokens, _, err := machineTokens(ctx, m, keyPath, apiBaseURL)
		if err != nil {
			return nil, err
		}
		return &runner.Manager{Layout: layout, Tokens: tokens, APIBaseURL: apiBaseURL}, nil
	}
}

// agentUpdateAt は、url の状態の配信を読み、agent.update を返す関数を作る。古いエージェント (agent か update が無い) なら nil。
func agentUpdateAt(url string) func(ctx context.Context) (*protocol.Update, error) {
	return func(ctx context.Context) (*protocol.Update, error) {
		snap, err := fetchSnapshot(ctx, &http.Client{Timeout: 2 * time.Second}, url)
		if err != nil || snap.Agent == nil {
			return nil, err
		}
		return snap.Agent.Update, nil
	}
}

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
	workflows := fs.Bool("workflows", false, "")
	mac := fs.Bool("this-mac", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, doctorUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+doctorUsage)
		return exitUsage
	}
	if *workflows {
		if fs.NArg() > 1 {
			fmt.Fprintf(stderr, "pochi doctor --workflows: リポジトリは 1 つだけ指定します\n\n%s", doctorUsage)
			return exitUsage
		}
		root := "."
		if fs.NArg() == 1 {
			root = fs.Arg(0)
		}
		var probe *thisMac
		if *mac {
			if deps.goos != "darwin" {
				fmt.Fprintln(stderr, "pochi doctor --workflows --this-mac: macOS でだけ使えます (--this-mac を外すと、見込みだけを診断します)")
				return exitError
			}
			p := deps.thisMac()
			probe = &p
		}
		return doctorWorkflows(root, probe, stdout, stderr)
	}
	if *mac {
		fmt.Fprintf(stderr, "pochi doctor: --this-mac は --workflows と一緒に使います\n\n%s", doctorUsage)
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
	count := printDoctorResults(stdout, results)
	fmt.Fprintf(stdout, "\n警告 %d 件、調べられない %d 件、問題なし %d 件\n",
		count[doctor.Warning], count[doctor.Unknown], count[doctor.OK])
	return exitOK
}

// printDoctorResults は doctor と setup の環境診断で同じ説明と次の手を表示する。
func printDoctorResults(stdout io.Writer, results []doctor.Result) map[doctor.Status]int {
	count := map[doctor.Status]int{}
	for _, r := range results {
		count[r.Status]++
		fmt.Fprintf(stdout, "[%s] %s\n    %s\n", doctorLabels[r.Status], r.Title, r.Detail)
		if r.Hint != "" {
			fmt.Fprintf(stdout, "    → %s\n", r.Hint)
		}
	}
	return count
}

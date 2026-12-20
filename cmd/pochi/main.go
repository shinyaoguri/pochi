// pochi は、macOS で動く GitHub Actions のセルフホストランナーを構築・運用する CLI。
// 常駐エージェント (`pochi agent`) も同じバイナリに入れる (docs/design/overview.md)。
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/shinyaoguri/pochi/internal/service"
)

// unknownVersion は、版が分からないビルド (git の外でのビルド・go run・go test) が名乗る版。
const unknownVersion = "0.0.0"

// version は pochi の版 (先頭の v は付けない)。正本は git のタグで、リリースのビルドは
// -ldflags "-X main.version=..." で上書きする (scripts/build-release.sh。docs/decisions/0031)。
// 上書きされていなければ、main が resolveVersion で埋める。
var version = unknownVersion

// 終了コード。2 は使い方の誤り (flag パッケージの慣習に合わせる)。
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

func main() {
	version = resolveVersion(version, debug.ReadBuildInfo)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// resolveVersion は、リリースのビルドが上書きした版 (injected) があればそれを、無ければ Go がバイナリに埋めた版を返す。
// `go install ...@v0.1.0` ならタグの版、リポジトリの中での go build なら Go がコミットから作る版になる。
func resolveVersion(injected string, read func() (*debug.BuildInfo, bool)) string {
	if injected != "" && injected != unknownVersion {
		return injected
	}
	info, ok := read()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return unknownVersion
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

// run はコマンドラインを解釈して実行し、終了コードを返す。テストから呼べるよう、出力先を引数で受け取る。
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pochi", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "版を表示して終わる")
	// 使い方は自分で出し分ける (--help は stdout、誤りは stderr)。flag が勝手に出さないよう空にしておく
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			usage(stdout, fs)
			return exitOK
		}
		// flag がエラーの 1 行を stderr に出したあと
		usage(stderr, fs)
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintf(stdout, "pochi %s\n", version)
		return exitOK
	}
	if fs.NArg() == 0 {
		usage(stderr, fs)
		return exitUsage
	}

	// サブコマンドは実装するマイルストーンで足す。空の殻を先に並べない
	switch cmd := fs.Arg(0); cmd {
	case "app":
		return runApp(fs.Args()[1:], stdout, stderr)
	case "agent":
		return runAgent(fs.Args()[1:], stdout, stderr)
	case "validate":
		return runValidate(fs.Args()[1:], stdout, stderr)
	case "doctor":
		return runDoctor(fs.Args()[1:], stdout, stderr)
	case "stats":
		return runStats(fs.Args()[1:], stdout, stderr)
	case "lan":
		return runLAN(fs.Args()[1:], stdout, stderr)
	case "display-user":
		return runDisplayUser(fs.Args()[1:], stdout, stderr)
	case "maintenance":
		return runMaintenance(fs.Args()[1:], stdout, stderr)
	case "service":
		return runService(fs.Args()[1:], stdout, stderr)
	case "runner":
		return runRunner(fs.Args()[1:], stdout, stderr)
	case service.RunnerUserCommand:
		// 隠しサブコマンド。エージェントが sudo でランナーのユーザーとして呼ぶ (docs/decisions/0036)。使い方には載せない
		return runRunnerUser(fs.Args()[1:], os.Stdin, stdout, stderr)
	case jobCleanCommand:
		// 隠しサブコマンド。job hooks がジョブのユーザーとして呼ぶ (docs/decisions/0040)。使い方には載せない。
		// 出力はジョブのログに載るので、標準出力にまとめる
		return runJobClean(fs.Args()[1:], stdout)
	case runnerReloadCommand:
		// 隠しサブコマンド。root の pochi init が、エージェントのユーザーとして呼ぶ (docs/decisions/0314)。使い方には載せない
		return runRunnerReload(fs.Args()[1:], stdout, stderr)
	case "app-display":
		return runAppDisplay(fs.Args()[1:], stdout)
	case "app-setup":
		return setupEntry(fs.Args()[1:], stdout, io.Discard, true)
	case "setup":
		return runSetup(fs.Args()[1:], stdout, stderr)
	case "init":
		return runInit(fs.Args()[1:], stdout, stderr)
	case "install":
		return runInstall(fs.Args()[1:], stdout, stderr)
	case "uninstall":
		return runUninstall(fs.Args()[1:], stdout, stderr)
	case "update":
		return runUpdate(fs.Args()[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "pochi: 未知のサブコマンド %q\n", cmd)
		usage(stderr, fs)
		return exitUsage
	}
}

func usage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprint(w, `pochi — macOS で動く GitHub Actions のセルフホストランナーを構築・運用する

使い方:
  pochi [フラグ] <サブコマンド>

サブコマンド:
  setup     この Mac を organization のランナーにする・更新する・直す (導入の入口。pochi setup --help)
  install   pochi を /usr/local/bin に root の所有で置く (setup の段の 1 つ。sudo ./pochi install)
  init      この Mac を初期設定する (setup の段の 1 つ。pochi init --help)
  uninstall pochi init と pochi install の逆を行う (pochi uninstall --help)
  update    設定リポジトリで選んだ版への、pochi 本体の更新の結果を見る (pochi update status)
  agent     常駐エージェントを起動し、状態を配る (pochi agent --help)
  validate  設定リポジトリを検査する (pochi validate --help)
  doctor    この Mac の設定の抜けを調べる (警告だけで、何も変えない。--workflows で移す前のワークフローを診断する)
  stats     ジョブの処理件数・実行時間・ランナーの稼働率・負荷を期間ごとに見る (pochi stats --help)
  lan       同じネットワークの別の端末のブラウザから見られるようにする (pochi lan --help)
  display-user  表示専用ユーザーのセッションで、閉じられない全画面で表示する (pochi display-user --help)
  maintenance   保守の前に、実行中のジョブを完走させてからランナーを止める (pochi maintenance --help)
  app       このマシン専用の GitHub App を作る (pochi app create)
  service   ランナーとエージェントを LaunchDaemon として登録・操作する
  runner    公式のランナーを導入し、organization に登録・削除する (pochi runner --help)

フラグ:
`)
	out := fs.Output()
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(out)
}

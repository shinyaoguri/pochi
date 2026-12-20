package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// installDeps は `pochi install`・`pochi uninstall` がマシンに触るところ。テストで差し替える。
type installDeps struct {
	goos   string
	goarch string
	// hostSupported は、この pochi が負荷を取れるビルドか (host.Supported)。
	hostSupported bool
	euid          int
	// admin は、sudo を付けずに打たれたときの案内に使う、管理者グループへの所属 (sudo_hint.go)。
	admin adminCheck
	// executable は、いま動いている pochi の場所を返す。
	executable func() (string, error)
	service    *service.Manager
	// local は、置き場のランナーを読むのに使う (root は隠しユーザーの置き場も読める)。
	local *runner.Manager
	// runAs は argv を別のユーザーとして実行する (init_exec_unix.go の execAs)。
	runAs func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error
	// stdin は、消す前の確かめの答えを読む。
	stdin io.Reader
	// legacyRunners は、ランナーの置き場がユーザーを分ける前の置き方かを返す (init の同名のものと同じ)。
	legacyRunners func() (bool, error)
	// planBinary は、バイナリを置く操作を返す。nil なら service.Manager.PlanInstallBinary。
	// テストは、置き場が root の所有で同じ内容になった (= 置き終わった) 形を、これで作る。
	planBinary func(src string) ([]service.Step, error)
	// verify は、更新したエージェントを確かめ、だめなら戻すところ (install_verify.go)。
	verify verifyDeps
	// fromSetup は、`pochi setup` の段として呼ばれたか。そのときは、次に打つコマンドの案内を出さない (setup が続けて行う)。
	fromSetup bool
	// insideUpdateJob は、pochi 本体の更新ジョブの子として動いているか (serviceDeps の同名のもの)。
	insideUpdateJob bool
	// runnerActivity は、names のランナーがジョブを実行中かのエージェントの判定 ("busy"・"idle"・"unknown") を返す
	// (initDeps の同名のもの)。uninstall が、ランナーの LaunchDaemon を外す前にだけ呼ぶ (#294)
	runnerActivity func(ctx context.Context, names []string) (map[string]string, error)
	// after は d だけ待つためのチャネルを返す。
	after func(d time.Duration) <-chan time.Time
}

func newInstallDeps() installDeps {
	layout := service.DefaultLayout()
	return installDeps{
		goos:          runtime.GOOS,
		goarch:        runtime.GOARCH,
		hostSupported: host.Supported,
		euid:          os.Geteuid(),
		admin:         currentAdmin,
		executable:    os.Executable,
		service:       &service.Manager{Layout: layout, Cmd: service.ExecCommander{}},
		local:         &runner.Manager{Layout: layout},
		runAs:         execAs(layout),
		legacyRunners: func() (bool, error) {
			return legacyRunnersDir(layout)
		},
		stdin:           os.Stdin,
		verify:          newVerifyDeps(),
		insideUpdateJob: insideUpdateJob(),
		runnerActivity:  agentRunnerActivity,
		after:           time.After,
	}
}

// checkAppleSilicon は、pochi の対象 (Apple シリコンの Mac。docs/decisions/0037) でなければ誤りを返す。
// goarch は pochi 自身の CPU (runtime.GOARCH)。Intel の Mac では arm64 の pochi は動かないので、これで Mac の CPU も分かる。
func checkAppleSilicon(goarch string) error {
	if goarch != "arm64" {
		return fmt.Errorf("Apple シリコン (M1 以上) の Mac でだけ使えます (この pochi は %s 向け)。Intel の Mac は対象にしていません", goarch)
	}
	return nil
}

// checkHostSampling は、この pochi が負荷を取れないビルド (cgo 無しでビルドした darwin) なら誤りを返す。
// そのまま置くと、エージェントが負荷を配らないまま黙って動く (#111)。
func checkHostSampling(supported bool) error {
	if !supported {
		return errors.New("この pochi は負荷を取れないビルドです (cgo 無しでビルドされた)。" +
			"Xcode Command Line Tools を入れてビルドし直すか、GitHub Releases の配布物を使ってください")
	}
	return nil
}

// runInstall は `pochi install` の入口。
func runInstall(args []string, stdout, stderr io.Writer) int {
	return installMain(context.Background(), newInstallDeps(), args, stdout, stderr)
}

// runUninstall は `pochi uninstall` の入口。
func runUninstall(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return uninstallMain(ctx, newInstallDeps(), args, stdout, stderr)
}

const installUsage = `pochi install — pochi のバイナリを /usr/local/bin/pochi に root の所有で置く (導入と更新)

使い方:
  sudo ./pochi install [--dry-run]

いま実行している pochi を /usr/local/bin/pochi へ写す。同じ内容が置かれていれば何もしない。
エージェントが LaunchDaemon として入っていれば、置き換える前の版を /usr/local/bin/pochi.previous に残し、
置いたあとに新しいバイナリで起こし直して、新しい版が動き始めたことを確かめる (最長 60 秒)。
動かなければ直前の版に戻して起こし直し、終了コード 1 で終わる。
前回の更新が確かめ終わる前に止まっていれば、同じ内容でも起こし直しをやり直す。
sudoers (エージェントがランナーの LaunchDaemon を増減するための許可) は、root の所有で管理者以外が
書き換えられない場所にある pochi にしか置かれないので、Homebrew の置き場ではなくここへ入れる。

sudo を付けずに実行するか --dry-run を付けると、行う操作を表示するだけで何も変えない。
初めて入れたあとは sudo pochi init --org <org> で初期設定する。
ふだんの導入・更新は、置くことから確かめることまでを続けて行う sudo ./pochi setup を使う (pochi setup --help)。
`

func installMain(ctx context.Context, deps installDeps, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("pochi install", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	dryRun := flags.Bool("dry-run", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, installUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+installUsage)
		return exitUsage
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi install: 余分な引数 %q\n\n%s", flags.Args(), installUsage)
		return exitUsage
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi install: macOS でだけ使えます")
		return exitError
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi install: %v\n", err)
		return exitError
	}
	if err := checkAppleSilicon(deps.goarch); err != nil {
		return fail(err)
	}
	if err := checkHostSampling(deps.hostSupported); err != nil {
		return fail(err)
	}

	m := deps.service
	// 古い置き方のマシンでは、バイナリを置く前に止める (置いて起こし直すと、置き場を半分だけ新しい置き方にしてしまう)
	if legacy, err := deps.legacyRunners(); err != nil {
		return fail(err)
	} else if legacy {
		return fail(legacyLayoutError(m.Layout))
	}
	dst := m.Layout.BinPath
	src, err := deps.executable()
	if err == nil {
		src, err = filepath.EvalSymlinks(src)
	}
	if err != nil {
		return fail(fmt.Errorf("pochi 自身の場所が分からない: %w", err))
	}
	planBinary := deps.planBinary
	if planBinary == nil {
		planBinary = m.PlanInstallBinary
	}
	steps, err := planBinary(src)
	if err != nil {
		return fail(err)
	}
	// plist の置き場を読めないときに「エージェントは入っていない」と見なすと、置いたバイナリでエージェントを起こし直さずに終わる
	labels, err := m.Labels()
	if err != nil {
		return fail(err)
	}
	agentInstalled := slices.Contains(labels, service.AgentLabel())
	marker := installPendingPath(m.Layout)
	pending, err := installPending(marker)
	if err != nil {
		return fail(err)
	}
	clearMarker := service.Step{Kind: service.StepRemoveFile, Desc: "更新中の印を消す", Path: marker}

	if len(steps) == 0 && !pending {
		fmt.Fprintf(stdout, "pochi は %s に置かれています (同じ内容)。変更はありません\n", dst)
		return exitOK
	}
	if agentInstalled && len(steps) > 0 {
		// 置いてから起こし直すまでの間に止まっても、やり直しで起こし直せるよう、置く前に印を残す (#121)。
		// 起こし直した版が動いていると確かめたら消すので、印が無く同じ内容なら、正常な再実行として何もしない。
		// 更新した版が動かなければ戻せるよう、置き換える前の版も残す (#124)。印だけ残った再開では、残してある版を上書きしない
		keep, err := m.PlanKeepPrevious()
		if err != nil {
			return fail(err)
		}
		steps = slices.Concat([]service.Step{{
			Kind: service.StepWriteFile,
			Desc: "更新中の印を残す (起こし直した版が動いていると確かめたら消す)",
			Path: marker,
			Data: []byte(installPendingNote),
		}}, keep, steps)
	}
	switch {
	case len(steps) > 0:
		printPlan(stdout, steps)
	case agentInstalled:
		fmt.Fprintf(stdout, "pochi は %s に置かれています (同じ内容) が、前回の更新はエージェントを起こし直す前に止まっています (%s)。続きを行います\n", dst, marker)
	default:
		fmt.Fprintf(stdout, "pochi は %s に置かれています (同じ内容)。前回の更新の印 (%s) が残っていますが、エージェントは入っていないので、印だけを消します\n", dst, marker)
	}
	switch {
	case agentInstalled && len(steps) > 0:
		fmt.Fprintf(stdout, "置いたあと、エージェントを %s で入れ直して起こし直します (内容は置いたあとに表示します)\n", dst)
	case agentInstalled:
		fmt.Fprintf(stdout, "エージェントを %s で入れ直して起こし直します (内容は実行するときに表示します)\n", dst)
	}
	if *dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		printNeedRoot(stderr, "pochi install", "上の操作", deps.admin)
		return exitError
	}
	fmt.Fprintln(stdout, "\n実行します")
	if err := m.Apply(ctx, steps, stdout); err != nil {
		return fail(err)
	}

	if !agentInstalled {
		if pending {
			if err := m.Apply(ctx, []service.Step{clearMarker}, stdout); err != nil {
				return fail(err)
			}
		}
		if len(steps) == 0 || deps.fromSetup {
			return exitOK
		}
		fmt.Fprintf(stdout, `
%s に置きました。初めてなら、次のコマンドでこの Mac を初期設定します:
  sudo pochi init --org <org>
`, dst)
		return exitOK
	}
	// エージェントを、置いた場所のバイナリで入れ直す (Homebrew などから移したときは plist の場所が変わる)。
	// sudoers は置いたバイナリを確かめてから置くので、置いたあとで計画する。
	// 前回の bootout のあとで止まっていれば、plist は同じでも読み込まれていないので、ここで登録し直す
	svc := serviceDeps{goos: deps.goos, euid: deps.euid, executable: func() (string, error) { return dst, nil }, manager: m, insideUpdateJob: deps.insideUpdateJob}
	refresh, err := planInstall(ctx, svc, "agent", dst, "", false, stderr)
	if err != nil {
		return fail(err)
	}
	// 計画には更新ジョブの LaunchDaemon も入る (docs/decisions/0045)。見るのはエージェントを登録し直すかだけ
	agentPlist := m.Layout.PlistPath(service.AgentLabel())
	if !slices.ContainsFunc(refresh, func(s service.Step) bool { return isBootstrap(s) && s.Argv[len(s.Argv)-1] == agentPlist }) {
		// plist は同じまま。動いているエージェントは古いバイナリを開いたままなので、起こし直す
		restart, err := m.PlanRestart(ctx, service.AgentLabel())
		if err != nil {
			return fail(err)
		}
		refresh = append(refresh, restart...)
	}
	// 印は、起こし直した版が動いていると確かめてから消す。途中で止まれば印が残り、やり直しで続きを行う。
	// 起こし直しか確かめるのに失敗したら、直前の版に戻す (#124)
	fmt.Fprintln(stdout, "\nエージェントを新しいバイナリで動かします")
	since := deps.verify.now()
	if err := m.Apply(ctx, refresh, stdout); err != nil {
		return rollbackAgent(ctx, m, deps.verify, err, clearMarker, deps.fromSetup, stdout, stderr)
	}
	checked := "エージェントは起こし直していないので、動いているかは確かめていません"
	if restarts(refresh) {
		fmt.Fprintf(stdout, "\n版 %s のエージェントが動き始めるのを待ちます (最長 %s)\n", version, deps.verify.timeoutOrDefault())
		if _, err := deps.verify.waitAgent(ctx, acceptUpdated(version, since)); err != nil {
			return rollbackAgent(ctx, m, deps.verify, err, clearMarker, deps.fromSetup, stdout, stderr)
		}
		checked = "版 " + version + " のエージェントが動いていることを確かめました"
	}
	if err := m.Apply(ctx, []service.Step{clearMarker}, stdout); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "\n%s を更新しました。%s。状態は pochi service status で確かめられます\n", dst, checked)
	return exitOK
}

// installPendingName は、更新中の印のファイル名 (installPendingPath)。
const installPendingName = "install-pending"

// installPendingNote は、更新中の印の中身。見つけた人に向けた説明で、pochi は中身を読まない (あるかどうかだけを見る)。
const installPendingNote = "pochi install が pochi を置き換え、エージェントを起こし直す途中です。\n" +
	"終わっていなければ、sudo pochi install をやり直すと起こし直しから続けます。\n"

// installPendingPath は、`pochi install` が「バイナリを置いたが、エージェントをまだ起こし直していない」ことを残す印の場所。
//
// ログの置き場 (LogDir) に置く。pochi のものだけが入る置き場のうち、root の所有で隠しユーザーが書けないのはここだけで
// (Layout.Dirs)、root が書くファイルの名前を、隠しユーザーやジョブがシンボリックリンクへ差し替えられない。
// データの根 (DataDir) は _pochi の所有なので使わない。管理者が sudo なしで中身を読めることと、
// `pochi uninstall` が置き場ごと消すことも、印の置き場として都合がよい。
func installPendingPath(l service.Layout) string {
	return filepath.Join(l.LogDir, installPendingName)
}

// installPending は、更新中の印があるかを返す。確かめられなければ誤り (無いと見なすと、起こし直しをやり直さずに終わる)。
func installPending(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("更新中の印 %s を確かめられない: %w", path, err)
	}
	return true, nil
}

func isBootstrap(step service.Step) bool {
	return len(step.Argv) >= 2 && step.Argv[1] == "bootstrap"
}

const uninstallUsage = `pochi uninstall — pochi init と pochi install の逆を行い、この Mac から pochi を取り除く

使い方:
  sudo pochi uninstall [--dry-run] [--yes] [--keep-registrations] [--skip-job-check]

次の順に行う:
  1. エージェントの LaunchDaemon を外す (これ以降、ランナーを増やさない)
  2. ランナーの LaunchDaemon を外す
  3. ランナーの GitHub への登録を解除する (_pochi として pochi runner remove を実行する。ディレクトリは sudoers の規則で
     _pochirunner に切り替えて消す)
  4. 旧表示専用ユーザーの LaunchAgent と管理下の表示アプリ・sudoers・/var/pochi (ランナー・秘密鍵・設定の写し)・
     /Library/Logs/pochi・_pochi と _pochirunner のユーザーとグループ・/usr/local/bin/pochi を消す

メニューバーの自動起動は各ユーザーが先に pochi menubar off で解除する。ホーム内の設定には触れない。
GitHub App と設定リポジトリ、表示専用ユーザー pochi-display のアカウントは消さない (消し方を最後に表示する)。消したものは戻せないので、
行う操作を表示してから確かめる。--yes を付けると確かめずに進む。--dry-run は表示するだけで何も変えない。

ランナーの LaunchDaemon を外すとジョブが途中で止まるので、確かめる前に、ジョブを実行中のランナーがあるかをエージェントに問い合わせる。
実行中のものがあるか、確かめられなければ、何も変えずに止まる。先に sudo pochi maintenance on で受付を止め、完走を待ってから取り除ける。

フラグ:
  --keep-registrations    3 を行わない (GitHub に届かない・秘密鍵が無いとき)。登録は organization の設定から消す
  --skip-job-check        ジョブを実行中かを問い合わせずに進む (エージェントが動かないとき)。実行中のジョブは途中で止まる
`

func uninstallMain(ctx context.Context, deps installDeps, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("pochi uninstall", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	dryRun := flags.Bool("dry-run", false, "")
	yes := flags.Bool("yes", false, "")
	keepRegistrations := flags.Bool("keep-registrations", false, "")
	skipJobCheck := flags.Bool("skip-job-check", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, uninstallUsage)
			return exitOK
		}
		fmt.Fprint(stderr, "\n"+uninstallUsage)
		return exitUsage
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "pochi uninstall: 余分な引数 %q\n\n%s", flags.Args(), uninstallUsage)
		return exitUsage
	}
	if deps.goos != "darwin" {
		fmt.Fprintln(stderr, "pochi uninstall: macOS でだけ使えます")
		return exitError
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "pochi uninstall: %v\n", err)
		return exitError
	}

	m := deps.service
	l := m.Layout
	mach, err := machine.Load(l.MachineFile)
	haveMachine := err == nil
	if err != nil && !errors.Is(err, machine.ErrNotInitialized) {
		// 読めない (権限が無い・壊れている)。GitHub の登録を解除できないだけなので、表示して先へ進む
		fmt.Fprintf(stderr, "警告: マシン側の設定 %s を読めません: %v\n", l.MachineFile, err)
	}

	// 1・2. LaunchDaemon。エージェントを先に外す (外している間に、リコンサイルがランナーを戻さないように)
	labels, err := m.Labels()
	if err != nil {
		return fail(err)
	}
	services, err := m.PlanUninstall(ctx, service.AgentLabel())
	if err != nil {
		return fail(err)
	}
	for _, label := range labels {
		if label == service.AgentLabel() {
			continue
		}
		steps, err := m.PlanUninstall(ctx, label)
		if err != nil {
			return fail(err)
		}
		services = append(services, steps...)
	}

	// 3. GitHub への登録の解除。置き場が無ければ、解除するものが無い
	var registered []string
	instances, err := deps.local.List()
	if err != nil {
		return fail(err)
	}
	for _, inst := range instances {
		if inst.Registered {
			registered = append(registered, inst.Name)
		}
	}
	deregister := len(registered) > 0 && !*keepRegistrations
	if deregister && !haveMachine {
		return fail(fmt.Errorf("ランナー %s の登録を解除するには、マシン側の設定 %s (GitHub App の ID) が要ります。"+
			"GitHub の登録を残して進むなら --keep-registrations を付けてください", strings.Join(registered, "・"), l.MachineFile))
	}

	// 4. sudoers・置き場・ユーザー・バイナリ。sudoers は 3 (ランナーのユーザーへの切り替え) のあとで外す
	teardown, err := m.PlanTeardown(ctx)
	if err != nil {
		return fail(err)
	}
	teardown = append(m.PlanRemoveSudoers(), teardown...)
	// 表示専用ユーザー (docs/decisions/0046) の LaunchAgent も外す。アカウントは消さない (消し方を最後に表示する)
	display, err := m.ReadDisplayUser(ctx)
	if err != nil {
		return fail(err)
	}
	teardown = append(service.PlanDisplayAgentRemoval(l, display), teardown...)

	if len(services) == 0 && !deregister && len(teardown) == 0 {
		fmt.Fprintln(stdout, "pochi はこの Mac に入っていません。変更はありません")
		return exitOK
	}
	if len(services) > 0 {
		fmt.Fprintln(stdout, "== 1・2. LaunchDaemon を外す")
		printPlan(stdout, services)
	}
	if deregister {
		fmt.Fprintf(stdout, "\n== 3. ランナーの GitHub への登録を解除する (%s として実行する)\n  pochi runner remove --app-id %d %s\n",
			l.User, mach.AppID, strings.Join(registered, " "))
	}
	if len(teardown) > 0 {
		fmt.Fprintln(stdout, "\n== 4. LaunchAgent・sudoers・置き場・ユーザー・バイナリを消す")
		printPlan(stdout, teardown)
	}
	if *dryRun {
		return exitOK
	}
	if deps.euid != 0 {
		fmt.Fprintln(stderr, "\npochi uninstall: 管理者権限が要るので何も実行していません。上の操作でよければ sudo を付けて実行し直してください")
		return exitError
	}
	// ランナーの LaunchDaemon を外すと、実行中のジョブが途中で止まる。確かめる前に、動いているランナーを調べる (#294)
	if !*skipJobCheck {
		if names := loadedRunners(instances, labels); len(names) > 0 {
			if holds := pollRunnerActivity(ctx, deps.runnerActivity, deps.after, names, stdout); !holds.empty() {
				reportUninstallHolds(stderr, holds)
				return exitError
			}
		}
	}
	if !*yes {
		fmt.Fprint(stdout, "\n消したものは戻せません。続けますか? [y/N] ")
		answer, _ := bufio.NewReader(deps.stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(stdout, "\n何も変えずに終わります")
			return exitError
		}
	}

	fmt.Fprintln(stdout, "\n実行します")
	if err := m.Apply(ctx, services, stdout); err != nil {
		return fail(err)
	}
	if deregister {
		bin, err := deps.executable()
		if err != nil {
			return fail(fmt.Errorf("pochi 自身の場所が分からない: %w", err))
		}
		argv := append([]string{bin, "runner", "remove", "--app-id", strconv.FormatInt(mach.AppID, 10)}, registered...)
		if err := deps.runAs(ctx, l.User, argv, stdout, stderr); err != nil {
			// ここで止めれば、置き場 (秘密鍵とランナー) が残るので、直してやり直せる
			fmt.Fprintf(stderr, `
pochi uninstall: ランナーの登録を解除できませんでした (%v)。置き場とユーザーは消さずに止めます。
上の表示に従って直してから同じコマンドをやり直すか、GitHub の登録を残して進むなら --keep-registrations を付けてください。
`, err)
			return exitError
		}
	}
	if err := m.Apply(ctx, teardown, stdout); err != nil {
		return fail(err)
	}

	fmt.Fprintln(stdout, "\npochi を取り除きました。")
	if len(registered) > 0 && !deregister {
		where := "organization の設定 (Settings > Actions > Runners)"
		if haveMachine {
			where = "https://github.com/organizations/" + mach.Org + "/settings/actions/runners"
		}
		fmt.Fprintf(stdout, "  GitHub に登録が残っているランナー: %s\n    %s から消してください\n", strings.Join(registered, "・"), where)
	}
	if haveMachine {
		fmt.Fprintf(stdout, `  GitHub App と設定リポジトリは残してあります。要らなければ消してください:
    GitHub App:       %s (Advanced > Delete GitHub App)
    設定リポジトリ:   https://github.com/%s/%s/settings (Danger Zone > Delete this repository)
`, appSettingsURL(mach), mach.ConfigRepo.Owner, mach.ConfigRepo.Name)
	}
	if display.Exists() && display.Ours() {
		printKeptDisplayUser(stdout)
	}
	return exitOK
}

// loadedRunners は、置き場のランナーのうち、LaunchDaemon が入っているもの (= ジョブを受けているかもしれないもの) の名前を返す。
// labels は、置かれている pochi のサービスのラベル (service.Manager.Labels)。
func loadedRunners(instances []runner.Instance, labels []string) []string {
	var names []string
	for _, inst := range instances {
		if label, err := service.RunnerLabel(inst.Name); err == nil && slices.Contains(labels, label) {
			names = append(names, inst.Name)
		}
	}
	return names
}

// reportUninstallHolds は、uninstall を止めた理由 (ジョブを実行中か、確かめられなかったランナー) と、次にすることを出す。
func reportUninstallHolds(w io.Writer, holds runnerHolds) {
	fmt.Fprintln(w)
	if len(holds.busy) > 0 {
		fmt.Fprintf(w, `pochi uninstall: 次のランナーがジョブを実行中なので、何も変えずに止めました (%s)。
取り除くとランナーが止まり、実行中のジョブが途中で失敗します。ジョブが終わってから同じコマンドをやり直すか、
先に sudo pochi maintenance on で受付を止め、ジョブの完走を確かめてから取り除いてください。
`, strings.Join(holds.busy, ", "))
	}
	if len(holds.unknown) > 0 {
		reason := "エージェントが GitHub のランナーの一覧をまだ確かめられておらず"
		if holds.cause != nil {
			reason = fmt.Sprintf("エージェントに問い合わせられず (%v)", holds.cause)
		}
		fmt.Fprintf(w, `pochi uninstall: %s、次のランナーがジョブを実行中かを確かめられないので、何も変えずに止めました (%s)。
エージェントが動いているかは pochi service status で確かめられます。
エージェントが動かないなど、確かめられないまま取り除くなら --skip-job-check を付けてください (実行中のジョブは途中で止まります)。
`, reason, strings.Join(holds.unknown, ", "))
	}
}

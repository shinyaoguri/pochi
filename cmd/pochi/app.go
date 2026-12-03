package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghapp"
)

// `pochi app` が外 (GitHub・ブラウザ) へ出る箇所。テストで差し替える。
var (
	appCreate      = ghapp.Create
	appOpenBrowser = ghapp.OpenBrowser
)

const appUsage = `使い方:
  pochi app create --org <org> --id <マシン ID> --key-out <パス> [--name <App 名>] [--timeout <時間>]

このマシン専用の GitHub App を organization に作り、インストールする。
ブラウザで GitHub の画面を 2 回 (作成・インストール) 進める。この Mac のブラウザで行うこと。

フラグ:
`

// runApp は `pochi app <サブコマンド>` を実行する。
func runApp(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		appCreateUsage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "create":
		return runAppCreate(args[1:], stdout, stderr)
	case "-h", "-help", "--help":
		appCreateUsage(stdout)
		return exitOK
	default:
		fmt.Fprintf(stderr, "pochi app: 未知のサブコマンド %q\n", args[0])
		appCreateUsage(stderr)
		return exitUsage
	}
}

type appCreateOptions struct {
	org, id, name, keyOut string
	timeout               time.Duration
}

func appCreateFlags(w io.Writer, o *appCreateOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("pochi app create", flag.ContinueOnError)
	fs.SetOutput(w)
	fs.StringVar(&o.org, "org", "", "App を作る organization (必須)")
	fs.StringVar(&o.id, "id", "", "このマシンの ID。pochi.yaml の id と同じにする (必須)")
	fs.StringVar(&o.name, "name", "", "App の名前。マシン ID を含めること (省略時は pochi-<org>-<マシン ID>)")
	fs.StringVar(&o.keyOut, "key-out", "", "秘密鍵 (PEM) を書き出すパス。すでにあるファイルには書かない (必須)")
	fs.DurationVar(&o.timeout, "timeout", 15*time.Minute, "ブラウザでの操作を待つ時間")
	// 使い方は自分で出し分ける (--help は stdout、誤りは stderr)
	fs.Usage = func() {}
	return fs
}

func appCreateUsage(w io.Writer) {
	fmt.Fprint(w, appUsage)
	appCreateFlags(w, &appCreateOptions{}).PrintDefaults()
}

func runAppCreate(args []string, stdout, stderr io.Writer) int {
	var o appCreateOptions
	fs := appCreateFlags(stderr, &o)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			appCreateUsage(stdout)
			return exitOK
		}
		// flag がエラーの 1 行を stderr に出したあと
		appCreateUsage(stderr)
		return exitUsage
	}
	if o.timeout <= 0 {
		fmt.Fprintln(stderr, "pochi app create: --timeout は正の時間にしてください")
		return exitUsage
	}
	if fs.NArg() > 0 || o.org == "" || o.id == "" || o.keyOut == "" {
		fmt.Fprintln(stderr, "pochi app create: --org・--id・--key-out は必須です")
		appCreateUsage(stderr)
		return exitUsage
	}
	// GitHub に App を作ってから保存に失敗すると鍵を失うので、書けない場所は先に弾く
	if _, err := os.Lstat(o.keyOut); err == nil {
		fmt.Fprintf(stderr, "pochi app create: %s はすでにあります。上書きしません\n", o.keyOut)
		return exitError
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "pochi app create: %v\n", err)
		return exitError
	}
	if info, err := os.Stat(filepath.Dir(o.keyOut)); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "pochi app create: %s を置くディレクトリがありません\n", o.keyOut)
		return exitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()

	res, err := appCreate(ctx, ghapp.Options{
		Org:         o.org,
		MachineID:   o.id,
		Name:        o.name,
		SaveKey:     fileKeySaver(o.keyOut),
		OpenBrowser: appOpenBrowser,
		Out:         stdout,
		UserAgent:   "pochi/" + version,
	})
	app := res.App
	switch {
	case err == nil:
		fmt.Fprintf(stdout, "\nGitHub App を作成し、インストールしました。\n")
		printApp(stdout, app, o.keyOut)
		fmt.Fprintf(stdout, "  インストール ID: %d\n", res.InstallationID)
		printNextSteps(stdout, o, app)
		fmt.Fprintf(stdout, `
設定リポジトリをあとから作ったときは、App のインストール先に追加してください:
  https://github.com/organizations/%s/settings/installations/%d
`, o.org, res.InstallationID)
		return exitOK

	case errors.Is(err, ghapp.ErrInvalidInput):
		fmt.Fprintf(stderr, "pochi app create: %v\n", err)
		return exitUsage

	case errors.Is(err, ghapp.ErrKeyNotSaved):
		fmt.Fprintf(stderr, `pochi app create: %v

GitHub App %q (App ID: %d) は作成済みですが、秘密鍵を保存できませんでした。
次のどちらかを行ってください:
  - App の設定画面で秘密鍵を発行し直す ("Generate a private key")
  - App を削除して、pochi app create をやり直す
設定画面: %s
`, err, app.Name, app.ID, app.SettingsURL)
		return exitError

	case errors.Is(err, ghapp.ErrNotInstalled):
		fmt.Fprintf(stderr, "pochi app create: %v\n", err)
		fmt.Fprintf(stdout, "\nGitHub App は作成済みですが、インストールを確認できませんでした。\n")
		printApp(stdout, app, o.keyOut)
		fmt.Fprintf(stdout, "\n次の URL から organization にインストールしてください (pochi app create はやり直さない):\n  %s\n", app.InstallURL)
		printNextSteps(stdout, o, app)
		return exitError

	default:
		fmt.Fprintf(stderr, "pochi app create: %v\n", err)
		return exitError
	}
}

func printApp(w io.Writer, app ghapp.App, keyOut string) {
	fmt.Fprintf(w, "  名前:            %s\n", app.Name)
	fmt.Fprintf(w, "  App ID:          %d\n", app.ID)
	fmt.Fprintf(w, "  秘密鍵:          %s (このマシンにだけ置く)\n", keyOut)
}

// printNextSteps は、App ID を設定リポジトリに書く手順を出す。秘密情報は出さない。
func printNextSteps(w io.Writer, o appCreateOptions, app ghapp.App) {
	fmt.Fprintf(w, `
次に、このマシンの設定リポジトリの pochi.yaml に App ID を書いてください。
秘密鍵やトークンは設定リポジトリに書きません。

  id: %s
  github:
    app_id: %d
`, o.id, app.ID)
}

// fileKeySaver は、秘密鍵を path に所有者だけが読める権限で書き出す ghapp.KeySaver を返す。
// すでにあるファイルには書かない。
//
// 秘密鍵の保管 (_pochi ユーザーだけが読める置き場) は #5 が決める。それが入ったら、ここを差し替える。
func fileKeySaver(path string) ghapp.KeySaver {
	return func(_ context.Context, _ ghapp.App, pem []byte) (err error) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer func() {
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				// 書きかけの鍵を残さない
				os.Remove(path)
			}
		}()
		_, err = f.Write(pem)
		return err
	}
}

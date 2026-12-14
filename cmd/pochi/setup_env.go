package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/envsetup"
	"github.com/shinyaoguri/pochi/internal/runnerenv"
	"github.com/shinyaoguri/pochi/internal/service"
)

// envRequest は、標準環境を揃える段 (setup の 2 の段。docs/decisions/0044) への指示。
type envRequest struct {
	tools []runnerenv.ID
	// plan なら、調べて行うことを表示するだけで、何も変えない。
	plan       bool
	cltTimeout time.Duration
	// resume は、揃え終わらずに止まったときに案内する、やり直しのコマンド (resumeCommand)。
	resume string
}

// setupEnvDeps は、標準環境を揃える段がマシンに触るところ。テストで差し替える。
type setupEnvDeps struct {
	machine envsetup.Machine
	getenv  func(string) string
	lookup  func(string) (*user.User, error)
}

func newSetupEnvDeps() setupEnvDeps {
	return setupEnvDeps{machine: liveEnvMachine{}, getenv: os.Getenv, lookup: user.Lookup}
}

// setupEnv は、標準環境を調べて表示し、plan でなければ揃える。揃え終われば nil、足りなければ *envsetup.Incomplete か、ほかの誤り。
func setupEnv(ctx context.Context, d setupEnvDeps, req envRequest, stdout io.Writer) error {
	s := &envsetup.Setup{Machine: d.machine, Path: service.JobPath(), Tools: req.tools, CLTTimeout: req.cltTimeout, Out: stdout, Resume: req.resume}
	inv, err := s.Inspect(ctx)
	if err != nil {
		return err
	}
	admin := sudoAdmin(d)
	var have []string
	for _, st := range inv.Items {
		if st.State == envsetup.Present {
			have = append(have, fmt.Sprintf("  - %s: %s", st.Item.Name, st.Detail))
		}
	}
	if len(have) > 0 {
		fmt.Fprintf(stdout, "入っているもの (そのまま使う):\n%s\n", strings.Join(have, "\n"))
	}
	actions := envsetup.Plan(inv, admin.Name)
	if len(actions) == 0 {
		fmt.Fprintln(stdout, "揃っています")
		return nil
	}
	fmt.Fprintln(stdout, "行うこと:")
	for _, a := range actions {
		fmt.Fprintf(stdout, "  - %s: %s\n", a.Item.Name, a.Desc)
	}
	if req.plan {
		return nil
	}
	return s.Apply(ctx, inv, admin)
}

// sudoAdmin は sudo した管理者 (SUDO_USER) を返す。分からなければ空 (管理者が要る操作は Apply が断る)。
func sudoAdmin(d setupEnvDeps) envsetup.Admin {
	name := d.getenv("SUDO_USER")
	if name == "" || name == "root" {
		return envsetup.Admin{}
	}
	u, err := d.lookup(name)
	if err != nil || u.Uid == "0" || u.HomeDir == "" {
		return envsetup.Admin{}
	}
	return envsetup.Admin{Name: u.Username, Home: u.HomeDir}
}

// envIncompleteMessage は、揃え終わらなかったときの表示。
func envIncompleteMessage(err error) string {
	inc, ok := envsetup.IsIncomplete(err)
	if !ok {
		return fmt.Sprintf("\npochi setup: ランナーの標準環境を揃えられませんでした (%v)。直してから、同じコマンドをやり直してください (済んだものは飛ばします)\n", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\npochi setup: ランナーの標準環境が揃っていません。%s\n次のようにしてください:\n", inc.Reason)
	for _, n := range inc.Next {
		fmt.Fprintf(&b, "  - %s\n", n)
	}
	b.WriteString("揃うまでは、初期設定 (ランナーの登録) に進みません。同じコマンドをやり直せば、済んだものは飛ばして続きから進みます\n")
	return b.String()
}

// sameTools は、a と b が同じ道具を同じ順に並べているか。
func sameTools(a []runnerenv.ID, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if string(a[i]) != b[i] {
			return false
		}
	}
	return true
}

// liveEnvMachine は、実機の envsetup.Machine。
type liveEnvMachine struct{}

// envCommandPath は、root として動かすコマンドに渡す PATH (sudo の環境に頼らない)。
const envCommandPath = "PATH=/usr/bin:/bin:/usr/sbin:/sbin"

func (liveEnvMachine) Run(ctx context.Context, argv []string) (string, int, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = []string{envCommandPath, "LANG=C", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode(), nil
	}
	if err != nil {
		return string(out), -1, err
	}
	return string(out), 0, nil
}

func (liveEnvMachine) RunAs(ctx context.Context, admin envsetup.Admin, argv, env []string, out io.Writer) error {
	return runAsUser(ctx, admin.Name, admin.Home, argv, env, out)
}

func (liveEnvMachine) Stat(path string) (fs.FileInfo, error) { return os.Stat(path) }

func (liveEnvMachine) Owner(path string) (string, error) { return fileOwner(path) }

// maxPkgSize は取る pkg の大きさの上限 (Homebrew の pkg は 160 MB ほど)。
const maxPkgSize = 1 << 30

func (liveEnvMachine) Download(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "pochi/"+version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s が %s を返した", url, resp.Status)
	}
	f, err := createNew(path)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxPkgSize+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxPkgSize {
		err = fmt.Errorf("%s が大きすぎる", url)
	}
	return err
}

func (liveEnvMachine) TempDir() (string, error) { return os.MkdirTemp("", "pochi-env-") }

func (liveEnvMachine) RemoveAll(path string) error { return os.RemoveAll(path) }

func (liveEnvMachine) CreateExclusive(path string, data []byte) error {
	f, err := createNew(path)
	if err != nil {
		return err
	}
	// umask に頼らず 0600 にする (Homebrew は root・0600 のものしか読まない)
	if err = f.Chmod(0o600); err == nil {
		_, err = f.Write(data)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func (liveEnvMachine) Now() time.Time { return time.Now() }

func (liveEnvMachine) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

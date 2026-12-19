package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
)

const (
	cmdAutoInstall  = "/usr/bin/plutil -extract AutomaticallyInstallMacOSUpdates raw -expect bool /Library/Preferences/com.apple.SoftwareUpdate.plist"
	cmdUsage        = "/bin/ps -Aww -o %cpu=,rss=,comm="
	cmdBackupStatus = "/usr/bin/tmutil status"
)

func backupCmd(root string) string { return "/usr/bin/tmutil isexcluded " + root }
func indexCmd(root string) string {
	return "/usr/bin/mdfind -count -onlyin " + root + ` kMDItemFSName == "*"`
}

// 2 区間の CPU 使用率、両区間のメモリ使用率と書き出しを指定する。
func samples(first, second, mem uint32, swap bool) func() (host.Sample, error) {
	s := host.Sample{Memory: host.MemoryCounts{PageSize: 1024, TotalBytes: 100 * 1024, Internal: uint64(mem)}}
	n := 0
	return func() (host.Sample, error) {
		if n > 0 {
			busy := first
			if n > 1 {
				busy = second
			}
			s.CPU.User += busy
			s.CPU.Idle += 100 - busy
			if swap {
				s.Swap.Outs++
			}
		}
		n++
		return s, nil
	}
}

func checkFinding(t *testing.T, r finding, want Status) {
	t.Helper()
	if r.status != want || r.detail == "" || (want != OK && r.hint == "") || strings.Contains(fmt.Sprint(r), "secret") {
		t.Errorf("want %d, got %+v", want, r)
	}
}

func TestBackup(t *testing.T) {
	for _, tt := range []struct {
		name, flag, status string
		want               Status
	}{
		{"対象だが停止中", "[Included]", "Running = 0;", OK},
		{"実行中", "[Included]", "Running = 1;", Warning},
		{"除外", "[Excluded]", "Running = 1;", OK},
		{"状態不明", "[Included]", "secret", Unknown},
		{"状態が矛盾", "[Included]", "Running = 1;\n Running = 0;", Unknown},
		{"対象外とは言えない", "[UNKNOWN]", "Running = 0;", Unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			root := f.Layout.RunnersDir
			f.cmd[backupCmd(root)] = reply{out: tt.flag + "   " + root}
			f.cmd[cmdBackupStatus] = reply{out: "Backup session status:\n{\n    " + tt.status + "\n    Name = secret;\n}"}
			checkFinding(t, f.checkBackup(t.Context()), tt.want)
		})
	}
}

func TestBackupPrivateVar(t *testing.T) {
	f := newFixture(t)
	stat := f.lstat
	f.lstat = func(string) (fs.FileInfo, error) { return stat(f.Layout.RunnersDir) }
	f.Layout.JobsDir = "/var/pochi/jobs"
	f.cmd[backupCmd(f.Layout.JobsDir)] = reply{out: "[Excluded]  /private/var/pochi/jobs"}
	checkFinding(t, f.checkBackup(t.Context()), OK)
	f.cmd[backupCmd(f.Layout.JobsDir)] = reply{out: "[Excluded]  /private/var/pochi/jobs-other"}
	checkFinding(t, f.checkBackup(t.Context()), Unknown)
}

func TestAutoInstall(t *testing.T) {
	for _, tt := range []struct {
		r    reply
		want Status
	}{
		{reply{out: "true\n"}, Warning}, {reply{out: "false"}, OK}, {reply{out: "1"}, Unknown}, {reply{out: "secret", code: 1}, Unknown},
	} {
		f := newFixture(t)
		f.cmd[cmdAutoInstall] = tt.r
		checkFinding(t, f.checkAutoInstall(t.Context()), tt.want)
	}
}

func TestAppPressure(t *testing.T) {
	const processes = "55.0 5 /Applications/Docker Desktop.app/com.docker.backend\n45.0 5 /usr/bin/qemu-system-aarch64\n101.5 20 /bin/mdworker_shared"
	for _, tt := range []struct {
		name, ps, count    string
		first, second, mem uint32
		swap               bool
		spotlight, vm      Status
	}{
		{"2区間", processes, "2", 90, 90, 10, false, Warning, Warning},
		{"一時的", processes, "2", 100, 89, 10, false, OK, OK},
		{"負荷なし", processes, "2", 10, 10, 10, false, OK, OK},
		{"検索結果なし", processes, "0", 90, 90, 10, false, OK, Warning},
		{"件数を読めない", processes, "secret", 90, 90, 10, false, Unknown, Warning},
		{"メモリとスワップ", processes, "1", 10, 10, 90, true, Warning, Warning},
		{"メモリだけ", processes, "1", 10, 10, 90, false, OK, OK},
		{"別プロセス", "300.0 80 /secret/com.docker.backend-old", "1", 100, 100, 99, true, OK, OK},
		{"出力不明", "NaN 2 /secret", "1", 100, 100, 99, true, Unknown, Unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.readHost = samples(tt.first, tt.second, tt.mem, tt.swap)
			f.cmd[cmdUsage] = reply{out: tt.ps}
			f.cmd[indexCmd(f.Layout.JobsDir)] = reply{out: tt.count}
			for _, r := range f.RunEnvironment(t.Context()) {
				if want, ok := map[ID]Status{Spotlight: tt.spotlight, VMLoad: tt.vm}[r.ID]; ok {
					checkFinding(t, finding{r.Status, r.Detail, r.Hint}, want)
				}
			}
		})
	}
}

func TestAppMeasurementGap(t *testing.T) {
	f := newFixture(t)
	f.cmd[cmdUsage] = reply{out: "200.0 50 /bin/mdworker"}
	f.readHost = samples(100, 100, 99, true)
	f.waitSample = func(context.Context) error { return context.Canceled }
	checkFinding(t, checkVM(f.observePressure(t.Context())), Unknown)
	now := testNow
	f.now = func() time.Time { return now }
	f.waitSample = func(context.Context) error { now = now.Add(4 * time.Second); return nil }
	checkFinding(t, checkVM(f.observePressure(t.Context())), Unknown)
}

func TestJobHTTPS(t *testing.T) {
	for _, tt := range []struct {
		out  string
		code int
		want Status
	}{
		{"200", 0, OK}, {"407", 0, Warning}, {"403", 0, Warning}, {"502", 0, Unknown}, {"302", 0, Unknown},
		{"secret", 60, Warning}, {"secret", 6, Warning}, {"secret", 7, Warning}, {"secret", 28, Unknown}, {"secret", 0, Unknown},
	} {
		f := newFixture(t)
		var urls []string
		f.RunAsJob = func(_ context.Context, argv []string) (string, int, error) {
			want := []string{"/usr/bin/curl", "-q", "--silent", "--head", "--max-time", "4", "--output", "/dev/null", "--write-out", "%{http_code}"}
			if !slices.Equal(argv[:len(argv)-1], want) {
				t.Fatalf("curl: %q", argv)
			}
			urls = append(urls, argv[len(argv)-1])
			if len(urls) == 1 {
				return "200", 0, nil
			}
			return tt.out, tt.code, nil
		}
		checkFinding(t, f.checkJobHTTPS(t.Context()), tt.want)
		if !slices.Equal(urls, []string{"https://github.com/", "https://api.github.com/"}) {
			t.Errorf("接続先: %v", urls)
		}
	}
}

func TestJobAccess(t *testing.T) {
	f := newFixture(t)
	for code, want := range []Status{OK, Warning, Unknown} {
		calls := 0
		f.RunAsJob = func(_ context.Context, argv []string) (string, int, error) {
			calls++
			if argv[0] != "/bin/test" || !slices.Contains(argv, f.Layout.JobArea(f.runners.list[calls-1].Name).Tmp) {
				t.Fatalf("確認: %q", argv)
			}
			if calls == 1 {
				return "", 0, nil
			}
			return "secret", code, nil
		}
		checkFinding(t, f.checkJobAccess(t.Context()), want)
		if calls != 2 {
			t.Fatalf("呼び出し %d 回", calls)
		}
	}
	f.runners.list = nil
	checkFinding(t, f.checkJobAccess(t.Context()), Unknown)
	f.RunAsJob = nil
	checkFinding(t, f.checkJobHTTPS(t.Context()), Unknown)
	checkFinding(t, f.checkJobAccess(t.Context()), Unknown)
}

func TestPartialInterference(t *testing.T) {
	f := newFixture(t)
	f.cmd[backupCmd(f.Layout.JobsDir)] = reply{err: fs.ErrPermission}
	f.cmd[backupCmd(f.Layout.RunnersDir)] = reply{out: "[Included]  " + f.Layout.RunnersDir}
	f.cmd[cmdBackupStatus] = reply{out: "Running = 1;"}
	checkFinding(t, f.checkBackup(t.Context()), Warning)
	f.cmd[cmdBackupStatus] = reply{out: "Running = 0;"}
	checkFinding(t, f.checkBackup(t.Context()), Unknown)
	f.cmd["/bin/test -r "+f.Layout.JobsDir+" -a -x "+f.Layout.JobsDir] = reply{code: 1}
	activity := func(context.Context) pressure { return pressure{known: true, spotlight: true} }
	checkFinding(t, f.checkSpotlight(t.Context(), activity), Unknown)
	f.cmd[indexCmd(f.Layout.RunnersDir)] = reply{out: "1"}
	checkFinding(t, f.checkSpotlight(t.Context(), activity), Warning)
}

// 実際の /bin/test が複数の条件を正しく扱い、無い場所を作らないことを確かめる。
func TestJobAccessOnDisk(t *testing.T) {
	f := newFixture(t)
	f.runners.list = f.runners.list[:1]
	name := f.runners.list[0].Name
	area := f.Layout.JobArea(name)
	work := filepath.Join(f.Layout.RunnerDir(name), "_work")
	for _, dir := range []string{area.Home, area.Tmp, work} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(f.Layout.RunnerDir(name), "run.sh")
	write(t, script, "実行しない", 0700)
	f.RunAsJob = func(ctx context.Context, argv []string) (string, int, error) {
		if argv[0] != "/bin/test" {
			t.Fatalf("想定外の実行: %q", argv)
		}
		err := exec.CommandContext(ctx, argv[0], argv[1:]...).Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", exit.ExitCode(), nil
		}
		return "", 0, err
	}
	checkFinding(t, f.checkJobAccess(t.Context()), OK)
	if err := os.Chmod(script, 0600); err != nil {
		t.Fatal(err)
	}
	checkFinding(t, f.checkJobAccess(t.Context()), Warning)
	if err := os.Chmod(script, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	checkFinding(t, f.checkJobAccess(t.Context()), Warning)
	if _, err := os.Stat(work); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("作業先を変更した")
	}
}

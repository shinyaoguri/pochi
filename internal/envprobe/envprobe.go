// Package envprobe は、ランナーがジョブを受け取る前に、ジョブと同じユーザー・HOME・PATH・TMPDIR で、
// ジョブが当てにする環境が使えるかを確かめる (docs/decisions/0044)。
//
// 確かめるのは、作業領域とキャッシュに書けること、Git の一時リポジトリを作って差分を取れること、
// 「標準で提供」と管理者が選んだ道具 (internal/runnerenv) が起動できること。どれも必須で、失敗も未確認も合格にしない。
//
// 呼んだプロセスのユーザーで動く。ランナーのユーザー (`_pochirunner`) として呼ぶのは呼ぶ側の役目
// (runner の AddLocal は `pochi runner-user add` の中で、setup は root から `pochi runner-user probe` を起こして)。
// root では呼ばない (ジョブの持ち物の作業領域を、root としてたどらないため)。
package envprobe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// Env は、確かめるジョブの環境。
type Env struct {
	// Environ は、子プロセスに渡す環境 (KEY=value)。LaunchDaemon のランナーに渡すもの (service.Layout.RunnerJob) をそのまま渡す。
	// HOME・PATH・TMPDIR はここから読む。
	Environ []string
	// Work はランナーの作業ディレクトリ (`<ランナーのディレクトリ>/_work`)。
	Work string
}

func (e Env) get(key string) string {
	for _, kv := range e.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// Runner は子プロセスを動かす境界。dir で、env だけを環境にして argv を実行し、標準出力と標準エラーを合わせたものと終了コードを返す。
// err は起動できなかったときだけ。
type Runner interface {
	Run(ctx context.Context, dir string, env, argv []string) (out string, code int, err error)
}

// State は 1 項目の結果。
type State int

const (
	// OK は確かめられた。
	OK State = iota
	// Failed は使えないことが分かった。
	Failed
	// Unknown は確かめられなかった (止められた・調べられない)。合格にしない。
	Unknown
)

// Check は 1 項目の結果。
type Check struct {
	Name   string
	State  State
	Detail string
}

// Result は確かめた結果。
type Result []Check

// OK は、全部が確かめられたか。
func (r Result) OK() bool {
	for _, c := range r {
		if c.State != OK {
			return false
		}
	}
	return len(r) > 0
}

// Err は、失敗・未確認があれば、それを並べた誤りを返す。
func (r Result) Err() error {
	if r.OK() {
		return nil
	}
	var bad []string
	for _, c := range r {
		if c.State != OK {
			bad = append(bad, c.Name+": "+c.Detail)
		}
	}
	if len(bad) == 0 {
		return errors.New("確かめた項目が無い")
	}
	return errors.New(strings.Join(bad, "、"))
}

// String は、項目ごとに 1 行ずつの表示。
func (r Result) String() string {
	var b strings.Builder
	for _, c := range r {
		mark := "✓"
		switch c.State {
		case Failed:
			mark = "×"
		case Unknown:
			mark = "?"
		}
		fmt.Fprintf(&b, "  %s %s: %s\n", mark, c.Name, c.Detail)
	}
	return b.String()
}

// launchTimeout は、道具 1 つの起動を待つ長さ (Chrome や xcodebuild は初回に時間がかかる)。
const launchTimeout = 60 * time.Second

// MinGit は、actions/checkout が git を使う下限の版 (これより古いと REST API で取り、`.git` ができない)。
var MinGit = [2]int{2, 18}

// Probe は env のジョブの環境を確かめる。items は起動を確かめる項目 (runnerenv.Targets)。
func Probe(ctx context.Context, env Env, items []runnerenv.Item, r Runner) Result {
	var res Result
	home, tmp := env.get("HOME"), env.get("TMPDIR")
	for _, w := range []struct{ name, dir string }{
		{"HOME に書ける", home},
		{"キャッシュ (HOME/Library/Caches) に書ける", filepath.Join(home, "Library", "Caches")},
		{"TMPDIR に書ける", tmp},
		{"作業ディレクトリ (_work) に書ける", env.Work},
		{"道具のキャッシュ (_work/_tool) に書ける", filepath.Join(env.Work, "_tool")},
	} {
		res = append(res, writable(w.name, w.dir))
	}
	res = append(res, gitWorks(ctx, env, tmp, r))
	path := env.get("PATH")
	for _, it := range items {
		for _, c := range it.Commands {
			res = append(res, launch(ctx, env, home, path, it, c, r))
		}
	}
	return res
}

// writable は dir (無ければ作る) にファイルを作って消せるかを確かめる。dir が空や相対パスなら確かめない。
func writable(name, dir string) Check {
	if !filepath.IsAbs(dir) {
		return Check{Name: name, State: Unknown, Detail: fmt.Sprintf("場所 %q が絶対パスでない", dir)}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("%s を作れない: %v", dir, err)}
	}
	f, err := os.CreateTemp(dir, ".pochi-probe-*")
	if err != nil {
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("%s に書けない: %v", dir, err)}
	}
	p := f.Name()
	_, err = f.WriteString("pochi\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if rerr := os.Remove(p); err == nil {
		err = rerr
	}
	if err != nil {
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("%s に書けない: %v", dir, err)}
	}
	return Check{Name: name, State: OK, Detail: dir}
}

var gitVersionRE = regexp.MustCompile(`^git version (\d+)\.(\d+)`)

// gitWorks は、TMPDIR に一時リポジトリを作り、ファイルを足して書き換え、`git diff` が差分を返すかを確かめる。
// コミットはしない (ジョブの HOME に user.name が無くても確かめられるように)。
func gitWorks(ctx context.Context, env Env, tmp string, r Runner) Check {
	const name = "Git で一時リポジトリを作って差分を取れる"
	ctx, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()
	git := func(dir string, args ...string) (string, int, error) {
		return r.Run(ctx, dir, env.Environ, append([]string{"git"}, args...))
	}
	out, code, err := git(tmp, "--version")
	if res, ok := failedRun(name, "git --version", out, code, err, ctx); !ok {
		return res
	}
	m := gitVersionRE.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("git --version が想定と違う: %q", firstLine(out))}
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < MinGit[0] || (major == MinGit[0] && minor < MinGit[1]) {
		return Check{Name: name, State: Failed,
			Detail: fmt.Sprintf("git が古い (%s。actions/checkout は %d.%d 以上でないと .git を作らない)", firstLine(out), MinGit[0], MinGit[1])}
	}

	if !filepath.IsAbs(tmp) {
		return Check{Name: name, State: Unknown, Detail: fmt.Sprintf("TMPDIR %q が絶対パスでない", tmp)}
	}
	dir, err := os.MkdirTemp(tmp, "pochi-probe-git-")
	if err != nil {
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("一時ディレクトリを作れない: %v", err)}
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "probe.txt")
	if err := os.WriteFile(file, []byte("before\n"), 0o600); err != nil {
		return Check{Name: name, State: Failed, Detail: err.Error()}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "probe.txt"}} {
		out, code, err := git(dir, args...)
		if res, ok := failedRun(name, "git "+strings.Join(args, " "), out, code, err, ctx); !ok {
			return res
		}
	}
	if err := os.WriteFile(file, []byte("after\n"), 0o600); err != nil {
		return Check{Name: name, State: Failed, Detail: err.Error()}
	}
	out, code, err = git(dir, "diff", "--no-color", "--exit-code")
	switch {
	case err != nil || ctx.Err() != nil:
		res, _ := failedRun(name, "git diff", out, code, err, ctx)
		return res
	case code != 1 || !strings.Contains(out, "-before") || !strings.Contains(out, "+after"):
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("git diff が差分を返さない (終了コード %d: %q)", code, firstLine(out))}
	}
	return Check{Name: name, State: OK, Detail: fmt.Sprintf("git %d.%d で init・add・diff ができた", major, minor)}
}

// launch は、項目 it の実行ファイル command を、ジョブの PATH から探し、版を出す引数で起こす。
func launch(ctx context.Context, env Env, home, path string, it runnerenv.Item, command string, r Runner) Check {
	name := fmt.Sprintf("%s を起動できる (%s)", it.Name, filepath.Base(command))
	p, ok := runnerenv.Find(command, path, os.Stat)
	if !ok {
		where := "ジョブの PATH (" + path + ") に"
		if filepath.IsAbs(command) {
			where = command + " が"
		}
		return Check{Name: name, State: Failed, Detail: where + "無い"}
	}
	args, ok := VersionArgs[command]
	if !ok {
		return Check{Name: name, State: Unknown, Detail: "版を出す引数を知らない"}
	}
	ctx, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()
	shown := filepath.Base(command) + " " + strings.Join(args, " ")
	out, code, err := r.Run(ctx, home, env.Environ, append([]string{p}, args...))
	if res, ok := failedRun(name, shown, out, code, err, ctx); !ok {
		return res
	}
	return Check{Name: name, State: OK, Detail: firstLine(out)}
}

// VersionArgs は、起動を確かめるときに渡す、版を出す引数 (runnerenv の Commands ごと)。
// 「標準で提供」と選べる項目の Commands は、どれもここに無ければならない (テストが確かめる)。
var VersionArgs = map[string][]string{
	"git":        {"--version"},
	"clang":      {"--version"},
	"make":       {"--version"},
	"brew":       {"--version"},
	"gh":         {"--version"},
	"git-lfs":    {"--version"},
	"gtar":       {"--version"},
	"jq":         {"--version"},
	"xcodebuild": {"-version"},
	"xcrun":      {"--version"},
	"ffmpeg":     {"-version"},
	"ffprobe":    {"-version"},
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome": {"--version"},
	"/Library/TeX/texbin/latexmk":                                  {"-v"},
	"/Library/TeX/texbin/lualatex":                                 {"--version"},
}

// failedRun は、コマンドの結果が成功でなければ、その Check と false を返す。
func failedRun(name, shown, out string, code int, err error, ctx context.Context) (Check, bool) {
	switch {
	case ctx.Err() != nil:
		return Check{Name: name, State: Unknown, Detail: fmt.Sprintf("%s を待ちきれなかった (%v)", shown, ctx.Err())}, false
	case err != nil:
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("%s を起動できない: %v", shown, err)}, false
	case code != 0:
		return Check{Name: name, State: Failed, Detail: fmt.Sprintf("%s が終了コード %d で終わった: %s", shown, code, firstLine(out))}, false
	}
	return Check{}, true
}

// firstLine は s の最初の空でない行 (長ければ切る)。
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 200 {
				line = line[:200] + "…"
			}
			return line
		}
	}
	return ""
}

// ExecRunner は、実機の Runner。標準入力はつながない。
type ExecRunner struct{}

// Run は argv を実行する。
func (ExecRunner) Run(ctx context.Context, dir string, env, argv []string) (string, int, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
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

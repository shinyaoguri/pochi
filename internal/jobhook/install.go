package jobhook

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// hookBody は hook スクリプトの本体。バイナリに埋め込み、Install が先頭に設定を足して書き出す。
//
//go:embed hook.sh
var hookBody string

const (
	// EnvJobStarted と EnvJobCompleted は、actions/runner が hook スクリプトのパスを読む環境変数。
	EnvJobStarted   = "ACTIONS_RUNNER_HOOK_JOB_STARTED"
	EnvJobCompleted = "ACTIONS_RUNNER_HOOK_JOB_COMPLETED"

	// ランナーは拡張子でシェルを選ぶので、.sh で終える。
	startedScript   = "job-started.sh"
	completedScript = "job-completed.sh"
)

// Scripts は配置した hook スクリプトの絶対パス。
type Scripts struct {
	Started   string
	Completed string
}

// Env は、ランナーの環境に設定する内容を KEY=VALUE の形で返す。
func (s Scripts) Env() []string {
	return []string{
		EnvJobStarted + "=" + s.Started,
		EnvJobCompleted + "=" + s.Completed,
	}
}

// ScriptPaths は、Install が dir に置く hook スクリプトのパスを返す。書き出しはしない。
// スクリプトを書けないユーザー (ジョブのユーザー) が、ランナーの .env に書くパスを知るのに使う。
func ScriptPaths(dir string) Scripts {
	return Scripts{
		Started:   filepath.Join(dir, startedScript),
		Completed: filepath.Join(dir, completedScript),
	}
}

// Install は dir に hook スクリプト (開始用と終了用) を書き出し、そのパスを返す。
// スクリプトは受け口のディレクトリ inbox (EnsureInbox・NewReader に渡すのと同じもの) の中の、
// ランナーのインスタンスごとのファイルへ追記する。同じ引数で何度呼んでも同じ結果になる。
//
// cleaner が空でなければ、追記のあとで `<cleaner> job-clean started|completed` を呼び、ジョブの作業領域を片付ける
// (docs/decisions/0040)。開始用のスクリプトは、片付けられなければ 0 以外で終わり、そのジョブのステップを始めさせない。
//
// dir は無ければ作る。ランナーのディレクトリの中には置かない (actions/runner の文書が避けるよう求めている)。
// 複数のランナーインスタンスで同じスクリプトを共有してよい (書き先と片付ける領域は RUNNER_NAME で分かれる)。
func Install(dir, inbox, cleaner string) (Scripts, error) {
	if err := checkPath(dir); err != nil {
		return Scripts{}, fmt.Errorf("jobhook: スクリプトの置き場: %w", err)
	}
	if err := checkPath(inbox); err != nil {
		return Scripts{}, fmt.Errorf("jobhook: 受け口: %w", err)
	}
	if cleaner != "" {
		if err := checkPath(cleaner); err != nil {
			return Scripts{}, fmt.Errorf("jobhook: 片付けに呼ぶ pochi: %w", err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Scripts{}, fmt.Errorf("jobhook: スクリプトの置き場を作れない: %w", err)
	}
	scripts := ScriptPaths(dir)
	for _, s := range []struct {
		path string
		kind Kind
	}{{scripts.Started, Started}, {scripts.Completed, Completed}} {
		if err := writeFileAtomic(s.path, []byte(render(s.kind, inbox, cleaner)), 0o755); err != nil {
			return Scripts{}, fmt.Errorf("jobhook: スクリプトを書けない: %w", err)
		}
	}
	return scripts, nil
}

// render は、種別と受け口と片付けに呼ぶ pochi を先頭で代入してから本体を続けたスクリプトを返す。
// ジョブの環境に同じ名前の変数があっても、スクリプトの中の代入が勝つ。
func render(kind Kind, inbox, cleaner string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("# pochi が生成したファイル。手で直しても、次の配置で上書きされる\n")
	b.WriteString("POCHI_JOBHOOK_KIND=" + shellQuote(string(kind)) + "\n")
	b.WriteString("POCHI_JOBHOOK_INBOX=" + shellQuote(inbox) + "\n")
	b.WriteString("POCHI_JOBHOOK_CLEANER=" + shellQuote(cleaner) + "\n")
	b.WriteString(hookBody)
	return b.String()
}

// shellQuote は s を sh の単一引用符で囲む。中の単一引用符は、いったん閉じてエスケープし、開き直す。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// WriteEnv は、ランナーの .env (envFile) に hook の環境変数を設定する。
// ほかの行はそのまま残し、hook の変数がすでにあれば置き換える。ファイルが無ければ作る。
//
// actions/runner は .env を起動時にしか読まないので、内容が変わったらランナーを再起動する。
// 変わったかどうかは changed で返す。
func WriteEnv(envFile string, s Scripts) (changed bool, err error) {
	for _, p := range []string{s.Started, s.Completed} {
		if err := checkPath(p); err != nil {
			return false, fmt.Errorf("jobhook: hook スクリプト: %w", err)
		}
	}
	mode := fs.FileMode(0o644)
	old, err := os.ReadFile(envFile)
	switch {
	case err == nil:
		if st, err := os.Stat(envFile); err == nil {
			mode = st.Mode().Perm()
		}
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("jobhook: .env を読めない: %w", err)
	}
	updated := mergeEnv(string(old), s)
	if updated == string(old) {
		return false, nil
	}
	if err := writeFileAtomic(envFile, []byte(updated), mode); err != nil {
		return false, fmt.Errorf("jobhook: .env を書けない: %w", err)
	}
	return true, nil
}

// mergeEnv は .env の内容 old から hook の変数の行を除き、s の内容を末尾に足したものを返す。
func mergeEnv(old string, s Scripts) string {
	var lines []string
	for _, line := range strings.Split(old, "\n") {
		key, _, _ := strings.Cut(line, "=")
		if key = strings.TrimSpace(key); key == EnvJobStarted || key == EnvJobCompleted {
			continue
		}
		lines = append(lines, strings.TrimSuffix(line, "\r"))
	}
	// 末尾の空行を落としてから足す。何度反映しても空行が増えない
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	lines = append(lines, s.Env()...)
	return strings.Join(lines, "\n") + "\n"
}

// checkPath は、スクリプトと .env に書いてよいパスかを確かめる。
// .env は 1 行に 1 つの KEY=VALUE で引用の仕組みが無いので、改行を含むパスは書けない。
func checkPath(p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("絶対パスでない: %q", p)
	}
	if strings.ContainsAny(p, "\n\r\x00") {
		return fmt.Errorf("改行などを含むパスは使えない: %q", p)
	}
	return nil
}

// writeFileAtomic は、同じディレクトリの一時ファイルに書いてから名前を付け替える。
// ランナーが読んでいる最中でも、書きかけのファイルを見せない。
func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

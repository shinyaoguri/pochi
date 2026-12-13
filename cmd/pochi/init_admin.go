package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"strings"
	"time"
)

// errNoAdminAuth は、init が管理者本人の GitHub の認証を使えないこと。init は、設定リポジトリの作り方を表示して待つ流れに戻る
// (docs/decisions/0038)。
var errNoAdminAuth = errors.New("管理者の GitHub の認証を使えない")

// ghCandidates は gh を探す場所。sudo は PATH を安全なものに置き換えるので、PATH では探さない。
var ghCandidates = []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"}

// adminTokenTimeout は gh auth token を待つ長さ。
const adminTokenTimeout = 10 * time.Second

// maxAdminTokenLength は受け入れるトークンの長さの上限。GitHub のトークンはどの種類もこれより短い。
const maxAdminTokenLength = 512

// adminTokenSource は、sudo した管理者 (SUDO_USER) として `gh auth token` を実行し、その GitHub の認証を返す。
// gh は管理者の uid で動かし、root では動かさない (管理者が書き換えられる場所にあるため)。外との境界はテストで差し替える。
type adminTokenSource struct {
	getenv func(string) string
	lookup func(string) (*user.User, error)
	// executable は path が実行できる通常のファイルかを返す。
	executable func(path string) bool
	// run は gh を u として実行し、標準出力を返す。標準エラーは捨てる (トークンを含みうる出力を表示しない)。
	run func(ctx context.Context, u *user.User, argv []string) ([]byte, error)
}

func newAdminTokenSource() adminTokenSource {
	return adminTokenSource{
		getenv: os.Getenv,
		lookup: user.Lookup,
		executable: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
		},
		run: runAsAdmin,
	}
}

// token は管理者のトークンを返す。使えなければ errNoAdminAuth を包んだ誤り (理由つき) を返す。
// 誤りの文面には、gh の出力を載せない。
func (s adminTokenSource) token(ctx context.Context) (string, error) {
	name := s.getenv("SUDO_USER")
	if name == "" || name == "root" {
		return "", fmt.Errorf("%w: sudo で実行した管理者が分からない (SUDO_USER が無い)", errNoAdminAuth)
	}
	u, err := s.lookup(name)
	if err != nil {
		return "", fmt.Errorf("%w: 管理者 %s が見つからない", errNoAdminAuth, name)
	}
	if u.Uid == "0" {
		return "", fmt.Errorf("%w: 管理者 %s が root になっている", errNoAdminAuth, name)
	}
	gh := ""
	for _, path := range ghCandidates {
		if s.executable(path) {
			gh = path
			break
		}
	}
	if gh == "" {
		return "", fmt.Errorf("%w: gh が見つからない (%s を探した)", errNoAdminAuth, strings.Join(ghCandidates, "・"))
	}
	ctx, cancel := context.WithTimeout(ctx, adminTokenTimeout)
	defer cancel()
	out, err := s.run(ctx, u, []string{gh, "auth", "token", "--hostname", "github.com"})
	if err != nil {
		return "", fmt.Errorf("%w: %s として gh auth token が失敗した (gh auth login でログインしているかを確かめてください)", errNoAdminAuth, name)
	}
	token := strings.TrimSpace(string(out))
	if !plausibleToken(token) {
		return "", fmt.Errorf("%w: gh auth token の出力がトークンの形でない", errNoAdminAuth)
	}
	return token, nil
}

// plausibleToken は、s が 1 つのトークンに見えるか (空でなく、空白・制御文字・非 ASCII を含まない) を返す。
func plausibleToken(s string) bool {
	if s == "" || len(s) > maxAdminTokenLength {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

package envsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

const (
	// HomebrewPkgURL は Homebrew の公式の pkg (Homebrew/brew の GitHub Releases の最新)。
	HomebrewPkgURL = "https://github.com/Homebrew/brew/releases/latest/download/Homebrew.pkg"
	// HomebrewTeamID は、Homebrew の pkg に署名している Apple Developer のチーム ID。
	// 2026-12 に、公式の pkg (7.0.21) を `pkgutil --check-signature` で確かめた値。署名者が変わったら、ここを確かめ直して直す
	// (変わったときは入れずに止まり、管理者が入れる。docs/decisions/0044)。
	HomebrewTeamID = "927JGANW46"
	// HomebrewPkgUserPlist は、Homebrew の pkg が導入先のユーザーを読むファイル (Homebrew の MDM 向けの仕組み)。
	// root の所有・0600・名前 1 つのときだけ読まれ、無ければ GUI でログインしているユーザーになる。
	HomebrewPkgUserPlist = "/var/tmp/.homebrew_pkg_user.plist"
)

// userNameRE は、plist に書いてよいユーザー名 (macOS のアカウント名の範囲。XML の特別な文字を含まない)。
var userNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

// installHomebrew は、Homebrew の公式の pkg を取り、署名を確かめてから、admin を持ち主にして入れる。
func (s *Setup) installHomebrew(ctx context.Context, admin Admin) error {
	if !userNameRE.MatchString(admin.Name) {
		return fmt.Errorf("管理者の名前 %q を Homebrew の導入先に書けない", admin.Name)
	}
	dir, err := s.Machine.TempDir()
	if err != nil {
		return fmt.Errorf("一時ディレクトリを作れない: %w", err)
	}
	defer s.Machine.RemoveAll(dir)
	pkg := filepath.Join(dir, "Homebrew.pkg")
	fmt.Fprintf(s.Out, "Homebrew の pkg を取ります (%s)\n", HomebrewPkgURL)
	if err := s.Machine.Download(ctx, HomebrewPkgURL, pkg); err != nil {
		return &Incomplete{Reason: fmt.Sprintf("Homebrew の pkg を取れません: %v", err),
			Next: []string{"ネットワークを確かめてから、同じコマンドをやり直す"}}
	}
	out, code, err := s.Machine.Run(ctx, []string{"/usr/sbin/pkgutil", "--check-signature", pkg})
	if err == nil {
		err = checkHomebrewSignature(out, code)
	}
	if err != nil {
		return &Incomplete{
			Reason: fmt.Sprintf("取った Homebrew の pkg の署名が想定と違うので、入れません: %v", err),
			Next: []string{
				"https://brew.sh の手順で、管理者が Homebrew を入れる (入っていれば pochi はそれを使う)",
				"そのあとで、同じコマンドをやり直す",
			},
		}
	}

	// 導入先のユーザーを管理者に決める。既にある (MDM などが置いた) ときは触らない。Homebrew がそれを読み、持ち主は後で確かめる
	plist := pkgUserPlist(admin.Name)
	switch err := s.Machine.CreateExclusive(HomebrewPkgUserPlist, plist); {
	case err == nil:
		defer s.Machine.RemoveAll(HomebrewPkgUserPlist)
	case errors.Is(err, fs.ErrExist):
		fmt.Fprintf(s.Out, "%s が既にあるので、そのまま使います (書き換えません)\n", HomebrewPkgUserPlist)
	default:
		return fmt.Errorf("Homebrew の導入先を %s に書けない: %w", HomebrewPkgUserPlist, err)
	}
	fmt.Fprintf(s.Out, "Homebrew を入れます (持ち主は %s)\n", admin.Name)
	out, code, err = s.Machine.Run(ctx, []string{"/usr/sbin/installer", "-pkg", pkg, "-target", "/"})
	if out != "" {
		fmt.Fprintln(s.Out, strings.TrimRight(out, "\n"))
	}
	if err == nil && code != 0 {
		err = fmt.Errorf("installer が終了コード %d で終わった", code)
	}
	if err != nil {
		return &Incomplete{Reason: fmt.Sprintf("Homebrew を入れられませんでした: %v", err),
			Next: []string{"上の表示を確かめてから、同じコマンドをやり直す"}}
	}
	return nil
}

// checkHomebrewSignature は、`pkgutil --check-signature` の出力が、Apple の Developer ID で署名され、公証され、
// 最初の証明書が Homebrew のチームの Developer ID Installer であることを確かめる。
func checkHomebrewSignature(out string, code int) error {
	if code != 0 {
		return fmt.Errorf("pkgutil --check-signature が終了コード %d で終わった", code)
	}
	var signed, notarized, team bool
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "Status: signed by a developer certificate issued by Apple for distribution":
			signed = true
		case line == "Notarization: trusted by the Apple notary service":
			notarized = true
		case strings.HasPrefix(line, "1. "):
			// 証明書の鎖の最初 (署名した証明書)
			team = strings.HasPrefix(line, "1. Developer ID Installer: ") && strings.HasSuffix(line, "("+HomebrewTeamID+")")
		}
	}
	switch {
	case !signed:
		return errors.New("Apple の Developer ID で署名されていない")
	case !notarized:
		return errors.New("Apple の公証を受けていない")
	case !team:
		return fmt.Errorf("署名したのが Homebrew のチーム (%s) の Developer ID Installer でない", HomebrewTeamID)
	}
	return nil
}

// pkgUserPlist は、Homebrew の pkg に導入先のユーザーを伝える plist。name は userNameRE に合うもの。
func pkgUserPlist(name string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>HOMEBREW_PKG_USER</key>
	<string>` + name + `</string>
</dict>
</plist>
`)
}

// brewEnv は brew を動かすときに足す環境。Homebrew 自身と、入っている formula を上げない (既にある版を断りなく変えない)。
var brewEnv = []string{
	"HOMEBREW_NO_AUTO_UPDATE=1",
	"HOMEBREW_NO_INSTALL_UPGRADE=1",
	"HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1",
	"HOMEBREW_NO_ENV_HINTS=1",
	"NONINTERACTIVE=1",
}

// brewInstall は、Homebrew の持ち主 (= admin) として `brew install` する。持ち主が admin でなければ、他人のアカウントでは動かさない。
func (s *Setup) brewInstall(ctx context.Context, it runnerenv.Item, inv Inventory, admin Admin) error {
	argv := []string{inv.Brew, "install"}
	if it.Provision.Kind == runnerenv.ProvisionBrewCask {
		argv = append(argv, "--cask")
	}
	argv = append(argv, it.Provision.Package)
	shown := "brew " + strings.Join(argv[1:], " ")
	switch {
	case inv.Brew == "":
		return &Incomplete{Reason: fmt.Sprintf("%s を入れるのに Homebrew が要りますが、見つかりません", it.Name),
			Next: []string{"同じコマンドをやり直す (Homebrew から入れる)"}}
	case inv.BrewOwner != admin.Name:
		owner := inv.BrewOwner
		if owner == "" {
			owner = "分からない"
		}
		return &Incomplete{
			Reason: fmt.Sprintf("%s を入れるには Homebrew の持ち主として brew を動かしますが、%s の持ち主 (%s) が %s ではありません", it.Name, inv.Brew, owner, admin.Name),
			Next: []string{
				fmt.Sprintf("Homebrew の持ち主 (%s) が、自分のアカウントで %s を実行する", owner, shown),
				"または、Homebrew の持ち主のアカウントで " + s.resume() + " をやり直す",
			},
		}
	}
	fmt.Fprintf(s.Out, "%s を入れます (%s として %s)\n", it.Name, admin.Name, shown)
	if err := s.Machine.RunAs(ctx, admin, argv, adminEnv(admin, brewEnv), s.Out); err != nil {
		return &Incomplete{Reason: fmt.Sprintf("%s を入れられませんでした (%s: %v)", it.Name, shown, err),
			Next: []string{"上の brew の表示を確かめてから、同じコマンドをやり直す"}}
	}
	return nil
}

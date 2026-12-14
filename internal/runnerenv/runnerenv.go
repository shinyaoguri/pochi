// Package runnerenv は、pochi のランナーでジョブが当てにしてよい道具と、そうでないものの定義を持つ
// (docs/decisions/0041・docs/design/runner-environment.md)。
//
// セットアップ (揃える・ジョブのユーザーで確かめる。#132)・診断 (ワークフローが求めるものと照らす。internal/workflowcheck)・ガイドが、
// 同じ一覧を見るために置く。値と、実行ファイルを stat だけで探す Find・Locate を持つ (何も実行しない)。表 (design doc) との一致はテストが確かめる。
package runnerenv

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// ID は項目の安定した名前。表示名を変えても変えない (診断の結果や設定から指すため)。
type ID string

// Class は、その項目を誰が用意するか。
type Class string

const (
	// Standard は pochi が揃える前提にするもの。ジョブはあるものとして使ってよい。
	Standard Class = "standard"
	// AdminChoice は用途で要否が分かれるもので、管理者が Mac に入れる。ジョブは入っているかを確かめてから使う。
	AdminChoice Class = "admin-choice"
	// Workflow はジョブごとに版を指定して、ワークフローが入れるもの。sudo 無しで入る。
	Workflow Class = "workflow"
	// Unsupported は pochi のランナーでは動かないもの。
	Unsupported Class = "unsupported"
)

// Label は分類の表示名 (design doc の表の書き方)。
func (c Class) Label() string {
	switch c {
	case Standard:
		return "標準で提供"
	case AdminChoice:
		return "管理者が選択"
	case Workflow:
		return "ワークフローで準備"
	case Unsupported:
		return "非対応"
	}
	return ""
}

// Item は 1 項目。
type Item struct {
	ID    ID
	Name  string
	Class Class
	// Commands は、その項目が置く実行ファイル。ジョブの PATH (`/opt/homebrew/bin` など) にあるものは名前で、
	// PATH に入らないもの (アプリの中・TeX) は絶対パスで書く。起動の確認とワークフローからの検出に使う。
	Commands []string
	// Actions は、その項目を入れる (か、それに頼る) アクション (`uses:` の owner/name)。
	Actions []string
	// Provision は、`pochi setup` がその項目をどう揃えるか (docs/decisions/0044)。「標準で提供」と「管理者が選択」だけが持つ。
	Provision Provision
}

// ProvisionKind は、揃える手段の種類。
type ProvisionKind string

const (
	// ProvisionCLT は Command Line Tools。Apple のインストール画面 (`xcode-select --install`) を出して、入るのを待つ。
	ProvisionCLT ProvisionKind = "clt"
	// ProvisionHomebrewPkg は Homebrew 自身。公式の署名付き pkg を確かめてから入れる。
	ProvisionHomebrewPkg ProvisionKind = "homebrew-pkg"
	// ProvisionBrew は Homebrew の formula。Homebrew の持ち主として `brew install <Package>` する。
	ProvisionBrew ProvisionKind = "brew"
	// ProvisionBrewCask は Homebrew の cask。Homebrew の持ち主として `brew install --cask <Package>` する。
	ProvisionBrewCask ProvisionKind = "brew-cask"
	// ProvisionManual は pochi が入れないもの (大きい・ライセンスの同意や管理者の権限が要る)。入れ方を示し、入るまで完了にしない。
	ProvisionManual ProvisionKind = "manual"
)

// Provision は、項目を揃える手段。
type Provision struct {
	Kind ProvisionKind
	// Package は Homebrew の formula か cask の名前 (ProvisionBrew・ProvisionBrewCask のときだけ)。
	// 名前はこの表にだけ書き、設定やワークフローからは受け取らない。
	Package string
}

// Selectable は、管理者が `pochi setup --tools` で選べる項目か (「管理者が選択」のうち、揃え方と確かめる実行ファイルがあるもの)。
func (it Item) Selectable() bool {
	return it.Class == AdminChoice && it.Provision.Kind != "" && len(it.Commands) > 0
}

// Lookup は id の項目を返す。
func Lookup(id ID) (Item, bool) {
	for _, it := range Items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// Targets は、setup が揃え、ジョブのユーザーで確かめる項目を返す: 「標準で提供」と、tools で選んだもの (Items の順)。
// tools に選べない ID があれば誤り。
func Targets(tools []ID) ([]Item, error) {
	for _, id := range tools {
		it, ok := Lookup(id)
		if !ok {
			return nil, fmt.Errorf("道具 %q を知らない (選べるのは %s)", id, strings.Join(selectable(), "・"))
		}
		if !it.Selectable() {
			return nil, fmt.Errorf("道具 %q は選べない (選べるのは %s)", id, strings.Join(selectable(), "・"))
		}
	}
	var items []Item
	for _, it := range Items {
		if it.Class == Standard || slices.Contains(tools, it.ID) {
			items = append(items, it)
		}
	}
	return items, nil
}

func selectable() []string {
	var ids []string
	for _, it := range Items {
		if it.Selectable() {
			ids = append(ids, string(it.ID))
		}
	}
	return ids
}

// Find は、実行ファイル command を、PATH の書き方 (`:` 区切り) の path から探し、見つけた場所を返す。
// command が絶対パスならその場所だけを見る。stat はリンクをたどって調べる関数 (os.Stat) を渡す。
// 調べるのは、通常のファイルで、誰かが実行できる権限があることだけ。何も実行しない
// (`/usr/bin/git` のような、Command Line Tools が無いと導入を促すだけの代わりのものも、あるとみなす)。
func Find(command, path string, stat func(string) (fs.FileInfo, error)) (string, bool) {
	executable := func(p string) bool {
		info, err := stat(p)
		return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
	}
	if strings.HasPrefix(command, "/") {
		return command, executable(command)
	}
	if command == "" || strings.Contains(command, "/") {
		return "", false
	}
	for _, dir := range filepath.SplitList(path) {
		// 空の要素 (カレントディレクトリ) と相対パスは見ない。ジョブの作業ディレクトリに置かれたものを、入っているとみなさない
		if !strings.HasPrefix(dir, "/") {
			continue
		}
		if p := filepath.Join(dir, command); executable(p) {
			return p, true
		}
	}
	return "", false
}

// Presence は、ある Mac で、1 項目の実行ファイルを探した結果 (#170)。ゼロ値は PresenceUnknown
// (結果を入れ忘れても「ある」にも「無い」にもならない)。
type Presence int

const (
	// PresenceUnknown は、調べられなかった (権限が無いなど)。
	PresenceUnknown Presence = iota
	// Present は、Commands がすべて見つかった。
	Present
	// Absent は、見つからないものがあり、調べられなかった場所は無い。
	Absent
)

// Location は Locate の結果。
type Location struct {
	Status Presence
	// Found は見つけた実行ファイルのパス、Missing は見つからなかった Commands (Commands の順)。
	Found, Missing []string
	// Errs は、見つからなかった Commands を探す途中で、調べられなかった場所 (無い、以外の誤り)。
	Errs []error
}

// Locate は、項目の Commands を 1 つずつ Find で探す。何も実行しない。
// 見つからない Commands のうち、探す途中で「無い」以外の誤り (権限が無いなど) に当たったものがあれば、
// 「無い」と言い切らず PresenceUnknown にする。Commands の無い項目も PresenceUnknown。
func Locate(it Item, path string, stat func(string) (fs.FileInfo, error)) Location {
	var loc Location
	unknown := false
	for _, c := range it.Commands {
		var errs []error
		p, ok := Find(c, path, func(name string) (fs.FileInfo, error) {
			info, err := stat(name)
			if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				errs = append(errs, err)
			}
			return info, err
		})
		switch {
		case ok:
			loc.Found = append(loc.Found, p)
		default:
			loc.Missing = append(loc.Missing, c)
			loc.Errs = append(loc.Errs, errs...)
			unknown = unknown || len(errs) > 0
		}
	}
	switch {
	case len(it.Commands) == 0 || unknown:
		loc.Status = PresenceUnknown
	case len(loc.Missing) == 0:
		loc.Status = Present
	default:
		loc.Status = Absent
	}
	return loc
}

// Items は定義の一覧。順は design doc の表と同じ。
var Items = []Item{
	// 揃える順は、この並びの順 (Command Line Tools → Homebrew → Homebrew で入れるもの)
	{ID: "command-line-tools", Name: "Xcode Command Line Tools (git・clang・make・python3)", Class: Standard,
		Commands: []string{"git", "clang", "make"}, Provision: Provision{Kind: ProvisionCLT}},
	{ID: "homebrew", Name: "Homebrew", Class: Standard, Commands: []string{"brew"}, Provision: Provision{Kind: ProvisionHomebrewPkg}},
	{ID: "gh", Name: "GitHub CLI", Class: Standard, Commands: []string{"gh"}, Provision: Provision{Kind: ProvisionBrew, Package: "gh"}},
	{ID: "git-lfs", Name: "Git LFS", Class: Standard, Commands: []string{"git-lfs"},
		Provision: Provision{Kind: ProvisionBrew, Package: "git-lfs"}},
	{ID: "gnu-tar", Name: "GNU tar", Class: Standard, Commands: []string{"gtar"},
		Provision: Provision{Kind: ProvisionBrew, Package: "gnu-tar"}},
	{ID: "jq", Name: "jq", Class: Standard, Commands: []string{"jq"}, Provision: Provision{Kind: ProvisionBrew, Package: "jq"}},

	{ID: "xcode", Name: "Xcode", Class: AdminChoice, Commands: []string{"xcodebuild", "xcrun"},
		Provision: Provision{Kind: ProvisionManual}},
	{ID: "ffmpeg", Name: "FFmpeg", Class: AdminChoice, Commands: []string{"ffmpeg", "ffprobe"},
		Provision: Provision{Kind: ProvisionBrew, Package: "ffmpeg"}},
	{ID: "google-chrome", Name: "Google Chrome", Class: AdminChoice,
		Commands:  []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		Provision: Provision{Kind: ProvisionBrewCask, Package: "google-chrome"}},
	{ID: "tex", Name: "TeX (MacTeX・BasicTeX)", Class: AdminChoice,
		Commands:  []string{"/Library/TeX/texbin/latexmk", "/Library/TeX/texbin/lualatex"},
		Provision: Provision{Kind: ProvisionManual}},
	{ID: "other-sdks", Name: "そのほかの SDK・CLI (Java・.NET・Ruby・Rust・Android SDK・クラウドの CLI・CocoaPods・fastlane など)", Class: AdminChoice},

	{ID: "nodejs", Name: "Node.js", Class: Workflow, Commands: []string{"node", "npm", "npx"},
		Actions: []string{"actions/setup-node"}},
	{ID: "go", Name: "Go", Class: Workflow, Commands: []string{"go"}, Actions: []string{"actions/setup-go"}},
	{ID: "python", Name: "Python", Class: Workflow, Commands: []string{"uv", "uvx"},
		Actions: []string{"astral-sh/setup-uv"}},
	{ID: "playwright-browsers", Name: "Playwright のブラウザ", Class: Workflow},
	{ID: "project-deps", Name: "プロジェクト固有の依存", Class: Workflow},

	{ID: "containers", Name: "コンテナ (`container:`・`services:`・Docker)", Class: Unsupported, Commands: []string{"docker"}},
	{ID: "sudo", Name: "管理者権限 (`sudo`)", Class: Unsupported, Commands: []string{"sudo"}},
	{ID: "apt", Name: "apt-get", Class: Unsupported, Commands: []string{"apt-get", "apt"}},
	{ID: "brew-install-in-job", Name: "ジョブの中での `brew install`", Class: Unsupported},
	{ID: "setup-python", Name: "actions/setup-python", Class: Unsupported, Actions: []string{"actions/setup-python"}},
}

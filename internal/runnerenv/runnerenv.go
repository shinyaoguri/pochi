// Package runnerenv は、pochi のランナーでジョブが当てにしてよい道具と、そうでないものの定義を持つ
// (docs/decisions/0041・docs/design/runner-environment.md)。
//
// セットアップ (揃える・ジョブのユーザーで確かめる。#132)・診断 (ワークフローが求めるものと照らす。internal/workflowcheck)・ガイドが、
// 同じ一覧を見るために置く。マシンには触らず、値だけを持つ。表 (design doc) との一致はテストが確かめる。
package runnerenv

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
}

// Items は定義の一覧。順は design doc の表と同じ。
var Items = []Item{
	{ID: "command-line-tools", Name: "Xcode Command Line Tools (git・clang・make・python3)", Class: Standard,
		Commands: []string{"git", "clang", "make"}},
	{ID: "homebrew", Name: "Homebrew", Class: Standard, Commands: []string{"brew"}},
	{ID: "gh", Name: "GitHub CLI", Class: Standard, Commands: []string{"gh"}},
	{ID: "git-lfs", Name: "Git LFS", Class: Standard, Commands: []string{"git-lfs"}},
	{ID: "gnu-tar", Name: "GNU tar", Class: Standard, Commands: []string{"gtar"}},
	{ID: "jq", Name: "jq", Class: Standard, Commands: []string{"jq"}},

	{ID: "xcode", Name: "Xcode", Class: AdminChoice, Commands: []string{"xcodebuild", "xcrun"}},
	{ID: "ffmpeg", Name: "FFmpeg", Class: AdminChoice, Commands: []string{"ffmpeg", "ffprobe"}},
	{ID: "google-chrome", Name: "Google Chrome", Class: AdminChoice,
		Commands: []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}},
	{ID: "tex", Name: "TeX (MacTeX・BasicTeX)", Class: AdminChoice,
		Commands: []string{"/Library/TeX/texbin/latexmk", "/Library/TeX/texbin/lualatex"}},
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

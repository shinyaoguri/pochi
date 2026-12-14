package workflowcheck

import (
	"path"
	"strings"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// このファイルは、アクションとコマンドについての知識。分類の正本は runnerenv.Items (docs/decisions/0041) で、
// ここには Items に無い対応 (`gofmt` は Go、`java` はそのほかの SDK など) と、対処の文面だけを置く。

// itemByID は runnerenv の項目を ID で引く。
func itemByID(id runnerenv.ID) (runnerenv.Item, bool) {
	for _, it := range runnerenv.Items {
		if it.ID == id {
			return it, true
		}
	}
	return runnerenv.Item{}, false
}

// extraCommands は、runnerenv.Items の Commands に無いが、項目に当てるコマンド。
var extraCommands = map[string]runnerenv.ID{
	// Command Line Tools が置くもの
	"swift": "command-line-tools", "swiftc": "command-line-tools", "clang++": "command-line-tools",
	"cc": "command-line-tools", "c++": "command-line-tools", "gcc": "command-line-tools", "g++": "command-line-tools",
	"ld": "command-line-tools", "lldb": "command-line-tools", "lipo": "command-line-tools", "otool": "command-line-tools",
	"install_name_tool": "command-line-tools", "strip": "command-line-tools", "nm": "command-line-tools",
	"ar": "command-line-tools", "ranlib": "command-line-tools", "libtool": "command-line-tools", "m4": "command-line-tools",
	"gcov": "command-line-tools", "vtool": "command-line-tools", "codesign_allocate": "command-line-tools",
	// Node.js
	"corepack": "nodejs", "yarn": "nodejs", "pnpm": "nodejs",
	// Go
	"gofmt": "go",
	// Python (python3・pip3 は Command Line Tools にもあるので、checkCommand で別に扱う)
	"python": "python", "pip": "python", "python3": "python", "pip3": "python",
	// コンテナ
	"docker-compose": "containers", "podman": "containers", "buildah": "containers", "nerdctl": "containers",
	// apt
	"dpkg": "apt", "aptitude": "apt", "add-apt-repository": "apt",
	// そのほかの SDK・CLI
	"java": "other-sdks", "javac": "other-sdks", "jar": "other-sdks", "mvn": "other-sdks", "gradle": "other-sdks",
	"kotlin": "other-sdks", "kotlinc": "other-sdks", "dotnet": "other-sdks", "ruby": "other-sdks", "gem": "other-sdks",
	"bundle": "other-sdks", "bundler": "other-sdks", "rake": "other-sdks", "cargo": "other-sdks", "rustc": "other-sdks",
	"rustup": "other-sdks", "pod": "other-sdks", "fastlane": "other-sdks", "aws": "other-sdks", "gcloud": "other-sdks",
	"gsutil": "other-sdks", "az": "other-sdks", "kubectl": "other-sdks", "helm": "other-sdks", "terraform": "other-sdks",
	"pwsh": "other-sdks", "deno": "other-sdks", "bun": "other-sdks", "php": "other-sdks", "composer": "other-sdks",
	"flutter": "other-sdks", "dart": "other-sdks", "Rscript": "other-sdks", "julia": "other-sdks", "conda": "other-sdks",
	"poetry": "other-sdks", "pipx": "other-sdks", "sdkmanager": "other-sdks", "carthage": "other-sdks", "swiftlint": "other-sdks",
}

// linuxOnly は Linux にしか無いコマンド。標準環境の表に項目は無いが、非対応として扱う。
var linuxOnly = map[string]bool{
	"yum": true, "dnf": true, "apk": true, "zypper": true, "snap": true, "pacman": true, "systemctl": true,
	"update-alternatives": true, "ldconfig": true, "useradd": true, "xvfb-run": true,
}

// baseCommands は、素の macOS にある (か、シェルの組み込みの) コマンド。道具は要らないので結果に出さない。
var baseCommands = func() map[string]bool {
	m := map[string]bool{}
	for _, list := range []string{
		// シェルの組み込み
		": . [ [[ alias bg break builtin caller cd command compgen complete continue declare dirs disown echo enable eval exec exit export false fc fg getopts hash help history jobs kill let local logout popd printf pushd pwd read readonly return set shift shopt source suspend test times trap true type typeset ulimit umask unalias unset wait",
		// 素の macOS の /bin・/usr/bin・/usr/sbin にあるもの (Command Line Tools の代わりのものは除く)
		"awk base64 basename bash bc bzip2 bunzip2 cat chflags chgrp chmod chown cksum clear cmp column comm cp cpio crontab csh curl cut dash date dc dd defaults df diff diff3 dig dirname ditto du ed egrep env expand expr fgrep file find fmt fold fs_usage getconf getopt grep gunzip gzip hdiutil head host hostname iconv id install jot join kill killall ksh launchctl less ln locale logger login logname look ls lsof md5 mdfind mdls mkdir mkfifo mkfile mktemp more mv nc nl nohup nslookup od open openssl osascript paste patch pbcopy pbpaste perl pgrep ping pkgbuild pkgutil pkill plutil pmset pr printenv productbuild ps realpath renice rev rm rmdir rsync say scp screen scutil sdiff security sed seq sftp sh shasum shlock sips sleep sort split sqlite3 ssh ssh-add ssh-agent ssh-keygen ssh-keyscan stat stty su sum sw_vers sysctl tail tar tcsh tee textutil tic tidy time top touch tput tr tty uname uncompress uniq unexpand units unzip uptime users uuidgen vi view vim vm_stat wait4path wc what whereis which who whoami xargs xattr xxd yes zcat zip zipinfo zsh codesign spctl networksetup systemsetup softwareupdate afplay caffeinate log nettop iostat netstat ifconfig route arp tmutil diskutil",
	} {
		for _, c := range strings.Fields(list) {
			m[c] = true
		}
	}
	return m
}()

// commandItem は、コマンドの名前 (か絶対パス) から標準環境の項目を引く。
func commandItem(name string) (runnerenv.Item, bool) {
	for _, it := range runnerenv.Items {
		for _, c := range it.Commands {
			if c == name || (!strings.Contains(name, "/") && path.Base(c) == name) {
				return it, true
			}
		}
	}
	if id, ok := extraCommands[name]; ok {
		return itemByID(id)
	}
	return runnerenv.Item{}, false
}

// brewMutating は、Homebrew の持ち物を書き換えるサブコマンド。ジョブからは動かない。
var brewMutating = map[string]bool{
	"install": true, "reinstall": true, "upgrade": true, "update": true, "tap": true, "untap": true,
	"uninstall": true, "remove": true, "rm": true, "link": true, "unlink": true, "bundle": true, "pin": true,
	"unpin": true, "cleanup": true, "services": true, "autoremove": true,
}

// provider は、ジョブの後ろのステップで使えるコマンドを用意するアクション。
type provider struct {
	item runnerenv.ID
	cmds []string
	// withCmds は、with の入力が書かれているときだけ用意するコマンド (setup-uv の python-version)。
	withCmds map[string][]string
}

// providers は、コマンドを用意するアクション (owner/name を小文字で)。runnerenv の Workflow の Actions と、少数の追加。
var providers = map[string]provider{
	"actions/setup-node": {item: "nodejs", cmds: []string{"node", "npm", "npx", "corepack"}},
	"actions/setup-go":   {item: "go", cmds: []string{"go", "gofmt"}},
	"astral-sh/setup-uv": {item: "python", cmds: []string{"uv", "uvx"},
		withCmds: map[string][]string{"python-version": {"python", "python3"}}},
	"actions/setup-java":   {item: "other-sdks", cmds: []string{"java", "javac", "jar"}},
	"actions/setup-dotnet": {item: "other-sdks", cmds: []string{"dotnet"}},
	"pnpm/action-setup":    {item: "nodejs", cmds: []string{"pnpm"}},
	// actions/setup-python 自体は非対応だが、後ろの python を二重に数えないよう用意したことにする。
	"actions/setup-python": {item: "setup-python", cmds: []string{"python", "python3", "pip", "pip3"}},
}

// actionNeeds は、使うと道具が要るアクションと、要る項目。
var actionNeeds = map[string]runnerenv.ID{
	"actions/checkout":              "command-line-tools",
	"actions/upload-pages-artifact": "gnu-tar",
}

// actionNeedsNode は、ジョブの PATH の Node.js を使うアクション (actions/setup-node を前に置く)。
var actionNeedsNode = map[string]bool{
	"cloudflare/wrangler-action": true,
}

// benignActions は、道具の要らない (ランナーが同梱する Node.js で動き、外のコマンドを呼ばない) アクション。
var benignActions = map[string]bool{
	"actions/cache": true, "actions/cache/restore": true, "actions/cache/save": true,
	"actions/upload-artifact": true, "actions/download-artifact": true, "actions/github-script": true,
	"actions/configure-pages": true, "actions/deploy-pages": true, "actions/labeler": true, "actions/stale": true,
	"actions/create-github-app-token": true, "actions/dependency-review-action": true, "actions/first-interaction": true,
	"actions/attest-build-provenance": true,
}

// unsupportedActionOwners は、使うとコンテナが要るアクションの持ち主。
var unsupportedActionOwners = map[string]runnerenv.ID{
	"docker": "containers",
}

// hints は、項目ごとの対処。分類の表 (runner-environment.md) の「根拠」の要約。
var hints = map[runnerenv.ID]string{
	"xcode":               "管理者が Xcode を入れ、ライセンスに同意して初回の準備を済ませておく。複数の版はワークフローで DEVELOPER_DIR を指して選ぶ",
	"ffmpeg":              "管理者が brew install ffmpeg で入れておく (ジョブの中の brew install は動かない)。使う前に ffmpeg -version で確かめるステップを置く",
	"google-chrome":       "管理者が入れておく。Playwright のブラウザで足りるなら npx playwright install を使う",
	"tex":                 "管理者が入れ、ワークフローで /Library/TeX/texbin を $GITHUB_PATH に足す",
	"other-sdks":          "actions/setup-java などユーザーの権限で入れる手段を先に考え、無ければ管理者が入れておく",
	"nodejs":              "前に actions/setup-node を置く",
	"go":                  "前に actions/setup-go を置く",
	"python":              "astral-sh/setup-uv で入れ、uv run python で動かす",
	"playwright-browsers": "--with-deps は Linux の依存を sudo で入れるためのもの。外す",
	"containers":          "このジョブは GitHub ホストの Linux で動かす (runs-on を ubuntu-latest のままにする)",
	"sudo":                "sudo の要る準備は管理者が先に済ませる。Linux でだけ要るなら if: runner.os == 'Linux' を付ける",
	"apt":                 "管理者が Homebrew で入れておき、このステップに if: runner.os == 'Linux' を付ける",
	"brew-install-in-job": "要るものは管理者が Mac に入れておき、このステップに if: runner.os != 'macOS' を付けるか消す",
	"setup-python":        "astral-sh/setup-uv に替える",
	"linux-only":          "Linux でだけ要る処理なら if: runner.os == 'Linux' を付ける",
}

// providerHint は、Workflow の項目を用意するアクションの案内。
func providerHint(id runnerenv.ID) string {
	if h, ok := hints[id]; ok {
		return h
	}
	return ""
}

import AppKit

// pochi menubar が自分の版を渡す。配布物の検査では画面に接続しない。
let version = AppVersion(CommandLine.arguments.dropFirst().first)
if CommandLine.arguments.dropFirst().dropFirst().first == "--version" {
    print(version.title)
    exit(0)
}

let app = NSApplication.shared
let delegate = AppDelegate(version: version)
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()

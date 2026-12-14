import AppKit
import PochiDisplayCore

// 表示アプリの殻 (docs/decisions/0029)。メニューバーに常駐し、renderer を全画面で出す。
// `--kiosk-user <名前>` 付きで起こされたら、そのユーザーのセッションでだけ閉じられない全画面にする (docs/decisions/0046)。
let mode = KioskPolicy.mode(arguments: CommandLine.arguments, userName: NSUserName())
switch mode {
case .notForThisUser(let kioskUser):
    // LaunchAgent はどのユーザーのログインでも読み込まれる。0 で終われば KeepAlive は起こし直さない
    logger.info("表示専用ユーザー \(kioskUser, privacy: .public) のセッションではないので、何もせずに終わります")
    exit(0)
case .invalid(let reason):
    logger.error("起動引数の誤り (\(reason, privacy: .public))。何もせずに終わります")
    exit(0)
case .normal, .kiosk:
    break
}

let app = NSApplication.shared
let delegate = AppDelegate(mode: mode)
app.delegate = delegate
// Dock に出さない。.app では Info.plist の LSUIElement が効くが、`swift run` でも同じ動きにする
app.setActivationPolicy(.accessory)
app.run()

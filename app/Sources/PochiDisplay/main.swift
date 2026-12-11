import AppKit

// 表示アプリの殻 (docs/decisions/0029)。メニューバーに常駐し、renderer を全画面で出す。
let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
// Dock に出さない。.app では Info.plist の LSUIElement が効くが、`swift run` でも同じ動きにする
app.setActivationPolicy(.accessory)
app.run()

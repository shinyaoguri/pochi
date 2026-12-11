import AppKit
import OSLog
import PochiDisplayCore

let logger = Logger(subsystem: "io.github.shinyaoguri.pochi.display", category: "app")

/// メニューバーの項目と、全画面表示の開始・終了をつなぐ。
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private let settings = DisplaySettings(defaults: .standard)
    private let loginItem = LoginItem()
    private lazy var fullscreen = FullscreenController(settings: settings)
    private var statusItem: NSStatusItem?

    func applicationDidFinishLaunching(_ notification: Notification) {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        item.button?.image = NSImage(systemSymbolName: "pawprint.fill", accessibilityDescription: "pochi")
        let menu = NSMenu()
        menu.delegate = self
        item.menu = menu
        statusItem = item

        if settings.startsFullscreenOnLaunch { fullscreen.start(reason: "起動") }
    }

    /// 起動中にもう一度開いたとき (Finder のダブルクリックなど)。メニューバーの項目が隠れていても始められるようにする。
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        fullscreen.start(reason: "開き直し")
        return false
    }

    func applicationWillTerminate(_ notification: Notification) {
        fullscreen.stop(reason: "アプリの終了")
    }

    // MARK: - メニュー

    /// 開くたびに作り直す。ディスプレイの増減と、システム設定で変えられたログイン項目を映すため。
    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        menu.addItem(
            item(fullscreen.isOn ? "全画面表示を終了 (Esc)" : "全画面表示を開始", #selector(toggleFullscreen)))
        menu.addItem(.separator())

        let displays = NSMenuItem(title: "表示するディスプレイ", action: nil, keyEquivalent: "")
        displays.submenu = displayMenu()
        menu.addItem(displays)
        menu.addItem(
            item("起動したら全画面で表示", #selector(toggleStartsFullscreen), on: settings.startsFullscreenOnLaunch))

        let login = item("ログイン時に起動", #selector(toggleLoginItem), on: loginItem.isEnabled)
        if loginItem.needsApproval {
            login.title = "ログイン時に起動 (システム設定で許可してください…)"
            login.state = .mixed
        }
        menu.addItem(login)
        if let problem = loginItem.problem {
            menu.addItem(NSMenuItem(title: problem, action: nil, keyEquivalent: ""))
        }

        menu.addItem(.separator())
        menu.addItem(NSMenuItem(title: "pochi を終了", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q"))
    }

    private func displayMenu() -> NSMenu {
        let menu = NSMenu()
        let selected = settings.displayUUID
        menu.addItem(item("自動 (主ディスプレイ)", #selector(selectDisplay), on: selected == nil))
        menu.addItem(.separator())
        let screens = NSScreen.screens.compactMap(\.info)
        for info in screens {
            let display = item(info.name, #selector(selectDisplay), on: selected == info.uuid)
            display.representedObject = info.uuid
            menu.addItem(display)
        }
        if let selected, !screens.contains(where: { $0.uuid == selected }) {
            let missing = NSMenuItem(title: "選んだディスプレイはつながっていません", action: nil, keyEquivalent: "")
            missing.state = .on
            menu.addItem(missing)
        }
        return menu
    }

    private func item(_ title: String, _ action: Selector, on: Bool = false) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: action, keyEquivalent: "")
        item.target = self
        item.state = on ? .on : .off
        return item
    }

    @objc private func toggleFullscreen() {
        if fullscreen.isOn { fullscreen.stop(reason: "メニュー") } else { fullscreen.start(reason: "メニュー") }
    }

    @objc private func selectDisplay(_ sender: NSMenuItem) {
        settings.displayUUID = sender.representedObject as? String
        fullscreen.placeWindow()
    }

    @objc private func toggleStartsFullscreen() {
        settings.startsFullscreenOnLaunch.toggle()
    }

    @objc private func toggleLoginItem() {
        loginItem.toggle()
    }
}

extension NSScreen {
    /// ディスプレイの UUID と名前。UUID を取れない仮想の画面は nil。
    var info: ScreenInfo? {
        guard let number = deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber,
            let uuid = CGDisplayCreateUUIDFromDisplayID(number.uint32Value)?.takeRetainedValue()
        else { return nil }
        return ScreenInfo(uuid: CFUUIDCreateString(nil, uuid) as String, name: localizedName)
    }
}

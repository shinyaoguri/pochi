import AppKit
import OSLog
import PochiDisplayCore

let logger = Logger(subsystem: "io.github.shinyaoguri.pochi.display", category: "app")

/// メニューバーの項目と、全画面表示の開始・終了をつなぐ。
///
/// 表示専用ユーザーのセッション (docs/decisions/0046) では、メニューバーの項目を出さず、全画面を終えない。
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private let mode: LaunchMode
    private let version: AppVersion
    private let settings = DisplaySettings(defaults: .standard)
    private let loginItem = LoginItem()
    private lazy var fullscreen = FullscreenController(settings: settings, mode: mode, version: version)
    private let maintenance = Maintenance()
    private var setupWindow: SetupWindow?
    private var statusItem: NSStatusItem?
    private var runners: RunnerMenu = .checking
    private var runnerTask: Task<Void, Never>?
    /// ログアウト・再起動・電源断の途中か、保守でログアウトを頼んだあと。キオスクでも終了を通す
    private var sessionEnding = false

    init(mode: LaunchMode, version: AppVersion = .current) {
        self.mode = mode
        self.version = version
        super.init()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        if case .kiosk(let user) = mode {
            startKiosk(user: user)
            return
        }
        fullscreen.onEscape = { [weak self] in self?.fullscreen.stop(reason: "Esc") }
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        let menu = NSMenu()
        menu.delegate = self
        item.menu = menu
        statusItem = item
        watchRunners()

        if SetupClient.team != nil && settings.mock == nil && NSUserName() != "pochi-display"
            && Bundle.main.bundlePath != "/Applications/pochi.app"
            && SetupWindow.launch == .new {
            let alert = NSAlert()
            alert.messageText = "pochi.app を「アプリケーション」に移してください"
            alert.informativeText = "移動後にもう一度開くと、この Mac のセットアップを始められます。"
            alert.runModal()
            NSApp.terminate(nil)
            return
        }
        if SetupWindow.available && settings.mock == nil {
            let launch = SetupWindow.launch
            if launch == .new || launch == .resume || launch == .unknown {
                openSetup()
                return
            }
        }
        if settings.startsFullscreenOnLaunch || fullscreen.style == .windowed { fullscreen.start(reason: "起動") }
    }

    /// 起動中にもう一度開いたとき (Finder のダブルクリックなど)。メニューバーの項目が隠れていても始められるようにする。
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        if let setupWindow {
            setupWindow.show()
            return false
        }
        fullscreen.start(reason: "開き直し")
        return false
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if mode.allowsTermination(sessionEnding: sessionEnding) { return .terminateNow }
        logger.notice("表示専用ユーザーのセッションなので、アプリの終了を取り消しました")
        return .terminateCancel
    }

    func applicationWillTerminate(_ notification: Notification) {
        runnerTask?.cancel()
        fullscreen.stop(reason: "アプリの終了")
    }

    // MARK: - 表示専用ユーザーのセッション

    private func startKiosk(user: String) {
        logger.notice("表示専用ユーザー \(user, privacy: .public) のセッションなので、閉じられない全画面で表示します")
        fullscreen.onEscape = { [weak self] in self?.maintenance.request() }
        maintenance.onBegin = { [weak self] in self?.fullscreen.lower(true) }
        maintenance.onCancel = { [weak self] in
            guard let self else { return }
            sessionEnding = false
            fullscreen.lower(false)
            fullscreen.start(reason: "保守の取り消し")
        }
        maintenance.onLogout = { [weak self] in self?.sessionEnding = true }

        let workspace = NSWorkspace.shared.notificationCenter
        workspace.addObserver(
            self, selector: #selector(sessionWillEnd), name: NSWorkspace.willPowerOffNotification, object: nil)
        workspace.addObserver(
            self, selector: #selector(otherAppActivated), name: NSWorkspace.didActivateApplicationNotification,
            object: nil)
        fullscreen.start(reason: "表示専用ユーザーのログイン")
    }

    @objc private func sessionWillEnd(_ notification: Notification) {
        logger.notice("ログアウト・再起動・電源断が始まったので、アプリの終了を通します")
        sessionEnding = true
    }

    /// presentationOptions は前面にある間だけ効くので、ほかのアプリが前に出たら取り返す。
    /// 保守の認証の画面を出している間とログアウトの途中は、取り返さない。
    @objc private func otherAppActivated(_ notification: Notification) {
        let app = notification.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication
        guard app?.processIdentifier != ProcessInfo.processInfo.processIdentifier,
            !maintenance.inProgress, !sessionEnding
        else { return }
        logger.notice("\(app?.bundleIdentifier ?? "不明なアプリ", privacy: .public) が前に出たので、全画面を前面に戻します")
        fullscreen.start(reason: "前面の取り戻し")
    }

    // MARK: - メニュー

    /// 全画面を閉じると WebView は破棄されるので、通常起動の間は独立して読む。
    private func watchRunners() {
        showRunners(settings.mock == nil ? .checking : .mock)
        guard settings.mock == nil else { return }
        let url = RunnerMenu.endpoint(settings.agentURL)
        runnerTask = Task { [weak self] in
            let config = URLSessionConfiguration.ephemeral
            config.timeoutIntervalForResource = 3
            let session = URLSession(configuration: config)
            defer { session.invalidateAndCancel() }
            while !Task.isCancelled {
                let menu = await RunnerMenu.read(from: url) { try await session.data(for: $0) }
                guard !Task.isCancelled, let self else { return }
                if menu != runners { showRunners(menu) }
                try? await Task.sleep(for: .seconds(5))
            }
        }
    }

    private func showRunners(_ menu: RunnerMenu) {
        runners = menu
        let button = statusItem?.button
        button?.image = menu.icon.image
        let label = "pochi　\(menu.summary)"
        button?.toolTip = label
        button?.setAccessibilityLabel(label)
    }

    /// 開くたびに作り直す。ディスプレイの増減と、システム設定で変えられたログイン項目を映すため。
    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        runners.addItems(to: menu)
        menu.addItem(.separator())
        menu.addItem(
            item(
                fullscreen.style.name + (fullscreen.isOn ? "を終了 (Esc)" : "を開始"), #selector(toggleFullscreen)))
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
        if SetupWindow.available && settings.mock == nil {
            menu.addItem(item("セットアップ…", #selector(openSetup)))
        }
        menu.addItem(.info(title: version.title))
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

    @objc private func openSetup() {
        guard mode == .normal, SetupWindow.available else { return }
        if fullscreen.isOn { fullscreen.stop(reason: "セットアップ") }
        if setupWindow == nil {
            setupWindow = SetupWindow(launch: SetupWindow.launch) { [weak self] show in
                self?.setupWindow = nil
                if show { self?.fullscreen.start(reason: "セットアップ完了") }
            }
        }
        setupWindow?.show()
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

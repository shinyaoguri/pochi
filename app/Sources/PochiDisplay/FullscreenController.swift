import AppKit
import PochiDisplayCore

/// 全画面表示の開始・終了と、置くディスプレイ・スリープの抑止・カーソルの面倒を見る。
///
/// macOS 標準のフルスクリーンは使わず、枠の無いウィンドウをディスプレイに重ねる (docs/decisions/0029)。
@MainActor
final class FullscreenController: NSObject, NSWindowDelegate {
    /// 始めたかどうか。ディスプレイが 1 枚も無くてウィンドウを出せない間も true のままで、つながれば出す。
    private(set) var isOn = false

    private let settings: DisplaySettings
    private let sleepBlocker = SleepBlocker()
    private var window: FullscreenWindow?
    private var renderer: RendererView?
    private var cursorTimer: Timer?

    init(settings: DisplaySettings) {
        self.settings = settings
        super.init()
        NotificationCenter.default.addObserver(
            self, selector: #selector(screensChanged), name: NSApplication.didChangeScreenParametersNotification,
            object: nil)
    }

    /// reason は記録に出す。常時表示の画面が閉じていたとき、人の操作だったのかを後から確かめられるようにする。
    func start(reason: String) {
        if !isOn { logger.notice("全画面表示を始めます (\(reason, privacy: .public))") }
        isOn = true
        sleepBlocker.start()
        placeWindow()
        NSApp.activate()
        window?.makeKeyAndOrderFront(nil)
    }

    func stop(reason: String) {
        guard isOn else { return }
        logger.notice("全画面表示を終えます (\(reason, privacy: .public))")
        isOn = false
        sleepBlocker.stop()
        closeWindow()
    }

    @objc private func screensChanged() {
        placeWindow()
    }

    /// 設定のディスプレイにウィンドウを置く。既に出ていれば動かす。
    func placeWindow() {
        guard isOn else { return }
        let screens = NSScreen.screens
        let picked = ScreenPicker.pick(selected: settings.displayUUID, from: screens.compactMap(\.info))
        guard let screen = screens.first(where: { $0.info == picked }) ?? screens.first else {
            if window != nil { logger.notice("ディスプレイが無いので、つながるまで表示を閉じます") }
            closeWindow()
            return
        }
        if window == nil { openWindow() }
        window?.setFrame(screen.frame, display: true)
        window?.orderFrontRegardless()
    }

    private func openWindow() {
        let window = FullscreenWindow()
        window.delegate = self
        window.onExit = { [weak self] in self?.stop(reason: "Esc") }
        window.onMouseMoved = { [weak self] in self?.hideCursorLater() }
        let renderer = RendererView(settings: settings)
        window.contentView = renderer.webView
        self.window = window
        self.renderer = renderer
    }

    /// WebView ごと捨てる。裏で描き続けさせず、次に始めるときは新しいページから始める。
    private func closeWindow() {
        cursorTimer?.invalidate()
        cursorTimer = nil
        NSCursor.setHiddenUntilMouseMoves(false)
        NSApp.presentationOptions = []
        renderer?.close()
        renderer = nil
        window?.orderOut(nil)
        window?.contentView = nil
        window = nil
    }

    // MARK: - 前面にある間だけ、Dock とメニューバーとカーソルを隠す

    // presentationOptions はアプリが前面にあるときだけ効く。ほかのディスプレイで別のアプリを使えば、そちらのメニューバーは戻る。
    // 表示しているディスプレイでは、ウィンドウの重なり順が Dock とメニューバーより上なので、前面でなくても隠れたまま
    func windowDidBecomeKey(_ notification: Notification) {
        NSApp.presentationOptions = [.hideDock, .hideMenuBar]
        hideCursorLater()
    }

    func windowDidResignKey(_ notification: Notification) {
        cursorTimer?.invalidate()
        NSApp.presentationOptions = []
    }

    private func hideCursorLater() {
        cursorTimer?.invalidate()
        guard window?.isKeyWindow == true else { return }
        cursorTimer = Timer.scheduledTimer(withTimeInterval: 2, repeats: false) { _ in
            NSCursor.setHiddenUntilMouseMoves(true)
        }
    }
}

/// 枠の無い全画面のウィンドウ。
@MainActor
final class FullscreenWindow: NSWindow {
    private static let escapeKeyCode: UInt16 = 53

    var onExit: () -> Void = {}
    var onMouseMoved: () -> Void = {}

    init() {
        super.init(contentRect: .zero, styleMask: .borderless, backing: .buffered, defer: false)
        isReleasedWhenClosed = false
        backgroundColor = .black
        level = NSWindow.Level(rawValue: NSWindow.Level.mainMenu.rawValue + 1)
        collectionBehavior = [.canJoinAllSpaces, .stationary, .fullScreenAuxiliary, .ignoresCycle]
        animationBehavior = .none
        acceptsMouseMovedEvents = true
    }

    // 枠の無いウィンドウは、既定ではキー入力を受けない
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { true }

    // メニューバーに重なる位置へ置くので、画面の中へ押し戻させない
    override func constrainFrameRect(_ frameRect: NSRect, to screen: NSScreen?) -> NSRect { frameRect }

    /// Esc は WebView へ渡す前に拾う。renderer がキーを横取りしても、必ず終われるようにする。
    override func sendEvent(_ event: NSEvent) {
        switch event.type {
        case .keyDown where event.keyCode == Self.escapeKeyCode:
            onExit()
            return
        case .mouseMoved:
            onMouseMoved()
        default:
            break
        }
        super.sendEvent(event)
    }
}

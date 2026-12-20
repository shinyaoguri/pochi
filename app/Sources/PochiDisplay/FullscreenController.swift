import AppKit
import PochiDisplayCore

/// 全画面表示の開始・終了と、置くディスプレイ・スリープの抑止・カーソルの面倒を見る。
///
/// macOS 標準のフルスクリーンは使わず、枠の無いウィンドウをディスプレイに重ねる (docs/decisions/0029)。
/// 開発用のウィンドウ表示 (`WindowStyle.windowed`) では、前面・Dock・メニューバー・カーソル・スリープのどれにも触らない。
@MainActor
final class FullscreenController: NSObject, NSWindowDelegate {
    /// 始めたかどうか。ディスプレイが 1 枚も無くてウィンドウを出せない間も true のままで、つながれば出す。
    private(set) var isOn = false

    private let settings: DisplaySettings
    private let mode: LaunchMode
    private let version: AppVersion
    let style: WindowStyle
    private let sleepBlocker = SleepBlocker()
    private var window: FullscreenWindow?
    private var renderer: RendererView?
    private var cursorTimer: Timer?

    /// Esc が押されたとき。ふつうは全画面を終え、表示専用ユーザーのセッションでは保守の出口になる (docs/decisions/0046)。
    var onEscape: () -> Void = {}

    init(settings: DisplaySettings, mode: LaunchMode, version: AppVersion) {
        self.settings = settings
        self.mode = mode
        self.version = version
        style = mode.windowStyle(windowed: settings.windowed)
        super.init()
        NotificationCenter.default.addObserver(
            self, selector: #selector(screensChanged), name: NSApplication.didChangeScreenParametersNotification,
            object: nil)
    }

    /// reason は記録に出す。常時表示の画面が閉じていたとき、人の操作だったのかを後から確かめられるようにする。
    func start(reason: String) {
        if !isOn { logger.notice("\(self.style.name, privacy: .public)を始めます (\(reason, privacy: .public))") }
        isOn = true
        if style == .windowed {
            // 前面を奪わない。既に出ていれば、動かした位置と大きさのまま前に出すだけにする
            if window == nil { placeWindow() } else { window?.orderFrontRegardless() }
            return
        }
        sleepBlocker.start()
        placeWindow()
        NSApp.activate()
        window?.makeKeyAndOrderFront(nil)
    }

    func stop(reason: String) {
        guard isOn else { return }
        logger.notice("\(self.style.name, privacy: .public)を終えます (\(reason, privacy: .public))")
        isOn = false
        sleepBlocker.stop()
        closeWindow()
    }

    @objc private func screensChanged() {
        // ウィンドウ表示では、動かした位置と大きさを保つ。外れたディスプレイからは macOS が移す
        if style == .windowed && window != nil { return }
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
        let frame = style == .windowed ? WindowStyle.windowedFrame(in: screen.visibleFrame) : screen.frame
        window?.setFrame(frame, display: true)
        window?.orderFrontRegardless()
    }

    private func openWindow() {
        let window = FullscreenWindow(style: style, version: version)
        window.delegate = self
        window.onExit = { [weak self] in self?.onEscape() }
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

    /// 保守の認証の間は、ウィンドウをふつうの重なり順に下げる。認証の画面を全画面のウィンドウの下に隠さないため。
    /// ほかのウィンドウは全画面のウィンドウの後ろのままなので、デスクトップは見えない。
    func lower(_ lowered: Bool) {
        window?.level = lowered ? .normal : FullscreenWindow.coveringLevel
    }

    // MARK: - 前面にある間だけ、Dock とメニューバーとカーソルを隠す

    // presentationOptions はアプリが前面にあるときだけ効く。ほかのディスプレイで別のアプリを使えば、そちらのメニューバーは戻る。
    // 表示しているディスプレイでは、ウィンドウの重なり順が Dock とメニューバーより上なので、前面でなくても隠れたまま
    // 表示専用ユーザーのセッションでは、アプリの切り替え・強制終了のパネル・ログアウトのメニューも止める (docs/decisions/0046)。
    // これも前面にある間だけ効くので、前面を取り戻すのは AppDelegate の役目
    func windowDidBecomeKey(_ notification: Notification) {
        guard style == .covering else { return }
        NSApp.presentationOptions = NSApplication.PresentationOptions(mode.presentation)
        hideCursorLater()
    }

    func windowDidResignKey(_ notification: Notification) {
        cursorTimer?.invalidate()
        if !mode.isKiosk { NSApp.presentationOptions = [] }
    }

    /// ウィンドウ表示の閉じるボタン。Esc と同じく WebView ごと捨てる。
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        stop(reason: "閉じるボタン")
        return false
    }

    private func hideCursorLater() {
        cursorTimer?.invalidate()
        guard style == .covering, window?.isKeyWindow == true else { return }
        cursorTimer = Timer.scheduledTimer(withTimeInterval: 2, repeats: false) { _ in
            NSCursor.setHiddenUntilMouseMoves(true)
        }
    }
}

/// renderer を出すウィンドウ。既定は枠の無い全画面で、開発用にふつうのウィンドウにもなる。
@MainActor
final class FullscreenWindow: NSWindow {
    private static let escapeKeyCode: UInt16 = 53
    /// メニューバーより上。メニューバーに重なる位置へ置く
    static let coveringLevel = NSWindow.Level(rawValue: NSWindow.Level.mainMenu.rawValue + 1)

    var onExit: () -> Void = {}
    var onMouseMoved: () -> Void = {}

    private let style: WindowStyle

    init(style: WindowStyle = .covering, version: AppVersion = .current) {
        self.style = style
        super.init(
            contentRect: .zero,
            styleMask: style == .windowed ? [.titled, .closable, .miniaturizable, .resizable] : .borderless,
            backing: .buffered, defer: false)
        isReleasedWhenClosed = false
        backgroundColor = .black
        animationBehavior = .none
        acceptsMouseMovedEvents = true
        switch style {
        case .covering:
            level = Self.coveringLevel
            collectionBehavior = [.canJoinAllSpaces, .stationary, .fullScreenAuxiliary, .ignoresCycle]
        case .windowed:
            title = "\(version.title) (開発用のウィンドウ表示)"
        }
    }

    // 枠の無いウィンドウは、既定ではキー入力を受けない
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { true }

    // メニューバーに重なる位置へ置くので、画面の中へ押し戻させない
    override func constrainFrameRect(_ frameRect: NSRect, to screen: NSScreen?) -> NSRect {
        style == .covering ? frameRect : super.constrainFrameRect(frameRect, to: screen)
    }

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

extension NSApplication.PresentationOptions {
    /// PochiDisplayCore の Presentation を AppKit の値へ写す。組み合わせの正しさは Presentation.isValid がテストで確かめる。
    init(_ presentation: Presentation) {
        let table: [(Presentation, NSApplication.PresentationOptions)] = [
            (.hideDock, .hideDock),
            (.hideMenuBar, .hideMenuBar),
            (.disableProcessSwitching, .disableProcessSwitching),
            (.disableForceQuit, .disableForceQuit),
            (.disableSessionTermination, .disableSessionTermination),
            (.disableHideApplication, .disableHideApplication),
            (.disableAppleMenu, .disableAppleMenu),
        ]
        self = table.reduce(into: []) { result, pair in
            if presentation.contains(pair.0) { result.insert(pair.1) }
        }
    }
}

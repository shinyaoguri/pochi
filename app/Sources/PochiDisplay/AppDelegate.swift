import AppKit
import PochiDisplayCore

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private let version: AppVersion
    private var statusItem: NSStatusItem?
    private var runners: RunnerMenu = .checking
    private var runnerTask: Task<Void, Never>?

    init(version: AppVersion) {
        self.version = version
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        let menu = NSMenu()
        menu.delegate = self
        item.menu = menu
        statusItem = item
        watchRunners()
    }

    func applicationWillTerminate(_ notification: Notification) {
        runnerTask?.cancel()
    }

    private func watchRunners() {
        showRunners(.checking)
        let url = RunnerMenu.endpoint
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

    /// メニューを開くたびに最新のランナー一覧を反映する。
    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        runners.addItems(to: menu)
        menu.addItem(.separator())
        let open = NSMenuItem(title: "ブラウザで開く", action: #selector(openBrowser), keyEquivalent: "")
        open.target = self
        menu.addItem(open)
        menu.addItem(.separator())
        menu.addItem(.info(title: version.title))
        menu.addItem(NSMenuItem(title: "メニューバーを終了", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q"))
    }

    @objc private func openBrowser() {
        NSWorkspace.shared.open(RunnerMenu.browserURL)
    }
}

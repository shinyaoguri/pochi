import AppKit
import Testing

@testable import PochiDisplay

@MainActor
@Suite struct AppVersionTests {
    @Test func menuOpensBrowserAndShowsVersion() throws {
        let version = AppVersion("1.2.3")
        let delegate = AppDelegate(version: version)
        let menu = NSMenu()
        delegate.menuNeedsUpdate(menu)
        delegate.menuNeedsUpdate(menu)
        let actions = menu.items.filter { $0.action != nil }
        #expect(actions.map(\.title) == ["ブラウザで開く", "メニューバーを終了"])
        let item = try #require(menu.items.dropLast().last)
        #expect(item.title == "pochi v1.2.3")
        #expect(item.accessibilityLabel() == item.title)
        let stack = try #require(item.view as? NSStackView)
        let label = try #require(stack.arrangedSubviews.first as? NSTextField)
        #expect(label.stringValue == item.title)
        #expect(label.textColor == .labelColor)
        #expect(item.action == nil)
        #expect(menu.items.filter { $0.title == item.title }.count == 1)
        #expect(menu.items.last?.action == #selector(NSApplication.terminate(_:)))
    }

    @Test func missingVersionIsExplicit() {
        #expect(AppVersion(nil).title == "pochi (バージョン不明)")
        #expect(AppVersion(" \n").title == "pochi (バージョン不明)")
    }
}

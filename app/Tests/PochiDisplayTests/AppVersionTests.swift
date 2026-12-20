import AppKit
import Testing

@testable import PochiDisplay

@MainActor
@Suite struct AppVersionTests {
    @Test func windowAndMenuShowTheSameVersion() throws {
        let version = AppVersion("1.2.3")
        let window = FullscreenWindow(style: .windowed, version: version)
        #expect(window.title == "pochi v1.2.3 (開発用のウィンドウ表示)")

        let delegate = AppDelegate(mode: .normal, version: version)
        let menu = NSMenu()
        delegate.menuNeedsUpdate(menu)
        delegate.menuNeedsUpdate(menu)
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

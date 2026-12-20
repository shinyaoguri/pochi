import AppKit
import Testing

@testable import PochiDisplay

@MainActor
@Suite struct SetupWindowTests {
    @Test func launchDoesNotStartInstallation() throws {
        _ = NSApplication.shared
        let setup = SetupWindow(launch: .new) { _ in Issue.record("操作前に終了しました") }
        let view = try #require(setup.window.contentView)
        view.layoutSubtreeIfNeeded()
        #expect(view.bounds.width >= 500)
        #expect(view.bounds.height > 300)
        #expect(!setup.window.isVisible)
        if let path = ProcessInfo.processInfo.environment["POCHI_PREVIEW"] {
            let bitmap = try #require(view.bitmapImageRepForCachingDisplay(in: view.bounds))
            view.cacheDisplay(in: view.bounds, to: bitmap)
            try bitmap.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: path))
        }
    }
}

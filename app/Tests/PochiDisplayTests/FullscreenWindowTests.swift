import AppKit
import Testing

import PochiDisplayCore
@testable import PochiDisplay

/// 画面には出さずに、ウィンドウがキーをどう扱うかだけを確かめる。
@MainActor
@Suite struct FullscreenWindowTests {
    /// 届いたキーをすべて自分のものにする中身 (キーを横取りする renderer の代わり)。
    private final class GreedyView: NSView {
        var received: [UInt16] = []
        override var acceptsFirstResponder: Bool { true }
        override func keyDown(with event: NSEvent) { received.append(event.keyCode) }
    }

    private func key(_ code: UInt16, in window: NSWindow) throws -> NSEvent {
        try #require(
            NSEvent.keyEvent(
                with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: window.windowNumber,
                context: nil, characters: "", charactersIgnoringModifiers: "", isARepeat: false, keyCode: code))
    }

    @Test(arguments: [WindowStyle.covering, .windowed])
    func escapeExitsEvenIfContentTakesKeys(style: WindowStyle) throws {
        let window = FullscreenWindow(style: style)
        let content = GreedyView()
        window.contentView = content
        window.makeFirstResponder(content)
        var exits = 0
        window.onExit = { exits += 1 }

        window.sendEvent(try key(0, in: window))  // a
        #expect(exits == 0)
        #expect(content.received == [0])

        window.sendEvent(try key(53, in: window))  // Esc
        #expect(exits == 1)
        #expect(content.received == [0])
    }

    @Test func coversMenuBarAndTakesKeys() {
        let window = FullscreenWindow()
        #expect(window.canBecomeKey)
        #expect(window.level > .mainMenu)
        let frame = NSRect(x: 0, y: 0, width: 1800, height: 1169)
        #expect(window.constrainFrameRect(frame, to: NSScreen.screens.first) == frame)
    }

    /// 開発用のウィンドウ表示は、ほかのウィンドウの上にも、ほかの Space にも居座らない (#364)。
    @Test func windowedBehavesLikeOrdinaryWindow() {
        let window = FullscreenWindow(style: .windowed)
        #expect(window.level == .normal)
        #expect(window.styleMask.isSuperset(of: [.titled, .closable, .resizable]))
        #expect(!window.collectionBehavior.contains(.canJoinAllSpaces))
        #expect(window.canBecomeKey)
    }
}

/// PochiDisplayCore の見せ方を、AppKit の値へ取りこぼさずに写す (docs/decisions/0046)。
@Suite struct PresentationOptionsTests {
    @Test func mapsNormal() {
        #expect(NSApplication.PresentationOptions(.normal) == [.hideDock, .hideMenuBar])
    }

    @Test func mapsKiosk() {
        #expect(
            NSApplication.PresentationOptions(.kiosk) == [
                .hideDock, .hideMenuBar, .disableProcessSwitching, .disableForceQuit, .disableSessionTermination,
                .disableHideApplication, .disableAppleMenu,
            ])
    }

    @Test func mapsNothing() {
        #expect(NSApplication.PresentationOptions(Presentation()) == [])
    }
}

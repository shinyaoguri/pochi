import AppKit
import Testing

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

    @Test func escapeExitsEvenIfContentTakesKeys() throws {
        let window = FullscreenWindow()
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
}

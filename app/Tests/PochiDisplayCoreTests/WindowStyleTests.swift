import CoreGraphics
import Testing

@testable import PochiDisplayCore

@Suite struct WindowStyleTests {
    @Test func windowedOnlyWhenAsked() {
        #expect(LaunchMode.normal.windowStyle(windowed: false) == .covering)
        #expect(LaunchMode.normal.windowStyle(windowed: true) == .windowed)
    }

    /// 閉じられない全画面 (docs/decisions/0046) の抜け道にしない。
    @Test func kioskAlwaysCovers() {
        let kiosk = LaunchMode.kiosk(user: "pochi-display")
        #expect(kiosk.windowStyle(windowed: true) == .covering)
        #expect(kiosk.windowStyle(windowed: false) == .covering)
    }

    /// 2 枚目のディスプレイ (原点が 0 でない) でも、その右下に置く。
    @Test func windowedFrameSitsAtBottomRight() {
        let visible = CGRect(x: -1920, y: 70, width: 1920, height: 985)
        #expect(WindowStyle.windowedFrame(in: visible) == CGRect(x: -980, y: 90, width: 960, height: 600))
    }

    @Test func windowedFrameFitsSmallScreens() {
        let visible = CGRect(x: 0, y: 0, width: 800, height: 500)
        #expect(visible.contains(WindowStyle.windowedFrame(in: visible)))
    }
}

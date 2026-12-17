import AppKit
import Testing

import PochiDisplayCore
@testable import PochiDisplay

@MainActor
@Suite struct RunnerIconTests {
    /// 同じ画像を明暗両方で描き、テンプレート化・色の固定・抜きの消失を検出する。
    @Test func rendersDistinctPaws() throws {
        let icons: [RunnerMenu.Icon] = [.idle, .busy, .partial, .offline, .unknown]
        var colors = Set<NSColor>()
        var shapes = Set<[Bool]>()
        for icon in icons {
            let image = icon.image
            #expect(!image.isTemplate)
            #expect(image.size == NSSize(width: 18, height: 18))
            for name in [NSAppearance.Name.aqua, .darkAqua] {
                let rep = try #require(NSBitmapImageRep(
                    bitmapDataPlanes: nil, pixelsWide: 36, pixelsHigh: 36, bitsPerSample: 8,
                    samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
                    bytesPerRow: 0, bitsPerPixel: 0))
                rep.size = image.size
                let context = try #require(NSGraphicsContext(bitmapImageRep: rep))
                let appearance = try #require(NSAppearance(named: name))
                NSGraphicsContext.saveGraphicsState()
                NSGraphicsContext.current = context
                appearance.performAsCurrentDrawingAppearance {
                    image.draw(in: NSRect(origin: .zero, size: image.size))
                }
                NSGraphicsContext.restoreGraphicsState()
                let toe = try #require(rep.colorAt(x: 13, y: 6))
                #expect(toe.alphaComponent > 0.95)
                colors.insert(toe)
                if name == .aqua {
                    shapes.insert((0..<1296).map { rep.colorAt(x: $0 % 36, y: $0 / 36)!.alphaComponent > 0.5 })
                }
            }
        }
        #expect(colors.count == 10)
        #expect(shapes.count == 5)
    }
}

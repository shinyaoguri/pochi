import AppKit
import PochiDisplayCore

extension RunnerMenu.Icon {
    /// 肉球とメニューの文字は、同じ sRGB 値からそれぞれの描画時の外観に合わせる。
    private func rgb(dark: Bool) -> Int {
        switch self {
        case .idle: dark ? 0x52E498 : 0x087F49
        case .busy: dark ? 0x69B5FF : 0x1165D7
        case .partial: dark ? 0xFFB34D : 0xB75300
        case .offline: dark ? 0xFF757D : 0xCC2938
        case .unknown: dark ? 0xC3C8D1 : 0x5F6470
        }
    }

    var textColor: NSColor {
        NSColor(name: nil) { appearance in
            let value = rgb(dark: appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua)
            return NSColor(
                srgbRed: CGFloat(value >> 16) / 255, green: CGFloat((value >> 8) & 255) / 255,
                blue: CGFloat(value & 255) / 255, alpha: 1)
        }
    }

    /// 壁紙によってメニューバーだけが暗くなる場合もあるので、描画時の外観に合わせる。
    var image: NSImage {
        NSImage(size: NSSize(width: 18, height: 18), flipped: false) { rect in
            let dark = NSAppearance.currentDrawing().bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
            guard let paw = NSImage(data: Data(svg(dark: dark).utf8)) else { return false }
            paw.draw(in: rect)
            return true
        }
    }

    // 18 pt の中で、共通の肉球から状態ごとの印を抜く。外部の値は SVG に渡さない。
    private func svg(dark: Bool) -> String {
        let color = String(format: "#%06X", rgb(dark: dark))
        let mark: String
        switch self {
        case .idle:
            mark = """
                M5.58 12.79A.88 .88 0 0 1 6.82 11.55L8.24 12.97L11.25 9.96A.88 .88 0 0 1 12.49 11.2
                L8.86 14.83Q8.24 15.45 7.62 14.83Z
                """
        case .busy:
            mark = """
                M7 9.95Q7 9 7.83 9.45L12.21 11.9Q13 12.35 12.21 12.8L7.83 15.25Q7 15.7 7 14.75Z
                """
        case .partial:
            mark = """
                M8 9.45A1 1 0 0 1 10 9.45L9.82 12.11A.82 .82 0 0 1 8.18 12.11ZM8 14.8A1 1 0 1 1 10 14.8
                A1 1 0 1 1 8 14.8Z
                """
        case .offline:
            mark = """
                M9 11.07L10.6 9.47A.87 .87 0 0 1 11.83 10.7L10.23 12.3L11.83 13.9A.87 .87 0 0 1 10.6 15.13
                L9 13.53L7.4 15.13A.87 .87 0 0 1 6.17 13.9L7.77 12.3L6.17 10.7A.87 .87 0 0 1 7.4 9.47Z
                """
        case .unknown:
            mark = """
                M6.6 10.2C6.85 9.08 7.81 8.42 9.14 8.42C10.61 8.42 11.56 9.22 11.56 10.48
                C11.56 11.52 10.88 12 10.28 12.4Q9.83 12.68 9.76 12.75C9.55 13.49 8.04 13.4 8.13 12.53
                C8.19 12.01 8.72 11.64 9.25 11.27Q9.91 10.85 9.91 10.47C9.91 9.62 8.48 9.5 8.14 10.56
                C7.9 11.39 6.38 11.23 6.6 10.2ZM8 14.94A1 1 0 1 1 10 14.94A1 1 0 1 1 8 14.94Z
                """
        }
        return """
            <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 18 18" width="18" height="18" fill="\(color)">
              <ellipse cx="6.55" cy="3.1" rx="1.91" ry="2.58" transform="rotate(-10 6.55 3.1)"/>
              <ellipse cx="11.45" cy="3.1" rx="1.91" ry="2.58" transform="rotate(10 11.45 3.1)"/>
              <ellipse cx="2.27" cy="6.8" rx="1.7" ry="2.35" transform="rotate(-22 2.27 6.8)"/>
              <ellipse cx="15.73" cy="6.8" rx="1.7" ry="2.35" transform="rotate(22 15.73 6.8)"/>
              <path fill-rule="evenodd" d="
                M9 6.65C11.35 6.65 12.39 8.26 13.78 9.85C15.28 11.56 16.18 12.76 16.18 14.25
                C16.18 16.13 14.79 17.54 12.91 17.54C11.54 17.54 10.4 16.97 9 16.97
                C7.6 16.97 6.46 17.54 5.09 17.54C3.21 17.54 1.82 16.13 1.82 14.25
                C1.82 12.76 2.72 11.56 4.22 9.85C5.61 8.26 6.65 6.65 9 6.65Z
                \(mark)"/>
            </svg>
            """
    }
}

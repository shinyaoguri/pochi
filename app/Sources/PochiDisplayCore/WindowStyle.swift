import CoreGraphics

/// renderer を出すウィンドウの見せ方。
public enum WindowStyle: Equatable, Sendable {
    /// 枠の無いウィンドウでディスプレイを覆う (docs/decisions/0029)
    case covering
    /// ふつうのウィンドウ。開発中に、動かしている Mac の画面とフォーカスを占有しないためのもの (#364)
    case windowed

    /// メニューと記録に出す名前。
    public var name: String {
        switch self {
        case .covering: "全画面表示"
        case .windowed: "ウィンドウ表示"
        }
    }

    /// ウィンドウ表示で最初に置く場所。作業の邪魔になりにくい右下に置き、狭い画面でははみ出さない大きさにする。
    /// visible はメニューバーと Dock を除いた範囲 (原点は左下)。
    public static func windowedFrame(in visible: CGRect) -> CGRect {
        let margin: CGFloat = 20
        let width = min(960, visible.width - margin * 2)
        let height = min(600, visible.height - margin * 2)
        return CGRect(x: visible.maxX - margin - width, y: visible.minY + margin, width: width, height: height)
    }
}

extension LaunchMode {
    /// 設定 `windowed` を見て、見せ方を決める。
    ///
    /// 表示専用ユーザーのセッションでは設定を見ない。閉じられない全画面 (docs/decisions/0046) の抜け道にしないため。
    public func windowStyle(windowed: Bool) -> WindowStyle {
        windowed && !isKiosk ? .windowed : .covering
    }
}

/// つながっているディスプレイ 1 枚。
public struct ScreenInfo: Equatable, Sendable {
    /// ディスプレイの UUID。つなぎ直しても変わらない (表示 ID は変わることがある)。
    public let uuid: String
    public let name: String

    public init(uuid: String, name: String) {
        self.uuid = uuid
        self.name = name
    }
}

/// 全画面表示を出すディスプレイの選び方。
public enum ScreenPicker {
    /// 選んだもの (selected) がつながっていればそれ、無ければ先頭を返す。1 枚も無ければ nil。
    ///
    /// screens は NSScreen.screens の順 (先頭がメニューバーのある主ディスプレイ)。
    /// 選んだものが外れていても設定は変えないので、つなぎ直せばそこへ戻る。
    public static func pick(selected: String?, from screens: [ScreenInfo]) -> ScreenInfo? {
        screens.first { $0.uuid == selected } ?? screens.first
    }
}

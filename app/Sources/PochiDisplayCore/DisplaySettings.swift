import Foundation

/// 表示アプリの設定。UserDefaults に置く。
///
/// UserDefaults は起動引数 (`-mock demo` の形) も読むので、開発用の値はそのまま引数で渡せる。
public struct DisplaySettings {
    enum Key {
        static let startsFullscreenOnLaunch = "startsFullscreenOnLaunch"
        static let displayUUID = "displayUUID"
        static let agentURL = "agentURL"
        static let rendererURL = "rendererURL"
        static let mock = "mock"
        static let windowed = "windowed"
    }

    private let defaults: UserDefaults

    public init(defaults: UserDefaults) {
        self.defaults = defaults
    }

    /// 起動したら全画面表示を始めるか。決めていなければ始める (ログイン時の起動と合わせて、人の操作なしで表示させるため)。
    public var startsFullscreenOnLaunch: Bool {
        get {
            defaults.object(forKey: Key.startsFullscreenOnLaunch) == nil
                || defaults.bool(forKey: Key.startsFullscreenOnLaunch)
        }
        nonmutating set { defaults.set(newValue, forKey: Key.startsFullscreenOnLaunch) }
    }

    /// 表示するディスプレイの UUID。nil は自動 (主ディスプレイ)。
    public var displayUUID: String? {
        get { text(Key.displayUUID) }
        nonmutating set { defaults.set(newValue, forKey: Key.displayUUID) }
    }

    // 以下は画面を作らない。`defaults write` か起動引数で渡す (docs/guide/display-app.md)。

    /// 状態を読むエージェントの URL。nil なら既定 (`RendererURL.defaultAgent`。http://127.0.0.1:27624)。
    public var agentURL: String? { text(Key.agentURL) }
    /// 同梱のものの代わりに読み込む renderer の URL (docs/decisions/0008)。
    public var rendererURL: String? { text(Key.rendererURL) }
    /// エージェントにつながず、モックの筋書きを流す (開発用)。
    public var mock: String? { text(Key.mock) }
    /// 画面を覆わず、ふつうのウィンドウで出す (開発用)。効くかどうかは `LaunchMode.windowStyle` が決める。
    public var windowed: Bool { defaults.bool(forKey: Key.windowed) }

    private func text(_ key: String) -> String? {
        guard let value = defaults.string(forKey: key), !value.isEmpty else { return nil }
        return value
    }
}

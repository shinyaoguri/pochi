import Foundation

/// 表示専用ユーザーのセッションで、閉じられない全画面にするかどうか (docs/decisions/0046)。
///
/// `pochi display-user on` が置く LaunchAgent は、どのユーザーのログインでも読み込まれる。
/// そこで LaunchAgent は `--kiosk-user <名前>` を渡し、アプリがログイン中のユーザーと比べて決める。
public enum LaunchMode: Equatable, Sendable {
    /// ふつうの起動 (Finder・ログイン項目・`open`)。Esc で全画面を終え、メニューバーに常駐する
    case normal
    /// 専用ユーザーのセッション。全画面を終えず、Esc は保守の出口 (管理者の認証からログアウト) になる
    case kiosk(user: String)
    /// LaunchAgent が専用ユーザー以外のセッションで起こした。何も出さずに 0 で終わる
    /// (KeepAlive の `SuccessfulExit: false` は、0 で終わったものを起こし直さない)
    case notForThisUser(kioskUser: String)
    /// `--kiosk-user` の値が無い。LaunchAgent の誤りなので、どのユーザーでも何も出さずに 0 で終わる
    /// (0 以外で終わると、すべてのユーザーのセッションで 10 秒ごとに起こし直される)
    case invalid(reason: String)
}

public enum KioskPolicy {
    /// LaunchAgent が渡す引数。`--kiosk-user <名前>` と `--kiosk-user=<名前>` を受け付ける。
    public static let argument = "--kiosk-user"

    /// 起動引数とログイン中のユーザーの短い名前から、起動のしかたを決める。
    ///
    /// 名前は大文字小文字まで一致したときだけ専用ユーザーとみなす。LaunchAgent は pochi が書くので食い違わず、
    /// 違うユーザーを閉じ込めるほうへ倒さないため。
    public static func mode(arguments: [String], userName: String) -> LaunchMode {
        var value: String?
        var index = arguments.startIndex
        while index < arguments.endIndex {
            let arg = arguments[index]
            if arg == argument {
                let next = arguments.index(after: index)
                guard next < arguments.endIndex, !arguments[next].hasPrefix("-") else {
                    return .invalid(reason: "\(argument) に名前がありません")
                }
                value = arguments[next]
                index = arguments.index(after: next)
                continue
            }
            if arg.hasPrefix(argument + "=") {
                value = String(arg.dropFirst(argument.count + 1))
            }
            index = arguments.index(after: index)
        }
        guard let value else { return .normal }
        guard !value.isEmpty else { return .invalid(reason: "\(argument) に名前がありません") }
        return value == userName ? .kiosk(user: value) : .notForThisUser(kioskUser: value)
    }
}

extension LaunchMode {
    public var isKiosk: Bool {
        if case .kiosk = self { return true }
        return false
    }

    /// Esc で何をするか。
    public var escapeAction: EscapeAction { isKiosk ? .requestMaintenance : .exitFullscreen }

    /// アプリの終了の要求 (⌘Q・メニュー・AppleScript の quit など) を通すか。
    ///
    /// キオスクでは、ログアウト・再起動・電源断の途中 (sessionEnding) だけ通す。そこで取り消すと、ログアウトを妨げる。
    public func allowsTermination(sessionEnding: Bool) -> Bool {
        !isKiosk || sessionEnding
    }

    /// ウィンドウが前面にある間の見せ方。
    public var presentation: Presentation {
        isKiosk ? .kiosk : .normal
    }
}

public enum EscapeAction: Equatable, Sendable {
    /// 全画面表示を終える (アプリはメニューバーに残る)
    case exitFullscreen
    /// 管理者の認証を求め、通ればこのセッションからログアウトする
    case requestMaintenance
}

/// 全画面の間に隠す・止めるもの。AppKit の `NSApplication.PresentationOptions` へ写す (PochiDisplay 側)。
public struct Presentation: OptionSet, Hashable, Sendable {
    public let rawValue: Int
    public init(rawValue: Int) { self.rawValue = rawValue }

    public static let hideDock = Presentation(rawValue: 1 << 0)
    public static let hideMenuBar = Presentation(rawValue: 1 << 1)
    /// ⌘Tab などのアプリの切り替え
    public static let disableProcessSwitching = Presentation(rawValue: 1 << 2)
    /// ⌥⌘Esc の強制終了のパネル
    public static let disableForceQuit = Presentation(rawValue: 1 << 3)
    /// 電源ボタンのパネルと、再起動・システム終了・ログアウトのメニュー
    public static let disableSessionTermination = Presentation(rawValue: 1 << 4)
    /// ⌘H でアプリを隠す
    public static let disableHideApplication = Presentation(rawValue: 1 << 5)
    /// Apple メニュー
    public static let disableAppleMenu = Presentation(rawValue: 1 << 6)

    public static let normal: Presentation = [.hideDock, .hideMenuBar]
    public static let kiosk: Presentation = [
        .hideDock, .hideMenuBar, .disableProcessSwitching, .disableForceQuit, .disableSessionTermination,
        .disableHideApplication, .disableAppleMenu,
    ]

    /// AppKit が受け付ける組み合わせか。受け付けない組み合わせを `presentationOptions` に入れると、例外で落ちる。
    /// 規則は `NSApplication.PresentationOptions` の文書のとおり (隠す側が先に要る)。
    public var isValid: Bool {
        if contains(.hideMenuBar) && !contains(.hideDock) { return false }
        if contains(.disableAppleMenu) && !contains(.hideMenuBar) { return false }
        if contains(.disableProcessSwitching) && !contains(.hideDock) { return false }
        return true
    }
}

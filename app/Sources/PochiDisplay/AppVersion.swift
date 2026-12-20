import Foundation

/// 画面右上のエージェントとは別に、起動中の表示アプリの版を示す。
struct AppVersion {
    static let current = AppVersion(Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String)

    let title: String

    init(_ version: String?) {
        if let version = version?.trimmingCharacters(in: .whitespacesAndNewlines), !version.isEmpty {
            title = "pochi v\(version)"
        } else {
            title = "pochi (バージョン不明)"
        }
    }
}

import Foundation

/// 起動元の pochi と同じ版を示す。
struct AppVersion {
    let title: String

    init(_ version: String?) {
        if let version = version?.trimmingCharacters(in: .whitespacesAndNewlines), !version.isEmpty {
            title = "pochi v\(version)"
        } else {
            title = "pochi (バージョン不明)"
        }
    }
}

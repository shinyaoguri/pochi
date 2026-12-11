import Foundation

/// 描画プロセスが落ちた・ページを読めなかったときに、読み直すまで待つ長さ。
///
/// 1 秒から倍にしていき、60 秒で頭打ちにする。落ち続ける renderer で CPU を使い切らないため。
/// 前の失敗から 5 分より長く動いていれば、1 秒からやり直す。
public struct RetryBackoff: Sendable {
    static let first: TimeInterval = 1
    static let limit: TimeInterval = 60
    static let stable: TimeInterval = 300

    private var next = first
    private var lastFailure: Date?

    public init() {}

    public mutating func delay(failedAt now: Date) -> TimeInterval {
        if let lastFailure, now.timeIntervalSince(lastFailure) > Self.stable { next = Self.first }
        lastFailure = now
        defer { next = min(next * 2, Self.limit) }
        return next
    }
}

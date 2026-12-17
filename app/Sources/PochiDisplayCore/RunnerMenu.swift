import Foundation

/// メニューバーに必要な情報だけを snapshot から取り出す。マシン全体の state は
/// ジョブの結果や設定の同期でも変わるので、ランナーの接続の判定には使わない。
public struct RunnerMenu: Equatable, Sendable {
    public enum Icon: Sendable { case idle, busy, partial, offline, unknown }

    public let icon: Icon
    public let summary: String
    public let rows: [String]

    public static let checking = RunnerMenu(icon: .unknown, summary: "ランナーを確認中…", rows: [])
    public static let unavailable = RunnerMenu(icon: .unknown, summary: "エージェントから状態を取得できません", rows: [])
    public static let mock = RunnerMenu(icon: .unknown, summary: "モック表示中（ランナーの確認は停止中）", rows: [])

    private struct Snapshot: Decodable {
        struct Runner: Decodable {
            let name: String
            let status: String
        }
        let type: String
        let v: Int
        let runners: [Runner]
    }

    private enum Status: String, CaseIterable {
        case busy, idle, offline, unknown

        var label: String {
            switch self {
            case .busy: "実行中"
            case .idle: "待機中"
            case .offline: "未接続"
            case .unknown: "未確認"
            }
        }
    }

    static func decode(_ data: Data) -> Self {
        guard let snapshot = try? JSONDecoder().decode(Snapshot.self, from: data),
            snapshot.type == "snapshot", snapshot.v == 1
        else { return .unavailable }

        var counts: [Status: Int] = [:]
        let rows = snapshot.runners.map { runner in
            let status = Status(rawValue: runner.status) ?? .unknown
            counts[status, default: 0] += 1
            return "\(runner.name)　\(status.label)"
        }
        guard !rows.isEmpty else { return Self(icon: .unknown, summary: "ランナー 0 台", rows: []) }

        let icon: Icon
        // ほかの枠のジョブが動いていても、未接続・未確認を隠さない。
        if let offline = counts[.offline] {
            icon = offline == rows.count ? .offline : .partial
        } else if counts[.unknown] != nil {
            icon = .unknown
        } else if counts[.busy] != nil {
            icon = .busy
        } else {
            icon = .idle
        }
        let details = Status.allCases.compactMap { status in
            counts[status].map { "\(status.label) \($0)" }
        }
        let summary = "ランナー \(rows.count) 台  ·  " + details.joined(separator: "  ")
        return Self(icon: icon, summary: summary, rows: rows)
    }

    /// renderer と同じ基準 URL から v1/state を解決する。
    public static func endpoint(_ agentURL: String?) -> URL {
        let base = agentURL.flatMap(RendererURL.webURL) ?? URL(string: "http://127.0.0.1:27624/")!
        return URL(string: "v1/state", relativeTo: base)!.absoluteURL
    }

    public static func read(
        from url: URL, fetch: @Sendable (URLRequest) async throws -> (Data, URLResponse)
    ) async -> Self {
        let request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 3)
        guard let (data, response) = try? await fetch(request),
            (response as? HTTPURLResponse)?.statusCode == 200
        else { return .unavailable }
        return decode(data)
    }
}

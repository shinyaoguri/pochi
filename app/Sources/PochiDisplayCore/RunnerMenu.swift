import Foundation

/// メニューバーに必要な情報だけを snapshot から取り出す。マシン全体の state は
/// ジョブの結果や設定の同期でも変わるので、ランナーの接続の判定には使わない。
public struct RunnerMenu: Equatable, Sendable {
    public enum Icon: Sendable { case idle, busy, partial, offline, unknown }

    public let icon: Icon
    public let heading: String
    public let rows: [Row]
    public let details: [Detail]

    public struct Detail: Equatable, Sendable {
        public let icon: Icon
        public let text: String
    }

    public struct Row: Equatable, Sendable {
        public let name: String
        public let status: Detail
        public var title: String { "\(name)　\(status.text)" }
    }

    public var summary: String {
        details.isEmpty ? heading : heading + "  ·  " + details.map(\.text).joined(separator: "  ")
    }

    public static let checking = RunnerMenu(icon: .unknown, heading: "ランナーを確認中…", rows: [], details: [])
    public static let unavailable = RunnerMenu(icon: .unknown, heading: "エージェントから状態を取得できません", rows: [], details: [])
    public static let mock = RunnerMenu(icon: .unknown, heading: "モック表示中（ランナーの確認は停止中）", rows: [], details: [])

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

        var icon: Icon {
            switch self {
            case .busy: .busy
            case .idle: .idle
            case .offline: .offline
            case .unknown: .unknown
            }
        }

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
            return Row(name: runner.name, status: Detail(icon: status.icon, text: status.label))
        }

        let icon: Icon
        // ほかの枠のジョブが動いていても、未接続・未確認を隠さない。
        if let offline = counts[.offline] {
            icon = offline == rows.count ? .offline : .partial
        } else if rows.isEmpty || counts[.unknown] != nil {
            icon = .unknown
        } else if counts[.busy] != nil {
            icon = .busy
        } else {
            icon = .idle
        }
        let details = Status.allCases.compactMap { status in
            counts[status].map { Detail(icon: status.icon, text: "\(status.label) \($0)") }
        }
        return Self(icon: icon, heading: "ランナー \(rows.count) 台", rows: rows, details: details)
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

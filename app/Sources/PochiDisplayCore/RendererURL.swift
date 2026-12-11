import Foundation

/// 設定から、WebView に読み込む URL を組み立てる。
public enum RendererURL {
    public struct Resolved: Equatable, Sendable {
        public let url: URL
        /// 使えずに既定へ戻した設定の説明 (記録に出す)。
        public let problems: [String]
    }

    public static func resolve(agentURL: String?, rendererURL: String?, mock: String?) -> Resolved {
        var problems: [String] = []
        var base = RendererBundle.indexURL
        if let rendererURL {
            if let url = webURL(rendererURL) {
                base = url
            } else {
                problems.append("rendererURL「\(rendererURL)」は http か https の URL ではないので、同梱の renderer を使います")
            }
        }
        var added: [URLQueryItem] = []
        if let agentURL {
            if webURL(agentURL) != nil {
                added.append(URLQueryItem(name: "agent", value: agentURL))
            } else {
                problems.append("agentURL「\(agentURL)」は http か https の URL ではないので、既定のエージェントを読みます")
            }
        }
        if let mock { added.append(URLQueryItem(name: "mock", value: mock)) }
        // rendererURL に書いてあるクエリは残し、同じ名前のものは設定の値で上書きする
        if !added.isEmpty {
            let names = Set(added.map(\.name))
            var components = URLComponents(url: base, resolvingAgainstBaseURL: false)!
            let kept = (components.queryItems ?? []).filter { !names.contains($0.name) }
            components.queryItems = kept + added
            base = components.url!
        }
        return Resolved(url: base, problems: problems)
    }

    private static func webURL(_ text: String) -> URL? {
        guard let url = URL(string: text), let scheme = url.scheme?.lowercased(), ["http", "https"].contains(scheme),
            let host = url.host(), !host.isEmpty
        else { return nil }
        return url
    }
}

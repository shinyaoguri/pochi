import Foundation

/// 設定から、WebView に読み込む URL を組み立てる。
///
/// 既定は同梱の一覧のページ (`peers.html?focus=self&agent=<エージェント>`) で、この Mac を大きく、仲間の Mac を帯に並べる
/// (docs/decisions/0065)。モックのときと、別の renderer を指定したときは、今までどおり 1 台分の renderer を開く。
public enum RendererURL {
    /// 既定のエージェント (この Mac の中の待ち受け。cmd/pochi/agent.go の defaultListen)。
    public static let defaultAgent = URL(string: "http://127.0.0.1:27624/")!

    public struct Resolved: Equatable, Sendable {
        public let url: URL
        /// 使えずに既定へ戻した設定の説明 (記録に出す)。
        public let problems: [String]
    }

    public static func resolve(agentURL: String?, rendererURL: String?, mock: String?) -> Resolved {
        var problems: [String] = []
        var base = RendererBundle.indexURL
        var custom = false
        if let rendererURL {
            if let url = webURL(rendererURL) {
                base = url
                custom = true
            } else {
                problems.append("rendererURL「\(rendererURL)」は http か https の URL ではないので、同梱の renderer を使います")
            }
        }
        var agent: String?
        if let agentURL {
            if webURL(agentURL) != nil {
                agent = agentURL
            } else {
                problems.append("agentURL「\(agentURL)」は http か https の URL ではないので、既定のエージェントを読みます")
            }
        }
        var added: [URLQueryItem] = []
        if !custom && mock == nil {
            // 一覧のページは読み先を同じオリジンとみなすので、既定のエージェントも書いて渡す
            base = RendererBundle.peersURL
            added.append(URLQueryItem(name: "focus", value: "self"))
            added.append(URLQueryItem(name: "agent", value: agent ?? defaultAgent.absoluteString))
        } else if let agent {
            added.append(URLQueryItem(name: "agent", value: agent))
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

    static func webURL(_ text: String) -> URL? {
        guard let url = URL(string: text), let scheme = url.scheme?.lowercased(), ["http", "https"].contains(scheme),
            let host = url.host(), !host.isEmpty
        else { return nil }
        return url
    }
}

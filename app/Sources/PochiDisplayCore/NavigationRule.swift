import Foundation

/// WebView の移動の制限。読み込んだ renderer のオリジンの外へは移動させない。
/// (移動だけの制限で、renderer がエージェントを読む fetch や SSE には掛からない)
public struct NavigationRule: Sendable {
    private let renderer: URL

    public init(renderer: URL) {
        self.renderer = renderer
    }

    public func allows(_ url: URL, isMainFrame: Bool) -> Bool {
        // プラグインが中に作る空の iframe (about:blank・about:srcdoc) は、親と同じ扱いになるので通す
        if !isMainFrame, url.scheme?.lowercased() == "about" { return true }
        return Self.origin(url) == Self.origin(renderer)
    }

    private static func origin(_ url: URL) -> [String] {
        let scheme = url.scheme?.lowercased() ?? ""
        let port = url.port ?? ["http": 80, "https": 443][scheme] ?? 0
        return [scheme, url.host()?.lowercased() ?? "", String(port)]
    }
}

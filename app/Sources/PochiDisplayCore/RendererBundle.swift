import Foundation

/// 同梱の renderer を `pochi://app/` で配るときの、URL とファイルの対応。
///
/// file:// で読むと ES modules の読み込みが断られ、オリジンも null になるので、カスタムスキームで配る (docs/decisions/0029)。
public struct RendererBundle: Sendable {
    public static let scheme = "pochi"
    public static let host = "app"
    /// エージェント (cmd/pochi/agent.go の displayAppOrigin) が既定で許可するオリジンと一致させる。
    public static let origin = "\(scheme)://\(host)"
    public static let indexURL = URL(string: "\(origin)/index.html")!
    /// 一覧のページ。表示アプリは、この Mac を大きく、仲間の Mac を帯に並べるのに使う (docs/decisions/0065)。
    public static let peersURL = URL(string: "\(origin)/peers.html")!

    public struct File: Equatable, Sendable {
        public let data: Data
        public let contentType: String
    }

    private let root: URL

    public init(root: URL) {
        self.root = root
    }

    /// url が指すファイルを返す。無い・外を指す・隠しファイル・ディレクトリなら nil (呼ぶ側は 404 にする)。
    public func file(for url: URL) -> File? {
        guard url.scheme?.lowercased() == Self.scheme, url.host()?.lowercased() == Self.host else { return nil }
        // 復号したあとのパスを検査する (%2e%2e や %2f で検査をすり抜けさせない)
        guard let path = url.path(percentEncoded: true).removingPercentEncoding, path.hasPrefix("/") else { return nil }
        let names = path == "/" ? ["index.html"] : path.dropFirst().components(separatedBy: "/")
        for name in names where name.isEmpty || name.hasPrefix(".") || name.contains("\\") || name.contains("\0") {
            return nil
        }
        let target = names.reduce(root) { $0.appending(path: $1, directoryHint: .notDirectory) }

        // リンクをたどった先が renderer の外なら配らない
        guard let realRoot = Self.realPath(root), let realTarget = Self.realPath(target),
            realTarget.hasPrefix(realRoot + "/"),
            // ディレクトリは読めずに nil になる
            let data = try? Data(contentsOf: URL(filePath: realTarget))
        else { return nil }
        return File(data: data, contentType: Self.contentType(forExtension: target.pathExtension))
    }

    static func contentType(forExtension ext: String) -> String {
        switch ext.lowercased() {
        case "html": "text/html; charset=utf-8"
        // module の読み込みは、JavaScript の MIME タイプでないと断られる
        case "js", "mjs": "text/javascript; charset=utf-8"
        case "css": "text/css; charset=utf-8"
        case "json": "application/json; charset=utf-8"
        case "wasm": "application/wasm"
        case "png": "image/png"
        case "jpg", "jpeg": "image/jpeg"
        case "gif": "image/gif"
        case "webp": "image/webp"
        case "svg": "image/svg+xml"
        case "woff2": "font/woff2"
        // 同梱したライブラリのライセンスと記録 (renderer/plugins/<id>/vendor/)
        case "md": "text/markdown; charset=utf-8"
        default: "application/octet-stream"
        }
    }

    private static func realPath(_ url: URL) -> String? {
        guard let resolved = realpath(url.path(percentEncoded: false), nil) else { return nil }
        defer { free(resolved) }
        return String(cString: resolved)
    }
}

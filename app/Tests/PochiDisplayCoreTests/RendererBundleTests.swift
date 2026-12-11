import Foundation
import Testing

@testable import PochiDisplayCore

/// 一時ディレクトリに renderer のまねを作る。外側にも、読まれてはいけないファイルを置く。
private final class Fixture {
    let base: URL
    let bundle: RendererBundle

    init() throws {
        base = FileManager.default.temporaryDirectory.appending(path: "pochi-app-\(UUID().uuidString)")
        let root = base.appending(path: "renderer")
        try FileManager.default.createDirectory(at: root.appending(path: "runtime"), withIntermediateDirectories: true)
        let files = [
            "renderer/index.html": "<html>", "renderer/runtime/host.js": "export {}", "renderer/.secret": "hidden",
            "renderer/runtime/犬.png": "png", "outside.txt": "outside", "renderer-other.txt": "sibling",
        ]
        for (path, text) in files { try Data(text.utf8).write(to: base.appending(path: path)) }
        try FileManager.default.createSymbolicLink(
            at: root.appending(path: "link.txt"), withDestinationURL: base.appending(path: "outside.txt"))
        try FileManager.default.createSymbolicLink(
            at: root.appending(path: "up"), withDestinationURL: base)
        bundle = RendererBundle(root: root)
    }

    deinit { try? FileManager.default.removeItem(at: base) }
}

@Suite struct RendererBundleTests {
    @Test(arguments: [
        ("pochi://app/index.html", "<html>", "text/html; charset=utf-8"),
        ("pochi://app/", "<html>", "text/html; charset=utf-8"),
        ("pochi://app/index.html?mock=demo", "<html>", "text/html; charset=utf-8"),
        ("pochi://app/runtime/host.js", "export {}", "text/javascript; charset=utf-8"),
        ("pochi://app/runtime/%E7%8A%AC.png", "png", "image/png"),
    ])
    func servesBundledFiles(url: String, text: String, type: String) throws {
        let fixture = try Fixture()
        let file = try #require(fixture.bundle.file(for: URL(string: url)!))
        #expect(file.data == Data(text.utf8))
        #expect(file.contentType == type)
    }

    @Test(arguments: [
        "pochi://app/missing.js",
        "pochi://app/runtime",
        "pochi://app/runtime/",
        "pochi://app//index.html",
        "pochi://app/../outside.txt",
        "pochi://app/%2e%2e/outside.txt",
        "pochi://app/runtime/..%2f..%2foutside.txt",
        "pochi://app/../renderer-other.txt",
        "pochi://app/.secret",
        "pochi://app/link.txt",
        "pochi://app/up/outside.txt",
        "pochi://other/index.html",
        "https://app/index.html",
    ])
    func refusesEverythingElse(url: String) throws {
        let fixture = try Fixture()
        #expect(fixture.bundle.file(for: URL(string: url)!) == nil)
    }

    /// エージェントの既定の許可 (cmd/pochi/agent.go) と食い違うと、状態を読めなくなる。
    @Test func originMatchesAgentDefault() throws {
        let source = URL(filePath: #filePath).appending(path: "../../../../cmd/pochi/agent.go").standardizedFileURL
        let agent = try String(contentsOf: source, encoding: .utf8)
        #expect(agent.contains("displayAppOrigin = \"\(RendererBundle.origin)\""))
    }

    /// リポジトリの renderer/ にあるファイルは、すべて型が決まっている。
    @Test func knowsTypesOfStandardRenderer() throws {
        let renderer = URL(filePath: #filePath).appending(path: "../../../../renderer").standardizedFileURL
        let files = try #require(FileManager.default.enumerator(at: renderer, includingPropertiesForKeys: nil))
        var count = 0
        for case let file as URL in files where !file.pathExtension.isEmpty {
            count += 1
            #expect(
                RendererBundle.contentType(forExtension: file.pathExtension) != "application/octet-stream",
                "\(file.lastPathComponent)")
        }
        #expect(count > 0)
    }
}

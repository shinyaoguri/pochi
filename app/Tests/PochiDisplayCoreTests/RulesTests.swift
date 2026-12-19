import Foundation
import Testing

@testable import PochiDisplayCore

@Suite struct RendererURLTests {
    private func resolve(agent: String? = nil, renderer: String? = nil, mock: String? = nil) -> RendererURL.Resolved {
        RendererURL.resolve(agentURL: agent, rendererURL: renderer, mock: mock)
    }

    /// 既定は同梱の一覧のページで、この Mac と仲間を同じ仕事部屋に描く。読み先は既定のエージェントも書いて渡す。
    @Test func defaultsToBundledPeersPage() {
        #expect(resolve() == .init(url: URL(string: "pochi://app/peers.html?focus=self&agent=http://127.0.0.1:27624/")!, problems: []))
        let url = resolve(agent: "http://127.0.0.1:9999").url
        #expect(url.path() == "/peers.html")
        #expect(URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems
            == [.init(name: "focus", value: "self"), .init(name: "agent", value: "http://127.0.0.1:9999")])
    }

    /// モックのときは、今までどおり 1 台分の renderer を開く。
    @Test func passesAgentAndMockAsQuery() {
        let url = resolve(agent: "http://127.0.0.1:9999", mock: "demo").url
        let items = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems
        #expect(items == [.init(name: "agent", value: "http://127.0.0.1:9999"), .init(name: "mock", value: "demo")])
        #expect(url.scheme == "pochi" && url.path() == "/index.html")
    }

    /// 値の中の & や # で、ほかのクエリを足せない。
    @Test func escapesValues() {
        let items = URLComponents(url: resolve(mock: "a&agent=http://evil#x").url, resolvingAgainstBaseURL: false)?.queryItems
        #expect(items == [.init(name: "mock", value: "a&agent=http://evil#x")])
    }

    @Test func replacesRendererAndKeepsItsQuery() {
        let url = resolve(renderer: "http://localhost:5173/?debug&mock=demo", mock: "offline").url
        #expect(url.absoluteString == "http://localhost:5173/?debug&mock=offline")
    }

    /// 別の renderer を指定したら、その URL をそのまま開く (一覧のページにはしない)。
    @Test func customRendererGetsAgentOnly() {
        let url = resolve(agent: "http://127.0.0.1:9999", renderer: "http://localhost:5173/").url
        #expect(url.absoluteString == "http://localhost:5173/?agent=http://127.0.0.1:9999")
    }

    @Test(arguments: ["file:///etc/passwd", "ftp://example.com/", "javascript:alert(1)", "localhost:5173", "http://", "なにか"])
    func fallsBackOnBadURLs(bad: String) {
        let resolved = resolve(agent: bad, renderer: bad)
        #expect(resolved.url == resolve().url)
        #expect(resolved.problems.count == 2)
    }
}

@Suite struct NavigationRuleTests {
    private let bundled = NavigationRule(renderer: RendererBundle.indexURL)

    @Test func staysInsideRendererOrigin() {
        #expect(bundled.allows(URL(string: "pochi://app/index.html?mock=demo")!, isMainFrame: true))
        #expect(!bundled.allows(URL(string: "pochi://other/")!, isMainFrame: true))
        #expect(!bundled.allows(URL(string: "https://example.com/")!, isMainFrame: true))
        #expect(!bundled.allows(URL(string: "https://example.com/")!, isMainFrame: false))
        #expect(!bundled.allows(URL(string: "file:///etc/passwd")!, isMainFrame: true))
    }

    @Test func allowsAboutOnlyInSubframes() {
        #expect(bundled.allows(URL(string: "about:srcdoc")!, isMainFrame: false))
        #expect(!bundled.allows(URL(string: "about:blank")!, isMainFrame: true))
    }

    @Test func comparesPorts() {
        let dev = NavigationRule(renderer: URL(string: "http://localhost:5173/")!)
        #expect(dev.allows(URL(string: "http://LOCALHOST:5173/a")!, isMainFrame: true))
        #expect(!dev.allows(URL(string: "http://localhost:5174/")!, isMainFrame: true))
        #expect(!dev.allows(URL(string: "https://localhost:5173/")!, isMainFrame: true))
        let web = NavigationRule(renderer: URL(string: "https://example.com/r/")!)
        #expect(web.allows(URL(string: "https://example.com:443/")!, isMainFrame: true))
    }
}

@Suite struct ScreenPickerTests {
    private let main = ScreenInfo(uuid: "A", name: "内蔵")
    private let external = ScreenInfo(uuid: "B", name: "外付け")

    @Test func usesSelectedOtherwiseMain() {
        #expect(ScreenPicker.pick(selected: "B", from: [main, external]) == external)
        #expect(ScreenPicker.pick(selected: nil, from: [main, external]) == main)
        // 選んだものが外れている
        #expect(ScreenPicker.pick(selected: "B", from: [main]) == main)
    }

    @Test func returnsNilWithoutScreens() {
        #expect(ScreenPicker.pick(selected: "B", from: []) == nil)
    }
}

@Suite struct RetryBackoffTests {
    @Test func doublesUpToLimit() {
        var backoff = RetryBackoff()
        let now = Date(timeIntervalSince1970: 0)
        let delays = (0..<8).map { _ in backoff.delay(failedAt: now) }
        #expect(delays == [1, 2, 4, 8, 16, 32, 60, 60])
    }

    @Test func startsOverAfterStablePeriod() {
        var backoff = RetryBackoff()
        let start = Date(timeIntervalSince1970: 0)
        _ = backoff.delay(failedAt: start)
        #expect(backoff.delay(failedAt: start + 300) == 2)  // ちょうど 5 分はまだ続き
        #expect(backoff.delay(failedAt: start + 601) == 1)
    }
}

@Suite struct DisplaySettingsTests {
    private func withSettings(_ body: (DisplaySettings, UserDefaults) -> Void) throws {
        let name = "pochi-test-\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: name))
        defer { defaults.removePersistentDomain(forName: name) }
        body(DisplaySettings(defaults: defaults), defaults)
    }

    @Test func startsFullscreenUnlessTurnedOff() throws {
        try withSettings { settings, _ in
            #expect(settings.startsFullscreenOnLaunch)
            settings.startsFullscreenOnLaunch = false
            #expect(!settings.startsFullscreenOnLaunch)
            settings.startsFullscreenOnLaunch = true
            #expect(settings.startsFullscreenOnLaunch)
        }
    }

    @Test func clearsDisplayAndIgnoresEmptyText() throws {
        try withSettings { settings, defaults in
            settings.displayUUID = "A"
            #expect(settings.displayUUID == "A")
            settings.displayUUID = nil
            #expect(settings.displayUUID == nil)
            defaults.set("", forKey: "agentURL")
            #expect(settings.agentURL == nil)
        }
    }

    /// 起動引数の `-windowed YES` は、文字列の "YES" として入る。
    @Test func windowedIsOffUnlessAsked() throws {
        try withSettings { settings, defaults in
            #expect(!settings.windowed)
            defaults.set("YES", forKey: "windowed")
            #expect(settings.windowed)
            defaults.set("NO", forKey: "windowed")
            #expect(!settings.windowed)
        }
    }
}

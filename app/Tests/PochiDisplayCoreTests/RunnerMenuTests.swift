import Foundation
import Testing

@testable import PochiDisplayCore

@Suite struct RunnerMenuTests {
    private func snapshot(_ statuses: [String]) -> Data {
        let rows = statuses.enumerated().map { index, status in
            #"{"name":"mac-\#(index)","status":"\#(status)","job":null}"#
        }
        return Data(#"{"type":"snapshot","v":1,"state":"idle","runners":[\#(rows.joined(separator: ","))]}"#.utf8)
    }

    @Test func summarizesEveryRunner() {
        let cases: [([String], RunnerMenu.Icon)] = [
            ([], .unknown), (["idle"], .idle), (["busy", "idle"], .busy),
            (["offline", "offline"], .offline), (["offline", "busy"], .partial),
            (["unknown", "offline"], .partial), (["busy", "unknown"], .unknown),
            (["future", "idle"], .unknown),
        ]
        for (statuses, expected) in cases {
            let menu = RunnerMenu.decode(snapshot(statuses))
            #expect(menu.icon == expected, "\(statuses)")
        }
    }

    @Test func menuKeepsNamesAndShowsWhichRunnerNeedsAttention() {
        let menu = RunnerMenu.decode(snapshot(["busy", "idle", "offline", "future"]))
        #expect(menu.summary == "ランナー 4 台  ·  実行中 1  待機中 1  未接続 1  未確認 1")
        #expect(menu.rows.map(\.title) == ["mac-0　実行中", "mac-1　待機中", "mac-2　未接続", "mac-3　未確認"])
        #expect(menu.details.map(\.icon) == [.busy, .idle, .offline, .unknown])
        #expect(menu.rows.map(\.status.icon) == [.busy, .idle, .offline, .unknown])
        #expect(RunnerMenu.decode(snapshot([])).summary == "ランナー 0 台")
    }

    @Test func badResponsesCannotLookHealthy() {
        for body in ["{}", "bad", #"{"type":"snapshot","v":2,"runners":[]}"#,
            #"{"type":"snapshot","v":1,"runners":[{"status":"idle"}]}"#]
        {
            #expect(RunnerMenu.decode(Data(body.utf8)) == .unavailable)
        }
    }

    @Test func recoversAfterFailureWithoutKeepingStaleRows() async {
        let url = URL(string: "http://127.0.0.1:27624/v1/state")!
        let data = snapshot(["idle"])
        for code in [200, 503, 0, 200] {
            let menu = await RunnerMenu.read(from: url) { request in
                #expect(request.url == url)
                #expect(request.cachePolicy == .reloadIgnoringLocalCacheData)
                guard code != 0 else { throw URLError(.timedOut) }
                return (data, HTTPURLResponse(url: url, statusCode: code, httpVersion: nil, headerFields: nil)!)
            }
            #expect(menu == (code == 200 ? RunnerMenu.decode(data) : .unavailable))
        }
    }

    @Test func usesRendererBaseURL() {
        #expect(RunnerMenu.endpoint(nil).absoluteString == "http://127.0.0.1:27624/v1/state")
        #expect(RunnerMenu.endpoint("http://localhost:9191/base/").absoluteString == "http://localhost:9191/base/v1/state")
        #expect(RunnerMenu.endpoint("file:///etc/") == RunnerMenu.endpoint(nil))
    }
}

import Foundation
import Testing

@testable import PochiKit

@Suite("MachineState")
struct MachineStateTests {
    /// docs/design/state-protocol.md の「状態の語彙」の表を写したもの (状態, フォールバック先)。
    static let vocabulary: [(raw: String, fallback: String?)] = [
        ("idle", nil),
        ("picking_up", "working"),
        ("working", nil),
        ("success", "idle"),
        ("failure", "idle"),
        ("cancelled", "failure"),
        ("offline", "idle"),
        ("syncing", "idle"),
        ("error", "offline"),
    ]

    @Test("生値が状態プロトコルの表と過不足なく一致する")
    func rawValuesMatchProtocol() {
        #expect(MachineState.allCases.map(\.rawValue).sorted() == Self.vocabulary.map(\.raw).sorted())
    }

    @Test("フォールバック先が状態プロトコルの表と一致する", arguments: vocabulary)
    func fallbackMatchesProtocol(raw: String, fallback: String?) throws {
        let state = try #require(MachineState(rawValue: raw))
        #expect(state.fallback?.rawValue == fallback)
    }

    @Test("JSON にすると生値の文字列になり、往復で元に戻る", arguments: MachineState.allCases)
    func jsonRoundTrip(state: MachineState) throws {
        let data = try JSONEncoder().encode([state])
        #expect(String(decoding: data, as: UTF8.self) == "[\"\(state.rawValue)\"]")
        #expect(try JSONDecoder().decode([MachineState].self, from: data) == [state])
    }

    @Test("フォールバックをたどると必ず終端に届く", arguments: MachineState.allCases)
    func fallbackChainTerminates(state: MachineState) {
        var visited: Set<MachineState> = [state]
        var current = state
        while let next = current.fallback {
            // 同じ状態を 2 度通るなら循環している (無限ループにしないよう、そこで打ち切る)
            guard visited.insert(next).inserted else {
                Issue.record("\(state.rawValue) のフォールバックが \(next.rawValue) で循環する")
                return
            }
            current = next
        }
        #expect(current.fallback == nil)
    }

    @Test(
        "未知の文字列・表記ゆれのデコードは失敗する",
        arguments: ["unknown", "pickingUp", "Idle", "canceled", ""]
    )
    func decodingUnknownStateFails(raw: String) {
        let data = Data("[\"\(raw)\"]".utf8)
        #expect(throws: DecodingError.self) {
            try JSONDecoder().decode([MachineState].self, from: data)
        }
    }
}

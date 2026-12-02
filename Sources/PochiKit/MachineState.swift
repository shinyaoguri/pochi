/// マシン全体の状態。状態プロトコルの「状態の語彙」(docs/design/state-protocol.md) に対応する。
///
/// 生値は `snapshot` の `state` に載る文字列そのもの。語彙を変えるときは state-protocol.md の表と一緒に直す。
public enum MachineState: String, Codable, CaseIterable, Sendable {
    /// ジョブ待ち
    case idle
    /// ジョブを受け取った直後
    case pickingUp = "picking_up"
    /// ジョブ実行中
    case working
    /// ジョブが成功した直後
    case success
    /// ジョブが失敗した直後
    case failure
    /// ジョブがキャンセルされた直後
    case cancelled
    /// すべてのランナーが GitHub に接続していない
    case offline
    /// 設定を反映中
    case syncing
    /// 設定の反映に失敗、last-known-good で動作中
    case error

    /// 見た目の割り当てが無いときに代わりに使う、近い状態。これ以上たどれない状態では `nil`。
    public var fallback: MachineState? {
        switch self {
        case .idle, .working: nil
        case .pickingUp: .working
        case .success, .failure, .offline, .syncing: .idle
        case .cancelled: .failure
        case .error: .offline
        }
    }
}

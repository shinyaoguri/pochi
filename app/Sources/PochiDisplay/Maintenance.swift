import AppKit
import Security

/// 表示専用ユーザーのセッションの、保守の出口 (docs/decisions/0046)。
///
/// Esc で管理者の認証を求め、通ればこのセッションからログアウトする。デスクトップには戻さない。
/// ジョブと監視は LaunchDaemon なので、ログアウトしても続く。
@MainActor
final class Maintenance {
    /// 認証の画面を出している間。前面の取り戻しを止める (認証の画面を隠さないように)。
    private(set) var inProgress = false

    /// 認証が始まる・終わる (通らなかった・ログアウトを頼めなかった) とき。
    var onBegin: () -> Void = {}
    var onCancel: () -> Void = {}
    /// ログアウトを頼む直前。アプリの終了を通すようにする。
    var onLogout: () -> Void = {}

    func request() {
        guard !inProgress else { return }
        inProgress = true
        logger.notice("保守のため、管理者の認証を求めます (Esc)")
        onBegin()
        Task.detached {
            let authorized = Self.authenticateAdministrator()
            await self.finish(authorized: authorized)
        }
    }

    private func finish(authorized: Bool) {
        inProgress = false
        guard authorized else {
            logger.notice("管理者の認証が通らなかったので、全画面表示を続けます")
            onCancel()
            return
        }
        logger.notice("管理者が認証したので、このセッションからログアウトします")
        onLogout()
        do {
            try Self.requestLogout()
        } catch {
            logger.error("ログアウトを頼めません: \(error, privacy: .public)")
            onCancel()
        }
    }

    /// 管理者の名前とパスワードを求める (system.privilege.admin)。認証の画面は SecurityAgent が出し、待つ間は戻らない。
    nonisolated static func authenticateAdministrator() -> Bool {
        var ref: AuthorizationRef?
        guard AuthorizationCreate(nil, nil, [], &ref) == errAuthorizationSuccess, let ref else { return false }
        defer { AuthorizationFree(ref, [.destroyRights]) }
        let prompt = "pochi の全画面表示を終えて、このセッションからログアウトします。"
        let status = kAuthorizationRightExecute.withCString { right in
            kAuthorizationEnvironmentPrompt.withCString { promptKey in
                prompt.withCString { text in
                    var rightItem = AuthorizationItem(name: right, valueLength: 0, value: nil, flags: 0)
                    var promptItem = AuthorizationItem(
                        name: promptKey, valueLength: strlen(text), value: UnsafeMutableRawPointer(mutating: text), flags: 0)
                    return withUnsafeMutablePointer(to: &rightItem) { rightPointer in
                        withUnsafeMutablePointer(to: &promptItem) { promptPointer in
                            var rights = AuthorizationRights(count: 1, items: rightPointer)
                            var environment = AuthorizationEnvironment(count: 1, items: promptPointer)
                            return AuthorizationCopyRights(ref, &rights, &environment, [.interactionAllowed, .extendRights], nil)
                        }
                    }
                }
            }
        }
        return status == errAuthorizationSuccess
    }

    /// loginwindow にログアウトを頼む (確かめの画面を出さない kAEReallyLogOut)。
    nonisolated static func requestLogout() throws {
        let loginwindow = NSAppleEventDescriptor(bundleIdentifier: "com.apple.loginwindow")
        let event = NSAppleEventDescriptor(
            eventClass: AEEventClass(kCoreEventClass), eventID: reallyLogOut, targetDescriptor: loginwindow,
            returnID: AEReturnID(kAutoGenerateReturnID), transactionID: AETransactionID(kAnyTransactionID))
        _ = try event.sendEvent(options: [.noReply], timeout: 10)
    }

    /// AERegistry.h の kAEReallyLogOut ('rlgo')。
    nonisolated static let reallyLogOut: AEEventID = 0x726c_676f
}

import ServiceManagement

/// ログイン時の起動 (SMAppService)。登録の正本はシステム設定の「ログイン項目」なので、状態は毎回そこへ尋ねる。
@MainActor
final class LoginItem {
    /// 直前の操作の失敗。メニューに出す。
    private(set) var problem: String?

    var isEnabled: Bool { SMAppService.mainApp.status == .enabled }
    var needsApproval: Bool { SMAppService.mainApp.status == .requiresApproval }

    func toggle() {
        problem = nil
        if needsApproval {
            SMAppService.openSystemSettingsLoginItems()
            return
        }
        do {
            if isEnabled {
                try SMAppService.mainApp.unregister()
            } else {
                try SMAppService.mainApp.register()
            }
        } catch {
            logger.error("ログイン項目を変えられません: \(error, privacy: .public)")
            problem = "ログイン項目を変えられません: \(error.localizedDescription)"
        }
    }
}

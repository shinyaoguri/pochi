import Foundation
import PochiDisplayCore
import Security
import ServiceManagement

private final class ProgressReceiver: NSObject, PochiProgress {
    let receive: @MainActor @Sendable (String) -> Void
    init(_ receive: @escaping @MainActor @Sendable (String) -> Void) { self.receive = receive }
    func progress(_ event: String) { DispatchQueue.main.async { [receive] in receive(event) } }
}

/// アプリの署名が導入機能を含む版でだけ利用する。管理者認証は OS に任せる。
@MainActor
final class SetupClient {
    static let team = Bundle.main.object(forInfoDictionaryKey: "PochiSetupTeam") as? String
    private let service = SMAppService.daemon(plistName: SetupService.name + ".plist")
    private var connection: NSXPCConnection?
    private var authorization: AuthorizationRef?
    private var attempt = UUID()

    static func prepareService(
        status: () -> SMAppService.Status, register: () throws -> Void
    ) throws -> SMAppService.Status {
        // 初回は plist があっても登録レコードが無く、.notFound が返ることがある。
        let initial = status()
        guard initial == .notRegistered || initial == .notFound else { return initial }
        do {
            try register()
        } catch {
            // 登録時にエラーが返っても、OS が承認待ちなら設定画面に案内する。
            if status() == .requiresApproval { return .requiresApproval }
            throw error
        }
        return status()
    }

    func start(
        org: String, kiosk: Bool, displayOnly: Bool,
        progress: @escaping @MainActor @Sendable (String) -> Void,
        completion: @escaping @MainActor @Sendable (Int32) -> Void
    ) {
        guard connection == nil, SetupFlow.valid(org), let team = Self.team, !team.isEmpty,
            Bundle.main.bundlePath == "/Applications/pochi.app"
        else {
            completion(4)
            return
        }
        do {
            let status = try Self.prepareService(status: { service.status }, register: service.register)
            if status == .requiresApproval {
                SMAppService.openSystemSettingsLoginItems()
                completion(5)
                return
            }
            guard status == .enabled else {
                logger.error("導入用ヘルパーの登録後の状態: \(status.rawValue, privacy: .public)")
                completion(4)
                return
            }
        } catch {
            logger.error("導入用ヘルパーの登録エラー: \((error as NSError).code, privacy: .public)")
            completion(4)
            return
        }
        guard let data = authorize() else {
            cleanUp()
            completion(2)
            return
        }
        let id = UUID()
        attempt = id
        let xpc = NSXPCConnection(machServiceName: SetupService.name, options: .privileged)
        connection = xpc
        xpc.setCodeSigningRequirement(
            SetupService.requirement(team: team, identifier: SetupService.name))
        xpc.remoteObjectInterface = NSXPCInterface(with: PochiInstaller.self)
        xpc.exportedInterface = NSXPCInterface(with: PochiProgress.self)
        xpc.exportedObject = ProgressReceiver { [weak self] line in
            if self?.attempt == id { progress(line) }
        }
        let finish: @Sendable (Int32) -> Void = { [weak self] code in
            DispatchQueue.main.async {
                guard let self, self.attempt == id else { return }
                self.cleanUp()
                completion(code)
            }
        }
        xpc.invalidationHandler = { finish(1) }
        xpc.interruptionHandler = { finish(1) }
        xpc.resume()
        guard
            let installer = xpc.remoteObjectProxyWithErrorHandler({ _ in finish(1) }) as? PochiInstaller
        else {
            finish(1)
            return
        }
        installer.install(
            org, kiosk: kiosk, displayOnly: displayOnly, authorization: data, reply: finish)
    }

    private func authorize() -> Data? {
        var ref: AuthorizationRef?
        guard AuthorizationCreate(nil, nil, [], &ref) == errAuthorizationSuccess, let ref else {
            return nil
        }
        authorization = ref
        let status = kAuthorizationRightExecute.withCString { name in
            var item = AuthorizationItem(name: name, valueLength: 0, value: nil, flags: 0)
            return withUnsafeMutablePointer(to: &item) {
                var rights = AuthorizationRights(count: 1, items: $0)
                return AuthorizationCopyRights(
                    ref, &rights, nil, [.interactionAllowed, .extendRights], nil)
            }
        }
        var form = AuthorizationExternalForm()
        guard status == errAuthorizationSuccess,
            AuthorizationMakeExternalForm(ref, &form) == errAuthorizationSuccess
        else { return nil }
        return withUnsafeBytes(of: &form) { Data($0) }
    }

    private func cleanUp() {
        attempt = UUID()
        connection?.invalidate()
        connection = nil
        if let authorization { AuthorizationFree(authorization, [.destroyRights]) }
        authorization = nil
        do { try service.unregister() } catch { logger.error("導入用ヘルパーの登録を解除できません") }
    }
}

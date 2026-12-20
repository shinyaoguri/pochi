// 初回導入の間だけ登録する LaunchDaemon。入力は署名したアプリからの org と表示の選択に限る。
import CryptoKit
import Foundation
import Security
import SystemConfiguration

private func approved(_ data: Data) -> Bool {
    var form = AuthorizationExternalForm()
    guard data.count == MemoryLayout.size(ofValue: form) else { return false }
    _ = withUnsafeMutableBytes(of: &form) { data.copyBytes(to: $0) }
    var auth: AuthorizationRef?
    guard AuthorizationCreateFromExternalForm(&form, &auth) == errAuthorizationSuccess, let auth
    else { return false }
    defer { AuthorizationFree(auth, [.destroyRights]) }
    return kAuthorizationRightExecute.withCString { name in
        var item = AuthorizationItem(name: name, valueLength: 0, value: nil, flags: 0)
        return withUnsafeMutablePointer(to: &item) {
            var rights = AuthorizationRights(count: 1, items: $0)
            return AuthorizationCopyRights(auth, &rights, nil, [], nil) == errAuthorizationSuccess
        }
    }
}

// OS が返すコンソール利用者と XPC の実効 UID の両方を確認する。
private func administrator(_ uid: uid_t) -> String? {
    var consoleUID: uid_t = 0
    guard uid != 0, let name = SCDynamicStoreCopyConsoleUser(nil, &consoleUID, nil) as String?,
        uid == consoleUID, name != "pochi-display"
    else { return nil }
    var id = uuid_t(0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
    var admin = id
    var member: Int32 = 0
    guard mbr_uid_to_uuid(uid, &id) == 0, mbr_gid_to_uuid(80, &admin) == 0,
        mbr_check_membership(&id, &admin, &member) == 0, member == 1
    else { return nil }
    return name
}

private final class Installer: NSObject, PochiInstaller {
    weak var connection: NSXPCConnection?

    func install(
        _ org: String, kiosk: Bool, displayOnly: Bool, authorization: Data,
        reply: @escaping (Int32) -> Void
    ) {
        guard !displayOnly || kiosk, let connection, SetupFlow.valid(org),
            let admin = administrator(connection.effectiveUserIdentifier),
            approved(authorization), let client = connection.remoteObjectProxy as? PochiProgress
        else {
            reply(2)
            return
        }
        // アプリの置き場は管理者が変更できる。実行するバイト列をビルド時に固定し、
        // 検証した同じ内容を root だけが入れる場所に書いてから起動する。
        let work = URL(fileURLWithPath: "/private/var/root").appendingPathComponent(
            "pochi-" + UUID().uuidString)
        do {
            let source = URL(fileURLWithPath: "/Applications/pochi.app/Contents/MacOS/pochi")
            let data = try Data(contentsOf: source, options: .uncached)
            guard
                SHA256.hash(data: data).map({ String(format: "%02x", $0) }).joined()
                    == InstallerBuild.digest
            else {
                reply(2)
                return
            }
            let fm = FileManager.default
            try fm.createDirectory(
                at: work, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
            defer { try? fm.removeItem(at: work) }
            let bin = work.appendingPathComponent("pochi")
            try data.write(to: bin, options: .withoutOverwriting)
            try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: bin.path)
            let environment = [
                "SUDO_USER": admin, "HOME": "/var/root", "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
            ]
            if !displayOnly {
                let child = Process()
                child.executableURL = URL(fileURLWithPath: "/bin/launchctl")
                child.arguments = [
                    "asuser", String(connection.effectiveUserIdentifier), bin.path, "app-setup", org,
                ]
                child.environment = environment
                child.currentDirectoryURL = work
                let pipe = Pipe()
                child.standardOutput = pipe
                child.standardError = FileHandle.nullDevice
                child.standardInput = FileHandle.nullDevice
                try child.run()
                var flow = SetupFlow()
                var buffer = Data()
                while true {
                    let bytes = pipe.fileHandleForReading.availableData
                    if bytes.isEmpty { break }
                    buffer.append(bytes)
                    while let end = buffer.firstIndex(of: 10) {
                        let line = String(decoding: buffer[..<end], as: UTF8.self)
                        buffer.removeSubrange(...end)
                        flow.accept(line)
                        client.progress(flow.event?.rawValue ?? "failed")
                    }
                }
                child.waitUntilExit()
                guard buffer.isEmpty, flow.succeeded(exitCode: child.terminationStatus) else {
                    reply(1)
                    return
                }
            }
            if kiosk {
                let display = Process()
                display.executableURL = bin
                display.arguments = ["app-display", org]
                display.environment = environment
                display.standardInput = FileHandle.nullDevice
                let output = Pipe()
                display.standardOutput = output
                display.standardError = FileHandle.nullDevice
                try display.run()
                let data = output.fileHandleForReading.readDataToEndOfFile()
                display.waitUntilExit()
                guard display.terminationStatus == 0 else {
                    reply(3)
                    return
                }
                if !data.isEmpty {
                    let name = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .newlines)
                    guard SetupFlow.enrollment(name) else {
                        reply(3)
                        return
                    }
                    client.progress(name)
                    reply(6)
                    return
                }
            }
            reply(0)
        } catch { reply(1) }
    }
}

private final class Delegate: NSObject, NSXPCListenerDelegate {
    func listener(_ listener: NSXPCListener, shouldAcceptNewConnection connection: NSXPCConnection)
        -> Bool
    {
        let installer = Installer()
        installer.connection = connection
        connection.setCodeSigningRequirement(
            SetupService.requirement(
                team: InstallerBuild.team, identifier: "io.github.shinyaoguri.pochi.display"))
        connection.exportedInterface = NSXPCInterface(with: PochiInstaller.self)
        connection.exportedObject = installer
        connection.remoteObjectInterface = NSXPCInterface(with: PochiProgress.self)
        connection.resume()
        return true
    }
}

guard geteuid() == 0, !InstallerBuild.team.isEmpty else { exit(1) }
private let delegate = Delegate()
let listener = NSXPCListener(machServiceName: SetupService.name)
listener.delegate = delegate
listener.resume()
dispatchMain()

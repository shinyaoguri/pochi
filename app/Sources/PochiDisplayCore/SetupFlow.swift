import Foundation

/// 通信断だけで初回導入に入らない。中断の印は再開を提案するためだけに使う。
public enum SetupLaunch: Sendable {
    case new, resume, installed, unknown
    public enum Presence {
        case missing, present, unknown
        public static func probe(_ path: String, directory: Bool) -> Self {
            var info = stat()
            if lstat(path, &info) != 0 { return errno == ENOENT ? .missing : .unknown }
            return info.st_mode & S_IFMT == (directory ? S_IFDIR : S_IFREG) ? .present : .unknown
        }
    }

    public static func decide(binary: Presence, data: Presence, pending: Bool) -> Self {
        if binary == .unknown || data == .unknown { return .unknown }
        if pending { return .resume }
        if binary == .missing && data == .missing { return .new }
        if binary == .present && data == .present { return .installed }
        return .unknown
    }
}

public struct SetupFlow: Sendable {
    public enum Event: String, Sendable {
        case check, install, environment, github, verify, login, conflict, busy, denied, invalid,
            failed, done
    }
    public private(set) var event: Event?
    public private(set) var stage: Event?
    public init() {}

    public static func enrollment(_ name: String) -> Bool {
        name.hasPrefix("pochi-") && name.utf8.count == 22
            && name.dropFirst(6).utf8.allSatisfy { (97...102).contains($0) || (48...57).contains($0) }
    }

    public static func valid(_ org: String) -> Bool {
        (1...39).contains(org.utf8.count) && !org.contains("--") && !org.hasPrefix("-")
            && !org.hasSuffix("-")
            && org.utf8.allSatisfy {
                (65...90).contains($0) || (97...122).contains($0) || (48...57).contains($0) || $0 == 45
            }
    }

    // ADR-0377。未知の語や順序のずれを成功と解釈しない。
    public mutating func accept(_ line: String) {
        guard let next = Event(rawValue: line) else {
            event = .failed
            return
        }
        switch (event, next) {
        case (nil, .check), (.check, .install), (.install, .environment), (.environment, .github),
            (.github, .verify):
            stage = next
        case (.check, .denied), (.check, .invalid), (.check, .busy), (.check, .conflict),
            (.environment, .login), (.verify, .done):
            break
        default:
            event = .failed
            return
        }
        event = next
    }

    public func succeeded(exitCode: Int32) -> Bool {
        event == .done && exitCode == 0
    }
}

/// ヘルパーとアプリが共有する唯一の XPC インターフェース。パスや任意の引数は渡さない。
@objc(PochiInstaller) public protocol PochiInstaller {
    func install(
        _ org: String, kiosk: Bool, displayOnly: Bool, authorization: Data,
        reply: @escaping (Int32) -> Void)
}
@objc(PochiProgress) public protocol PochiProgress {
    func progress(_ event: String)
}

public enum SetupService {
    public static let name = "io.github.shinyaoguri.pochi.installer"
    public static func requirement(team: String, identifier: String) -> String {
        "anchor apple generic and certificate leaf[subject.OU] = \"\(team)\" and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and identifier \"\(identifier)\""
    }
}

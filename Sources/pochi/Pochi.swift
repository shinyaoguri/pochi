import ArgumentParser
import Foundation
import PochiKit

@main
struct Pochi: ParsableCommand {
    static let configuration = CommandConfiguration(
        commandName: "pochi",
        abstract: "macOS で動く GitHub Actions のセルフホストランナーを構築・運用する",
        version: PochiVersion.current,
        // サブコマンドは実装するマイルストーンで足す。空の殻を先に並べない
        subcommands: [Agent.self]
    )
}

struct Agent: ParsableCommand {
    static let configuration = CommandConfiguration(
        commandName: "agent",
        abstract: "常駐エージェントを起動する (未実装)"
    )

    func run() throws {
        FileHandle.standardError.write(Data("pochi agent はまだ実装されていません\n".utf8))
        throw ExitCode.failure
    }
}

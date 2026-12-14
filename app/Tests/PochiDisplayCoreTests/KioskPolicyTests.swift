import Testing

@testable import PochiDisplayCore

@Suite struct KioskPolicyTests {
    private let binary = "/Applications/pochi.app/Contents/MacOS/PochiDisplay"

    @Test func normalWithoutArgument() {
        #expect(KioskPolicy.mode(arguments: [binary], userName: "pochi-display") == .normal)
        // UserDefaults の起動引数 (-mock demo) は関係しない
        #expect(KioskPolicy.mode(arguments: [binary, "-mock", "demo"], userName: "so") == .normal)
    }

    @Test(arguments: [["--kiosk-user", "pochi-display"], ["--kiosk-user=pochi-display"]])
    func kioskForThatUser(args: [String]) {
        #expect(KioskPolicy.mode(arguments: [binary] + args, userName: "pochi-display") == .kiosk(user: "pochi-display"))
    }

    @Test func otherUsersAreLeftAlone() {
        let mode = KioskPolicy.mode(arguments: [binary, "--kiosk-user", "pochi-display"], userName: "so")
        #expect(mode == .notForThisUser(kioskUser: "pochi-display"))
        #expect(!mode.isKiosk)
    }

    /// 大文字小文字が違うだけでも閉じ込めない。違うユーザーを閉じ込めるほうへ倒さない。
    @Test func comparesNameExactly() {
        let mode = KioskPolicy.mode(arguments: [binary, "--kiosk-user", "Pochi-Display"], userName: "pochi-display")
        #expect(mode == .notForThisUser(kioskUser: "Pochi-Display"))
    }

    @Test(arguments: [["--kiosk-user"], ["--kiosk-user="], ["--kiosk-user", "-mock", "demo"]])
    func missingNameIsInvalid(args: [String]) {
        let mode = KioskPolicy.mode(arguments: [binary] + args, userName: "pochi-display")
        guard case .invalid = mode else {
            Issue.record("invalid になるはず: \(mode)")
            return
        }
        #expect(!mode.isKiosk)
    }

    @Test func escapeAndTermination() {
        let normal = LaunchMode.normal
        #expect(normal.escapeAction == .exitFullscreen)
        #expect(normal.allowsTermination(sessionEnding: false))

        let kiosk = LaunchMode.kiosk(user: "pochi-display")
        #expect(kiosk.escapeAction == .requestMaintenance)
        #expect(!kiosk.allowsTermination(sessionEnding: false))
        // ログアウトの途中で取り消すと、ログアウトを妨げる
        #expect(kiosk.allowsTermination(sessionEnding: true))
    }

    @Test func presentations() {
        #expect(LaunchMode.normal.presentation == [.hideDock, .hideMenuBar])
        let kiosk = LaunchMode.kiosk(user: "pochi-display").presentation
        #expect(kiosk.contains([.disableProcessSwitching, .disableForceQuit, .disableSessionTermination]))
        #expect(Presentation.normal.isValid)
        #expect(kiosk.isValid)
    }

    @Test(arguments: [
        Presentation.hideMenuBar,
        [.hideDock, .disableAppleMenu],
        .disableProcessSwitching,
    ] as [Presentation])
    func rejectsCombinationsAppKitRefuses(options: Presentation) {
        #expect(!options.isValid)
    }
}

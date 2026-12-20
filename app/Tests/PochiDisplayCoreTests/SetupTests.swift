import Testing

@testable import PochiDisplayCore

@Suite struct SetupTests {
    @Test func locationDoesNotDependOnAgentHealth() {
        #expect(SetupLaunch.decide(binary: .missing, data: .missing, pending: false) == .new)
        #expect(SetupLaunch.decide(binary: .present, data: .present, pending: false) == .installed)
        #expect(SetupLaunch.decide(binary: .present, data: .missing, pending: false) == .unknown)
        #expect(SetupLaunch.decide(binary: .unknown, data: .present, pending: true) == .unknown)
        #expect(SetupLaunch.decide(binary: .present, data: .present, pending: true) == .resume)
    }
    @Test func onlyExplicitSuccess() {
        var flow = SetupFlow()
        for event in ["check", "install", "environment", "github", "verify"] { flow.accept(event) }
        #expect(!flow.succeeded(exitCode: 0))
        flow.accept("done")
        #expect(!flow.succeeded(exitCode: 1))
        #expect(flow.succeeded(exitCode: 0))
        flow.accept("sensitive")
        #expect(!flow.succeeded(exitCode: 0))
        #expect(flow.event == .failed)
    }
    @Test func loginAndRetry() {
        var flow = SetupFlow()
        for event in ["check", "install", "environment", "login"] { flow.accept(event) }
        #expect(flow.event == .login)
        flow.accept("done")
        #expect(!flow.succeeded(exitCode: 0))
    }
    @Test func enrollmentAcceptsOnlyTheTemporaryName() {
        #expect(SetupFlow.enrollment("pochi-0123456789abcdef"))
        #expect(!SetupFlow.enrollment("pochi-display"))
        #expect(!SetupFlow.enrollment("pochi-0123456789abcdef\n"))
        #expect(!SetupFlow.enrollment("pochi-0123456789abcdeg"))
    }
    @Test func input() {
        #expect(SetupFlow.valid("my-org"))
        for value in ["", "a/b", "--help", "a--b", "a-", "a\n", String(repeating: "a", count: 40)] {
            #expect(!SetupFlow.valid(value))
        }
    }
}

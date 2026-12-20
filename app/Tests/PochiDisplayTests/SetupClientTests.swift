import ServiceManagement
import Testing

@testable import PochiDisplay

@MainActor
@Suite struct SetupClientTests {
    @Test(arguments: [SMAppService.Status.notFound, .notRegistered])
    func firstRegistration(initial: SMAppService.Status) throws {
        var state = initial
        var attempts = 0
        let result = try SetupClient.prepareService(status: { state }) {
            attempts += 1
            state = .requiresApproval
        }
        #expect(attempts == 1)
        #expect(result == .requiresApproval)
    }

    @Test(arguments: [SMAppService.Status.requiresApproval, .enabled])
    func existingRegistration(state: SMAppService.Status) throws {
        let result = try SetupClient.prepareService(status: { state }) {
            Issue.record("登録済みのヘルパーを再登録しました")
        }
        #expect(result == state)
    }

    @Test func stillMissingAfterRegistration() throws {
        var attempts = 0
        let result = try SetupClient.prepareService(status: { .notFound }) { attempts += 1 }
        #expect(attempts == 1)
        #expect(result == .notFound)
    }

    @Test func registrationError() {
        struct Failure: Error {}
        #expect(throws: Failure.self) {
            try SetupClient.prepareService(status: { .notFound }) { throw Failure() }
        }
    }

    @Test func approvalPendingAfterError() throws {
        struct Failure: Error {}
        var state = SMAppService.Status.notRegistered
        let result = try SetupClient.prepareService(status: { state }) {
            state = .requiresApproval
            throw Failure()
        }
        #expect(result == .requiresApproval)
    }
}

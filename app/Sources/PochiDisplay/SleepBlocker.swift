import IOKit.pwr_mgt

/// ディスプレイのスリープを止める。持っている間だけ効き、プロセスが落ちれば macOS が外す。
@MainActor
final class SleepBlocker {
    private var assertion: IOPMAssertionID?

    func start() {
        guard assertion == nil else { return }
        var id = IOPMAssertionID(0)
        // 名前は `pmset -g assertions` に出る。日本語だと空になるので ASCII で書く
        let result = IOPMAssertionCreateWithName(
            kIOPMAssertPreventUserIdleDisplaySleep as CFString, IOPMAssertionLevel(kIOPMAssertionLevelOn),
            "pochi full-screen display" as CFString, &id)
        if result == kIOReturnSuccess {
            assertion = id
        } else {
            logger.error("スリープを止められません: \(result)")
        }
    }

    func stop() {
        if let assertion { IOPMAssertionRelease(assertion) }
        assertion = nil
    }
}

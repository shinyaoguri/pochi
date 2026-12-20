import AppKit
import Testing

import PochiDisplayCore
@testable import PochiDisplay

@MainActor
@Suite struct RunnerMenuItemTests {
    @Test func checkingDoesNotUseDimmedMenuText() throws {
        let delegate = AppDelegate(version: AppVersion(nil))
        let menu = NSMenu()
        delegate.menuNeedsUpdate(menu)
        let item = try #require(menu.items.first)
        #expect(item.action == nil)
        #expect(item.title == RunnerMenu.checking.summary)
        let view = try #require(item.view as? NSStackView)
        let label = try #require(view.arrangedSubviews.first as? NSTextField)
        #expect(label.textColor == .labelColor)
        #expect(label.stringValue == item.title)
    }

    @Test func showsColorsInSummaryAndRows() async throws {
        let url = RunnerMenu.endpoint
        let runners = await RunnerMenu.read(from: url) { _ in
            let body = """
                {"type":"snapshot","v":1,"runners":[
                    {"name":"mac-1","status":"idle"},{"name":"mac-2","status":"busy"},
                    {"name":"mac-3","status":"offline"},{"name":"mac-4","status":"future"}]}
                """
            return (Data(body.utf8), HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil)!)
        }
        let menu = NSMenu()
        runners.addItems(to: menu)
        #expect(menu.items.map(\.title) == [runners.summary] + runners.rows.map(\.title))
        for (index, item) in menu.items.enumerated() {
            #expect(item.action == nil)
            #expect(item.accessibilityLabel() == item.title)
            let stack = try #require(item.view as? NSStackView)
            let labels = stack.arrangedSubviews.compactMap { $0 as? NSTextField }
            let details = index == 0 ? runners.details : [runners.rows[index - 1].status]
            #expect(labels.first?.textColor == .labelColor)
            #expect(labels.count == details.count + 1)
            for (field, detail) in zip(labels.dropFirst(), details) {
                #expect(field.stringValue.hasSuffix(detail.text))
                for name in [NSAppearance.Name.aqua, .darkAqua] {
                    let appearance = try #require(NSAppearance(named: name))
                    appearance.performAsCurrentDrawingAppearance {
                        #expect(field.textColor?.usingColorSpace(.sRGB) == detail.icon.textColor.usingColorSpace(.sRGB))
                    }
                }
            }
        }
    }
}

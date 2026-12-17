import AppKit
import PochiDisplayCore

@MainActor
extension RunnerMenu {
    func addItems(to menu: NSMenu) {
        menu.addItem(infoItem(title: summary, name: heading, details: details, heading: true))
        for row in rows {
            menu.addItem(infoItem(title: row.title, name: row.name, details: [row.status], heading: false))
        }
    }

    /// 操作のない NSMenuItem は標準の描画だと文字が薄くなる。操作は付けず、
    /// 読み上げ用の全文を残して、見た目だけをラベルで組み立てる。
    private func infoItem(title: String, name: String, details: [Detail], heading: Bool) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        let label = NSTextField(labelWithString: name)
        label.font = .systemFont(ofSize: NSFont.systemFontSize, weight: heading ? .semibold : .regular)
        label.textColor = .labelColor
        label.lineBreakMode = .byTruncatingMiddle

        let stack = NSStackView(views: [label, NSView()])
        stack.orientation = .horizontal
        stack.alignment = .centerY
        stack.spacing = 10
        stack.edgeInsets = NSEdgeInsets(top: heading ? 6 : 3, left: 16, bottom: 4, right: 16)
        for detail in details {
            let status = NSTextField(labelWithString: heading ? detail.text : "●  \(detail.text)")
            status.textColor = detail.icon.textColor
            status.font = .systemFont(ofSize: NSFont.systemFontSize, weight: .medium)
            status.setContentCompressionResistancePriority(.required, for: .horizontal)
            stack.addArrangedSubview(status)
        }
        stack.frame.size = stack.fittingSize
        stack.autoresizingMask = [.width]
        item.view = stack
        item.setAccessibilityLabel(title)
        return item
    }
}

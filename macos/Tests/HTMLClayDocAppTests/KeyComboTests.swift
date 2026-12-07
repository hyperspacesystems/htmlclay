import XCTest
import Carbon.HIToolbox
import AppKit
@testable import HTMLClayDocApp

final class KeyComboTests: XCTestCase {
    func testKeyCombosMatchTheHost() {
        let rows: [(input: String, ok: Bool, name: String, global: Bool, menu: Bool)] = [
            ("CmdOrCtrl+Shift+J", true, "⇧⌘J", true, true),
            ("shift+cmd+j", true, "⇧⌘J", true, true),
            ("Cmd+C", true, "⌘C", false, true),
            ("Shift+J", true, "⇧J", false, false),
            ("Ctrl+Alt+Space", true, "⌃⌥Space", true, true),
            ("Cmd+Alt+Esc", true, "⌥⌘⎋", false, true),
            ("Cmd+Shift+Q", true, "⇧⌘Q", false, true),
            ("Ctrl+Cmd+Q", true, "⌃⌘Q", false, true),
            ("Cmd+Q", true, "⌘Q", false, false),
            ("Cmd+Shift+F5", true, "⇧⌘F5", true, true),
            ("Cmd+Cmd+J", false, "", false, false),
            ("Hyper+J", false, "", false, false),
            ("Cmd+", false, "", false, false),
            ("", false, "", false, false),
            ("Cmd+Shift+JJ", false, "", false, false),
        ]
        for row in rows {
            let combo = KeyCombo(row.input)
            XCTAssertEqual(combo != nil, row.ok, row.input)
            guard let combo else { continue }
            XCTAssertEqual(combo.text, row.name, row.input)
            XCTAssertEqual(combo.globalAllowed, row.global, row.input)
            XCTAssertEqual(combo.menuAllowed, row.menu, row.input)
        }
        XCTAssertEqual(KeyCombo("Cmd+Shift+J")?.keyCode, UInt32(kVK_ANSI_J))
        XCTAssertEqual(KeyCombo("Cmd+F5")?.keyEquivalent, String(Character(UnicodeScalar(UInt32(NSF5FunctionKey))!)))
    }
}

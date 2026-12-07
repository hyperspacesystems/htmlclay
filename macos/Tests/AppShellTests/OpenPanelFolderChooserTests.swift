import XCTest
import AppKit
@testable import AppShell

final class OpenPanelFolderChooserTests: XCTestCase {
    /// Behaviour guarded: the install picker enables only `.html` and `.htmlclay`
    /// files (and folders to browse into), because the host refuses `.htm` and
    /// `.shtml` and the person would see nothing happen. Bug that fails it:
    /// filtering by content type alone, where `public.html` also matches `.htm`.
    func testInstallPickerAllowsOnlyTheExtensionsTheHostInstalls() {
        let filter = OpenPanelFolderChooser.ExtensionFilter(["html", "htmlclay"])
        let panel = NSObject()
        XCTAssertTrue(filter.panel(panel, shouldEnable: URL(fileURLWithPath: "/Users/sam/notes.html")))
        XCTAssertTrue(filter.panel(panel, shouldEnable: URL(fileURLWithPath: "/Users/sam/Timer.HTMLCLAY")))
        XCTAssertTrue(filter.panel(panel, shouldEnable: URL(fileURLWithPath: "/Users/sam/Apps", isDirectory: true)))
        XCTAssertFalse(filter.panel(panel, shouldEnable: URL(fileURLWithPath: "/Users/sam/notes.htm")))
        XCTAssertFalse(filter.panel(panel, shouldEnable: URL(fileURLWithPath: "/Users/sam/page.shtml")))
    }
}

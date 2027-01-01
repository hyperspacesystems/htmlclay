import XCTest
@testable import PreviewCore

final class OwnNameTests: XCTestCase {
    func testAnswers() {
        XCTAssertEqual(OwnName.answer("moved /Applications/Hyperclay Desktop.app"), .moved("/Applications/Hyperclay Desktop.app"))
        XCTAssertEqual(OwnName.answer("open /Applications/Hyperclay Desktop.app"), .open("/Applications/Hyperclay Desktop.app"))
        for line in ["stay", "", "moved", "moved Hyperclay Desktop.app", "moved /tmp/x", "htmlclay: error"] {
            XCTAssertEqual(OwnName.answer(line), .stay, line)
        }
    }

    func testAnInstalledAppLooksInBothApplicationsFolders() {
        let all: (String) -> Bool = { _ in true }
        XCTAssertEqual(OwnName.oldCopies(bundlePath: "/Applications/Hyperclay Desktop.app", home: "/Users/ann", isBundle: all),
                       ["/Applications/HTMLClay.app", "/Users/ann/Applications/HTMLClay.app"])
        XCTAssertEqual(OwnName.oldCopies(bundlePath: "/Applications/Hyperclay Desktop.app", home: "/Users/ann", isBundle: { _ in false }), [])
    }

    /// Two copies of one version must not each hand over to the other and both close.
    func testTheOldNameGoesUnlessItIsNewer() {
        XCTAssertFalse(OwnName.yields(version: "2.5.0", to: "2.4.0"))
        XCTAssertFalse(OwnName.yields(version: "2.5.0", to: "2.5.0"))
        XCTAssertFalse(OwnName.yields(version: "2.5.0", to: ""))
        XCTAssertTrue(OwnName.yields(version: "2.5.0", to: "2.6.0"))
    }

    /// A copy tried from Downloads leaves the installed app alone.
    func testACopyOutsideApplicationsLooksOnlyBesideItself() {
        XCTAssertEqual(OwnName.oldCopies(bundlePath: "/Users/ann/Downloads/Hyperclay Desktop.app", home: "/Users/ann", isBundle: { _ in true }),
                       ["/Users/ann/Downloads/HTMLClay.app"])
    }

    func testTheAppItselfIsNotAnOlderCopy() {
        XCTAssertEqual(OwnName.oldCopies(bundlePath: "/Applications/HTMLClay.app", home: "/Users/ann", isBundle: { $0.hasPrefix("/Applications") }), [])
    }
}

import XCTest
@testable import PreviewCore

final class OwnNameTests: XCTestCase {
    func testAnswers() {
        XCTAssertEqual(OwnName.answer("moved /Applications/Hyperclay Desktop.app"), .moved("/Applications/Hyperclay Desktop.app"))
        for line in ["stay", "", "moved", "moved Hyperclay Desktop.app", "moved /tmp/x", "htmlclay: error"] {
            XCTAssertEqual(OwnName.answer(line), .stay, line)
        }
    }

    func testAnInstalledAppLooksInBothApplicationsFolders() {
        XCTAssertEqual(OwnName.oldPaths(bundlePath: "/Applications/Hyperclay Desktop.app", home: "/Users/ann"),
                       ["/Applications/HTMLClay.app", "/Users/ann/Applications/HTMLClay.app"])
    }

    /// The older-named copy of two with one version is the one that quits.
    func testTheOldNameGoesUnlessItIsNewer() {
        XCTAssertFalse(OwnName.yields(version: "2.5.0", to: "2.4.0"))
        XCTAssertFalse(OwnName.yields(version: "2.5.0", to: "2.5.0"))
        XCTAssertFalse(OwnName.yields(version: "2.5.0", to: ""))
        XCTAssertTrue(OwnName.yields(version: "2.5.0", to: "2.6.0"))
    }

    /// A copy tried from Downloads leaves the installed app alone.
    func testACopyOutsideApplicationsLooksOnlyBesideItself() {
        XCTAssertEqual(OwnName.oldPaths(bundlePath: "/Users/ann/Downloads/Hyperclay Desktop.app", home: "/Users/ann"),
                       ["/Users/ann/Downloads/HTMLClay.app"])
    }

    /// At login macOS can hand the app its old path, which is a link to it.
    func testTheAppIsNotAFileToOpen() throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("OwnNameTests-\(UUID())")
        let app = folder.appendingPathComponent("Hyperclay Desktop.app").path, old = folder.appendingPathComponent("HTMLClay.app").path
        try FileManager.default.createDirectory(atPath: app, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: folder) }
        try FileManager.default.createSymbolicLink(atPath: old, withDestinationPath: "Hyperclay Desktop.app")
        XCTAssertTrue(OwnName.isItself(old, bundlePath: app))
        XCTAssertTrue(OwnName.isItself(app + "/", bundlePath: app))
        XCTAssertFalse(OwnName.isItself(folder.appendingPathComponent("page.hyperclay").path, bundlePath: app))
    }

    func testTheAppItselfIsNotAnOlderCopy() {
        XCTAssertEqual(OwnName.oldPaths(bundlePath: "/Applications/HTMLClay.app", home: "/Users/ann"), ["/Users/ann/Applications/HTMLClay.app"])
    }
}

import XCTest
@testable import PreviewCore

final class AppsControlsTests: XCTestCase {
    func testInstallQuestionNamesOriginAndPowers() {
        let request = ProgramRequest(
            id: "r1", kind: .installApp, document: "/tmp/focus.htmlclay", program: "",
            detail: "Focus Timer", origin: "unknown", mayAskFor: ["full-access", "notifications"]
        )
        XCTAssertEqual(AppsControls.installLines(request), [
            Strings.Apps.originUnknown,
            "May ask for: run commands and change files",
            "May ask for: show notifications",
            Strings.Apps.mayAskNote,
        ])
        let mine = ProgramRequest(id: "r2", kind: .installApp, document: "/tmp/x.htmlclay", program: "", detail: "X", origin: "mine")
        XCTAssertEqual(AppsControls.installLines(mine), [Strings.Apps.originMine])
    }

    func testAKeptFolderActivityNamesTheFolder() {
        let record = AppActivity(at: "2026-01-01T10:00:00Z", kind: "grant", power: "files", root: "/Users/sam/Notes")
        let app = InstalledApp(id: "a1", name: "Y", path: "/tmp/y.htmlclay")
        let line = AppsControls.activity(record, app: app)
        XCTAssertTrue(line.hasPrefix(Strings.Apps.activityGrant(power: "files", item: "Notes")), line)
    }

    /// The host sends a command's end and full-access file counts as JSON; the
    /// lines name the command, its real exit code and Full access.
    func testFullAccessActivityNamesTheCommandAndFullAccess() throws {
        let app = InstalledApp(id: "a1", name: "Y", path: "/tmp/y.htmlclay")
        let end = try JSONDecoder().decode(AppActivity.self, from: Data(#"{"at":"2026-01-01T10:00:00Z","kind":"command","phase":"end","run":"r1","argv":["git","push"],"exit":2,"end":"exited","ms":1200}"#.utf8))
        XCTAssertTrue(AppsControls.activity(end, app: app).hasPrefix("git push exited with code 2 · 1.2s"), AppsControls.activity(end, app: app))
        let files = AppActivity(at: "2026-01-01T10:00:00Z", kind: "files", root: "full-access", reads: 3)
        XCTAssertTrue(AppsControls.activity(files, app: app).hasPrefix("Full access: 3 reads"), AppsControls.activity(files, app: app))
    }

    func testAppsSubtitleShortensTheHomeFolder() {
        let path = NSHomeDirectory() + "/x.htmlclay"
        let app = InstalledApp(id: "a1", name: "X", path: path, origin: "mine")
        XCTAssertEqual(AppsControls.subtitle(app), "\(Strings.Apps.originMine) · ~/x.htmlclay")
    }
}

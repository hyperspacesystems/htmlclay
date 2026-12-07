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

    func testAppsSubtitleShortensTheHomeFolder() {
        let path = NSHomeDirectory() + "/x.htmlclay"
        let app = InstalledApp(id: "a1", name: "X", path: path, origin: "mine")
        XCTAssertEqual(AppsControls.subtitle(app), "\(Strings.Apps.originMine) · ~/x.htmlclay")
    }
}

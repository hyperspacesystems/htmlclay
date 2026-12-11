import XCTest
@testable import PreviewCore

final class NewAppControlsTests: XCTestCase {
    // Guards: New App starts in the workspace folder and keeps the person's choice. Fails when the first served folder wins over the workspace, or a folder that is not served is used.
    func testWorkspaceIsTheDefaultAndAChoiceWins() {
        let places = [
            NewAppControls.Place(id: "a", name: "Notes", served: true, local: true),
            NewAppControls.Place(id: "w", name: "workspace", served: true, local: true),
            NewAppControls.Place(id: "x", name: "Hidden", served: false, local: true),
        ]
        XCTAssertEqual(NewAppControls.folderID(places, chosen: nil), "w")
        XCTAssertEqual(NewAppControls.folderID(places, chosen: "a"), "a")
        XCTAssertEqual(NewAppControls.folderID(places, chosen: "x"), "w")
        XCTAssertNil(NewAppControls.folderID([], chosen: nil))
    }
}

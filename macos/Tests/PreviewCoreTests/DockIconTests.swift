import XCTest
@testable import PreviewCore

final class DockIconTests: XCTestCase {
    private let old = ["/Applications/HTMLClay.app"], app = "/Applications/Hyperclay Desktop.app"

    private func icon(_ address: String, _ label: String, type: Int = 15) -> DockIcon.Tile {
        ["tile-type": "file-tile", "GUID": 7,
         "tile-data": ["bundle-identifier": label, "book": Data([1]), "file-mod-date": 1, "parent-mod-date": 2, "file-label": label,
                       "file-data": ["_CFURLString": address, "_CFURLStringType": type]] as DockIcon.Tile]
    }

    private func labels(_ list: [DockIcon.Tile]?) -> [String]? {
        list?.map { ($0["tile-data"] as? DockIcon.Tile)?["file-label"] as? String ?? "?" }
    }

    func testAKeptIconOpensTheAppAtItsNewPlace() throws {
        let notes = icon("file:///Applications/Notes.app/", "Notes")
        let moved = try XCTUnwrap(DockIcon.moved([notes, icon("file:///Applications/HTMLClay.app/", "HTMLClay"), notes], from: old, to: app))
        XCTAssertEqual(labels(moved), ["Notes", "Hyperclay Desktop", "Notes"])
        XCTAssertEqual(moved[0] as NSDictionary, notes as NSDictionary)
        XCTAssertEqual(moved[1]["GUID"] as? Int, 7)
        let data = try XCTUnwrap(moved[1]["tile-data"] as? DockIcon.Tile)
        XCTAssertEqual(data["file-data"] as? NSDictionary, ["_CFURLString": "file:///Applications/Hyperclay%20Desktop.app/", "_CFURLStringType": 15])
        XCTAssertEqual(data["bundle-identifier"] as? String, "HTMLClay")
        for key in ["book", "file-mod-date", "parent-mod-date"] { XCTAssertNil(data[key], key) }
    }

    func testAPlainPathIsAnIconToo() {
        XCTAssertEqual(labels(DockIcon.moved([icon("/Applications/HTMLClay.app", "HTMLClay", type: 0)], from: old, to: app)), ["Hyperclay Desktop"])
    }

    func testTheAppKeepsOneIcon() {
        let before = icon("file:///Applications/HTMLClay.app/", "HTMLClay"), now = icon("file:///Applications/Hyperclay%20Desktop.app/", "Now")
        XCTAssertEqual(labels(DockIcon.moved([before, now], from: old, to: app)), ["Now"])
        XCTAssertEqual(labels(DockIcon.moved([before, before], from: old, to: app)), ["Hyperclay Desktop"])
    }

    /// The caller restarts the Dock for every answer that is not nil.
    func testADockWithoutTheOldIconStaysAsItIs() {
        let space: DockIcon.Tile = ["tile-type": "spacer-tile", "tile-data": DockIcon.Tile()]
        XCTAssertNil(DockIcon.moved([], from: old, to: app))
        XCTAssertNil(DockIcon.moved([space, icon("file:///Applications/Hyperclay%20Desktop.app/", "Hyperclay Desktop"),
                                     icon("file:///Users/ann/Downloads/HTMLClay.app/", "HTMLClay")], from: old, to: app))
    }
}

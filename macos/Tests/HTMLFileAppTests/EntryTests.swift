import XCTest
@testable import HTMLFileApp

final class EntryTests: XCTestCase {
    /// The library runs under this loader and any newer one, and answers
    /// loaderTooOld to an older one. Bugs that fail it: comparing for
    /// equality, which refuses every app once a newer loader ships, or no
    /// check, which runs under a loader whose app.json it cannot read.
    func testEntryRunsUnderThisLoaderAndNewerOnes() {
        XCTAssertTrue(Entry.accepts(loaderVersion: 1))
        XCTAssertTrue(Entry.accepts(loaderVersion: 2))
        XCTAssertFalse(Entry.accepts(loaderVersion: 0))
        XCTAssertFalse(Entry.accepts(loaderVersion: -1))
        XCTAssertEqual(Entry.loaderTooOld, 3)
    }
}

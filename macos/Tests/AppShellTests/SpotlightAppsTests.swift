import XCTest
import AppKit
import CoreSpotlight
import PreviewCore
@testable import AppShell

@MainActor
private final class FakeSpotlightIndex: SpotlightIndex {
    var indexed: [String] = []
    var deleted: [String] = []
    var cleared: [String] = []

    func index(_ items: [CSSearchableItem]) { indexed.append(contentsOf: items.map(\.uniqueIdentifier)) }
    func delete(ids: [String]) { deleted.append(contentsOf: ids) }
    func deleteAll(domain: String) { cleared.append(domain) }
}

@MainActor
final class SpotlightAppsTests: XCTestCase {
    private let a = InstalledApp(id: "focus-timer", name: "Focus Timer", path: "~/Notes/focus-timer.htmlclay",
                                launcher: "~/Applications/Hyperclay Desktop Apps/Focus Timer.app")
    private let b = InstalledApp(id: "daily-journal", name: "Daily Journal", path: "~/Notes/journal.htmlclay",
                                launcher: "~/Applications/Hyperclay Desktop Apps/Daily Journal.app")

    func testFirstListClearsOldEntriesThenIndexesEveryApp() {
        let index = FakeSpotlightIndex()
        let apps = SpotlightApps(index: index) { _ in }
        apps.update([a, b])
        XCTAssertEqual(index.cleared, [SpotlightApps.domain])
        XCTAssertEqual(index.indexed, [a.id, b.id])
    }

    func testOnlyChangedAppsAreIndexedAgain() {
        let index = FakeSpotlightIndex()
        let apps = SpotlightApps(index: index) { _ in }
        apps.update([a, b])
        index.indexed = []
        var renamed = b
        renamed.name = "Daily Notes"
        apps.update([a, renamed])
        XCTAssertEqual(index.indexed, [renamed.id])
        XCTAssertTrue(index.deleted.isEmpty)
        index.indexed = []
        apps.update([a, renamed])
        XCTAssertTrue(index.indexed.isEmpty)
        XCTAssertTrue(index.deleted.isEmpty)
    }

    func testUninstalledAppIsRemoved() {
        let index = FakeSpotlightIndex()
        let apps = SpotlightApps(index: index) { _ in }
        apps.update([a, b])
        apps.update([a])
        XCTAssertEqual(index.deleted, [b.id])
    }

    func testAPickBeforeTheListArrivesOpensOnceTheAppIsListed() {
        let index = FakeSpotlightIndex()
        var opened: [String] = []
        let apps = SpotlightApps(index: index) { opened.append($0) }
        let activity = NSUserActivity(activityType: CSSearchableItemActionType)
        activity.userInfo = [CSSearchableItemActivityIdentifier: a.id]
        XCTAssertTrue(apps.continueActivity(activity))
        XCTAssertTrue(opened.isEmpty)
        apps.update([a])
        XCTAssertEqual(opened, [a.id])
        apps.update([a])
        XCTAssertEqual(opened, [a.id])

        let other = NSUserActivity(activityType: "com.example.other")
        XCTAssertFalse(apps.continueActivity(other))
    }
}

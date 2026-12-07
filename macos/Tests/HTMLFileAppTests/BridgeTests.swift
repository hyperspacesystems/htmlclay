import XCTest
@testable import HTMLFileApp

@MainActor
final class BridgeTests: XCTestCase {
    /// The host's reload goes to the launcher, which saves first and loads the
    /// HTML file itself when the page is on a pushState route, as on Windows
    /// and Linux. Fails when the bridge reloads the web view itself, which
    /// reloaded a route address the server has no file for.
    func testTheHostsReloadGoesThroughTheLauncher() async {
        let bridge = Bridge()
        let reloaded = expectation(description: "the launcher's reload ran")
        bridge.reload = { reloaded.fulfill() }
        XCTAssertTrue(bridge.heard(["type": "push", "name": "reload"]))
        await fulfillment(of: [reloaded], timeout: 2)
    }
}

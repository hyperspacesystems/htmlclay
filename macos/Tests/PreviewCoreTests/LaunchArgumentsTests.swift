import XCTest
@testable import PreviewCore

final class LaunchArgumentsTests: XCTestCase {
    private let existing: Set<String> = ["/tmp/a.htmlclay", "notes.html", "serve"]

    private func role(_ rest: [String]) -> LaunchRole {
        LaunchArguments.role(["/Applications/HTMLClay.app/Contents/MacOS/htmlclay"] + rest, fileExists: { self.existing.contains($0) })
    }

    func testTheAppKeepsItsOwnLaunches() {
        XCTAssertEqual(role([]), .app(open: []))
        XCTAssertEqual(role(["--profile", "newPerson"]), .app(open: []))
        XCTAssertEqual(role(["--no-welcome"]), .app(open: []))
        XCTAssertEqual(role(["-NSDocumentRevisionsDebugMode", "YES"]), .app(open: []))
        XCTAssertEqual(role(["-psn_0_12345"]), .app(open: []))
        XCTAssertEqual(role(["/tmp/a.htmlclay"]), .app(open: ["/tmp/a.htmlclay"]))
        XCTAssertEqual(role(["/tmp/a.htmlclay", "notes.html"]), .app(open: ["/tmp/a.htmlclay", "notes.html"]))
    }

    func testEveryOtherLaunchGoesToTheHost() {
        XCTAssertEqual(role(["--no-tray"]), .host)
        XCTAssertEqual(role(["--finish-update"]), .host)
        XCTAssertEqual(role(["serve", "/tmp/site"]), .host)
        XCTAssertEqual(role(["serve"]), .host)
        XCTAssertEqual(role(["wire", "status"]), .host)
        XCTAssertEqual(role(["update-info"]), .host)
        XCTAssertEqual(role(["/tmp/missing.htmlclay"]), .host)
        XCTAssertEqual(role(["/tmp/a.htmlclay", "--no-tray"]), .host)
    }

    func testUpdateNowAndUnregisterAreNamed() {
        XCTAssertEqual(role(["update-now", "--version", "1.2.3"]), .updateNow(["--version", "1.2.3"]))
        XCTAssertEqual(role(["--unregister"]), .unregister)
        XCTAssertEqual(role(["quit-copy", "412"]), .quitCopy(412))
        XCTAssertEqual(role(["quit-copy"]), .host)
        XCTAssertEqual(role(["quit-copy", "all"]), .host)
    }

    func testLoginItemLaunchDetection() {
        let loginEvent = NSAppleEventDescriptor(
            eventClass: LaunchArguments.coreEventClass,
            eventID: LaunchArguments.openApplicationEventID,
            targetDescriptor: nil,
            returnID: AEReturnID(kAutoGenerateReturnID),
            transactionID: AETransactionID(kAnyTransactionID)
        )
        loginEvent.setParam(
            NSAppleEventDescriptor(typeCode: LaunchArguments.launchedAsLoginItemCode),
            forKeyword: LaunchArguments.propDataKeyword
        )
        let userEvent = NSAppleEventDescriptor(
            eventClass: LaunchArguments.coreEventClass,
            eventID: LaunchArguments.openApplicationEventID,
            targetDescriptor: nil,
            returnID: AEReturnID(kAutoGenerateReturnID),
            transactionID: AETransactionID(kAnyTransactionID)
        )

        XCTAssertTrue(LaunchArguments.isLoginItemLaunch(loginEvent))
        XCTAssertFalse(LaunchArguments.isLoginItemLaunch(userEvent))
        XCTAssertFalse(LaunchArguments.isLoginItemLaunch(nil))
    }

    func testWelcomeShowsOnceThenOpensByHandBringUpTheDashboard() {
        func first(done: Bool, login: Bool = false, opens: Bool = false, args: [String] = ["htmlclay"], profile: Bool = false,
                   update: Bool = false) -> LaunchWindow {
            LaunchArguments.firstWindow(welcomeDone: done, isLoginItem: login, hasPendingOpens: opens, arguments: args,
                                        hasProfile: profile, afterUpdateRestart: update)
        }
        XCTAssertEqual(first(done: false), .welcome)
        XCTAssertEqual(first(done: false, login: true), .welcome)
        XCTAssertEqual(first(done: true), .dashboard)
        XCTAssertEqual(first(done: true, login: true), .none)
        XCTAssertEqual(first(done: false, opens: true), .none)
        XCTAssertEqual(first(done: true, opens: true), .none)
        XCTAssertEqual(first(done: false, args: ["htmlclay", "--no-welcome"]), .none)
        XCTAssertEqual(first(done: true, args: ["htmlclay", "--no-welcome"]), .none)
        XCTAssertEqual(first(done: false, profile: true), .none)
        XCTAssertEqual(first(done: true, update: true), .none)
    }

    func testUpdateRestartMarkIsReadOnce() throws {
        let suite = "UpdateRestartMarkTests-\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let now = Date()

        XCTAssertFalse(UpdateRestartMark.take(defaults, now: now))
        UpdateRestartMark.set(defaults, now: now)
        XCTAssertTrue(UpdateRestartMark.take(defaults, now: now.addingTimeInterval(5)))
        XCTAssertFalse(UpdateRestartMark.take(defaults, now: now.addingTimeInterval(6)))

        UpdateRestartMark.set(defaults, now: now)
        XCTAssertFalse(UpdateRestartMark.take(defaults, now: now.addingTimeInterval(UpdateRestartMark.freshFor + 1)))
    }
}

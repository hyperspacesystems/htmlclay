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

    /// The install question shows "I made this", with a label of its own, only
    /// when HTML Clay offers it. Bugs that fail it: the install screen leaving
    /// the answer out, or the label table falling through to the raw answer
    /// name.
    func testTheInstallQuestionOffersIMadeThis() {
        let fromElsewhere = ProgramRequest(id: "r1", kind: .installApp, document: "/tmp/focus.htmlclay", program: "",
                                           detail: "Focus Timer", answers: [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine])
        let choices = AppsControls.installChoices(fromElsewhere, isSample: false)
        XCTAssertEqual(choices.map(\.answer), [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine])
        XCTAssertEqual(choices.last?.title, Strings.Request.installMine)
        let madeHere = ProgramRequest(id: "r2", kind: .installApp, document: "/tmp/focus.htmlclay", program: "",
                                      detail: "Focus Timer", answers: [RequestAnswer.deny, RequestAnswer.install])
        XCTAssertEqual(AppsControls.installChoices(madeHere, isSample: false).map(\.answer), [RequestAnswer.deny, RequestAnswer.install])
    }

    func testAKeptFolderActivityNamesTheFolder() {
        let record = AppActivity(at: "2026-01-01T10:00:00Z", kind: "grant", power: "files", root: "/Users/sam/Notes")
        let app = InstalledApp(id: "a1", name: "Y", path: "/tmp/y.htmlclay")
        let line = AppsControls.activity(record, app: app)
        XCTAssertTrue(line.hasPrefix("Allowed keeping Notes"), line)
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

    /// A Running now row says what the item does: a menu bar item, an ask about a
    /// folder, or a plain ask, never all three alike.
    func testRunningSubtitleNamesTheKind() {
        let now = ISO8601DateFormatter().date(from: "2026-01-01T10:01:05Z")!
        let menuBar = RunningItem(id: "r1", appID: "a1", appName: "Timer", kind: "menu-bar", started: "2026-01-01T10:00:00Z")
        XCTAssertEqual(AppsControls.runningSubtitle(menuBar, now: now), "Running in the menu bar · 1m")
        let folder = RunningItem(id: "r2", appID: "a1", appName: "Timer", kind: "ai", engine: "claude", started: "2026-01-01T10:00:00Z", label: "Notes")
        XCTAssertEqual(AppsControls.runningSubtitle(folder, now: now), "Asking Claude about Notes… · 1m")
        let plain = RunningItem(id: "r3", appID: "a1", appName: "Timer", kind: "ai", engine: "claude", started: "2026-01-01T10:00:00Z")
        XCTAssertEqual(AppsControls.runningSubtitle(plain, now: now), "Asking Claude… · 1m")
    }

    /// An Ask AI record names the folder it read, or how many files it attached.
    func testAskAIActivityNamesTheFolderOrFileCount() {
        let app = InstalledApp(id: "a1", name: "Y", path: "/tmp/y.htmlclay")
        let folder = AppActivity(at: "2026-01-01T10:00:00Z", kind: "ai", root: "/Users/x/Notes", engine: "claude", end: "done")
        XCTAssertTrue(AppsControls.activity(folder, app: app).hasPrefix("Asked Claude about Notes"), AppsControls.activity(folder, app: app))
        let files = AppActivity(at: "2026-01-01T10:00:00Z", kind: "ai", files: 2, engine: "claude", end: "done")
        XCTAssertTrue(AppsControls.activity(files, app: app).hasPrefix("Asked Claude about 2 files"), AppsControls.activity(files, app: app))
    }

    /// A granted permission the app follows says so, a followed code change says
    /// so, and both ways the follow ends have their own line. Bug that fails it:
    /// the follow worded as full access only.
    func testFollowActivityLines() {
        let app = InstalledApp(id: "a1", name: "Y", path: "/tmp/y.htmlclay")
        let menuBar = AppActivity(at: "2026-01-01T10:00:00Z", kind: "grant", power: "menu-bar", follow: true)
        XCTAssertTrue(AppsControls.activity(menuBar, app: app).hasPrefix("Allowed menu bar and background while this HTML file stays yours"), AppsControls.activity(menuBar, app: app))
        let full = AppActivity(at: "2026-01-01T10:00:00Z", kind: "grant", power: "full-access", follow: true)
        XCTAssertTrue(AppsControls.activity(full, app: app).hasPrefix("Allowed full access while this HTML file stays yours"), AppsControls.activity(full, app: app))
        let folder = AppActivity(at: "2026-01-01T10:00:00Z", kind: "grant", power: "files", root: "/Users/sam/Notes", follow: true)
        XCTAssertTrue(AppsControls.activity(folder, app: app).hasPrefix("Allowed keeping Notes while this HTML file stays yours"), AppsControls.activity(folder, app: app))
        let change = AppActivity(at: "2026-01-01T10:00:00Z", kind: "code-change", follow: true)
        XCTAssertTrue(AppsControls.activity(change, app: app).hasPrefix("Code changed without asking while this HTML file stays yours"), AppsControls.activity(change, app: app))
        let lost = AppActivity(at: "2026-01-01T10:00:00Z", kind: "unfollow", end: "not-mine")
        XCTAssertTrue(AppsControls.activity(lost, app: app).hasPrefix("Asking again on code changes because this HTML file is no longer yours"), AppsControls.activity(lost, app: app))
        let again = AppActivity(at: "2026-01-01T10:00:00Z", kind: "unfollow", end: "ask-again")
        XCTAssertTrue(AppsControls.activity(again, app: app).hasPrefix("Chose Ask Again on Code Changes"), AppsControls.activity(again, app: app))
        let hourly = AppActivity(at: "2026-01-01T10:00:00Z", kind: "grant", power: "ai-hourly")
        XCTAssertTrue(AppsControls.activity(hourly, app: app).hasPrefix("Allowed asking AI more than 60 times an hour until midnight"), AppsControls.activity(hourly, app: app))
        let hourlyNever = AppActivity(at: "2026-01-01T10:00:00Z", kind: "never", power: "ai-hourly")
        XCTAssertTrue(AppsControls.activity(hourlyNever, app: app).hasPrefix("Chose Never for asking AI more than 60 times an hour"), AppsControls.activity(hourlyNever, app: app))
    }

    func testAppsSubtitleShortensTheHomeFolder() {
        let path = NSHomeDirectory() + "/x.htmlclay"
        let app = InstalledApp(id: "a1", name: "X", path: path, origin: "mine")
        XCTAssertEqual(AppsControls.subtitle(app), "\(Strings.Apps.originMine) · ~/x.htmlclay")
    }
}

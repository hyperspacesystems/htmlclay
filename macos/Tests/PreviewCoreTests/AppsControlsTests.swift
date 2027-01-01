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
            Strings.Apps.mayAskNoteElsewhere,
        ])
        let mine = ProgramRequest(id: "r2", kind: .installApp, document: "/tmp/x.htmlclay", program: "", detail: "X", origin: "mine")
        XCTAssertEqual(AppsControls.installLines(mine), [Strings.Apps.originMine])
    }

    /// The install question shows "I made this", with a label of its own, only
    /// when Hyperclay Desktop offers it. Bugs that fail it: the install screen leaving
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

    /// Behaviour guarded: `AppsControls` formats `owner` (`yours`, `elsewhere`,
    /// and fallback `origin` values `mine`, `ecosystem`, `verified`, `team`,
    /// `unknown`), `codeState` (`accepted`, `pending`, and nil omission),
    /// `clipboardReads` (`0` omitted, `1` singular, `N` plural, plus
    /// `clipboard-read` activity entries), and `stopNotice` banners.
    /// Bugs that fail it: `subtitle` ignoring `app.owner`, `codeStateRow`
    /// hiding `pending` or marking `accepted` pending, `clipboardReadsRow`
    /// showing zero counts, `activity` falling through to raw `"clipboard-read"`,
    /// or `stopNoticeRuns` returning runs without `stopNotice`.
    func testSettingsRowShowsOwnerCodeStateClipboardReadsAndStopNotice() {
        let home = NSHomeDirectory()
        let yours = InstalledApp(id: "a1", name: "Notes", path: home + "/notes.htmlclay", origin: "mine",
                                 owner: "yours", codeState: "accepted", clipboardReads: 0)
        XCTAssertEqual(AppsControls.subtitle(yours), "\(Strings.Apps.ownerYours) · ~/notes.htmlclay")
        XCTAssertEqual(AppsControls.codeStateRow(yours),
                       AppCodeStateRow(title: Strings.Apps.codeStateTitle, status: Strings.Apps.codeStateAccepted, subtitle: nil, isPending: false))
        XCTAssertNil(AppsControls.clipboardReadsRow(yours))

        let elsewhere = InstalledApp(id: "a2", name: "Calc", path: home + "/Downloads/calc.htmlclay", origin: "unknown",
                                     owner: "elsewhere", codeState: "pending", clipboardReads: 1)
        XCTAssertEqual(AppsControls.subtitle(elsewhere), "\(Strings.Apps.ownerElsewhere) · ~/Downloads/calc.htmlclay")
        XCTAssertEqual(AppsControls.codeStateRow(elsewhere),
                       AppCodeStateRow(title: Strings.Apps.codeStateTitle, status: Strings.Apps.codeStatePending,
                                       subtitle: Strings.Apps.codeStatePendingSub, isPending: true))
        XCTAssertEqual(AppsControls.clipboardReadsRow(elsewhere)?.title, Strings.Apps.clipboardReadsTitle)
        XCTAssertEqual(AppsControls.clipboardReadsRow(elsewhere)?.value, Strings.Apps.clipboardReadsValue(1))

        var manyReads = elsewhere
        manyReads.clipboardReads = 7
        manyReads.codeState = nil
        XCTAssertNil(AppsControls.codeStateRow(manyReads))
        XCTAssertEqual(AppsControls.clipboardReadsRow(manyReads)?.value, Strings.Apps.clipboardReadsValue(7))

        XCTAssertEqual(AppsControls.ownerLabel(owner: nil, origin: "ecosystem"), Strings.Apps.originEcosystem)
        XCTAssertEqual(AppsControls.ownerLabel(owner: nil, origin: "verified"), Strings.Apps.originEcosystem)
        XCTAssertEqual(AppsControls.ownerLabel(owner: nil, origin: "team"), Strings.Apps.originTeam)
        XCTAssertEqual(AppsControls.ownerLabel(owner: nil, origin: "unknown"), Strings.Apps.originUnknown)

        let clipOne = AppActivity(at: "2026-01-01T10:00:00Z", kind: "clipboard-read", reads: 1)
        let clipMany = AppActivity(at: "2026-01-01T10:01:00Z", kind: "clipboard-read", reads: 4)
        XCTAssertTrue(AppsControls.activity(clipOne, app: yours).hasPrefix(Strings.Apps.activityClipboardReads(1)),
                      AppsControls.activity(clipOne, app: yours))
        XCTAssertTrue(AppsControls.activity(clipMany, app: yours).hasPrefix(Strings.Apps.activityClipboardReads(4)),
                      AppsControls.activity(clipMany, app: yours))
        XCTAssertFalse(AppsControls.activity(clipMany, app: yours).hasPrefix("clipboard-read"))

        let quietRun = RunningItem(id: "r1", appID: "a1", appName: "Notes", kind: "command", started: "2026-01-01T10:00:00Z", label: "git status")
        let flaggedRun = RunningItem(id: "r2", appID: "a1", appName: "Notes\u{202E}", kind: "command", started: "2026-01-01T10:00:00Z", label: "/usr/bin/curl\u{200B}", stopNotice: true)
        let snap = HostSnapshot(runningNow: [quietRun, flaggedRun])
        XCTAssertEqual(AppsControls.stopNoticeRuns(snap), [flaggedRun])
        XCTAssertEqual(AppsControls.stopNoticeText(flaggedRun), Strings.Apps.stopNoticeBanner(name: "Notes", command: "/usr/bin/curl"))
    }

    /// Behaviour guarded: `AppsControls.showsClaim` requires all four terms:
    /// `claimable == true`, `!missing`, app from elsewhere, and
    /// `snapshot.hostCan("app.claimFile")`. Each term is flipped independently.
    /// Bugs that fail it: gating on `claimable == true` alone so a `"yours"` or
    /// `missing` app shows `"I made this…"`, ignoring `host.can`, or ignoring
    /// `claimable`.
    func testShowsClaimRequiresClaimableElsewherePresentAndHostCan() {
        let baseApp = InstalledApp(id: "a1", name: "Calc", path: "/tmp/calc.html", missing: false,
                                   origin: "unknown", claimable: true, owner: "elsewhere")
        var snapshot = HostSnapshot()
        snapshot.host.can = [HostActionType.appClaimFile: true]

        XCTAssertTrue(AppsControls.showsClaim(baseApp, in: snapshot))

        var legacyElsewhere = baseApp
        legacyElsewhere.owner = nil
        XCTAssertTrue(AppsControls.showsClaim(legacyElsewhere, in: snapshot))

        var notClaimable = baseApp
        notClaimable.claimable = false
        XCTAssertFalse(AppsControls.showsClaim(notClaimable, in: snapshot))

        var yoursApp = baseApp
        yoursApp.owner = "yours"
        XCTAssertFalse(AppsControls.showsClaim(yoursApp, in: snapshot))

        var legacyMine = legacyElsewhere
        legacyMine.origin = "mine"
        XCTAssertFalse(AppsControls.showsClaim(legacyMine, in: snapshot))

        var missingApp = baseApp
        missingApp.missing = true
        XCTAssertFalse(AppsControls.showsClaim(missingApp, in: snapshot))

        var disallowed = snapshot
        disallowed.host.can = [HostActionType.appClaimFile: false]
        XCTAssertFalse(AppsControls.showsClaim(baseApp, in: disallowed))
    }

    /// An app's answer about one exact command names the command, whether it may
    /// run and the folder it starts in, in Settings and in the app's activity.
    /// Bugs that fail it: a Never shown as allowed, or a record that says only
    /// that some permission changed.
    func testAnAnswerForOneCommandNamesTheCommand() {
        let allowed = AppCommand(id: "k1", command: "git status", dir: "/tmp/notes", answer: "allow")
        XCTAssertEqual(AppsControls.commandRow(allowed).title, "Can run git status")
        XCTAssertEqual(AppsControls.commandRow(allowed).subtitle, "Starts in /tmp/notes")
        var never = allowed
        never.answer = "never"
        XCTAssertEqual(AppsControls.commandRow(never).title, "Never runs git status")
        let app = InstalledApp(id: "a1", name: "Notes", path: "/tmp/notes.htmlclay")
        for (kind, line) in [("grant", "Allowed running git status"), ("never", "Chose Never for running git status"), ("revoke", "Removed permission to run git status")] {
            let record = AppActivity(at: "2026-12-29T10:00:00Z", kind: kind, power: "command", argv: ["git", "status"])
            XCTAssertTrue(AppsControls.activity(record, app: app).hasPrefix(line), AppsControls.activity(record, app: app))
        }
    }

    /// Behaviour guarded: `AppsControls.pageSubtitle` says which answer the
    /// person gave and where the page is, and `canRevokePage` offers Remove only
    /// when the host takes `page.revoke`. An answer for one command names it and
    /// what it covers. Bugs that fail it: a never page shown as allowed, one
    /// command shown as any command, or Remove shown when the host would refuse it.
    func testPageSubtitleNamesTheAnswerAndRemoveFollowsTheHost() {
        let allowed = PageGrant(id: "page-01", name: "Budget", path: "/Users/sam/budget", answer: "allow")
        XCTAssertEqual(AppsControls.pageSubtitle(allowed),
                       Strings.Apps.pageAllowed + " · /Users/sam/budget")
        var never = allowed
        never.answer = "never"
        XCTAssertEqual(AppsControls.pageSubtitle(never),
                       Strings.Apps.pageNever + " · /Users/sam/budget")
        let command = "/opt/homebrew/bin/clay-search todo"
        let one = PageGrant(id: "page-02", name: "a.html", path: "/Users/sam/a.html", answer: "allow", command: command)
        XCTAssertEqual(AppsControls.pageSubtitle(one), "Can run " + command + " · /Users/sam/a.html")
        XCTAssertTrue(AppsControls.pageRemoveBody(one).contains(command))
        var elsewhere = one
        elsewhere.dir = "/Users/sam/tools"
        XCTAssertEqual(AppsControls.pageSubtitle(elsewhere), "Can run " + command + ", started in /Users/sam/tools · /Users/sam/a.html")
        let folder = PageGrant(id: "page-03", name: "site", path: "/Users/sam/site", answer: "allow", command: command, folder: true, tree: true)
        XCTAssertEqual(AppsControls.pageSubtitle(folder), "HTML files in this folder and its subfolders can run " + command + " · /Users/sam/site")
        var snapshot = HostSnapshot()
        XCTAssertFalse(AppsControls.canRevokePage(snapshot))
        snapshot.host.can = [HostActionType.pageRevoke: true]
        XCTAssertTrue(AppsControls.canRevokePage(snapshot))
        snapshot.host.can = [HostActionType.pageRevoke: false]
        XCTAssertFalse(AppsControls.canRevokePage(snapshot))
    }

    /// Behaviour guarded: `AppsControls.installLines` shows the `owner` line,
    /// cleaned `addresses`, `clipboardBackground`, and `mayAskFor` in order,
    /// omitting empty `addresses` and false `clipboardBackground`, while sample
    /// answers offer `installMine` only for an app from elsewhere.
    /// Bugs that fail it: ignoring `request.owner`, dropping `addresses` or
    /// `clipboardBackground`, showing `clipboardBackground` when false, or
    /// offering `installMine` on `"yours"`.
    func testInstallLinesIncludeOwnerAddressesAndBackgroundClipboard() {
        let elsewhere = ProgramRequest(
            id: "r1", kind: .installApp, document: "/tmp/map.htmlclay", program: "",
            detail: "Trail Map", origin: "unknown", owner: "elsewhere",
            mayAskFor: ["files"],
            addresses: ["https://tiles.example.com\u{200B}", "https://api.example.com"],
            clipboardBackground: false
        )
        XCTAssertEqual(AppsControls.installLines(elsewhere), [
            Strings.Request.installOwnerElsewhere,
            "It can reach only these sites: https://tiles.example.com, https://api.example.com",
            "May ask for: read and change files and folders you choose",
            Strings.Apps.mayAskNoteElsewhere,
        ])
        XCTAssertEqual(AppsControls.installChoices(elsewhere, isSample: true).map(\.answer),
                       [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine])

        let yours = ProgramRequest(
            id: "r2", kind: .installApp, document: "/tmp/clip.htmlclay", program: "",
            detail: "Clip Tool", origin: "mine", owner: "yours",
            mayAskFor: ["clipboard"],
            addresses: [],
            clipboardBackground: true
        )
        XCTAssertEqual(AppsControls.installLines(yours), [
            Strings.Request.installOwnerYours,
            Strings.Request.installClipboardBackground,
            "May ask for: use the clipboard",
            Strings.Apps.mayAskNoteYours,
        ])
        XCTAssertEqual(AppsControls.installChoices(yours, isSample: true).map(\.answer),
                       [RequestAnswer.deny, RequestAnswer.install])
    }

    /// Settings › Apps names every app and running item even when its name is
    /// only hidden characters, and cleans what a command or folder name could
    /// use to reorder or split a Recent activity line. Bugs that fail it: a
    /// title of zero-width characters showing as a blank row, a Stop card
    /// saying "started  for the first time", or a command argument with a line
    /// break or bidi override reaching the activity line.
    func testInstallReachLineOnlyForElsewhere() {
        let noSites = ProgramRequest(
            id: "r3", kind: .installApp, document: "/tmp/map.htmlclay", program: "",
            origin: "unknown", owner: "elsewhere", addresses: []
        )
        XCTAssertEqual(AppsControls.installReachLine(noSites), "It can't reach any websites.")
        let yoursSites = ProgramRequest(
            id: "r4", kind: .installApp, document: "/tmp/clip.htmlclay", program: "",
            origin: "mine", owner: "yours", addresses: ["https://api.example.com"]
        )
        XCTAssertNil(AppsControls.installReachLine(yoursSites))
    }

    /// Behaviour guarded: A4's AI read lines on the install question, the web
    /// sheet's rule: one line while it runs, naming the AI tool reading, one per
    /// failure reason, a quiet line when the read found nothing, an intro and
    /// Hyperclay Desktop's own sentence per confirmed problem right after the sites
    /// line, nothing for an unknown kind, and nothing for your own app.
    /// Bugs that fail it: a line losing the engine's name, a clean read showing
    /// nothing, an unknown kind shown, a failure reason falling through to the
    /// wrong line, a sentence losing its host, or the lines shown for your own
    /// app.
    func testInstallLinesShowTheAIReadOnlyInFixedSentences() throws {
        var request = ProgramRequest(
            id: "r6", kind: .installApp, document: "/tmp/map.htmlclay", program: "",
            origin: "unknown", owner: "elsewhere", addresses: []
        )
        request.aiRead = AIRead(state: "running", engine: "Codex")
        XCTAssertEqual(AppsControls.installLines(request), [
            Strings.Request.installOwnerElsewhere, Strings.Request.installNoAddresses, Strings.Request.aiReadRunning("Codex"),
        ])
        request.aiRead = AIRead(state: "running")
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadRunning("your AI tool")])
        request.aiRead = AIRead(state: "failed", reason: "noTool")
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadNoTool])
        request.aiRead = AIRead(state: "failed", reason: "tooLarge")
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadTooLarge])
        request.aiRead = AIRead(state: "failed", reason: "failed", engine: "Gemini")
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadFailed("Gemini")])
        request.aiRead = AIRead(state: "done", engine: "Gemini", findings: [])
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadClean("Gemini")])
        request.aiRead = AIRead(state: "done", engine: "Codex", findings: [AIFinding(kind: "theAppIsSafe", host: "api.example.com", line: 2)])
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadClean("Codex")])
        let sends = try XCTUnwrap(Strings.Request.aiReadFinding("sendsData", host: "api.example.com", line: 2))
        let runs = try XCTUnwrap(Strings.Request.aiReadFinding("runsCommands", host: "cmd.example.net", line: 9))
        XCTAssertTrue(sends.contains("api.example.com") && sends.contains("2"))
        request.aiRead = AIRead(state: "done", engine: "Codex", findings: [
            AIFinding(kind: "sendsData", host: "api.example.com", line: 2),
            AIFinding(kind: "runsCommands", host: "cmd.example.net", line: 9),
        ])
        XCTAssertEqual(AppsControls.aiReadLines(request), [Strings.Request.aiReadFound("Codex"), sends, runs])
        var yours = request
        yours.owner = "yours"
        XCTAssertEqual(AppsControls.aiReadLines(yours), [])
    }

    func testCodeChangeReachLine() {
        let base = ProgramRequest(id: "r5", kind: .appCodeChange, document: "/tmp/map.htmlclay", program: "")
        XCTAssertNil(AppsControls.codeChangeReachLine(base))
        var none = base
        none.addresses = []
        XCTAssertNil(AppsControls.codeChangeReachLine(none))
        var added = base
        added.addresses = ["https://new.example\u{202E}"]
        XCTAssertEqual(AppsControls.codeChangeReachLine(added), "The new code also reaches: https://new.example")
    }

    func testSettingsNamesAreNeverEmptyAndActivityIsCleaned() {
        let hidden = InstalledApp(id: "a1", name: "\u{200B}\u{202E}", path: "/Users/me/budget.htmlclay")
        XCTAssertEqual(AppsControls.appName(hidden), "budget.htmlclay")
        let joined = InstalledApp(id: "a2", name: "Dev \u{2028}Notes", path: "/tmp/x.htmlclay")
        XCTAssertEqual(AppsControls.appName(joined), "Dev  Notes")
        let run = RunningItem(id: "r1", appID: "a1", appName: "\u{200B}", kind: "command", started: "2026-01-01T10:00:00Z", label: "\u{200B}", stopNotice: true)
        XCTAssertEqual(AppsControls.runName(run), Strings.Apps.unnamedApp)
        XCTAssertEqual(AppsControls.stopNoticeText(run), Strings.Apps.stopNoticeBanner(name: Strings.Apps.unnamedApp, command: "command"))
        let record = AppActivity(at: "2026-01-01T10:00:00Z", kind: "command", phase: "start", argv: ["/usr/bin/curl", "https://e.example/\u{202E}hs.txt\nAllowed full access"])
        let line = AppsControls.commandLine(record)
        XCTAssertFalse(line.unicodeScalars.contains { $0.value == 0x202E || $0.value == 0x0A }, line)
        XCTAssertEqual(AppsControls.keptName("/tmp/doc\u{202E}fdp.app"), "docfdp.app")
    }

    /// Ask AI on an app from elsewhere still asks once, so its switch says so
    /// and its Allowed row (with Revoke) stays; your own apps never ask, so a
    /// leftover Ask AI row is hidden. Bugs that fail it: the switch telling a
    /// person a downloaded app sends questions "without asking", or a Revoke
    /// on your own app that changes nothing.
    func testAskAIRowsFollowTheOwner() {
        let ai = [AllowedPower(power: "ai", scope: nil), AllowedPower(power: "notifications", scope: nil)]
        let elsewhere = InstalledApp(id: "a1", name: "Map", path: "/tmp/map.htmlclay", origin: "unknown", owner: "elsewhere", allowed: ai)
        let yours = InstalledApp(id: "a2", name: "Notes", path: "/tmp/notes.htmlclay", origin: "mine", owner: "yours", allowed: ai)
        XCTAssertEqual(AppsControls.askAISub(elsewhere), Strings.Apps.askAISubElsewhere)
        XCTAssertEqual(AppsControls.askAISub(yours), Strings.Apps.askAISub)
        XCTAssertEqual(AppsControls.allowedRows(elsewhere).map(\.power), ["ai", "notifications"])
        XCTAssertEqual(AppsControls.allowedRows(yours).map(\.power), ["notifications"])
    }
}

extension AppsControlsTests {
    /// A running background service reads as its own row, with the gear icon
    /// and its own activity lines.
    func testRunningServiceRowsAndActivity() {
        let at = "2026-01-01T10:00:00Z"
        let run = RunningItem(id: "run1", appID: "app1", appName: "local-search", kind: "service", started: at)
        XCTAssertEqual(AppsControls.runningSubtitle(run, now: ISO8601DateFormatter().date(from: at)!), "Background service \u{00b7} 0s")
        XCTAssertEqual(AppsControls.runningIcon(run), "gearshape.2")

        let service = InstalledApp(id: "app1", name: "Search", path: "/tmp/search.htmlclay", windowless: true)
        XCTAssertTrue(AppsControls.activity(AppActivity(at: at, kind: "install"), app: service).hasPrefix(Strings.Apps.activityServiceInstall))
        let call = AppActivity(at: at, kind: "service-call", power: "find", root: "caller.html")
        XCTAssertTrue(AppsControls.activity(call, app: service).hasPrefix("caller.html called \u{201c}find\u{201d}"),
                      AppsControls.activity(call, app: service))
    }

    func testServiceStatusLabelsAndCallers() {
        XCTAssertEqual(AppsControls.serviceStatusLabel(nil), "Idle")
        XCTAssertEqual(AppsControls.serviceStatusLabel("running"), "Running")
        XCTAssertEqual(AppsControls.serviceStatusLabel("restarting"), "Restarting\u{2026}")
        XCTAssertEqual(AppsControls.serviceStatusLabel("failed"), "Stopped (error)")
        let folder = ServiceGrant(id: "g1", serviceID: "app1", serviceName: "local-search",
                                  callerOrigin: "folder:/Users/sam/Notes", callerLabel: "Notes", answer: "allow", at: "2026-01-01T10:00:00Z")
        XCTAssertTrue(AppsControls.serviceCallerSubtitle(folder).hasPrefix("Every HTML file in "), AppsControls.serviceCallerSubtitle(folder))
        let never = ServiceGrant(id: "g2", serviceID: "app1", serviceName: "local-search",
                                 callerOrigin: "file:/Users/sam/a.html", callerLabel: "a.html", answer: "never", at: "2026-01-01T10:00:00Z")
        XCTAssertEqual(AppsControls.serviceCallerSubtitle(never), "Never asks to use this service")
    }
}

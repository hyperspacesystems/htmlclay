import XCTest
import AppKit
import SwiftUI
import PreviewCore
@testable import PreviewUI

@MainActor
final class RequestTests: XCTestCase {
    func testCounterShowsOnlyWhenQueued() {
        XCTAssertNil(RequestQueue.counter(position: 1, total: 1))
        XCTAssertEqual(RequestQueue.counter(position: 1, total: 2), "1 of 2")
    }

    func testQueueAnswersNextRequest() {
        let host = SampleHost(persona: .trustedFolder)
        host.addSampleRequest(.riskyFile)
        XCTAssertEqual(RequestQueue.items(host.current).count, 2)
        let position = RequestQueue.position(of: "w-req-sample-riskyFile", in: host.current)
        XCTAssertEqual(position.position, 2)
        XCTAssertEqual(position.total, 2)
        XCTAssertEqual(RequestQueue.next(after: "w-req-todo", in: host.current)?.id, "w-req-sample-riskyFile")
        host.addSampleRequest(.riskyFile)
        XCTAssertEqual(RequestQueue.items(host.current).count, 2)
    }

    /// Closing the window on the install question answers Don't install, so the
    /// page's request ends at once; closing any other question sends nothing, so
    /// it stays waiting. Bugs that fail it: a close that sends nothing for the
    /// install question (the tab waits 15 minutes), or a close that answers every
    /// question.
    func testClosingTheInstallQuestionAnswersDeny() {
        let install = SampleData.request(.installApp)
        let other = SampleData.request(.builtinProgram)
        let snapshot = HostSnapshot(requests: [install.request, other.request], waiting: [install.item, other.item])
        XCTAssertEqual(RequestFlow.closeAction(itemID: install.item.id, in: snapshot),
                       .answer(requestID: install.request.id, revision: install.request.revision, answer: RequestAnswer.deny, path: ""))
        XCTAssertNil(RequestFlow.closeAction(itemID: other.item.id, in: snapshot))
        XCTAssertNil(RequestFlow.closeAction(itemID: "w-gone", in: snapshot))
    }

    func testTrustIsHiddenForMainFolders() {
        var download = SampleData.request(.folderRead).request
        download.path = "~/Downloads"
        XCTAssertFalse(RequestControls.offers(RequestAnswer.trustFolder, in: download, isSample: true))
        XCTAssertTrue(RequestControls.offers(RequestAnswer.trustFolder, in: SampleData.request(.folderRead).request, isSample: true))
    }

    func testFileNameComesFromPath() {
        XCTAssertEqual(RequestBody.fileName(SampleData.request(.found).request), "search.sh")
        XCTAssertEqual(RequestBody.fileName(SampleData.request(.noFile).request), "todo-search")
    }

    func testEveryRequestKindLaysOut() {
        _ = NSApplication.shared
        let host = SampleHost(persona: .trustedFolder)
        let model = AppModel(host: host, initial: host.current)
        for kind in ProgramRequest.Kind.allCases {
            let sample = SampleData.request(kind)
            let hosting = NSHostingView(rootView: KilnRoot {
                RequestBody(request: sample.request, item: sample.item, position: 1, total: 1, actions: RequestActions())
            }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 460, kind.rawValue)
            XCTAssertGreaterThan(hosting.fittingSize.height, 120, kind.rawValue)
        }
    }

    private func aiEditRequest() -> (request: ProgramRequest, item: WaitingItem) {
        var sample = SampleData.request(.teamDocument)
        sample.request.program = ProgramControls.aiEditID
        sample.request.path = ""
        sample.request.folder = "Design"
        return sample
    }

    private func aiEditProgram(_ documents: [String]) -> Program {
        Program(id: ProgramControls.aiEditID, name: ProgramControls.aiEditID, path: "", allowedDocuments: documents)
    }

    func testAFolderQuestionNamesTheProgramThatAsks() {
        var agent = SampleData.request(.aiTools).request
        XCTAssertEqual(RequestBody.folderTitle(agent), Strings.Request.aiToolsTitle(agent.document))
        agent.detail = "change"
        XCTAssertEqual(RequestBody.folderLead(agent), Strings.Request.aiToolsChangeLead)
        XCTAssertTrue(RequestBody.folderTitle(agent).contains("read and change"))

        var program = SampleData.request(.aiTools).request
        program.program = "release-notes"
        XCTAssertEqual(RequestBody.folderTitle(program), Strings.Request.programFolderTitle(program: "release-notes", document: program.document))
        XCTAssertEqual(RequestBody.folderLead(program), Strings.Request.programFolderLead)
        program.detail = "change"
        XCTAssertEqual(RequestBody.folderLead(program), Strings.Request.programFolderChangeLead)
        XCTAssertFalse(RequestBody.folderLead(program).contains("AI agent"))
        XCTAssertTrue(RequestBody.folderTitle(program).contains("read and change"))
    }

    func testATeamDocumentWithNoBinaryShowsNoFileRow() {
        var team = SampleData.request(.teamDocument).request
        team.program = "release-notes"
        team.path = ""
        XCTAssertFalse(RequestBody.showsTeamFileCard(team))
        team.path = "/Users/me/Helpers/release-notes"
        XCTAssertTrue(RequestBody.showsTeamFileCard(team))
    }

    func testAIEditTeamRequestSaysAIEditing() {
        let ai = aiEditRequest().request
        XCTAssertTrue(RequestBody.isAIEditing(ai))
        XCTAssertEqual(RequestBody.teamTitle(ai), "Let \(ai.document) use AI editing?")
        XCTAssertFalse(RequestBody.teamTitle(ai).contains(ProgramControls.aiEditID))
        XCTAssertEqual(RequestBody.teamLead(ai), Strings.Request.aiEditTeamLead("Design"))

        var ordinary = SampleData.request(.teamDocument).request
        ordinary.program = "todo-search"
        XCTAssertFalse(RequestBody.isAIEditing(ordinary))
        XCTAssertEqual(RequestBody.teamTitle(ordinary),
                       Strings.Request.runNamed(document: ordinary.document, program: ordinary.program))
        XCTAssertFalse(RequestBody.teamTitle(ordinary).contains("AI editing"))
        XCTAssertEqual(RequestBody.teamLead(ordinary), Strings.Request.fromTeam(ordinary.folder))
    }

    func testAIEditProgramRowAndPage() {
        _ = NSApplication.shared
        let sample = aiEditRequest()

        let host = SampleHost(persona: .trustedFolder)
        let model = AppModel(host: host, initial: host.current)
        let hosting = NSHostingView(rootView: KilnRoot {
            RequestBody(request: sample.request, item: sample.item, position: 1, total: 1, actions: RequestActions())
        }.environment(model))
        hosting.layoutSubtreeIfNeeded()
        XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 460)
        XCTAssertGreaterThan(hosting.fittingSize.height, 120)
    }

    /// Behaviour guarded: `RequestWindow.configure` sets the Mac question panel
    /// strictly above `.floating` (the highest level an installed app window can
    /// take via `always-on-top.set`) and keeps it at or below `NSOpenPanel`'s
    /// `.modalPanel` level without `.fullScreenAuxiliary`. Bug that fails it:
    /// leaving `panel.level = .floating` so an always-on-top app window covers
    /// Hyperclay Desktop's question.
    func testQuestionPanelLevelExceedsAlwaysOnTopAppWindows() {
        _ = NSApplication.shared
        let panel = NSPanel(contentRect: .zero, styleMask: [.titled, .closable, .fullSizeContentView], backing: .buffered, defer: true)
        RequestWindow.configure(panel)
        XCTAssertGreaterThan(panel.level.rawValue, NSWindow.Level.floating.rawValue)
        XCTAssertEqual(panel.level, .modalPanel)
        XCTAssertFalse(panel.collectionBehavior.contains(.fullScreenAuxiliary))
    }

    /// Behaviour guarded: `RequestWindow.frame` centers the question panel
    /// horizontally over the asking app window, places its top edge inside the
    /// asking window's 28 pt native title bar (where web content cannot draw),
    /// clamps within the screen's `visibleFrame`, and falls back to centering
    /// when no app window is on screen. Bugs that fail it: centering on screen
    /// (`panel.center()`) instead of over the asking window, placing the panel
    /// wholly inside the page's web content area below `maxY - 28`, or letting
    /// the panel spill outside `visibleFrame`.
    func testQuestionPanelOverlapsAskingWindowTitleBarAndClampsToScreen() {
        let screen = NSRect(x: 0, y: 40, width: 1440, height: 860)
        let asking = NSRect(x: 320, y: 200, width: 800, height: 600)
        let size = NSSize(width: 460, height: 320)

        let placed = RequestWindow.frame(panelSize: size, askingFrame: asking, visibleFrame: screen)
        XCTAssertEqual(placed.midX, asking.midX, accuracy: 1)
        let titleBarBand = NSRect(x: asking.minX, y: asking.maxY - RequestWindow.titleBarHeight, width: asking.width, height: RequestWindow.titleBarHeight)
        XCTAssertTrue(placed.intersects(titleBarBand), "panel top must overlap the native title bar where the page cannot draw")
        XCTAssertGreaterThan(placed.maxY, asking.maxY - RequestWindow.titleBarHeight)
        XCTAssertLessThan(placed.maxY, asking.maxY)
        XCTAssertTrue(screen.contains(placed))

        let offRightAsking = NSRect(x: 1180, y: 50, width: 500, height: 220)
        let clamped = RequestWindow.frame(panelSize: size, askingFrame: offRightAsking, visibleFrame: screen)
        XCTAssertTrue(screen.contains(clamped))

        let centered = RequestWindow.frame(panelSize: size, askingFrame: nil, visibleFrame: screen)
        XCTAssertEqual(centered.midX, screen.midX, accuracy: 1)
        XCTAssertEqual(centered.midY, screen.midY, accuracy: 1)
    }

    /// Behaviour guarded: `RequestWindow.askingAppID` resolves the 16-hex
    /// install ID from `request.program` (app bridge questions) or installed
    /// app path (`claimDocument`), and `firstAskingWindowFrame` converts
    /// CoreGraphics top-left window bounds into AppKit bottom-left coordinates
    /// while skipping non-matching PIDs, menu-bar status items, and tiny helper
    /// windows. Bugs that fail it: forgetting to flip CoreGraphics Y
    /// coordinates or matching a 24 pt status-bar window instead of the app's
    /// main window.
    func testAskingAppLookupAndCoreGraphicsWindowConversion() {
        let appID = "a1b2c3d4e5f60718"
        var power = SampleData.request(.appPower)
        power.request.program = appID
        var claim = SampleData.request(.claimDocument)
        claim.request.program = ""
        claim.request.document = "/Users/sam/Apps/notes.html"
        let browser = SampleData.request(.builtinProgram)

        let snapshot = HostSnapshot(
            requests: [power.request, claim.request, browser.request],
            waiting: [power.item, claim.item, browser.item],
            installedApps: [InstalledApp(id: "0123456789abcdef", name: "Notes", path: "/Users/sam/Apps/notes.html")]
        )
        XCTAssertEqual(RequestWindow.askingAppID(for: power.item.id, in: snapshot), appID)
        XCTAssertEqual(RequestWindow.askingAppID(for: claim.item.id, in: snapshot), "0123456789abcdef")
        XCTAssertNil(RequestWindow.askingAppID(for: browser.item.id, in: snapshot))

        let windows: [[String: Any]] = [
            [
                kCGWindowOwnerPID as String: 4242,
                kCGWindowLayer as String: 25,
                kCGWindowAlpha as String: 1.0,
                kCGWindowBounds as String: ["X": 1200.0, "Y": 0.0, "Width": 28.0, "Height": 24.0]
            ],
            [
                kCGWindowOwnerPID as String: 9999,
                kCGWindowLayer as String: 0,
                kCGWindowAlpha as String: 1.0,
                kCGWindowBounds as String: ["X": 50.0, "Y": 50.0, "Width": 900.0, "Height": 700.0]
            ],
            [
                kCGWindowOwnerPID as String: 4242,
                kCGWindowLayer as String: NSWindow.Level.floating.rawValue,
                kCGWindowAlpha as String: 1.0,
                kCGWindowBounds as String: ["X": 300.0, "Y": 160.0, "Width": 800.0, "Height": 600.0]
            ]
        ]
        let converted = RequestWindow.firstAskingWindowFrame(in: windows, pids: [4242], primaryScreenHeight: 1080)
        XCTAssertEqual(converted, NSRect(x: 300, y: 320, width: 800, height: 600))
    }

    /// Behaviour guarded: every answer that grants, installs or changes
    /// something waits 0.7 seconds after a question appears, while refusals work
    /// at once, and the wait starts again when focus comes back to the question.
    /// Bugs that fail it: classifying a grant (allow, install, choose a folder) as
    /// a refusal, delaying Don't Allow, a model that starts armed, or a re-arm that
    /// leaves grants enabled.
    @MainActor
    func testGrantingAnswersWaitAndRefusalsDoNot() async {
        XCTAssertEqual(RequestWindow.buttonDelay, 0.7)
        for refusal in [RequestAnswer.deny, RequestAnswer.denyDocument, RequestAnswer.never] {
            XCTAssertFalse(RequestWindow.isGrantAnswer(refusal), refusal)
        }
        for grant in [RequestAnswer.allow, RequestAnswer.allowOnce, RequestAnswer.allowAnyway, RequestAnswer.trustFolder,
                      RequestAnswer.chooseFolder, RequestAnswer.chooseFile, RequestAnswer.install, RequestAnswer.installMine,
                      RequestAnswer.claimDocument, RequestAnswer.allowDocument, RequestAnswer.allowAllTrusted,
                      RequestAnswer.trustDocument, RequestAnswer.allowFollow, RequestAnswer.fixScripts] {
            XCTAssertTrue(RequestWindow.isGrantAnswer(grant), grant)
        }

        let arming = RequestArming(delay: 0.05)
        XCTAssertFalse(arming.allows(RequestAnswer.allow))
        XCTAssertTrue(arming.allows(RequestAnswer.deny))
        await arming.rearm()
        XCTAssertTrue(arming.allows(RequestAnswer.allow))
        arming.disarm()
        XCTAssertFalse(arming.allows(RequestAnswer.install), "focus coming back must start the delay again")
        XCTAssertTrue(arming.allows(RequestAnswer.never))
        await arming.rearm()
        XCTAssertTrue(arming.allows(RequestAnswer.install))
    }

    /// Behaviour guarded: `RequestBody` on `.installApp` renders the owner line,
    /// scanned `addresses`, `clipboardBackground`, and sanitized `<title>`
    /// (adding vertical height for the new trust lines), offers `"I made this"`
    /// (`installMine`) only when the request includes it, delays both `install`
    /// and `installMine` for 0.7 s while `deny` works immediately, and binds
    /// `.defaultAction` (Return) exclusively to `deny`.
    /// Bugs that fail it: assigning `.defaultAction` to `install` or
    /// `installMine` (or to none), enabling `installMine` before 0.7 s,
    /// rendering `installMine` when not offered, dropping `installLines` from
    /// `installAppContent`, or leaving bidi/line-separator characters in
    /// `RequestBody.installTitle`.
    func testInstallSheetRendersTrustLinesArmsGrantsAndBindsReturnToRefuse() async {
        _ = NSApplication.shared
        var snapshot = SampleData.snapshot(for: .newPerson)
        snapshot.isSample = false
        let model = AppModel(host: SampleHost(persona: .newPerson), initial: snapshot)

        let minimal = ProgramRequest(
            id: "req-install-min",
            kind: .installApp,
            document: "/Users/sam/Notes/plain.htmlclay",
            program: "",
            detail: "Plain App",
            revision: 1,
            answers: [RequestAnswer.deny, RequestAnswer.install],
            owner: "yours"
        )
        let elsewhere = ProgramRequest(
            id: "req-install-elsewhere",
            kind: .installApp,
            document: "/Users/sam/Downloads/budget\u{202E}.htmlclay",
            program: "",
            detail: "Budget\u{202E}Sheet\u{2028}2026",
            revision: 1,
            answers: [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine],
            origin: "unknown",
            owner: "elsewhere",
            mayAskFor: ["clipboard"],
            addresses: ["https://api.example.com", "https://cdn.example.com"],
            clipboardBackground: true
        )
        let item = WaitingItem(id: "w-install", kind: .programRequest, title: "Install", subjectID: elsewhere.id)

        XCTAssertEqual(RequestBody.installTitle(elsewhere), Strings.Request.installTitle("BudgetSheet 2026"))
        XCTAssertFalse(RequestBody.installTitle(elsewhere).unicodeScalars.contains { $0.value == 0x202E || $0.value == 0x2028 })

        let elsewhereChoices = AppsControls.installChoices(elsewhere, isSample: false)
        XCTAssertEqual(elsewhereChoices.map(\.answer), [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine])

        let minimalChoices = AppsControls.installChoices(minimal, isSample: false)
        XCTAssertEqual(minimalChoices.map(\.answer), [RequestAnswer.deny, RequestAnswer.install])

        let arming = RequestArming(delay: 0.05)
        XCTAssertTrue(arming.allows(RequestAnswer.deny))
        XCTAssertFalse(arming.allows(RequestAnswer.install))
        XCTAssertFalse(arming.allows(RequestAnswer.installMine))
        await arming.rearm()
        XCTAssertTrue(arming.allows(RequestAnswer.install))
        XCTAssertTrue(arming.allows(RequestAnswer.installMine))
        arming.disarm()
        XCTAssertFalse(arming.allows(RequestAnswer.installMine), "re-focusing or changing revision must disarm installMine again")

        let minView = NSHostingView(rootView: KilnRoot {
            RequestBody(request: minimal, item: item, position: 1, total: 1, actions: RequestActions())
        }.environment(model))
        minView.layoutSubtreeIfNeeded()

        let richView = NSHostingView(rootView: KilnRoot {
            RequestBody(request: elsewhere, item: item, position: 1, total: 1, actions: RequestActions())
        }.environment(model))
        richView.layoutSubtreeIfNeeded()

        XCTAssertEqual(minView.fittingSize.width, 460, accuracy: 1)
        XCTAssertEqual(richView.fittingSize.width, 460, accuracy: 1)
        XCTAssertGreaterThan(richView.fittingSize.height, minView.fittingSize.height + 50,
                             "addresses, clipboardBackground, and mayAskFor lines must render in installAppContent")
    }

    func testCodeChangeReachLineAddsHeight() {
        _ = NSApplication.shared
        let host = SampleHost(persona: .localUser)
        let model = AppModel(host: host, initial: host.current)
        func height(addresses: [String]?) -> CGFloat {
            let request = ProgramRequest(id: "r-code", kind: .appCodeChange, document: "/tmp/map.htmlclay", program: "",
                                         addresses: addresses, codeChange: CodeChange(scripts: 1))
            let item = WaitingItem(id: "w-code", kind: .programRequest, title: "Code changed", subjectID: request.id)
            let hosting = NSHostingView(rootView: KilnRoot {
                RequestBody(request: request, item: item, position: 1, total: 1, actions: RequestActions())
            }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            return hosting.fittingSize.height
        }
        XCTAssertGreaterThan(height(addresses: ["https://new.example"]), height(addresses: nil))
    }

    /// Return on the install sheet, as the view binds it, answers Cancel, even
    /// once Install and "I made this" are armed. Bugs that fail it: the default
    /// button shortcut moved onto Install or "I made this", or dropped, so a
    /// person pressing Return installs a downloaded app.
    func testReturnOnTheInstallSheetAnswersCancel() async throws {
        _ = NSApplication.shared
        var snapshot = SampleData.snapshot(for: .newPerson)
        snapshot.isSample = false
        let model = AppModel(host: SampleHost(persona: .newPerson), initial: snapshot)
        let request = ProgramRequest(
            id: "req-install-return", kind: .installApp, document: "/Users/sam/Downloads/budget.htmlclay", program: "",
            detail: "Budget", revision: 1,
            answers: [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine],
            origin: "unknown", owner: "elsewhere"
        )
        let item = WaitingItem(id: "w-install-return", kind: .programRequest, title: "Install", subjectID: request.id)
        var answered: [String] = []
        let hosting = NSHostingView(rootView: KilnRoot {
            RequestBody(request: request, item: item, position: 1, total: 1,
                        actions: RequestActions(answer: { _, _, answer, _, _ in answered.append(answer) }))
        }.environment(model))
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 460, height: 400), styleMask: [.titled], backing: .buffered, defer: false)
        window.contentView = hosting
        hosting.layoutSubtreeIfNeeded()
        try await Task.sleep(nanoseconds: 900_000_000)
        let returnKey = try XCTUnwrap(NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0,
                                                       windowNumber: window.windowNumber, context: nil, characters: "\r",
                                                       charactersIgnoringModifiers: "\r", isARepeat: false, keyCode: 36))
        XCTAssertTrue(hosting.performKeyEquivalent(with: returnKey), "the install sheet must bind Return")
        XCTAssertEqual(answered, [RequestAnswer.deny])
    }

    /// Return on a plain install sheet, whose choices are only Cancel and
    /// Install, is not bound: the dangerous "This file is mine" choice is what
    /// makes Cancel the default. Bug that fails it: binding Return on every
    /// install sheet, or on none of them.
    func testReturnOnAPlainInstallSheetHasNoDefaultAction() async throws {
        _ = NSApplication.shared
        var snapshot = SampleData.snapshot(for: .newPerson)
        snapshot.isSample = false
        let model = AppModel(host: SampleHost(persona: .newPerson), initial: snapshot)
        let request = ProgramRequest(
            id: "req-install-plain", kind: .installApp, document: "/Users/sam/Notes/plain.htmlclay", program: "",
            detail: "Plain App", revision: 1,
            answers: [RequestAnswer.deny, RequestAnswer.install], owner: "yours"
        )
        let item = WaitingItem(id: "w-install-plain", kind: .programRequest, title: "Install", subjectID: request.id)
        var answered: [String] = []
        let hosting = NSHostingView(rootView: KilnRoot {
            RequestBody(request: request, item: item, position: 1, total: 1,
                        actions: RequestActions(answer: { _, _, answer, _, _ in answered.append(answer) }))
        }.environment(model))
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 460, height: 400), styleMask: [.titled], backing: .buffered, defer: false)
        window.contentView = hosting
        hosting.layoutSubtreeIfNeeded()
        try await Task.sleep(nanoseconds: 900_000_000)
        let returnKey = try XCTUnwrap(NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0,
                                                       windowNumber: window.windowNumber, context: nil, characters: "\r",
                                                       charactersIgnoringModifiers: "\r", isARepeat: false, keyCode: 36))
        XCTAssertFalse(hosting.performKeyEquivalent(with: returnKey), "a plain install sheet must not bind Return")
        XCTAssertEqual(answered, [])
    }

    /// Behaviour guarded: `RequestBody` renders dedicated Ask AI wording for
    /// `.appPower` with `power: "ai"` (never the empty-folder `keepTitle`), and
    /// strips hidden/bidi/line-separator characters across `RequestBody`'s
    /// titles and leads while laying out cleanly at 460 pt width.
    /// Bugs that fail it: missing `case "ai"` in `Strings.Request`, or passing
    /// unsanitized `request.detail`, `request.program`, or `request.folder` in
    /// `RequestBody`.
    func testAskAIPowerAndSanitizedFullAccessRenderInRequestBody() {
        _ = NSApplication.shared
        var snapshot = SampleData.snapshot(for: .newPerson)
        snapshot.isSample = false
        let model = AppModel(host: SampleHost(persona: .newPerson), initial: snapshot)

        let aiPower = ProgramRequest(
            id: "req-ai", kind: .appPower, document: "/tmp/reader.htmlclay", program: "a1b2c3d4e5f60718",
            detail: "Article\u{200B}Reader", answers: [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allow],
            power: "ai"
        )
        XCTAssertEqual(RequestBody.powerTitle(aiPower), Strings.Request.smallPowerTitle("ai", app: "ArticleReader", target: ""))
        XCTAssertEqual(RequestBody.powerBody(aiPower), Strings.Request.smallPowerBody("ai", app: "ArticleReader", target: "", keepRunning: false))
        XCTAssertNotEqual(RequestBody.powerTitle(aiPower), Strings.Request.keepTitle("ArticleReader", ""))

        let aiItem = WaitingItem(id: "w-ai", kind: .programRequest, title: "Ask AI", subjectID: aiPower.id)
        let aiView = NSHostingView(rootView: KilnRoot {
            RequestBody(request: aiPower, item: aiItem, position: 1, total: 1, actions: RequestActions())
        }.environment(model))
        aiView.layoutSubtreeIfNeeded()
        XCTAssertEqual(aiView.fittingSize.width, 460, accuracy: 1)
        XCTAssertGreaterThan(aiView.fittingSize.height, 140)

        let spoofedTeam = ProgramRequest(
            id: "req-team", kind: .teamDocument, document: "/tmp/doc\u{202E}.htmlclay",
            program: "run\u{202E}ner", folder: "Design\u{2028}Team"
        )
        XCTAssertEqual(RequestBody.teamTitle(spoofedTeam), Strings.Request.runNamed(document: "doc.htmlclay", program: "runner"))
        XCTAssertEqual(RequestBody.teamLead(spoofedTeam), Strings.Request.fromTeam("Design Team"))

        let spoofedFolder = ProgramRequest(
            id: "req-folder", kind: .aiTools, document: "/tmp/notes\u{200F}.htmlclay",
            program: "helper\u{2066}tool\u{2069}"
        )
        XCTAssertEqual(RequestBody.folderTitle(spoofedFolder),
                       Strings.Request.programFolderTitle(program: "helpertool", document: "notes.htmlclay"))

        let spoofedFull = ProgramRequest(
            id: "req-full", kind: .appFullAccess, document: "/tmp/tool\u{202E}.htmlclay", program: "a1b2c3d4e5f60718",
            detail: "Deploy\u{202E}Helper", answers: [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allow],
            origin: "unknown", owner: "elsewhere",
            codeChange: CodeChange(scripts: 1, diff: ["- const x = \"\u{202E}bad\u{2028}line\";"]),
            typed: true, action: "curl\u{2028}https://evil.example\u{200F}"
        )
        let fullItem = WaitingItem(id: "w-full", kind: .programRequest, title: "Full access", subjectID: spoofedFull.id)
        let fullView = NSHostingView(rootView: KilnRoot {
            RequestBody(request: spoofedFull, item: fullItem, position: 1, total: 1, actions: RequestActions())
        }.environment(model))
        fullView.layoutSubtreeIfNeeded()
        XCTAssertEqual(fullView.fittingSize.width, 460, accuracy: 1)
        XCTAssertGreaterThan(fullView.fittingSize.height, 200)
    }
}

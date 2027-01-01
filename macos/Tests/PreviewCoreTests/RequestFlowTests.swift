import XCTest
@testable import PreviewCore

@MainActor
private final class AnswerHost: HostClient {
    private(set) var recorded: [HostAction] = []
    private let outcome: HostOutcome

    init(_ outcome: HostOutcome) { self.outcome = outcome }

    func load() async throws -> HostSnapshot { HostSnapshot() }

    func perform(_ action: HostAction) async -> HostOutcome {
        recorded.append(action)
        return outcome
    }

    func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> { .success(HostCheckAnswer()) }

    func subscribe(_ onChange: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription { HostSubscription {} }
}

@MainActor
final class RequestFlowTests: XCTestCase {
    private static let fixtures = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .appendingPathComponent("Fixtures/v1")

    private let budget = ProgramRequest(id: "r3f09a1c22b7e", kind: .folderRead, document: "budget.htmlclay",
                                        program: String(), folder: "Receipts", path: "/Users/x/Receipts",
                                        detail: String(), revision: 2,
                                        answers: ["deny", "allow-once", "trust-folder"])
    private var budgetItem: WaitingItem {
        WaitingItem(id: "w-budget", kind: .programRequest, title: "budget.htmlclay wants", subjectID: budget.id)
    }

    override func tearDown() async throws {
        await LiveHost.stopAll()
    }

    private func waitUntil(_ message: String, timeout: TimeInterval = 10, _ check: () -> Bool) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if check() { return }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        XCTAssertTrue(check(), message)
    }

    func testASnapshotWithAnswersDecodes() throws {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("trustedFolder.snapshot.json"))
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: data)
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let source = try XCTUnwrap(wire.requests.first)
        let request = try XCTUnwrap(snapshot.requests.first)
        XCTAssertEqual(request.id, source.id)
        XCTAssertEqual(request.kind.rawValue, source.kind)
        XCTAssertEqual(request.revision, source.revision)
        XCTAssertEqual(request.answers, source.answers)
        XCTAssertFalse(request.answers.isEmpty)
    }

    func testAnAppsQuestionsDecodeWhatTheHostSent() throws {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("trustedFolder.snapshot.json"))
        var root = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        root["requests"] = [[
            "id": "r-app", "kind": "appCodeChange", "revision": 1, "document": "/tmp/focus.htmlclay",
            "program": "", "folder": "", "path": "", "detail": "Focus Timer",
            "answers": ["deny", "never", "allow"],
            "power": "files-keep", "target": "Notes", "loads": ["cdn.example.com"],
            "codeChange": ["added": ["notifications"], "removed": ["clipboard"], "scripts": 1, "handlers": 2,
                           "other": 0, "valuesOnly": true, "diff": ["- const a = 1;", "+ const a = 2;"],
                           "diffCut": true, "noBefore": false, "held": ["files"]],
        ]]
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: try JSONSerialization.data(withJSONObject: root))
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let request = try XCTUnwrap(snapshot.requests.first)
        XCTAssertEqual(request.kind, .appCodeChange)
        XCTAssertEqual(request.answers, ["deny", "never", "allow"])
        XCTAssertEqual(request.detail, "Focus Timer")
        XCTAssertEqual(request.power, "files-keep")
        XCTAssertEqual(request.target, "Notes")
        XCTAssertEqual(request.loads, ["cdn.example.com"])
        let change = try XCTUnwrap(request.codeChange)
        XCTAssertEqual(change.added, ["notifications"])
        XCTAssertEqual(change.removed, ["clipboard"])
        XCTAssertEqual(change.scripts, 1)
        XCTAssertEqual(change.handlers, 2)
        XCTAssertEqual(change.other, 0)
        XCTAssertTrue(change.valuesOnly)
        XCTAssertEqual(change.diff, ["- const a = 1;", "+ const a = 2;"])
        XCTAssertTrue(change.diffCut)
        XCTAssertFalse(change.noBefore)
        XCTAssertEqual(change.held, ["files"])
    }

    func testAnAppsQuestionsOfferNotNowNeverAndAllowInThatOrder() {
        let power = ProgramRequest(id: "r1", kind: .appPower, document: "/tmp/focus.htmlclay", program: "",
                                   detail: "Focus Timer", power: "files-keep", target: "Notes")
        XCTAssertEqual(RequestControls.answers(power, isSample: true),
                       [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allow, RequestAnswer.allowFollow])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: power, isSample: true)?.title,
                       Strings.Request.notNow)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.never, in: power, isSample: true)?.title,
                       Strings.Request.neverForThisApp)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allow, in: power, isSample: true)?.title,
                       Strings.Request.allow)

        let change = ProgramRequest(id: "r2", kind: .appCodeChange, document: "/tmp/focus.htmlclay", program: "",
                                    detail: "Focus Timer", answers: ["deny", "never", "allow"])
        XCTAssertEqual(RequestControls.answers(change, isSample: false), ["deny", "never", "allow"])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.never, in: change, isSample: false)?.title, RequestAnswer.never)
        XCTAssertEqual(RequestControls.answers(change, isSample: true),
                       [RequestAnswer.deny, RequestAnswer.allow, RequestAnswer.allowFollow])

        let full = ProgramRequest(id: "r3", kind: .appFullAccess, document: "/tmp/focus.htmlclay", program: "",
                                  detail: "Focus Timer", answers: ["deny", "never", "allow"])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.never, in: full, isSample: false)?.title,
                       Strings.Request.neverForThisApp)
    }

    /// A served page's question says Never for This Page, while an installed
    /// app's full-access question keeps Never for This App. Bugs that fail it: a
    /// page told it is an app, or every full-access question given the page words.
    func testAPagesNeverAnswerNamesThePage() {
        let page = ProgramRequest(id: "r1", kind: .appFullAccess, document: "", program: "page-0123456789abcdef",
                                  detail: "Budget", answers: ["deny", "never", "allow"])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.never, in: page, isSample: false)?.title,
                       Strings.Request.neverForThisPage)
        let app = ProgramRequest(id: "r2", kind: .appFullAccess, document: "/tmp/focus.htmlclay", program: "app-1",
                                 detail: "Focus Timer", answers: ["deny", "never", "allow"])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.never, in: app, isSample: false)?.title,
                       Strings.Request.neverForThisApp)
    }

    /// A full-access question and an unpinned refusal decode every field the
    /// host sends. Bug that fails it: fixes decoded with snake_case keys, so
    /// noVersion comes back nil.
    func testFullAccessQuestionsDecodeEveryField() throws {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("trustedFolder.snapshot.json"))
        var root = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        root["requests"] = [[
            "id": "r-full", "kind": "appFullAccess", "revision": 2, "document": "/tmp/focus.htmlclay",
            "program": "", "folder": "", "path": "", "detail": "Focus Timer",
            "answers": ["deny", "never", "allow", "allow-follow"], "typed": true,
            "action": "/usr/bin/say Time is up", "origin": "unknown",
            "codeChange": ["added": [], "removed": [], "scripts": 1, "handlers": 0, "other": 0,
                           "valuesOnly": false, "diff": ["- const a = 1;", "+ const a = 2;"],
                           "diffCut": false, "noBefore": false, "held": ["full-access"]],
        ], [
            "id": "r-unpinned", "kind": "appUnpinned", "revision": 1, "document": "/tmp/focus.htmlclay",
            "program": "", "folder": "", "path": "", "detail": "Focus Timer",
            "answers": ["deny"], "power": "full-access",
            "fixes": [["src": "https://cdn.example/a@1.0/a.js", "action": "pin"],
                      ["src": "https://cdn.example/b.js", "action": "copy", "noVersion": true],
                      ["src": "http://cdn.example/c.js", "action": "cannot", "why": "http"]],
        ]]
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: try JSONSerialization.data(withJSONObject: root))
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let full = try XCTUnwrap(snapshot.requests.first)
        XCTAssertEqual(full.kind, .appFullAccess)
        XCTAssertEqual(full.typed, true)
        XCTAssertEqual(full.action, "/usr/bin/say Time is up")
        XCTAssertEqual(full.origin, "unknown")
        XCTAssertEqual(full.answers, ["deny", "never", "allow", "allow-follow"])
        XCTAssertEqual(full.codeChange?.held, ["full-access"])
        let unpinned = try XCTUnwrap(snapshot.requests.last)
        XCTAssertEqual(unpinned.kind, .appUnpinned)
        let fixes = try XCTUnwrap(unpinned.fixes)
        XCTAssertEqual(fixes.map(\.action), ["pin", "copy", "cannot"])
        XCTAssertEqual(fixes[1].noVersion, true)
        XCTAssertEqual(fixes[2].why, "http")
    }

    /// The question says what the app is trying to do: a command line, or a file
    /// call on its path. Bug that fails it: a file call worded as a command
    /// ("It's trying to run: write /tmp/note.txt").
    func testFullAccessTitleNamesTheCommandOrTheFileCall() {
        let run = ProgramRequest(id: "r1", kind: .appFullAccess, document: "/tmp/focus.htmlclay", program: "",
                                 detail: "Focus Timer", answers: ["deny", "never", "allow"], action: "git status")
        XCTAssertEqual(RequestControls.fullAccessTitle(run), Strings.Request.fullAccessQuestion("Focus Timer", command: "git status"))
        var file = run
        file.action = "write"
        file.target = "/tmp/note.txt"
        XCTAssertEqual(RequestControls.fullAccessTitle(file),
                       Strings.Request.fullAccessQuestion("Focus Timer", fileAction: Strings.Request.fullAccessFileAction("write", path: "/tmp/note.txt")))
    }

    /// Allow sends the follow answer only while David's checkbox is ticked, and
    /// only when the host offered it. Guards item 49. Bug that fails it:
    /// allow-follow sent as its own fourth button's answer.
    func testFullAccessFollowIsTheCheckboxNotAFourthButton() {
        let mine = ProgramRequest(id: "r1", kind: .appFullAccess, document: "/tmp/focus.htmlclay", program: "",
                                  detail: "Focus Timer", answers: ["deny", "never", "allow", "allow-follow"])
        XCTAssertTrue(RequestControls.showsFollowCheckbox(mine, isSample: false))
        XCTAssertEqual(RequestControls.allowAnswer(followChecked: false, request: mine), RequestAnswer.allow)
        XCTAssertEqual(RequestControls.allowAnswer(followChecked: true, request: mine), RequestAnswer.allowFollow)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allow, in: mine, isSample: false)?.title,
                       Strings.Request.allowFullAccess)

        let stranger = ProgramRequest(id: "r2", kind: .appFullAccess, document: "/tmp/focus.htmlclay", program: "",
                                      detail: "Focus Timer", answers: ["deny", "never", "allow"], typed: true)
        XCTAssertFalse(RequestControls.showsFollowCheckbox(stranger, isSample: false))
        XCTAssertEqual(RequestControls.allowAnswer(followChecked: true, request: stranger), RequestAnswer.allow)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: stranger, isSample: false)?.title,
                       Strings.Request.keepLimited)
    }

    /// The typed warning's Allow works only for the exact phrase, and the
    /// answer carries what was typed. Bug that fails it: the local check
    /// trimming nothing.
    /// A smaller power's question shows the same box, and its Allow sends
    /// allow-follow while the box is ticked. Bug that fails it: the box offered
    /// on full access only.
    func testASmallPowersAllowSendsTheFollowAnswer() {
        let mine = ProgramRequest(id: "r1", kind: .appPower, document: "/tmp/focus.htmlclay", program: "",
                                  detail: "Focus Timer", answers: ["deny", "never", "allow", "allow-follow"], power: "menu-bar")
        XCTAssertTrue(RequestControls.showsFollowCheckbox(mine, isSample: false))
        XCTAssertEqual(RequestControls.allowAnswer(followChecked: true, request: mine), RequestAnswer.allowFollow)
        XCTAssertEqual(RequestControls.allowAnswer(followChecked: false, request: mine), RequestAnswer.allow)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allow, in: mine, isSample: false)?.title, Strings.Request.allow)
    }

    /// The hourly question says Keep Asking Today on Allow and has no box.
    func testTheHourlyQuestionNamesKeepAskingToday() {
        let hourly = ProgramRequest(id: "r1", kind: .appPower, document: "/tmp/focus.htmlclay", program: "",
                                    detail: "Focus Timer", answers: ["deny", "never", "allow"], power: "ai-hourly")
        XCTAssertFalse(RequestControls.showsFollowCheckbox(hourly, isSample: false))
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allow, in: hourly, isSample: false)?.title, Strings.Request.keepAskingToday)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: hourly, isSample: false)?.title, Strings.Request.notNow)
    }

    func testATypedAnswerNeedsTheExactPhrase() {
        let request = ProgramRequest(id: "r1", kind: .appFullAccess, document: "/tmp/focus.htmlclay", program: "",
                                     detail: "Focus Timer", revision: 7,
                                     answers: ["deny", "never", "allow"], typed: true)
        XCTAssertFalse(RequestControls.phraseOK("i understand"))
        XCTAssertFalse(RequestControls.phraseOK("I understand"))
        XCTAssertTrue(RequestControls.phraseOK(" I UNDERSTAND "))
        XCTAssertEqual(RequestFlow.action(RequestAnswer.allow, text: " I UNDERSTAND ", request: request),
                       .answer(requestID: "r1", revision: 7, answer: RequestAnswer.allow, text: " I UNDERSTAND "))
    }

    func testClosingAnAppsQuestionAnswersNotNow() throws {
        let request = ProgramRequest(id: "r1", kind: .appPower, document: "/tmp/focus.htmlclay", program: "",
                                     detail: "Focus Timer", revision: 4, answers: ["deny", "never", "allow"])
        let item = WaitingItem(id: "w1", kind: .programRequest, title: "Focus Timer", subjectID: request.id)
        let snapshot = HostSnapshot(requests: [request], waiting: [item])
        XCTAssertEqual(RequestFlow.closeAction(itemID: item.id, in: snapshot),
                       .answer(requestID: request.id, revision: 4, answer: RequestAnswer.deny, path: String()))
        var codeChange = request
        codeChange.kind = .appCodeChange
        let other = WaitingItem(id: "w2", kind: .programRequest, title: "Focus Timer", subjectID: codeChange.id)
        XCTAssertEqual(RequestFlow.closeAction(itemID: other.id, in: HostSnapshot(requests: [codeChange], waiting: [other])),
                       .answer(requestID: codeChange.id, revision: 4, answer: RequestAnswer.deny, path: String()))
        var install = request
        install.kind = .installApp
        let installItem = WaitingItem(id: "w3", kind: .programRequest, title: "Focus Timer", subjectID: install.id)
        XCTAssertNotNil(RequestFlow.closeAction(itemID: installItem.id, in: HostSnapshot(requests: [install], waiting: [installItem])))
        var folderRead = request
        folderRead.kind = .folderRead
        let readItem = WaitingItem(id: "w4", kind: .programRequest, title: "Receipts", subjectID: folderRead.id)
        XCTAssertNil(RequestFlow.closeAction(itemID: readItem.id, in: HostSnapshot(requests: [folderRead], waiting: [readItem])))
    }

    /// This File Is Mine: the sample question needs the typed phrase, its
    /// buttons are David\u{2019}s words, and closing it answers Not Now. Bug that
    /// fails it: the claim treated as a one-click warning, or closing it left
    /// the page waiting.
    func testThisFileIsMineNeedsThePhraseAndClosingItSaysNotNow() {
        let (request, item) = SampleData.request(.claimDocument)
        XCTAssertTrue(RequestControls.needsPhrase(request))
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allow, in: request, isSample: true)?.title, Strings.Request.thisFileIsMine)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: request, isSample: true)?.title, Strings.Request.notNow)
        XCTAssertEqual(RequestFlow.closeAction(itemID: item.id, in: HostSnapshot(requests: [request], waiting: [item])),
                       .answer(requestID: request.id, revision: request.revision, answer: RequestAnswer.deny, path: String()))
    }

    func testOneClickSendsOneAnswerWithTheRequestsIDAndRevision() throws {
        XCTAssertEqual(RequestFlow.action(RequestAnswer.allowOnce, request: budget),
                       .answer(requestID: "r3f09a1c22b7e", revision: 2, answer: "allow-once", path: String()))

        let plain = try XCTUnwrap(HostActionWire.wire(RequestFlow.action(RequestAnswer.allowOnce, request: budget)))
        XCTAssertEqual(plain.type, "request.answer")
        XCTAssertEqual(plain.args, ["id": .string("r3f09a1c22b7e"),
                                    "revision": .int(2),
                                    "answer": .string("allow-once")])

        let picked = try XCTUnwrap(HostActionWire.wire(
            RequestFlow.action(RequestAnswer.chooseFile, path: "/Users/x/bin/resize", request: budget)))
        XCTAssertEqual(picked.args["path"], .string("/Users/x/bin/resize"))
    }

    func testTheAllTrustedOptionIsOneAnswer() throws {
        let found = ProgramRequest(id: "r1", kind: .found, document: "todo.htmlclay", program: "todo-search",
                                   path: "/Users/x/bin/todo-search", revision: 4,
                                   answers: ["deny", "allow-document", "allow-all-trusted", "choose-file"])
        XCTAssertEqual(RequestControls.options(found, isSample: false),
                       [RequestAnswer.allowDocument, RequestAnswer.allowAllTrusted])
        XCTAssertTrue(RequestControls.showsAllTrusted(found, isSample: false))

        let wire = try XCTUnwrap(HostActionWire.wire(
            RequestFlow.action(RequestAnswer.allowAllTrusted, request: found)))
        XCTAssertEqual(wire.args, ["id": .string("r1"),
                                   "revision": .int(4),
                                   "answer": .string("allow-all-trusted")])
    }

    func testATeamDocumentCanNeverOfferAllTrusted() {
        let team = ProgramRequest(id: "r-team", kind: .teamDocument, document: "roadmap.html",
                                  program: "export-csv", folder: "Design Team", path: "/Users/x/bin/export-csv.py",
                                  revision: 1, answers: ["deny", "allow-document", "choose-file"])
        XCTAssertFalse(RequestControls.showsAllTrusted(team, isSample: false))
        XCTAssertFalse(RequestControls.options(team, isSample: false).contains(RequestAnswer.allowAllTrusted))
        XCTAssertNil(RequestControls.choice(RequestAnswer.allowAllTrusted, in: team, isSample: false))

        let sample = SampleData.request(.teamDocument).request
        XCTAssertFalse(RequestControls.showsAllTrusted(sample, isSample: true))
        XCTAssertFalse(RequestControls.options(sample, isSample: true).contains(RequestAnswer.allowAllTrusted))
    }

    func testOnlyOfferedAnswersAreShown() {
        let mainFolder = ProgramRequest(id: "r2", kind: .folderRead, document: "budget.htmlclay", program: String(),
                                        folder: "Documents", path: "~/Documents", revision: 1,
                                        answers: ["deny", "allow-once"])
        XCTAssertNil(RequestControls.choice(RequestAnswer.trustFolder, in: mainFolder, isSample: false))
        XCTAssertNotNil(RequestControls.choice(RequestAnswer.trustFolder, in: budget, isSample: false))
        XCTAssertNotNil(RequestControls.choice(RequestAnswer.allowOnce, in: budget, isSample: false))
        XCTAssertNotNil(RequestControls.choice(RequestAnswer.allowOnce, in: mainFolder, isSample: false))
    }

    func testARefusedAnswerKeepsTheWindowOnTheSameRequest() async {
        let item = budgetItem
        let roadmap = ProgramRequest(id: "r-roadmap", kind: .found, document: "roadmap.html", program: "export-csv",
                                     path: "/Users/x/bin/export-csv.py", revision: 1,
                                     answers: ["deny", "allow-document", "allow-all-trusted", "choose-file"])
        let queued = WaitingItem(id: "w-roadmap", kind: .programRequest, title: "roadmap.html wants", subjectID: roadmap.id)
        let refusal = HostRefusal(code: "request-changed", text: "That question changed.")
        let host = AnswerHost(.refused(refusal))
        let model = AppModel(host: host, initial: HostSnapshot(requests: [budget, roadmap], waiting: [item, queued]))

        let move = await RequestFlow.answer(RequestAnswer.allowOnce, request: budget, item: item, model: model)

        XCTAssertEqual(move, .stay)
        XCTAssertEqual(host.recorded, [.answer(requestID: "r3f09a1c22b7e", revision: 2, answer: "allow-once", path: String())])
        XCTAssertEqual(model.snapshot.waiting.map(\.id), ["w-budget", "w-roadmap"])
        XCTAssertEqual(model.snapshot.requests.map(\.id), ["r3f09a1c22b7e", "r-roadmap"])
        XCTAssertEqual(model.lastRefusal?.code, "request-changed")
    }

    func testAnAcceptedAnswerMovesToTheNextRequest() async {
        let item = budgetItem
        let next = WaitingItem(id: "w-roadmap", kind: .programRequest, title: "roadmap.html wants", subjectID: "r-team")
        let after = HostSnapshot(requests: [budget], waiting: [item, next])
        let host = AnswerHost(.done(after))
        let model = AppModel(host: host, initial: HostSnapshot(requests: [budget], waiting: [item, next]))

        let move = await RequestFlow.answer(RequestAnswer.allowOnce, request: budget, item: item, model: model)

        XCTAssertEqual(move, .next(next))
        XCTAssertEqual(host.recorded, [.answer(requestID: "r3f09a1c22b7e", revision: 2, answer: "allow-once", path: String())])
    }

    func testAnsweringALiveReadRequestLetsTheReadThrough() async throws {
        let host = try await LiveHost.start()
        let fable = host.home.appendingPathComponent("work/review/fable")
        let shared = host.home.appendingPathComponent("work/review/shared")
        try FileManager.default.createDirectory(at: fable, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: shared, withIntermediateDirectories: true)
        let page = fable.appendingPathComponent("fable.htmlclay")
        try Data("<html><body>fable</body></html>".utf8).write(to: page)
        try Data("console.log('redpen')".utf8).write(to: shared.appendingPathComponent("redpen.js"))

        let model = AppModel(host: host.client, initial: try await host.client.load())
        _ = await model.submit(.openFile(path: page.path))

        let opened = try await openedURL(in: host.home.appendingPathComponent("open.log"))
        let read = Task { await fetch(opened, path: "/work/review/shared/redpen.js") }

        await waitUntil("the read question never reached the snapshot") {
            model.snapshot.requests.contains { $0.kind == .folderRead }
        }
        let request = try XCTUnwrap(model.snapshot.requests.first { $0.kind == .folderRead })
        XCTAssertEqual(request.answers, ["deny", "allow-once", "trust-folder"])
        XCTAssertTrue(RequestControls.offers(RequestAnswer.allowOnce, in: request, isSample: false))
        let item = try XCTUnwrap(model.snapshot.waiting.first { $0.subjectID == request.id })

        let move = await RequestFlow.answer(RequestAnswer.allowOnce, request: request, item: item, model: model)
        guard case let .next(remaining) = move else {
            XCTFail("the live host refused allow-once: \(model.lastRefusal?.code ?? String())")
            return
        }
        XCTAssertNil(remaining, "the answered request stayed in the queue")

        let (status, body) = await read.value
        XCTAssertEqual(status, 200, "an allowed read was not served")
        XCTAssertTrue(body.contains("redpen"), "the allowed read answered without the file's text: \(body)")
        XCTAssertFalse(model.snapshot.requests.contains { $0.id == request.id }, "the question stayed after the answer")
    }

    private func openedURL(in log: URL) async throws -> URL {
        let deadline = Date().addingTimeInterval(10)
        while Date() < deadline {
            if let text = try? String(contentsOf: log, encoding: .utf8),
               let line = text.split(separator: "\n").first(where: { $0.hasPrefix("http") }),
               let url = URL(string: String(line)) {
                return url
            }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        throw LiveHostFailure.start("the host never logged the URL it opened at \(log.path)")
    }

    private func fetch(_ base: URL, path: String) async -> (Int, String) {
        var components = URLComponents(url: base, resolvingAgainstBaseURL: false)
        components?.path = path
        components?.query = nil
        guard let url = components?.url,
              let (data, response) = try? await URLSession.shared.data(from: url) else { return (0, String()) }
        return ((response as? HTTPURLResponse)?.statusCode ?? 0, String(decoding: data, as: UTF8.self))
    }

    /// Behaviour guarded: `Strings.Request.smallPowerTitle` and `smallPowerBody`
    /// have dedicated `COPY:` wording for `power == "ai"` (Ask AI asked once on
    /// an app from elsewhere), and `RequestControls.fullAccessWarning` avoids
    /// saying `"wasn't made on this Mac"` on a claimed `"yours"` app.
    /// Bugs that fail it: missing `case "ai"` so `smallPowerTitle` falls through
    /// to `keepTitle("Focus Timer", "")` (`"Let Focus Timer keep using ?"`), or
    /// contradicting `"Yours"` with `"wasn't made on this Mac"`.
    func testAskAIPowerQuestionUsesAskAIWordingAndClaimedFullAccessAvoidsContradiction() {
        let title = Strings.Request.smallPowerTitle("ai", app: "Focus Timer", target: "")
        let body = Strings.Request.smallPowerBody("ai", app: "Focus Timer", target: "", keepRunning: false)
        XCTAssertNotEqual(title, Strings.Request.keepTitle("Focus Timer", ""))
        XCTAssertNotEqual(body, Strings.Request.keepBody("Focus Timer", ""))
        XCTAssertTrue(title.contains("Ask AI"), title)
        XCTAssertTrue(body.contains("Ask AI"), body)

        let claimed = ProgramRequest(id: "r-claimed", kind: .appFullAccess, document: "/tmp/focus.htmlclay",
                                     program: "a1b2c3d4e5f60718", detail: "Focus Timer",
                                     answers: ["deny", "never", "allow"], origin: "mine", owner: "yours", typed: true)
        let claimedWarn = RequestControls.fullAccessWarning(claimed)
        XCTAssertFalse(claimedWarn.contains("wasn't made"), claimedWarn)

        let stranger = ProgramRequest(id: "r-else", kind: .appFullAccess, document: "/tmp/focus.htmlclay",
                                      program: "a1b2c3d4e5f60718", detail: "Focus Timer",
                                      answers: ["deny", "never", "allow"], origin: "unknown", owner: "elsewhere", typed: true)
        XCTAssertTrue(RequestControls.fullAccessWarning(stranger).contains("wasn't made"))
    }

    /// Behaviour guarded: `RequestControls.cleanText`, `cleanDiffLine`,
    /// `appName`, `documentName`, `fileName`, `fullAccessTitle`, and `fixes`
    /// strip Unicode control characters, bidi overrides (`U+202A-202E`),
    /// isolates (`U+2066-2069`), marks (`U+200E`, `U+200F`, `U+061C`), and
    /// zero-width characters (`U+200B-200D`, `U+2060`, `U+FEFF`), turn line and
    /// paragraph breaks (`U+2028`, `U+2029`, `\r\n`, `\n`, `\t`) into spaces,
    /// and fall back to the file name when `<title>` holds only hidden scalars.
    /// Bugs that fail it: leaving any bidi/zero-width/line-separator scalar in
    /// `cleanText` or `cleanDiffLine`, trimming unified diff context indentation,
    /// or returning an empty string from `appName`.
    func testCleanTextAndCleanDiffLineStripControlBidiAndZeroWidthCharacters() {
        let spoofed = "\u{FEFF}Safe\u{200B}\u{200C}\u{200D}\u{2060}App\u{202E}txt.exe\u{202C}\u{2066}iso\u{2069}\u{200E}\u{200F}\u{061C}\u{0007}\u{0085}Line1\u{2028}Line2\u{2029}Line3\r\nLine4\tEnd"
        XCTAssertEqual(RequestControls.cleanText(spoofed),
                       "SafeApptxt.exeiso Line1 Line2 Line3 Line4 End")

        XCTAssertEqual(RequestControls.cleanDiffLine("  \tconst x = \"\u{202E}evil\u{2028}break\u{200B}\";\r"),
                       "      const x = \"evil break\"; ")
        XCTAssertEqual(RequestControls.cleanDiffLine("+ allow\u{2067}spoof\u{2069}"),
                       "+ allowspoof")

        let blankTitle = ProgramRequest(id: "r-blank", kind: .installApp,
                                        document: "/Users/sam/Downloads/notes\u{202E}.htmlclay",
                                        program: "", detail: "\u{200B}\u{202E}\u{FEFF}")
        XCTAssertEqual(RequestControls.documentName(blankTitle), "notes.htmlclay")
        XCTAssertEqual(RequestControls.appName(blankTitle), "notes.htmlclay")

        let full = ProgramRequest(id: "r-full", kind: .appFullAccess,
                                  document: "/tmp/tool.htmlclay", program: "",
                                  detail: "Build\u{202E}Tool",
                                  action: "rm\u{2028}-rf /tmp/x\u{200F}",
                                  fixes: [ScriptFix(src: "https://cdn.example.com/\u{202E}a.js", action: "pin")])
        let fullTitle = RequestControls.fullAccessTitle(full)
        XCTAssertTrue(fullTitle.contains("BuildTool"), fullTitle)
        XCTAssertTrue(fullTitle.contains("rm -rf /tmp/x"), fullTitle)
        XCTAssertFalse(fullTitle.unicodeScalars.contains { $0.value == 0x202E || $0.value == 0x2028 || $0.value == 0x200F })
        XCTAssertEqual(RequestControls.fixes(full).first?.src, "https://cdn.example.com/a.js")
    }
}

extension RequestFlowTests {
    /// A downloaded HTML file that provides a service asks with Don't Trust as
    /// the safe default and This File Is Mine enabled only after the phrase.
    /// Bugs that fail it: the claim question offering the plain install copy, or
    /// accepting anything but the exact typed phrase.
    func testDownloadedServiceInstallAsksForTheTypedPhrase() {
        let claim = ProgramRequest(id: "r1", kind: .installApp, document: "/tmp/search.htmlclay", program: "",
                                   detail: "Search",
                                   answers: [RequestAnswer.deny, RequestAnswer.installMine],
                                   typed: true, service: true, serviceName: "local-search")
        XCTAssertTrue(RequestControls.isServiceInstall(claim))
        XCTAssertTrue(RequestControls.isServiceInstallClaim(claim))
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: claim, isSample: false)?.title, "Don't Trust")
        XCTAssertEqual(RequestControls.choice(RequestAnswer.installMine, in: claim, isSample: false)?.title, "This File Is Mine")
        XCTAssertTrue(RequestControls.phraseOK("I UNDERSTAND"))
        XCTAssertFalse(RequestControls.phraseOK("i understand"))

        let yours = ProgramRequest(id: "r2", kind: .installApp, document: "/tmp/search.htmlclay", program: "",
                                   detail: "Search", answers: [RequestAnswer.deny, RequestAnswer.install], service: true)
        XCTAssertFalse(RequestControls.isServiceInstallClaim(yours))
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: yours, isSample: false)?.title, "Cancel")
        XCTAssertEqual(RequestControls.choice(RequestAnswer.install, in: yours, isSample: false)?.title, "Install Service")
    }

    /// The caller question names the caller and service, warns about full
    /// access, and trims the summary's trailing period.
    func testServiceCallerQuestionWordsTheWarningAndSummary() {
        let request = ProgramRequest(id: "r3", kind: .serviceCaller, document: "/tmp/caller.html", program: "",
                                     folder: "/tmp", detail: "Search", answers: [RequestAnswer.deny, RequestAnswer.never,
                                                                RequestAnswer.allowFile, RequestAnswer.allowFolder],
                                     serviceName: "local-search", serviceSummary: "Find your notes.",
                                     preferFile: true)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: request, isSample: false)?.title, "Don't Allow")
        XCTAssertEqual(RequestControls.choice(RequestAnswer.never, in: request, isSample: false)?.title, "Never")
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allowFile, in: request, isSample: false)?.title, "Allow This HTML File")
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allowFolder, in: request, isSample: false)?.title,
                       "Allow for Folder /tmp")
        let body = RequestControls.serviceCallerBody(request)
        XCTAssertTrue(body.hasPrefix("caller.html wants to use your \u{201c}local-search\u{201d} background service (Find your notes)."), body)
        let bare = ProgramRequest(id: "r4", kind: .serviceCaller, document: "/tmp/caller.html", program: "",
                                  detail: "Search", serviceName: "local-search")
        XCTAssertTrue(RequestControls.serviceCallerBody(bare).contains("background service. Hyperclay Desktop"),
                      RequestControls.serviceCallerBody(bare))
    }
}

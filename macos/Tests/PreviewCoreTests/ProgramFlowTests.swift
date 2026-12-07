import XCTest
@testable import PreviewCore

@MainActor
private final class ProgramHost: HostClient {
    private(set) var recorded: [HostAction] = []
    var checkAnswer: Result<HostCheckAnswer, HostRefusal> = .success(HostCheckAnswer())
    var outcome: HostOutcome = .done(HostSnapshot())
    private var current: HostSnapshot

    init(_ snapshot: HostSnapshot = HostSnapshot()) { current = snapshot }

    func load() async throws -> HostSnapshot { current }

    func perform(_ action: HostAction) async -> HostOutcome {
        recorded.append(action)
        if case let .done(next) = outcome {
            current = next
            return .done(next)
        }
        return outcome
    }

    func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> { checkAnswer }

    func subscribe(_ onChange: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription { HostSubscription {} }
}

@MainActor
private final class PickOnce: FolderChooser {
    var path: String

    init(path: String) { self.path = path }

    func first(in snapshot: HostSnapshot) -> String? { path }
    func choose(after current: String?, in snapshot: HostSnapshot) async -> String? { path }
    func chooseToTrust(after current: String?, in snapshot: HostSnapshot) async -> String? { path }
    func chooseFile() async -> String? { path }
    func chooseProgram() async -> String? { path }
}

@MainActor
final class ProgramFlowTests: XCTestCase {
    private let resize = Program(id: "p1", name: "resize", path: "/tmp/bin/resize")

    override func tearDown() async throws {
        await LiveHost.stopAll()
    }

    private func snapshot(programs: [Program] = [], can: [String: Bool] = [:]) -> HostSnapshot {
        HostSnapshot(programs: programs, host: HostInfo(can: can))
    }

    private func waitUntil(_ message: String, timeout: TimeInterval = 10, _ check: () -> Bool) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if check() { return }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        XCTAssertTrue(check(), message)
    }

    func testTheControlEnumsReadTheHostsCanList() {
        let nothing = snapshot(can: [
            "program.askAgain": false, "program.removeAccess": false, "program.removeAllAccess": false,
        ])
        XCTAssertFalse(ProgramControls.canAskAgain(nothing))
        XCTAssertFalse(ProgramControls.canRemoveAccess(nothing))

        let everything = snapshot(can: ["program.askAgain": true, "program.removeAccess": true])
        XCTAssertTrue(ProgramControls.canAskAgain(everything))
        XCTAssertTrue(ProgramControls.canRemoveAccess(everything))

        XCTAssertTrue(ProgramControls.canAskAgain(snapshot()))
        XCTAssertTrue(ProgramControls.canRemoveAccess(snapshot()))
    }

    func testRemovingAllAccessTakesEveryDocumentAndTheBroadGrant() async throws {
        let broad = Program(id: "p1", name: "resize", path: "/tmp/bin/resize",
                            allowedDocuments: ["/tmp/a.htmlclay", "/tmp/b.htmlclay"], allTrustedFolders: true)
        let host = ProgramHost(snapshot(programs: [broad]))
        let model = AppModel(host: host, initial: snapshot(programs: [broad]))

        let removed = await ProgramFlow.removeAllAccess(broad, model: model)
        XCTAssertTrue(removed)
        XCTAssertEqual(host.recorded, [.removeAllProgramAccess(programID: "p1")])
        let wire = try XCTUnwrap(HostActionWire.wire(host.recorded[0]))
        XCTAssertEqual(wire.type, "program.removeAllAccess")
        XCTAssertEqual(wire.args, ["programID": .string("p1")])
    }

    func testRemoveAllAccessShowsOnlyWhenThereIsAccessToRemove() {
        let unused = Program(id: "p1", name: "resize", path: "/tmp/bin/resize")
        let oneDocument = Program(id: "p1", name: "resize", path: "/tmp/bin/resize", allowedDocuments: ["/tmp/a.htmlclay"])
        let broad = Program(id: "p1", name: "resize", path: "/tmp/bin/resize", allTrustedFolders: true)
        let live = snapshot(programs: [unused])
        XCTAssertFalse(ProgramControls.showsRemoveAllAccess(unused, live), "Remove all access showed with nothing to remove")
        XCTAssertTrue(ProgramControls.showsRemoveAllAccess(oneDocument, live))
        XCTAssertTrue(ProgramControls.showsRemoveAllAccess(broad, live))
        XCTAssertFalse(ProgramControls.showsRemoveAllAccess(broad, snapshot(can: ["program.removeAllAccess": false])))
    }

    func testABuiltinProgramRequestOffersTwoAnswers() {
        let request = ProgramRequest(id: "r1", kind: .builtinProgram, document: "/Users/sam/notes/todo.htmlclay",
                                     program: "file-search", folder: "Notes",
                                     answers: [RequestAnswer.deny, RequestAnswer.allowDocument])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: request, isSample: false)?.title,
                       Strings.Request.dontAllow)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allowDocument, in: request, isSample: false)?.title,
                       Strings.Request.allowForThisDocument)
        XCTAssertNil(RequestControls.choice(RequestAnswer.allowAllTrusted, in: request, isSample: false))
        XCTAssertNil(RequestControls.choice(RequestAnswer.chooseFile, in: request, isSample: false))
        XCTAssertEqual(RequestControls.documentName(request), "todo.htmlclay")

        let sample = ProgramRequest(id: "s1", kind: .builtinProgram, document: "todo.htmlclay",
                                    program: "file-search", folder: "Notes")
        XCTAssertEqual(RequestControls.answers(sample, isSample: true),
                       [RequestAnswer.deny, RequestAnswer.allowDocument])
    }

    func testAnUnknownDocumentOffersThreeAnswersAndSaysWhy() {
        let request = ProgramRequest(id: "r1", kind: .unknownDocument, document: "/Users/sam/Downloads/invoice.html",
                                     program: "", folder: "Downloads", path: "/Users/sam/Downloads", detail: "downloaded",
                                     answers: [RequestAnswer.denyDocument, RequestAnswer.allowDocument, RequestAnswer.trustDocument])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.denyDocument, in: request, isSample: false)?.title,
                       Strings.Request.dontAllow)
        XCTAssertNil(RequestControls.choice(RequestAnswer.deny, in: request, isSample: false))
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allowDocument, in: request, isSample: false)?.title,
                       Strings.Request.allowForThisDocument)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.trustDocument, in: request, isSample: false)?.title,
                       Strings.Request.trustLikeMine)
        XCTAssertNil(RequestControls.choice(RequestAnswer.chooseFile, in: request, isSample: false))
        XCTAssertEqual(RequestControls.unknownReason(request), Strings.Request.unknownDownloaded)
        var unrecorded = request
        unrecorded.detail = "unrecorded"
        XCTAssertEqual(RequestControls.unknownReason(unrecorded), Strings.Request.unknownUnrecorded)
        var broken = request
        broken.detail = "broken-signature"
        XCTAssertEqual(RequestControls.unknownReason(broken), Strings.Request.unknownBrokenSignature)
        XCTAssertEqual(RequestControls.answers(SampleData.request(.unknownDocument).request, isSample: true),
                       [RequestAnswer.denyDocument, RequestAnswer.allowDocument, RequestAnswer.claimDocument])
    }

    func testAnAIToolsRequestOffersAFolderPickAndNoFile() {
        let request = ProgramRequest(id: "r2", kind: .aiTools, document: "/Users/sam/Reviews/whatthefunc.htmlclay",
                                     program: "ai-tools", folder: "Reviews", path: "/Users/sam/Reviews",
                                     answers: [RequestAnswer.deny, RequestAnswer.chooseFolder])
        XCTAssertEqual(RequestControls.choice(RequestAnswer.chooseFolder, in: request, isSample: false)?.title,
                       Strings.Request.chooseAFolder)
        XCTAssertEqual(RequestControls.choice(RequestAnswer.deny, in: request, isSample: false)?.title,
                       Strings.Request.dontAllow)
        XCTAssertNil(RequestControls.choice(RequestAnswer.chooseFile, in: request, isSample: false))
        XCTAssertEqual(RequestControls.answers(SampleData.request(.aiTools).request, isSample: true),
                       [RequestAnswer.deny, RequestAnswer.chooseFolder])
        XCTAssertEqual(RequestFlow.action(RequestAnswer.chooseFolder, path: "/Users/sam/app", request: request),
                       .answer(requestID: "r2", revision: request.revision, answer: "choose-folder", path: "/Users/sam/app"))
    }

    func testAskDocumentAgainClearsStoredDontAllow() async throws {
        let denied = "/Users/sam/Downloads/stranger.html"
        let initial = HostSnapshot(deniedDocuments: [denied])
        let host = ProgramHost(initial)
        host.outcome = .done(HostSnapshot())
        let model = AppModel(host: host, initial: initial)

        let cleared = await ProgramFlow.askDocumentAgain(denied, model: model)
        XCTAssertTrue(cleared)
        XCTAssertEqual(host.recorded, [.askProgramAgain(programID: ProgramControls.documentTrustID, documentID: denied)])
        let wire = try XCTUnwrap(HostActionWire.wire(host.recorded[0]))
        XCTAssertEqual(wire.type, "program.askAgain")
        XCTAssertEqual(wire.args, [
            "programID": .string("document-trust"),
            "documentID": .string(denied),
        ])
        XCTAssertTrue(model.snapshot.deniedDocuments.isEmpty)

        let sampleHost = SampleHost(persona: .trustedFolder)
        let sampleOutcome = await sampleHost.perform(
            .askProgramAgain(programID: ProgramControls.documentTrustID, documentID: denied)
        )
        if case let .done(next) = sampleOutcome {
            XCTAssertFalse(next.deniedDocuments.contains(denied))
        } else {
            XCTFail("sample host refused askProgramAgain for document-trust")
        }
    }

    func testADocumentTheHostListsByPathShowsByItsName() {
        XCTAssertEqual(ProgramControls.documentLabel("/tmp/work/todo.htmlclay"), "todo.htmlclay")
        XCTAssertEqual(ProgramControls.documentLabel("todo.htmlclay"), "todo.htmlclay")
    }
}

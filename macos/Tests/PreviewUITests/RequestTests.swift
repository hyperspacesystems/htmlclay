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
        let ai = aiEditProgram(["roadmap.htmlclay"])
        let aiTeam = aiEditProgram(["roadmap.htmlclay", "budget.htmlclay", "notes.htmlclay"])
        XCTAssertEqual(ProgramRow.subtitle(ai), "Allowed for roadmap.htmlclay")
        XCTAssertEqual(ProgramRow.subtitle(aiTeam), "Allowed for 3 HTML files")
        XCTAssertEqual(ProgramControls.fileName(ai), "AI editing")
        XCTAssertFalse(ProgramPage.showsFileControls(ai))
        XCTAssertTrue(ProgramPage.showsFileControls(Program(id: "todo-search", name: "todo-search", path: "~/bin/todo-search")))

        let sample = aiEditRequest()
        let snapshot = HostSnapshot(requests: [sample.request], waiting: [sample.item])
        XCTAssertEqual(ProgramsPane.waitingTitle(sample.item, snapshot: snapshot),
                       Strings.Programs.aiEditWaiting(document: sample.request.document))

        let host = SampleHost(persona: .trustedFolder)
        let model = AppModel(host: host, initial: host.current)
        let hosting = NSHostingView(rootView: KilnRoot {
            RequestBody(request: sample.request, item: sample.item, position: 1, total: 1, actions: RequestActions())
        }.environment(model))
        hosting.layoutSubtreeIfNeeded()
        XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 460)
        XCTAssertGreaterThan(hosting.fittingSize.height, 120)
    }
}

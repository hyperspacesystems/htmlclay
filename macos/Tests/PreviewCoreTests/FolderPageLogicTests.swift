import XCTest
@testable import PreviewCore

final class FolderPageLogicTests: XCTestCase {
    private func folder(can: FolderCan? = nil, why: FolderWhy = FolderWhy(),
                        served: Bool = false, synced: Bool = false,
                        address: String = "", onThisMac: Bool = true) -> Folder {
        Folder(id: "f", name: "f", path: "/tmp/f", served: served, synced: synced,
               address: address, onThisMac: onThisMac, can: can, why: why)
    }

    func testSampleFoldersLeaveEverySwitchEnabled() {
        let sample = folder()
        XCTAssertEqual(FolderControls.trusted(folder: sample),
                       FolderToggle(value: true, enabled: true))
        XCTAssertEqual(FolderControls.served(folder: sample, pending: nil),
                       FolderToggle(value: false, enabled: true))
        XCTAssertEqual(FolderControls.synced(folder: sample, pending: nil, hostCan: true),
                       FolderToggle(value: false, enabled: true))
        XCTAssertTrue(FolderControls.showsMerge(child: sample, hostCan: true))
    }

    func testARefusedServeDisablesTheSwitchAndSaysWhy() {
        let refused = folder(can: FolderCan(serve: false),
                             why: FolderWhy(serve: HostReason(code: "inside-served", text: "X")))
        XCTAssertEqual(FolderControls.served(folder: refused, pending: nil),
                       FolderToggle(value: false, enabled: false, note: "X"))
    }

    func testAPendingServeShowsTheValueBeingSent() {
        let stopped = folder(can: FolderCan(serve: true), served: false)
        XCTAssertEqual(FolderControls.served(folder: stopped,
                                             pending: .setServed(folderID: "f", on: true)),
                       FolderToggle(value: true, enabled: true))
    }

    func testAStoppedServedFolderAsksStopServingToMove() {
        let served = folder(can: FolderCan(serve: true, stopServing: false),
                            why: FolderWhy(serve: HostReason(code: "busy", text: "Still writing")),
                            served: true, address: "f.htmlclay.localhost:1212")
        XCTAssertEqual(FolderControls.served(folder: served, pending: nil),
                       FolderToggle(value: true, enabled: false, note: "Still writing"))
    }

    func testATrustedFolderSaysWhyStopTrustingIsRefused() {
        let trusted = folder(can: FolderCan(stopTrusting: false),
                             why: FolderWhy(stopTrusting: HostReason(code: "busy", text: "Reading it")))
        XCTAssertEqual(FolderControls.trusted(folder: trusted),
                       FolderToggle(value: true, enabled: false, note: "Reading it"))
    }

    func testAnEmptyReasonLeavesTheNoteEmpty() {
        let refused = folder(can: FolderCan(serve: false),
                             why: FolderWhy(serve: HostReason(code: "inside-served")))
        XCTAssertEqual(FolderControls.served(folder: refused, pending: nil),
                       FolderToggle(value: false, enabled: false, note: nil))
    }

    func testASyncSwitchNeedsBothTheFolderAndTheHost() {
        let synced = folder(can: FolderCan(sync: true, stopSyncing: true), synced: true)
        XCTAssertEqual(FolderControls.synced(folder: synced,
                                             pending: .setSynced(folderID: "f", on: false),
                                             hostCan: false),
                       FolderToggle(value: false, enabled: false))

        let refused = folder(can: FolderCan(sync: false),
                             why: FolderWhy(sync: HostReason(code: "not-connected", text: "Connect first")))
        XCTAssertEqual(FolderControls.synced(folder: refused, pending: nil, hostCan: true),
                       FolderToggle(value: false, enabled: false, note: "Connect first"))
    }

    func testMergeNeedsBothTheChildAndTheHost() {
        XCTAssertFalse(FolderControls.showsMerge(child: folder(can: FolderCan(merge: false)), hostCan: true))
        XCTAssertFalse(FolderControls.showsMerge(child: folder(can: FolderCan(merge: true)), hostCan: false))
        XCTAssertTrue(FolderControls.showsMerge(child: folder(can: FolderCan(merge: true)), hostCan: true))
    }

    func testASharedSwitchOnlyShowsWhenSomethingSharesTheFolder() {
        XCTAssertNil(FolderControls.shared(nil, pending: nil, hostCan: true))
        let shared = FolderShared(service: "Dropbox", on: false)
        XCTAssertEqual(FolderControls.shared(shared, pending: nil, hostCan: true),
                       FolderToggle(value: false, enabled: true))
        XCTAssertEqual(FolderControls.shared(FolderShared(service: "Dropbox", on: true), pending: nil, hostCan: false),
                       FolderToggle(value: true, enabled: false))
    }

    func testAPendingSharedValueWinsOverTheFoldersOwn() {
        let shared = FolderShared(service: "Dropbox", on: false)
        XCTAssertEqual(FolderControls.shared(shared, pending: .setShared(folderID: "f", on: true), hostCan: true)?.value, true)
        XCTAssertEqual(FolderControls.shared(shared, pending: .setAppShared(id: "a1", on: true), hostCan: true)?.value, true)
    }

    // Guards end-list item 79: turning a shared switch off asks first on the
    // Mac, as the host asks on Windows and Linux; turning one on does not ask.
    // An app's switch names the folder that holds its file, as the host does.
    // Bug that fails it: the switch turning off on one click.
    func testTurningASharedSwitchOffAsksFirst() {
        XCTAssertNil(FolderControls.questionBeforeShared(on: true, folderPath: "~/Dropbox/notes", service: "Dropbox"))
        let asked = FolderControls.questionBeforeShared(on: false, folderPath: "~/Dropbox/notes", service: "Dropbox")
        XCTAssertEqual(asked, SharedOffQuestion(title: Strings.FolderPage.sharedOffTitle,
                                                message: Strings.FolderPage.sharedOffMessage("~/Dropbox/notes", "Dropbox"),
                                                confirm: Strings.FolderPage.sharedOffConfirm))
        XCTAssertTrue(asked?.message.contains("~/Dropbox/notes") == true)

        var app = InstalledApp(id: "a1", name: "Todo", path: "/Users/me/Dropbox/apps/todo.html")
        XCTAssertNil(AppsControls.sharedOffQuestion(app, on: false), "an app nothing shares has no switch")
        app.shared = FolderShared(service: "Dropbox", on: true)
        XCTAssertNil(AppsControls.sharedOffQuestion(app, on: true))
        XCTAssertEqual(AppsControls.sharedOffQuestion(app, on: false)?.message,
                       Strings.FolderPage.sharedOffMessage("/Users/me/Dropbox/apps", "Dropbox"))
    }

    // Guards that the Mac asks in the host's words: its title, message and
    // button put back together are the host's TextGrantSharedOff and
    // TextGrantSharedOffYes (internal/appcore/copy.go), the "COPY: " draft
    // markers aside. Bug that fails it: one side's sentence changed alone.
    func testTheSharedOffQuestionUsesTheHostsWords() throws {
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent()
        let copy = try String(contentsOf: root.appendingPathComponent("internal/appcore/copy.go"), encoding: .utf8)
        func host(_ name: String) throws -> String {
            let line = try XCTUnwrap(copy.split(separator: "\n").first { $0.contains("\t" + name + " ") && $0.contains("= \"") },
                                     "\(name) not in copy.go")
            let start = line.index(after: try XCTUnwrap(line.firstIndex(of: "\"")))
            let end = try XCTUnwrap(line.lastIndex(of: "\""))
            return String(line[start..<end]).replacingOccurrences(of: "\\n", with: "\n")
        }
        let unmarked = { (s: String) in s.replacingOccurrences(of: "COPY: ", with: "") }
        let question = FolderControls.sharedOffQuestion(folderPath: "~/Dropbox/notes", service: "Dropbox")
        let hostMessage = String(format: try host("TextGrantSharedOff").replacingOccurrences(of: "%s", with: "%@"), "~/Dropbox/notes", "Dropbox")
        XCTAssertEqual(unmarked(question.title + "\n\n" + question.message), unmarked(hostMessage))
        XCTAssertEqual(unmarked(question.confirm), unmarked(try host("TextGrantSharedOffYes")))
    }

    // Guards that the Mac asks before the danger switch turns on, in the
    // host's words (TextGrantDangerOn and TextGrantDangerOnYes in
    // internal/appcore/copy.go, the "COPY: " markers aside), and turns it off
    // without asking. Bugs that fail it: one side's warning changed alone, or
    // the switch turning on with one click on the Mac.
    func testTheDangerQuestionUsesTheHostsWords() throws {
        XCTAssertNil(AppsControls.dangerQuestion(on: false))
        let question = try XCTUnwrap(AppsControls.dangerQuestion(on: true))
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent()
        let copy = try String(contentsOf: root.appendingPathComponent("internal/appcore/copy.go"), encoding: .utf8)
        func host(_ name: String) throws -> String {
            let line = try XCTUnwrap(copy.split(separator: "\n").first { $0.contains("\t" + name + " ") && $0.contains("= \"") },
                                     "\(name) not in copy.go")
            let start = line.index(after: try XCTUnwrap(line.firstIndex(of: "\"")))
            let end = try XCTUnwrap(line.lastIndex(of: "\""))
            return String(line[start..<end]).replacingOccurrences(of: "\\n", with: "\n")
        }
        let unmarked = { (s: String) in s.replacingOccurrences(of: "COPY: ", with: "") }
        XCTAssertEqual(unmarked(question.title + "\n\n" + question.message), unmarked(try host("TextGrantDangerOn")))
        XCTAssertEqual(unmarked(question.confirm), unmarked(try host("TextGrantDangerOnYes")))
    }

    func testCascadingStopTrustingRequiresConfirmOnlyWhenSynced() {
        XCTAssertEqual(FolderControls.stopTrustingDecision(for: folder(served: false, synced: false)), .immediate)
        XCTAssertEqual(FolderControls.stopTrustingDecision(for: folder(served: true, synced: false)), .immediate)
        XCTAssertEqual(FolderControls.stopTrustingDecision(for: folder(served: true, synced: true)), .confirmSync)
    }
}

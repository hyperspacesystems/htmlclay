import XCTest
@testable import PreviewCore

@MainActor
final class M3ExportedContractTests: XCTestCase {
    private static let transcript = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .appendingPathComponent("Fixtures/v1/events.v1.ndjson")

    private let notesPath = "/Users/sam/notes"
    private let writingPath = "/Users/sam/writing"
    private let draftsPath = "/Users/sam/writing/drafts"
    private let allowedDocument = "/Users/sam/writing/todo.htmlclay"
    private let askingDocument = "/Users/sam/writing/drafts/essay.htmlclay"
    private let offered = [RequestAnswer.deny, RequestAnswer.allowDocument]

    private func wire() throws -> [WireSnapshot] {
        let data = try Data(contentsOf: Self.transcript)
        let snapshots = try data.split(separator: 0x0A).compactMap { line in
            try HostWireCoding.decoder().decode(WireEvent.self, from: Data(line)).snapshot
        }
        XCTAssertEqual(snapshots.map(\.rev), [0, 1, 3, 5, 7])
        return snapshots
    }

    private func shown() throws -> [HostSnapshot] {
        try wire().map { HostSnapshotAdapter.snapshot(from: $0) }
    }

    private func folder(_ path: String, in snapshot: HostSnapshot) throws -> Folder {
        try XCTUnwrap(snapshot.folders.first { $0.fullPath == path || $0.path == path }, path)
    }

    private func wireFolder(_ path: String, in snapshot: WireSnapshot) throws -> WireFolder {
        try XCTUnwrap(snapshot.folders.first { $0.path == path }, path)
    }

    func testARequestCarriesItsAnswers() throws {
        let sent = try wire()
        let snapshots = try shown()
        XCTAssertEqual(sent.map(\.requests.count), [0, 1, 1, 1, 0])
        XCTAssertEqual(snapshots.map(\.requests.count), [0, 1, 1, 1, 0])

        for index in 1...3 {
            let onWire = try XCTUnwrap(sent[index].requests.first)
            XCTAssertEqual(onWire.answers, offered, "rev \(sent[index].rev)")

            let request = try XCTUnwrap(snapshots[index].requests.first)
            XCTAssertEqual(request.kind, .teamDocument)
            XCTAssertEqual(request.id, onWire.id)
            XCTAssertEqual(request.revision, 1)
            XCTAssertEqual(request.program, ProgramControls.aiEditID)
            XCTAssertEqual(request.document, askingDocument)
            XCTAssertEqual(request.answers, offered)
            XCTAssertEqual(RequestControls.answers(request, isSample: false), offered)
            XCTAssertEqual(RequestControls.options(request, isSample: false), [RequestAnswer.allowDocument])
            XCTAssertFalse(RequestControls.showsAllTrusted(request, isSample: false))
            XCTAssertNil(RequestControls.choice(RequestAnswer.chooseFile, in: request, isSample: false))
            XCTAssertNil(RequestControls.choice(RequestAnswer.allowOnce, in: request, isSample: false))

            let answer = try XCTUnwrap(HostActionWire.wire(RequestFlow.action(RequestAnswer.deny, request: request)))
            XCTAssertEqual(answer.args, ["id": .string(request.id),
                                         "revision": .int(1),
                                         "answer": .string(RequestAnswer.deny)])
        }
        XCTAssertEqual(Set(snapshots[1...3].compactMap { $0.requests.first?.id }).count, 1)
    }

    func testAWaitingRequestNamesItsDocumentNotItsPath() throws {
        let snapshots = try shown()
        XCTAssertEqual(snapshots.map(\.waiting.count), [0, 1, 1, 1, 0])
        for snapshot in snapshots[1...3] {
            let request = try XCTUnwrap(snapshot.requests.first)
            let item = try XCTUnwrap(snapshot.waiting.first)
            XCTAssertEqual(item.kind, .programRequest)
            XCTAssertEqual(item.subjectID, request.id)
            XCTAssertEqual(item.title, "Allow AI editing for essay.htmlclay?")
            XCTAssertEqual(RequestControls.documentName(request), "essay.htmlclay")
            XCTAssertEqual(RequestControls.optionTitle(RequestAnswer.allowDocument, in: request),
                           Strings.Request.only("essay.htmlclay"))
            XCTAssertEqual(snapshot.count(in: .aiEditing), 1)
        }
    }

    func testTheProgramCarriesItsFacts() throws {
        let sent = try wire()
        for (index, snapshot) in try shown().enumerated() {
            XCTAssertEqual(sent[index].programs.filter { $0.builtin ?? false }.count, 1)
            let program = try XCTUnwrap(snapshot.programs.first)
            XCTAssertEqual(program.id, ProgramControls.aiEditID)
            XCTAssertEqual(program.name, ProgramControls.aiEditID)
            XCTAssertTrue(program.isBuiltin)
            XCTAssertEqual(program.path, String())
            XCTAssertFalse(program.fileMissing)
            XCTAssertEqual(program.allowedDocuments, [allowedDocument])
            XCTAssertFalse(program.allTrustedFolders)
            XCTAssertEqual(program.removedDocuments, [])
            XCTAssertEqual(program.allowedDocuments.map(ProgramControls.documentLabel), ["todo.htmlclay"])
            XCTAssertEqual(snapshot.program(program.id), program)
        }
        XCTAssertEqual(Set(sent.compactMap { $0.programs.first?.id }).count, 1)
    }

    func testARecentDocumentIsListed() throws {
        let sent = try wire()
        for (index, snapshot) in try shown().enumerated() {
            XCTAssertEqual(snapshot.documents.count, 1)
            let document = try XCTUnwrap(snapshot.documents.first)
            let writing = try folder(writingPath, in: snapshot)
            XCTAssertEqual(document.name, "todo.htmlclay")
            XCTAssertEqual(document.place, "~/writing")
            XCTAssertEqual(document.folderID, writing.id)
            XCTAssertFalse(document.openNow)
            XCTAssertFalse(document.fileMissing)
            XCTAssertEqual(document.url, String())
            XCTAssertNotNil(document.openedAt)
            XCTAssertEqual(document.id, sent[index].documents.first?.id)
            XCTAssertEqual(document.id.count, 16)
            XCTAssertNotNil(sent[index].documents.first?.openedAt)
        }
        XCTAssertEqual(Set(sent.compactMap { $0.documents.first?.id }).count, 1)
    }

    func testAFolderKeepsOneID() throws {
        let sent = try wire()
        var ids: [String: Set<String>] = [:]
        for snapshot in sent {
            XCTAssertEqual(snapshot.folders.map(\.path).sorted(), [notesPath, writingPath, draftsPath].sorted())
            for folder in snapshot.folders {
                XCTAssertEqual(folder.id.count, 16, folder.path)
                ids[folder.path, default: []].insert(folder.id)
            }
        }
        XCTAssertEqual(ids.count, 3)
        for (path, seen) in ids {
            XCTAssertEqual(seen.count, 1, path)
        }
        XCTAssertEqual(Set(ids.values.flatMap { $0 }).count, 3)

        let snapshots = try shown()
        XCTAssertEqual(try folder(notesPath, in: snapshots[1]).id, try folder(notesPath, in: snapshots[2]).id)
        XCTAssertEqual(try folder(notesPath, in: snapshots[2]).id, try wireFolder(notesPath, in: sent[2]).id)
    }

    func testTheHostOffersWhatTheMilestoneBuilt() throws {
        let built: [HostAction] = [
            .answer(requestID: "r", revision: 1, answer: RequestAnswer.deny),
            .showRequest(requestID: "r"),
            .removeProgramAccess(programID: "p", document: "d"),
            .removeAllProgramAccess(programID: "p"),
            .askProgramAgain(programID: "p", documentID: "d"),
            .openDocument(id: "d"),
            .forgetDocument(id: "d"),
            .exportDocument(id: "d"),
            .recoverDocument(id: "d", destination: "/tmp/d"),
            .openVersions(id: "d"),
            .openRecoveredChanges,
            .openDashboard(route: String()),
            .relinkFolder(folderID: "f", path: "/tmp/f"),
            .mergeIntoParent(folderID: "f"),
        ]
        let types = try built.map { try XCTUnwrap(HostActionWire.wire($0)).type }
        XCTAssertEqual(Set(types).count, built.count)
        let sent = try wire()
        for (index, snapshot) in try shown().enumerated() {
            for type in types {
                XCTAssertEqual(sent[index].host.can[type], true, "\(type) at rev \(snapshot.rev)")
                XCTAssertTrue(snapshot.hostCan(type), type)
            }
            XCTAssertTrue(PanelControls.showsAnswer(can: snapshot.hostCan(HostActionType.requestAnswer)))
            XCTAssertTrue(PanelControls.showsExport(isSample: false, can: snapshot.hostCan(HostActionType.documentExport)))
            XCTAssertTrue(snapshot.hostCan(HostActionType.appOpenRecoveredChanges))
            XCTAssertTrue(FolderControls.canRelink(snapshot))
            XCTAssertFalse(snapshot.isSample)
        }
    }

    func testThePreviewRemovesADocumentFromRecent() async throws {
        let host = SampleHost(persona: .fiveDocuments)
        let model = AppModel(host: host, initial: host.current)
        let before = host.current.documents.map(\.id)
        let gone = try XCTUnwrap(before.first)

        let outcome = await model.submit(.forgetDocument(id: gone))

        guard case .done = outcome else { return XCTFail("the preview refused to forget a document") }
        XCTAssertEqual(host.current.documents.map(\.id), Array(before.dropFirst()))
        XCTAssertEqual(SampleReducer.apply(.forgetDocument(id: "nobody"), to: host.current), host.current)
    }

    /// Behaviour guarded: C3.4's `installedApps` (`owner`, `codeState`,
    /// `clipboardReads`, `claimable`), `runningNow` (`stopNotice`), and
    /// `installApp` `requests` (`owner`, `addresses`, `clipboardBackground`,
    /// `installMine`, `aiRead` and its `engine`) decode through
    /// `HostStreamState.receive(line:)`
    /// on the exported transcript wire, round-trip through
    /// `HostWireCoding.encoder()` with neither lost nor invented keys, and map
    /// onto `HostSnapshot`.
    /// Bugs that fail it: dropping any new C3.4 field in `HostWire.swift` or
    /// `HostSnapshotAdapter.swift`, dropping `aiRead` from `WireRequest's keys
    /// or encode, or from the adapter, or encoding nil optionals without
    /// `encodeIfPresent`.
    func testTrustFactsDecodeAndRoundTripFromExportedTranscript() throws {
        let lines = try Data(contentsOf: Self.transcript).split(separator: 0x0A)
        let firstLine = try XCTUnwrap(lines.first)
        var event = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(firstLine)) as? [String: Any])
        var snap = try XCTUnwrap(event["snapshot"] as? [String: Any])
        var host = try XCTUnwrap(snap["host"] as? [String: Any])
        var can = try XCTUnwrap(host["can"] as? [String: Bool])
        can[HostActionType.appClaimFile] = true
        host["can"] = can
        snap["host"] = host
        snap["installedApps"] = [
            [
                "id": "a1b2c3d4e5f60718",
                "name": "Budget Tracker",
                "path": "/Users/sam/Downloads/budget.htmlclay",
                "missing": false,
                "origin": "unknown",
                "owner": "elsewhere",
                "codeState": "pending",
                "clipboardReads": 5,
                "claimable": true,
                "launcher": "/Users/sam/Applications/Hyperclay Desktop Apps/Budget Tracker.app",
                "shared": NSNull(),
            ],
            [
                "id": "1122334455667788",
                "name": "Daily Notes",
                "path": "/Users/sam/notes/daily.htmlclay",
                "missing": false,
                "origin": "mine",
                "owner": "yours",
                "codeState": "accepted",
                "launcher": "/Users/sam/Applications/Hyperclay Desktop Apps/Daily Notes.app",
                "shared": NSNull(),
            ],
        ]
        snap["runningNow"] = [
            [
                "id": "run-1",
                "appId": "1122334455667788",
                "appName": "Daily Notes",
                "kind": "command",
                "label": "/usr/local/bin/backup-notes",
                "started": "2026-11-13T12:00:00Z",
                "stopNotice": true,
            ],
        ]
        snap["requests"] = [
            [
                "id": "req-install-1",
                "kind": "installApp",
                "revision": 2,
                "documentID": NSNull(),
                "document": "/Users/sam/Downloads/budget.htmlclay",
                "program": "",
                "folder": "",
                "path": "",
                "detail": "Budget Tracker",
                "origin": "unknown",
                "owner": "elsewhere",
                "mayAskFor": ["clipboard", "full-access"],
                "addresses": ["https://api.example.com", "https://fonts.googleapis.com"],
                "clipboardBackground": true,
                "aiRead": [
                    "state": "done",
                    "engine": "Codex",
                    "findings": [["kind": "sendsData", "host": "api.example.com", "line": 12]],
                ],
                "answers": ["deny", "install", "installMine"],
            ],
        ]
        event["snapshot"] = snap

        let encodedEvent = try JSONSerialization.data(withJSONObject: event)
        var stream = HostStreamState()
        let changes = try stream.receive(line: encodedEvent)
        guard case let .show(wireSnapshot)? = changes.first else {
            return XCTFail("expected .show from snapshot event, got \(changes)")
        }

        let originalSnapData = try JSONSerialization.data(withJSONObject: snap)
        let reencodedSnapData = try HostWireCoding.encoder().encode(wireSnapshot)
        var originalPaths: Set<String> = []
        var roundPaths: Set<String> = []
        Self.collectKeyPaths(in: try JSONSerialization.jsonObject(with: originalSnapData), prefix: "", into: &originalPaths)
        Self.collectKeyPaths(in: try JSONSerialization.jsonObject(with: reencodedSnapData), prefix: "", into: &roundPaths)
        XCTAssertEqual(roundPaths.subtracting(originalPaths), [], "re-encoded keys Go omitted")
        XCTAssertEqual(originalPaths.subtracting(roundPaths), [], "lost keys Go sent")

        let adapted = HostSnapshotAdapter.snapshot(from: wireSnapshot)
        XCTAssertEqual(adapted.installedApps.count, 2)
        let elsewhere = adapted.installedApps[0]
        XCTAssertEqual(elsewhere.owner, "elsewhere")
        XCTAssertEqual(elsewhere.codeState, "pending")
        XCTAssertEqual(elsewhere.clipboardReads, 5)
        XCTAssertEqual(elsewhere.claimable, true)
        XCTAssertTrue(AppsControls.showsClaim(elsewhere, in: adapted))

        let yours = adapted.installedApps[1]
        XCTAssertEqual(yours.owner, "yours")
        XCTAssertEqual(yours.codeState, "accepted")
        XCTAssertNil(yours.clipboardReads)
        XCTAssertNil(yours.claimable)
        XCTAssertFalse(AppsControls.showsClaim(yours, in: adapted))

        let run = try XCTUnwrap(adapted.runningNow.first)
        XCTAssertEqual(run.stopNotice, true)
        XCTAssertEqual(AppsControls.stopNoticeRuns(adapted).map(\.id), ["run-1"])

        let installReq = try XCTUnwrap(adapted.requests.first)
        XCTAssertEqual(installReq.kind, .installApp)
        XCTAssertEqual(installReq.owner, "elsewhere")
        XCTAssertEqual(installReq.addresses, ["https://api.example.com", "https://fonts.googleapis.com"])
        XCTAssertEqual(installReq.clipboardBackground, true)
        XCTAssertEqual(installReq.aiRead, AIRead(state: "done", engine: "Codex", findings: [AIFinding(kind: "sendsData", host: "api.example.com", line: 12)]))
        XCTAssertEqual(AppsControls.installChoices(installReq, isSample: false).map(\.answer),
                       [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine])

        let claimWire = try XCTUnwrap(HostActionWire.wire(.claimFile(id: elsewhere.id)))
        XCTAssertEqual(claimWire.type, HostActionType.appClaimFile)
        XCTAssertEqual(claimWire.args, ["id": .string(elsewhere.id)])
    }

    private static func collectKeyPaths(in object: Any, prefix: String, into paths: inout Set<String>) {
        if let dictionary = object as? [String: Any] {
            for (key, value) in dictionary {
                let path = prefix.isEmpty ? key : "\(prefix).\(key)"
                paths.insert(path)
                collectKeyPaths(in: value, prefix: path, into: &paths)
            }
        } else if let array = object as? [Any] {
            for value in array {
                collectKeyPaths(in: value, prefix: "\(prefix)[]", into: &paths)
            }
        }
    }
}

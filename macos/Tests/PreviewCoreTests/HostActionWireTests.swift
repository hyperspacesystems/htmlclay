import XCTest
@testable import PreviewCore

final class HostActionWireTests: XCTestCase {
    private static let fixtures = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .appendingPathComponent("Fixtures/v1")

    private static let goArgumentNames: Set<String> = [
        "id", "ids", "path", "name", "route", "key", "value", "on", "allow", "paused", "force",
        "programID", "documentID", "revision", "answer", "username", "folderIDs", "acknowledged",
        "destination", "keep", "choice", "port", "tool", "model", "command", "confirmed", "effort",
        "version", "pane", "root", "power", "run", "text", "prompt", "shared",
    ]

    private static let everyAction: [HostAction] = [
        .setServed(folderID: "f1", on: true),
        .setServed(folderID: "f1", on: false),
        .setSynced(folderID: "f1", on: true),
        .setShared(folderID: "f1", on: false),
        .stopTrusting(folderID: "f1"),
        .mergeIntoParent(folderID: "f1"),
        .answer(requestID: "r1", revision: 3, answer: "choose-file", path: "/tmp/resize"),
        .setSyncPaused(true),
        .setOpenAtLogin(true),
        .setAIEditing(false),
        .setHTMLFileApps(true),
        .setAIReadApps(true),
        .setDangerApps(true),
        .dismissProgramsRetiredNotice,
        .setOfflineCopies(false),
        .setOfflinePolicy(OfflinePolicy()),
        .clearOfflineCopies,
        .setAppearance(.dark),
        .setYourName("Sam"),
        .removeProgramAccess(programID: "p1", document: "d1"),
        .connectSample,
        .disconnect,
        .setUpTeamFolder(folderID: "f1"),
        .resolveConflict(id: "s1:901:1790000000000", path: "board.html", keep: "theirs"),
        .resolveRemoval(id: "0dd3adfe2b553e75", choice: "restore"),
        .setUseName(true),
        .setAutoUpdate(false),
        .trustFolder(name: "Folder", path: "/tmp/folder"),
        .serveFolder(path: "/tmp/folder", name: "folder"),
        .serveFolder(path: "/tmp/x", name: "", shared: true),
        .relinkFolder(folderID: "f1", path: "/tmp/Moved", acknowledged: ["different-folder"]),
        .askProgramAgain(programID: "p1", documentID: "/tmp/todo.htmlclay"),
        .startUpdate,
        .updatePrepared("2.1.0"),
        .finishUpdate,
        .restartHost,
        .restartService,
        .moveFromLocal(folderIDs: ["f1", "f2"]),
        .quitLocal,
        .markSeen(waitingIDs: ["w1"]),
        .openApp(id: "a1"),
        .revealApp(id: "a1"),
        .revealAppFile(id: "a1"),
        .renameApp(id: "a1", name: "Timer"),
        .uninstallApp(id: "a1"),
        .locateApp(id: "a1", path: "/tmp/picked.htmlclay"),
        .removeFolder(id: "a1", root: "r1"),
        .setAskAI(id: "a1", on: false),
        .setAppShared(id: "a1", on: true),
        .allowAsking(id: "a1", power: "files"),
        .revokeAll(id: "a1"),
        .revokePower(id: "a1", key: "full-access"),
        .unfollow(id: "a1"),
        .claimFile(id: "a1"),
        .clearActivity(id: "a1"),
        .stopRun(id: "a1", run: "run1"),
        .revokePage(id: "page-1"),
        .newApp(prompt: "a focus timer", folder: nil),
        .stopNewApp,
        .installApp(path: "/tmp/timer.htmlclay"),
        .openDocument(id: "d1"),
        .revealDocument(id: "d1"),
        .forgetDocument(id: "d1"),
        .exportDocument(id: "d1"),
        .recoverDocument(id: "d1", destination: "/tmp/recovered.html"),
        .openVersions(id: "d1"),
        .openRecoveredChanges,
        .revealLog,
        .setPort(1313),
        .setPort(1313, confirmed: true),
        .removeAllProgramAccess(programID: "p1"),
        .removeReadAccess(id: "a1"),
        .setAIEditEffort(tool: "codex", effort: "high"),
        .setAIEditTool("claude"),
        .setAIEditModel(tool: "claude", model: "claude-opus-5-5"),
        .setAIEditCustom(command: "ollama run qwen2.5-coder:14b"),
        .checkForUpdates,
        .makeDefaultFileType,
        .setHTMLOpenWith(true),
        .stopOpeningFiles,
        .openFile(path: "/tmp/file.html"),
        .openDashboard(route: "/folders"),
        .openSettings(pane: .aiEditing),
        .revealFolder(id: "f1"),
        .copyAddress(folderID: "f1"),
        .answer(requestID: "r1", revision: 3, answer: "allow"),
        .answer(requestID: "r1", revision: 3, answer: "allow", text: "I UNDERSTAND"),
        .showRequest(requestID: "r1"),
        .connect(username: "sam", key: "abc123"),
        .revealSyncLog,
        .setAgentSessions(false),
        .unlinkAgentFile(id: "link-1"),
        .unlinkAllAgentFiles,
        .quit(force: true),
        .stopService(id: "app1"),
        .restartHeadlessService(id: "app1"),
        .removeServiceGrant(id: "grant1"),
    ]

    private func goActionTypes() throws -> Set<String> {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("actions.json"))
        let raw = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        let actions = try XCTUnwrap(raw["actions"] as? [[String: Any]])
        return Set(try actions.map { try XCTUnwrap($0["type"] as? String) })
    }

    func testEveryGoActionHasASwiftCase() throws {
        let go = try goActionTypes()
        var swift: Set<String> = []
        for action in Self.everyAction {
            if let wire = HostActionWire.wire(action) { swift.insert(wire.type) }
        }
        XCTAssertEqual(go.subtracting(swift), [], "Go actions with no Swift case")
        XCTAssertEqual(swift.subtracting(go), [], "Swift actions the host does not know")
    }

    func testArgumentNamesGoKnows() {
        for action in Self.everyAction {
            guard let wire = HostActionWire.wire(action) else { continue }
            let unknown = Set(wire.args.keys).subtracting(Self.goArgumentNames)
            XCTAssertEqual(unknown, [], "\(wire.type) sends unknown args")
        }
    }

    func testBodies() throws {
        let served = try XCTUnwrap(HostActionWire.wire(.setServed(folderID: "f1", on: true)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", served), as: UTF8.self),
                       #"{"args":{"id":"f1"},"id":"a1","type":"folder.serve"}"#)
        let appearance = try XCTUnwrap(HostActionWire.wire(.setAppearance(.dark)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", appearance), as: UTF8.self),
                       #"{"args":{"key":"appearance","value":"dark"},"id":"a1","type":"prefs.set"}"#)
        let htmlFileApps = try XCTUnwrap(HostActionWire.wire(.setHTMLFileApps(true)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", htmlFileApps), as: UTF8.self),
                       #"{"args":{"key":"htmlFileApps","value":true},"id":"a1","type":"prefs.set"}"#)
        let aiRead = try XCTUnwrap(HostActionWire.wire(.setAIReadApps(true)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", aiRead), as: UTF8.self),
                       #"{"args":{"key":"aiReadApps","value":true},"id":"a1","type":"prefs.set"}"#)
        let danger = try XCTUnwrap(HostActionWire.wire(.setDangerApps(true)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", danger), as: UTF8.self),
                       #"{"args":{"on":true},"id":"a1","type":"apps.setDanger"}"#)
        let offlineCopies = try XCTUnwrap(HostActionWire.wire(.setOfflineCopies(false)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", offlineCopies), as: UTF8.self),
                       #"{"args":{"key":"offlineCopies","value":false},"id":"a1","type":"prefs.set"}"#)
        let clearOffline = try XCTUnwrap(HostActionWire.wire(.clearOfflineCopies))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", clearOffline), as: UTF8.self),
                       #"{"id":"a1","type":"offline.clear"}"#)
        let update = try XCTUnwrap(HostActionWire.wire(.startUpdate))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", update), as: UTF8.self),
                       #"{"id":"a1","type":"update.start"}"#)
        let stopPlain = try XCTUnwrap(HostActionWire.wire(.stopTrusting(folderID: "f1")))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", stopPlain), as: UTF8.self),
                       #"{"args":{"id":"f1"},"id":"a1","type":"folder.stopTrusting"}"#)
        let stopConfirmed = try XCTUnwrap(HostActionWire.wire(.stopTrusting(folderID: "f1", confirmed: true)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", stopConfirmed), as: UTF8.self),
                       #"{"args":{"confirmed":true,"id":"f1"},"id":"a1","type":"folder.stopTrusting"}"#)
        let stopForce = try XCTUnwrap(HostActionWire.wire(.stopTrusting(folderID: "f1", confirmed: true, force: true)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", stopForce), as: UTF8.self),
                       #"{"args":{"confirmed":true,"force":true,"id":"f1"},"id":"a1","type":"folder.stopTrusting"}"#)
    }

    func testDismissProgramsRetiredNotice() throws {
        let dismiss = try XCTUnwrap(HostActionWire.wire(.dismissProgramsRetiredNotice))
        XCTAssertEqual(dismiss.type, "prefs.set")
        XCTAssertEqual(dismiss.args["key"], .string("programsRetiredNotice"))
        XCTAssertEqual(dismiss.args["value"], .bool(true))
    }

    func testNewAppActions() throws {
        let newApp = try XCTUnwrap(HostActionWire.wire(.newApp(prompt: "a focus timer", folder: nil)))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", newApp), as: UTF8.self),
                       #"{"args":{"prompt":"a focus timer"},"id":"a1","type":"app.new"}"#)
        let stopNewApp = try XCTUnwrap(HostActionWire.wire(.stopNewApp))
        XCTAssertEqual(String(decoding: try HostActionWire.body(id: "a1", stopNewApp), as: UTF8.self),
                       #"{"id":"a1","type":"app.newStop"}"#)
    }

    func testOfflinePolicyEncodesWireObject() throws {
        let policy = OfflinePolicy(
            mode: .full,
            space: .gb2,
            limited: true,
            images: false,
            video: true,
            audio: false,
            limitMB: 5000
        )
        let wire = try XCTUnwrap(HostActionWire.wire(.setOfflinePolicy(policy)))
        XCTAssertEqual(
            String(decoding: try HostActionWire.body(id: "a1", wire), as: UTF8.self),
            #"{"args":{"key":"offlinePolicy","value":{"audio":false,"images":false,"limitMB":5000,"limited":true,"mode":"full","space":"2gb","video":true}},"id":"a1","type":"prefs.set"}"#
        )
    }

    func testServeSendsSharedOnlyWhenOn() throws {
        let on = try XCTUnwrap(HostActionWire.wire(.serveFolder(path: "/tmp/x", name: "", shared: true)))
        XCTAssertEqual(on.type, "folder.serve")
        XCTAssertEqual(on.args["shared"], .bool(true))
        let off = try XCTUnwrap(HostActionWire.wire(.serveFolder(path: "/tmp/x", name: "", shared: false)))
        XCTAssertNil(off.args["shared"])
        let shared = try XCTUnwrap(HostActionWire.wire(.setShared(folderID: "f1", on: false)))
        XCTAssertEqual(shared.type, "folder.setShared")
        XCTAssertEqual(shared.args, ["id": .string("f1"), "on": .bool(false)])
        let app = try XCTUnwrap(HostActionWire.wire(.setAppShared(id: "a1", on: true)))
        XCTAssertEqual(app.type, "app.setShared")
        XCTAssertEqual(app.args, ["id": .string("a1"), "on": .bool(true)])
    }

    /// Remove in Settings, Apps takes a page's answer away on the host. Bug
    /// that fails it: Remove sending the app revoke action, or no id at all.
    func testRevokePageSendsThePageAndItsId() throws {
        let wire = try XCTUnwrap(HostActionWire.wire(.revokePage(id: "page-1")))
        XCTAssertEqual(wire.type, "page.revoke")
        XCTAssertEqual(wire.args, ["id": .string("page-1")])
    }

    func testSampleOnlyActionsDoNotMap() {
        XCTAssertNil(HostActionWire.wire(.connectSample))
        XCTAssertNil(HostActionWire.wire(.finishUpdate))
        XCTAssertNil(HostActionWire.wire(.restartHost))
    }
}

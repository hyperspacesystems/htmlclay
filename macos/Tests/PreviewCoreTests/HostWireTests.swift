import XCTest
@testable import PreviewCore

final class HostWireTests: XCTestCase {
    private static let fixtures = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .appendingPathComponent("Fixtures/v1")

    private static let snapshotFixtures = [
        "fiveDocuments",
        "localUser",
        "newPerson",
        "servedFolder",
        "syncedWithTeams",
        "trustedFolder",
    ]

    private func data(_ name: String) throws -> Data {
        try Data(contentsOf: Self.fixtures.appendingPathComponent(name))
    }

    func testEverySnapshotFixtureDecodes() throws {
        for name in Self.snapshotFixtures {
            let data = try data("\(name).snapshot.json")
            let snapshot = try HostWireCoding.decoder().decode(WireSnapshot.self, from: data)
            XCTAssertEqual(snapshot.v, 1, name)
            let raw = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any], name)
            let folders = try XCTUnwrap(raw["folders"] as? [[String: Any]], name)
            XCTAssertEqual(snapshot.folders.count, folders.count, name)
        }
    }

    func testDatesReadWithAndWithoutFractions() throws {
        struct Holder: Codable { var at: Date }
        let decoder = HostWireCoding.decoder()
        func read(_ text: String) throws -> TimeInterval {
            try decoder.decode(Holder.self, from: Data("{\"at\":\"\(text)\"}".utf8)).at.timeIntervalSince1970
        }
        XCTAssertEqual(try read("2026-12-26T22:10:32Z"), 1_798_323_032, accuracy: 0.0001)
        XCTAssertEqual(try read("2026-12-26T22:10:32.5Z"), 1_798_323_032.5, accuracy: 0.001)
        XCTAssertEqual(try read("2026-12-26T22:10:32.147882Z"), 1_798_323_032.147, accuracy: 0.002)
        XCTAssertEqual(try read("2026-12-26T17:10:32-05:00"), 1_798_323_032, accuracy: 0.0001)
        XCTAssertThrowsError(try read("yesterday"))
        let encoded = try HostWireCoding.encoder().encode(Holder(at: Date(timeIntervalSince1970: 1_798_323_032.5)))
        XCTAssertEqual(String(decoding: encoded, as: UTF8.self), "{\"at\":\"2026-12-26T22:10:32.500Z\"}")
    }

    func testNothingIsLost() throws {
        for name in Self.snapshotFixtures {
            let data = try data("\(name).snapshot.json")
            let snapshot = try HostWireCoding.decoder().decode(WireSnapshot.self, from: data)
            let encoded = try HostWireCoding.encoder().encode(snapshot)
            let original = try JSONSerialization.jsonObject(with: data)
            let round = try JSONSerialization.jsonObject(with: encoded)
            var originalPaths: Set<String> = []
            var roundPaths: Set<String> = []
            Self.collectKeyPaths(in: original, prefix: "", into: &originalPaths)
            Self.collectKeyPaths(in: round, prefix: "", into: &roundPaths)
            XCTAssertEqual(
                roundPaths.subtracting(originalPaths), [],
                "\(name) re-encodes keys Go does not send"
            )
            XCTAssertEqual(
                originalPaths.subtracting(roundPaths), [],
                "\(name) loses keys Go sends"
            )
        }
    }

    func testEventTranscriptDecodes() throws {
        let data = try data("events.v1.ndjson")
        let text = try XCTUnwrap(String(data: data, encoding: .utf8))
        let lines = text.split(separator: "\n").map(String.init).filter { !$0.isEmpty }
        let decoder = HostWireCoding.decoder()
        let events = try lines.map { try decoder.decode(WireEvent.self, from: Data($0.utf8)) }
        let revisions = events.compactMap { $0.type == "snapshot" ? $0.rev : nil }
        XCTAssertGreaterThanOrEqual(revisions.count, 3)
        XCTAssertEqual(revisions, revisions.sorted())
        XCTAssertEqual(Set(revisions).count, revisions.count)
        XCTAssertTrue(events.contains { $0.snapshot != nil })
        XCTAssertEqual(events.last?.type, "bye")
    }

    func testFixtureSnapshotDecodesOfflinePolicy() throws {
        let decoder = HostWireCoding.decoder()
        let newPersonWire = try decoder.decode(WireSnapshot.self, from: try data("newPerson.snapshot.json"))
        XCTAssertEqual(
            newPersonWire.preferences.offlinePolicy,
            WireOfflinePolicy(mode: "", space: "", limited: false, images: false, video: false, audio: false, limitMB: 0)
        )
        XCTAssertEqual(
            HostSnapshotAdapter.snapshot(from: newPersonWire).preferences.offlinePolicy,
            OfflinePolicy(mode: .default, space: .mb500, limited: false, images: true, video: true, audio: true, limitMB: 0)
        )

        let eventLines = try XCTUnwrap(String(data: try data("events.v1.ndjson"), encoding: .utf8))
            .split(separator: "\n")
            .map(String.init)
            .filter { !$0.isEmpty }
        let events = try eventLines.map { try decoder.decode(WireEvent.self, from: Data($0.utf8)) }
        let liveSnapshot = try XCTUnwrap(events.compactMap(\.snapshot).first)
        XCTAssertEqual(
            liveSnapshot.preferences.offlinePolicy,
            WireOfflinePolicy(mode: "default", space: "500mb", limited: false, images: true, video: true, audio: true, limitMB: 0)
        )
        XCTAssertEqual(
            HostSnapshotAdapter.snapshot(from: liveSnapshot).preferences.offlinePolicy,
            OfflinePolicy(mode: .default, space: .mb500, limited: false, images: true, video: true, audio: true, limitMB: 0)
        )

        var customWire = liveSnapshot
        customWire.preferences.offlinePolicy = WireOfflinePolicy(
            mode: "full",
            space: "10gb",
            limited: true,
            images: false,
            video: true,
            audio: false,
            limitMB: 5000
        )
        XCTAssertEqual(
            HostSnapshotAdapter.snapshot(from: customWire).preferences.offlinePolicy,
            OfflinePolicy(mode: .full, space: .gb10, limited: true, images: false, video: true, audio: false, limitMB: 5000)
        )
    }

    func testActionListDecodes() throws {
        let list = try HostWireCoding.decoder().decode(WireActionList.self, from: try data("actions.json"))
        XCTAssertEqual(list.v, 1)
        XCTAssertEqual(list.actions.count, 80)
        let classes: Set<String> = ["safe", "revoke", "grant"]
        for action in list.actions {
            XCTAssertTrue(classes.contains(action.class), action.type)
        }
    }

    func testSharedSwitchesDecodeAndKeepNull() throws {
        var wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: try data("trustedFolder.snapshot.json"))
        wire.folders[0].shared = WireFolderShared(service: "Dropbox", on: true)
        wire.installedApps = [
            WireInstalledApp(id: "a1", name: "Tiles", path: "/Users/sam/Dropbox/Tiles.html",
                             shared: WireFolderShared(service: "Dropbox", on: true))
        ]
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        XCTAssertEqual(snapshot.folders[0].shared, FolderShared(service: "Dropbox", on: true))
        XCTAssertEqual(snapshot.installedApps.first?.shared, FolderShared(service: "Dropbox", on: true))

        let encoded = try HostWireCoding.encoder().encode(wire)
        let raw = try XCTUnwrap(JSONSerialization.jsonObject(with: encoded) as? [String: Any])
        let folders = try XCTUnwrap(raw["folders"] as? [[String: Any]])
        XCTAssertTrue(folders.contains { $0["shared"] is NSNull })
    }

    /// Send from hyperclay.com rows reach the settings model, and a folder
    /// without them encodes no remoteSend key, as Go omits it. Bug that fails
    /// it: the rows dropped in the adapter, or an empty key written back.
    func testRemoteSendRowsDecodeAndStayAbsent() throws {
        var wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: try data("trustedFolder.snapshot.json"))
        wire.folders[0].remoteSend = [WireFolderRemoteSend(rel: "forms", state: "error", code: "nested_folder", waiting: 3)]
        wire.folders[0].remotePasskeys = [WireFolderRemotePasskey(id: "key-1", name: "MacBook", added: "2026-12-13T10:00:00Z", trusted: true)]
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        XCTAssertEqual(snapshot.folders[0].remoteSend, [FolderRemoteSend(rel: "forms", state: "error", code: "nested_folder", waiting: 3)])
        XCTAssertEqual(snapshot.folders[1].remoteSend, [])
        XCTAssertEqual(snapshot.folders[0].remotePasskeys, [FolderRemotePasskey(id: "key-1", name: "MacBook", added: "2026-12-13T10:00:00Z", trusted: true)])
        XCTAssertEqual(snapshot.folders[1].remotePasskeys, [])

        let encoded = try HostWireCoding.encoder().encode(wire)
        let raw = try XCTUnwrap(JSONSerialization.jsonObject(with: encoded) as? [String: Any])
        let folders = try XCTUnwrap(raw["folders"] as? [[String: Any]])
        XCTAssertNotNil(folders[0]["remoteSend"])
        XCTAssertNil(folders[1]["remoteSend"])
        XCTAssertNotNil(folders[0]["remotePasskeys"])
        XCTAssertNil(folders[1]["remotePasskeys"])
    }

    func testFractionalSecondsDecode() throws {
        let json = """
        {"id":"index","name":"index.html","place":"panphora","folderID":null,"url":"http://panphora.htmlclay.localhost:1212/index.html","openNow":true,"openedAt":"2026-11-13T12:00:00.123456789Z","fileMissing":false,"versionsKept":0}
        """
        let document = try HostWireCoding.decoder().decode(WireDocument.self, from: Data(json.utf8))
        XCTAssertNotNil(document.openedAt)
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

extension HostWireTests {
    /// A snapshot from a host with background services: the caller answers, and
    /// a windowless app's status, summary and ops decode into Settings' model.
    func testServiceGrantsAndServiceAppsDecode() throws {
        var raw = try XCTUnwrap(JSONSerialization.jsonObject(with: try data("servedFolder.snapshot.json")) as? [String: Any])
        raw["serviceGrants"] = [[
            "id": "g1", "serviceId": "app1", "serviceName": "local-search",
            "callerOrigin": "file:/tmp/caller.html", "callerLabel": "caller.html",
            "answer": "allow", "at": "2026-01-01T10:00:00Z",
        ]]
        raw["installedApps"] = [[
            "id": "app1", "name": "Search", "path": "/tmp/search.htmlclay",
            "missing": false, "origin": "mine", "launcher": "",
            "windowless": true, "serviceName": "local-search", "serviceStatus": "running",
            "serviceSummary": "Find your notes.", "serviceOps": ["Find", "Slow"],
            "serviceKeepRunning": true, "serviceError": "Restarted once.",
        ]]
        let decoded = try HostWireCoding.decoder().decode(WireSnapshot.self, from: JSONSerialization.data(withJSONObject: raw))

        let grant = try XCTUnwrap(decoded.serviceGrants?.first)
        XCTAssertEqual(grant.serviceID, "app1")
        XCTAssertEqual(grant.callerOrigin, "file:/tmp/caller.html")
        let wireApp = try XCTUnwrap(decoded.installedApps?.first)
        XCTAssertEqual(wireApp.windowless, true)
        XCTAssertEqual(wireApp.serviceStatus, "running")
        XCTAssertEqual(wireApp.serviceOps, ["Find", "Slow"])
        XCTAssertEqual(wireApp.serviceKeepRunning, true)

        let snapshot = HostSnapshotAdapter.snapshot(from: decoded)
        let grantModel = try XCTUnwrap(snapshot.serviceGrants.first)
        XCTAssertEqual(grantModel.serviceName, "local-search")
        let app = try XCTUnwrap(snapshot.installedApps.first)
        XCTAssertEqual(app.windowless, true)
        XCTAssertEqual(app.serviceStatus, "running")
        XCTAssertEqual(app.serviceSummary, "Find your notes.")
        XCTAssertEqual(app.serviceOps, ["Find", "Slow"])
        XCTAssertEqual(app.serviceError, "Restarted once.")
    }

    /// Guards: the one-command question and its Settings row reach the Mac app with
    /// the command, the folder and every answer. Bug that fails it: the kind
    /// unknown to the Mac app, so the page waits with no question on screen, or the
    /// row losing its command and reading as any command.
    func testOneCommandSurvivesHostSnapshotAdapter() throws {
        var raw = try XCTUnwrap(JSONSerialization.jsonObject(with: try data("newPerson.snapshot.json")) as? [String: Any])
        raw["requests"] = [[
            "id": "req-run", "kind": "runCommand", "revision": 1,
            "document": "/Users/sam/project/pages/list.html", "program": "page-0123456789abcdef", "folder": "project",
            "path": "/Users/sam/project", "detail": "list.html", "typed": true,
            "target": "clay-search", "action": "/opt/homebrew/bin/clay-search todo", "dir": "/Users/sam/project/pages",
            "answers": ["deny", "never", "allow-folder", "any-command"],
        ]]
        raw["pageGrants"] = [[
            "id": "page-0123456789abcdef", "name": "project", "path": "/Users/sam/project", "answer": "allow", "owner": "yours",
            "typed": false, "at": "2026-12-29T10:00:00Z", "command": "/opt/homebrew/bin/clay-search todo", "dir": "/Users/sam/project/pages", "folder": true, "tree": true,
        ]]
        raw["installedApps"] = [[
            "id": "app-1", "name": "Notes", "path": "/Users/sam/notes.htmlclay", "missing": false, "origin": "mine",
            "commands": [["id": "k1", "command": "git status", "dir": "/Users/sam", "answer": "never"]],
        ]]
        let decoded = try HostWireCoding.decoder().decode(WireSnapshot.self, from: JSONSerialization.data(withJSONObject: raw))
        let snapshot = HostSnapshotAdapter.snapshot(from: decoded)

        let request = try XCTUnwrap(snapshot.requests.first)
        XCTAssertEqual(request.kind, .runCommand)
        XCTAssertEqual(request.action, "/opt/homebrew/bin/clay-search todo")
        XCTAssertEqual(request.target, "clay-search")
        XCTAssertNil(RequestControls.choice(RequestAnswer.allowFile, in: request, isSample: false))
        XCTAssertEqual(RequestControls.choice(RequestAnswer.allowFolder, in: request, isSample: false)?.title, "Allow for Folder project")
        XCTAssertTrue(RequestControls.needsPhrase(request))
        XCTAssertTrue(RequestControls.runCommandLines(request, isSample: false).contains(Strings.Request.runCommandWholeFolder("project")))
        XCTAssertEqual(RequestControls.runCommandLines(request, isSample: false).first, "The program starts in /Users/sam/project/pages.")

        XCTAssertEqual(snapshot.installedApps.first?.commands, [AppCommand(id: "k1", command: "git status", dir: "/Users/sam", answer: "never")])
        let grant = try XCTUnwrap(snapshot.pageGrants.first)
        XCTAssertEqual(grant, PageGrant(id: "page-0123456789abcdef", name: "project", path: "/Users/sam/project", answer: "allow",
                                        command: "/opt/homebrew/bin/clay-search todo", dir: "/Users/sam/project/pages", folder: true, tree: true))
    }

    /// Guards: all seven service request fields survive HostSnapshotAdapter.snapshot(from:)
    /// so Mac dialogs render the downloaded-service trust prompt and full-access caller warning.
    /// Bug that fails it: HostSnapshotAdapter.request(_:) dropping wire.service or wire.preferFile.
    func testServiceRequestsSurviveHostSnapshotAdapter() throws {
        var raw = try XCTUnwrap(JSONSerialization.jsonObject(with: try data("newPerson.snapshot.json")) as? [String: Any])
        raw["requests"] = [
            [
                "id": "req-install", "kind": "installApp", "revision": 1,
                "document": "/Users/sam/Downloads/link-check.htmlclay", "program": "", "folder": "",
                "path": "/Users/sam/Downloads/link-check.htmlclay", "detail": "Link checker",
                "answers": ["deny", "installMine"], "typed": true,
                "service": true, "serviceName": "link-check", "serviceSummary": "Checks links.",
                "serviceOps": ["Check links"], "replaceService": "Old checker",
            ],
            [
                "id": "req-caller", "kind": "serviceCaller", "revision": 1,
                "document": "/Users/sam/notes/list.htmlclay", "program": "link-check", "folder": "notes",
                "path": "/Users/sam/notes", "detail": "Link checker",
                "answers": ["deny", "never", "allow-file", "allow-folder"],
                "serviceName": "link-check", "serviceSummary": "Checks links.",
                "serviceOps": ["Check links"], "preferFile": true,
                "serviceWarning": "This service has full access to run commands and change files on this Mac.",
            ],
        ]
        let decoded = try HostWireCoding.decoder().decode(WireSnapshot.self, from: JSONSerialization.data(withJSONObject: raw))
        let snapshot = HostSnapshotAdapter.snapshot(from: decoded)
        XCTAssertEqual(snapshot.requests.count, 2)

        let installReq = snapshot.requests[0]
        XCTAssertEqual(installReq.service, true)
        XCTAssertEqual(installReq.serviceName, "link-check")
        XCTAssertEqual(installReq.serviceSummary, "Checks links.")
        XCTAssertEqual(installReq.serviceOps, ["Check links"])
        XCTAssertEqual(installReq.replaceService, "Old checker")
        XCTAssertTrue(RequestControls.isServiceInstallClaim(installReq))

        let callerReq = snapshot.requests[1]
        XCTAssertEqual(callerReq.kind, .serviceCaller)
        XCTAssertEqual(callerReq.serviceName, "link-check")
        XCTAssertEqual(callerReq.preferFile, true)
        XCTAssertEqual(callerReq.serviceWarning, "This service has full access to run commands and change files on this Mac.")
        XCTAssertEqual(callerReq.serviceOps, ["Check links"])
        XCTAssertTrue(RequestControls.serviceCallerBody(callerReq).contains("“link-check”"))
    }
}

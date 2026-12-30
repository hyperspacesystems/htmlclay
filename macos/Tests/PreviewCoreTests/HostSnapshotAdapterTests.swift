import XCTest
@testable import PreviewCore

final class HostSnapshotAdapterTests: XCTestCase {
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

    private func wire(_ name: String) throws -> WireSnapshot {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("\(name).snapshot.json"))
        return try HostWireCoding.decoder().decode(WireSnapshot.self, from: data)
    }

    private func decode(_ json: String) throws -> WireSnapshot {
        try HostWireCoding.decoder().decode(WireSnapshot.self, from: Data(json.utf8))
    }

    func testEveryFixtureMaps() throws {
        for name in Self.snapshotFixtures {
            let wire = try wire(name)
            let snapshot = HostSnapshotAdapter.snapshot(from: wire, now: Date(), calendar: .current)
            XCTAssertEqual(snapshot.folders.count, wire.folders.count, name)
            XCTAssertEqual(snapshot.programs.count, wire.programs.count, name)
            XCTAssertEqual(snapshot.documents.count, wire.documents.count, name)
            XCTAssertEqual(snapshot.totalCount, wire.counts.total, name)
            for pane in SettingsPane.allCases {
                XCTAssertEqual(snapshot.count(in: pane), wire.counts.byPane[pane.rawValue] ?? 0, "\(name) \(pane.rawValue)")
            }
            XCTAssertEqual(snapshot.rev, wire.rev, name)
            XCTAssertEqual(snapshot.epoch, wire.epoch, name)
            XCTAssertEqual(snapshot.host.can, wire.host.can, name)
        }
    }

    func testEachDocumentSaysWhenItWasOpened() throws {
        var wire = try wire("fiveDocuments")
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = try XCTUnwrap(TimeZone(identifier: "America/New_York"))
        let now = Date(timeIntervalSince1970: 1_798_323_032)
        let hour: TimeInterval = 3600
        wire.documents = Array(wire.documents.prefix(4))
        for (index, openedAt) in [now - hour, now - 20 * hour, now - 72 * hour, nil].enumerated() {
            wire.documents[index].openedAt = openedAt
        }
        let opened = HostSnapshotAdapter.snapshot(from: wire, now: now, calendar: calendar).documents.map(\.opened)
        XCTAssertEqual(opened.map { $0.replacingOccurrences(of: "\u{202F}", with: " ") },
                       ["Today at 4:10 PM", "Yesterday at 9:10 PM", "Dec 23, 2026", ""])
    }

    func testReadAccessReachesTheFoldersPane() throws {
        var wire = try wire("trustedFolder")
        XCTAssertEqual(HostSnapshotAdapter.snapshot(from: wire).readAccess, [])
        wire.readAccess = [WireReadAccess(id: "a1", folder: "/Users/x/Receipts", place: "~/Receipts", pages: ["/Users/x/a.htmlclay", "/Users/x/b.htmlclay"])]
        let access = try XCTUnwrap(HostSnapshotAdapter.snapshot(from: wire).readAccess.first)
        XCTAssertEqual(access, ReadAccess(id: "a1", place: "~/Receipts", pages: ["/Users/x/a.htmlclay", "/Users/x/b.htmlclay"]))
        XCTAssertEqual(Strings.Folders.readAccessPages(access.pages), "Readable by a.htmlclay and 1 more")
        XCTAssertEqual(Strings.Folders.readAccessPages(["/Users/x/a.htmlclay"]), "Readable by a.htmlclay")
        XCTAssertEqual(Strings.Folders.readAccessPages([]), "No HTML files open right now")
    }

    func testNewAppAndAllowedPowersReachTheModel() throws {
        var wire = try wire("trustedFolder")
        wire.newApp = WireNewAppRun(sentence: "x", started: "2026-11-28T04:00:00Z")
        wire.installedApps = [
            WireInstalledApp(id: "a1", name: "Timer", path: "/Users/x/Timer.htmlclay", origin: "mine",
                             activity: [WireAppActivity(at: "2026-11-28T04:00:00Z", kind: "ai", files: 2)],
                             allowed: [WireAllowedPower(power: "shortcuts", scope: "⇧⌘J")])
        ]
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        XCTAssertEqual(snapshot.newApp, NewAppRun(sentence: "x", started: "2026-11-28T04:00:00Z"))
        let app = try XCTUnwrap(snapshot.installedApps.first)
        XCTAssertEqual(app.allowed, [AllowedPower(power: "shortcuts", scope: "⇧⌘J")])
        XCTAssertEqual(app.activity.first?.files, 2)
    }

    func testAppsAvailableAndRetiredNoticeComeThrough() throws {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("newPerson.snapshot.json"))
        var raw = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        var host = try XCTUnwrap(raw["host"] as? [String: Any])
        host["appsAvailable"] = true
        raw["host"] = host
        raw["programsRetiredNotice"] = true
        raw["servicesRetiredNotice"] = true
        let json = try JSONSerialization.data(withJSONObject: raw)
        let withFields = HostSnapshotAdapter.snapshot(from: try HostWireCoding.decoder().decode(WireSnapshot.self, from: json))
        XCTAssertTrue(withFields.host.appsAvailable)
        XCTAssertTrue(withFields.programsRetiredNotice)
        XCTAssertTrue(withFields.servicesRetiredNotice)
        let without = HostSnapshotAdapter.snapshot(from: try wire("newPerson"))
        XCTAssertFalse(without.host.appsAvailable)
        XCTAssertFalse(without.programsRetiredNotice)
        XCTAssertFalse(without.servicesRetiredNotice)
    }

    func testServedFolderFixture() throws {
        let snapshot = HostSnapshotAdapter.snapshot(from: try wire("servedFolder"))
        let served = try XCTUnwrap(snapshot.folders.first { $0.served })
        XCTAssertEqual(served.address, "prototypes.htmlclay.localhost:1212")
        XCTAssertEqual(served.can?.stopServing, true)
        XCTAssertTrue(served.fullPath.hasPrefix("/"))
        XCTAssertTrue(served.path.hasPrefix("~"))
    }

    func testWhyTextReachesTheFolder() throws {
        let wire = try wire("trustedFolder")
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let folder = try XCTUnwrap(snapshot.folder("notes"))
        let text = try XCTUnwrap(folder.why.sync?.text)
        XCTAssertFalse(text.isEmpty)
        XCTAssertEqual(text, wire.folders.first { $0.id == "notes" }?.why.sync?.text)
    }

    func testRequestKeepsRevisionAndAnswers() throws {
        let wire = try wire("trustedFolder")
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let request = try XCTUnwrap(snapshot.requests.first)
        let source = try XCTUnwrap(wire.requests.first)
        XCTAssertEqual(request.revision, source.revision)
        XCTAssertEqual(request.answers, source.answers)
        XCTAssertFalse(request.answers.isEmpty)
        XCTAssertEqual(request.documentID, source.documentID)
    }

    @MainActor func testHostCountsAndDotWin() throws {
        let json = """
        {
          "v": 1,
          "rev": 7,
          "epoch": "e1",
          "host": {"version":"2.0.3","os":"macOS","port":1212,"dashboardURL":"http://localhost:1212","service":"stopped","stopped":false,"can":{}},
          "documents": [],
          "folders": [
            {"id":"martian","name":"Martian","path":"/tmp/martian","displayPath":"~/martian","origin":{"kind":"martian"},"parentID":null,"trusted":true,"served":false,"synced":false,"address":"","url":"","state":"ok","documentCount":0,"storageBytes":0,"sync":{"state":"off","files":0,"lastFinishedAt":null,"uploadedToday":0,"downloadedToday":0},"can":{"serve":true,"stopServing":false,"sync":false,"stopSyncing":false,"stopTrusting":true,"merge":false,"openWorkspace":false},"why":{}},
            {"id":"notes","name":"Notes","path":"/tmp/notes","displayPath":"~/notes","origin":{"kind":"local"},"parentID":null,"trusted":true,"served":false,"synced":false,"address":"","url":"","state":"ok","documentCount":0,"storageBytes":0,"sync":{"state":"off","files":0,"lastFinishedAt":null,"uploadedToday":0,"downloadedToday":0},"can":{"serve":true,"stopServing":false,"sync":false,"stopSyncing":false,"stopTrusting":true,"merge":false,"openWorkspace":false},"why":{}}
          ],
          "programs": [],
          "requests": [
            {"id":"r1","kind":"martian","revision":1,"documentID":"d","document":"d.htmlclay","program":"p","folder":"","path":"","detail":"","answers":[]}
          ],
          "waiting": [
            {"id":"w1","kind":"martian","pane":"folders","earnsDot":true,"seen":false,"title":"t","detail":"","subjectID":null}
          ],
          "counts": {"total":2,"byPane":{"folders":2},"dot":true},
          "sync": {"connected":false,"username":"","keySuffix":"","paused":false,"syncingFiles":0,"offlineChanges":0,"viewOnlyTeams":0,"lastFinishedAt":null,"fullName":""},
          "update": {"current":"2.0.3","ready":null,"checkedAt":null,"automatic":true,"finishing":false},
          "preferences": {"openAtLogin":true,"openAtLoginChosen":true,"aiEditing":true,"appearance":"system","yourName":"","useName":false},
          "deniedDocuments": ["/Users/sam/Downloads/stranger.html"]
        }
        """
        let snapshot = HostSnapshotAdapter.snapshot(from: try decode(json))
        XCTAssertEqual(snapshot.deniedDocuments, ["/Users/sam/Downloads/stranger.html"])
        XCTAssertTrue(snapshot.waiting.isEmpty)
        XCTAssertEqual(snapshot.totalCount, 2)
        XCTAssertEqual(snapshot.count(in: .folders), 2)
        let model = AppModel(host: SampleHost(persona: .newPerson), initial: snapshot)
        XCTAssertTrue(model.showsDot)
    }

    func testUnknownKindsAreSkipped() throws {
        let json = """
        {
          "v": 1,
          "rev": 7,
          "epoch": "e1",
          "host": {"version":"2.0.3","os":"macOS","port":1212,"dashboardURL":"http://localhost:1212","service":"stopped","stopped":false,"can":{}},
          "documents": [],
          "folders": [
            {"id":"martian","name":"Martian","path":"/tmp/martian","displayPath":"~/martian","origin":{"kind":"martian"},"parentID":null,"trusted":true,"served":false,"synced":false,"address":"","url":"","state":"ok","documentCount":0,"storageBytes":0,"sync":{"state":"off","files":0,"lastFinishedAt":null,"uploadedToday":0,"downloadedToday":0},"can":{"serve":true,"stopServing":false,"sync":false,"stopSyncing":false,"stopTrusting":true,"merge":false,"openWorkspace":false},"why":{}},
            {"id":"notes","name":"Notes","path":"/tmp/notes","displayPath":"~/notes","origin":{"kind":"local"},"parentID":null,"trusted":true,"served":false,"synced":false,"address":"","url":"","state":"ok","documentCount":0,"storageBytes":0,"sync":{"state":"off","files":0,"lastFinishedAt":null,"uploadedToday":0,"downloadedToday":0},"can":{"serve":true,"stopServing":false,"sync":false,"stopSyncing":false,"stopTrusting":true,"merge":false,"openWorkspace":false},"why":{}}
          ],
          "programs": [],
          "requests": [
            {"id":"r1","kind":"martian","revision":1,"documentID":"d","document":"d.htmlclay","program":"p","folder":"","path":"","detail":"","answers":[]}
          ],
          "waiting": [
            {"id":"w1","kind":"martian","pane":"folders","earnsDot":true,"seen":false,"title":"t","detail":"","subjectID":null}
          ],
          "counts": {"total":0,"byPane":{},"dot":false},
          "sync": {"connected":false,"username":"","keySuffix":"","paused":false,"syncingFiles":0,"offlineChanges":0,"viewOnlyTeams":0,"lastFinishedAt":null,"fullName":""},
          "update": {"current":"2.0.3","ready":null,"checkedAt":null,"automatic":true,"finishing":false},
          "preferences": {"openAtLogin":true,"openAtLoginChosen":true,"aiEditing":true,"appearance":"system","yourName":"","useName":false}
        }
        """
        let snapshot = HostSnapshotAdapter.snapshot(from: try decode(json))
        XCTAssertEqual(snapshot.folders.map(\.id), ["notes"])
        XCTAssertTrue(snapshot.requests.isEmpty)
        XCTAssertTrue(snapshot.waiting.isEmpty)
    }

    /// Settings, Apps lists the pages the person answered about in the host's
    /// order, each with its own answer. Bugs that fail it: page grants dropped
    /// on the way to the view model, or a field taken from its neighbor.
    func testPagesThatCanRunCommandsMapInOrder() throws {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("servedFolder.snapshot.json"))
        var root = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        root["pageGrants"] = [
            ["id": "page-01", "name": "Budget", "path": "/tmp/budget/index.html", "answer": "allow",
             "owner": "yours", "typed": false, "at": "2026-01-01T10:00:00Z"],
            ["id": "page-02", "name": "Notes", "path": "/tmp/notes/index.html", "answer": "never",
             "owner": "elsewhere", "typed": true, "at": "2026-01-01T11:00:00Z"],
        ]
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: try JSONSerialization.data(withJSONObject: root))
        XCTAssertEqual(HostSnapshotAdapter.snapshot(from: wire).pageGrants, [
            PageGrant(id: "page-01", name: "Budget", path: "/tmp/budget/index.html", answer: "allow"),
            PageGrant(id: "page-02", name: "Notes", path: "/tmp/notes/index.html", answer: "never"),
        ])
    }

    /// A host older than page commands sends no pageGrants key, and Settings,
    /// Apps shows no page group. Bug that fails it: a missing key decoded as an
    /// error, or as a page list the settings pane would show.
    func testAPageListMissingFromAnOlderHostIsEmpty() throws {
        let data = try Data(contentsOf: Self.fixtures.appendingPathComponent("servedFolder.snapshot.json"))
        var root = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        root.removeValue(forKey: "pageGrants")
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: try JSONSerialization.data(withJSONObject: root))
        XCTAssertTrue(HostSnapshotAdapter.snapshot(from: wire).pageGrants.isEmpty)
    }

    func testTimesFormat() throws {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = try XCTUnwrap(TimeZone(identifier: "UTC"))
        let now = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 11, day: 13, hour: 15, minute: 30)))
        let today = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 11, day: 13, hour: 9, minute: 12)))
        let yesterday = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 11, day: 12, hour: 18, minute: 5)))
        let older = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 11, day: 4, hour: 12, minute: 0)))

        func checked(_ date: Date) -> String {
            HostSnapshotAdapter.snapshot(from: WireSnapshot(
                v: 1,
                rev: 0,
                epoch: "",
                host: WireHostState(version: "", os: "", port: 0, dashboardURL: "", service: "", stopped: false, can: [:]),
                documents: [],
                folders: [],
                programs: [],
                requests: [],
                waiting: [],
                counts: WireCounts(total: 0, byPane: [:], dot: false),
                sync: WireSyncState(connected: false, username: "", keySuffix: "", paused: false, syncingFiles: 0, offlineChanges: 0, viewOnlyTeams: 0, lastFinishedAt: nil, fullName: ""),
                update: WireUpdateState(current: "", ready: nil, checkedAt: date, automatic: false, finishing: false),
                preferences: WirePreferences(openAtLogin: true, openAtLoginChosen: true, aiEditing: true, appearance: "system", yourName: "", useName: false),
                move: nil
            ), now: now, calendar: calendar).update.checked
        }

        XCTAssertTrue(checked(today).hasPrefix("Today at "), checked(today))
        XCTAssertTrue(checked(yesterday).hasPrefix("Yesterday at "), checked(yesterday))
        XCTAssertFalse(checked(older).contains(" at "), checked(older))
    }

    func testModelEffortsMapFromWireAndResolvePerModel() throws {
        var wire = try wire("syncedWithTeams")
        wire.preferences.aiEditTools = [
            WireAIEditTool(
                id: "agy",
                custom: false,
                found: true,
                model: "",
                defaultModel: "gemini-4-carbon",
                models: ["gemini-4-carbon", "gemini-4-neon"],
                effort: "high",
                defaultEffort: "high",
                efforts: ["low", "medium", "high", "xhigh"],
                modelEfforts: [
                    "gemini-4-neon": ["low", "medium", "high", "xhigh"],
                    "gemini-4-carbon": ["low", "medium", "high"],
                ],
                command: ""
            ),
        ]
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let agy = try XCTUnwrap(snapshot.preferences.aiEditTools.first { $0.id == "agy" })
        XCTAssertEqual(agy.efforts(for: ""), ["low", "medium", "high"])
        XCTAssertEqual(agy.efforts(for: "gemini-4-carbon"), ["low", "medium", "high"])
        XCTAssertEqual(agy.efforts(for: "gemini-4-neon"), ["low", "medium", "high", "xhigh"])
    }

    func testHTMLFileAppsPreferenceMapsFromWire() throws {
        var wire = try wire("syncedWithTeams")
        wire.preferences.htmlFileApps = false
        XCTAssertFalse(HostSnapshotAdapter.snapshot(from: wire).preferences.htmlFileApps)
        wire.preferences.htmlFileApps = nil
        XCTAssertTrue(HostSnapshotAdapter.snapshot(from: wire).preferences.htmlFileApps)
    }

    // Guards that the Mac shows the danger switch as the host has it. Bug that
    // fails it: the adapter dropping dangerApps, so Settings shows the switch
    // off while every app from elsewhere acts as yours.
    func testDangerAppsPreferenceMapsFromWire() throws {
        var wire = try wire("syncedWithTeams")
        wire.preferences.dangerApps = true
        XCTAssertTrue(HostSnapshotAdapter.snapshot(from: wire).preferences.dangerApps)
        wire.preferences.dangerApps = nil
        XCTAssertFalse(HostSnapshotAdapter.snapshot(from: wire).preferences.dangerApps)
    }

    func testSampleSnapshotsUnchanged() {
        let expected: [Persona: (total: Int, folders: Int)] = [
            .newPerson: (0, 0),
            .fiveDocuments: (0, 0),
            .trustedFolder: (1, 1),
            .servedFolder: (1, 1),
            .syncedWithTeams: (3, 3),
            .localUser: (0, 0),
        ]
        for persona in Persona.allCases {
            let snapshot = SampleData.snapshot(for: persona)
            XCTAssertNil(snapshot.hostCounts, persona.rawValue)
            XCTAssertEqual(snapshot.totalCount, snapshot.waiting.count, persona.rawValue)
            for pane in SettingsPane.allCases {
                XCTAssertEqual(snapshot.count(in: pane), snapshot.waiting.filter { $0.pane == pane }.count, "\(persona.rawValue) \(pane.rawValue)")
            }
            let want = expected[persona]!
            XCTAssertEqual(snapshot.totalCount, want.total, persona.rawValue)
            XCTAssertEqual(snapshot.count(in: .folders), want.folders, persona.rawValue)
            XCTAssertTrue(snapshot.hostCan("anything"), persona.rawValue)
        }
    }
}

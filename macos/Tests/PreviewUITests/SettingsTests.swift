import XCTest
import AppKit
import SwiftUI
import PreviewCore
@testable import PreviewUI

@MainActor
final class SettingsTests: XCTestCase {
    func testSidebarBadgeCountsMatchTheSnapshot() {
        for persona in Persona.allCases {
            let host = SampleHost(persona: persona)
            let snapshot = host.current
            for pane in SettingsPane.allCases {
                let expected = snapshot.count(in: pane)
                XCTAssertEqual(SettingsSidebar.badgeCount(for: pane, snapshot: snapshot),
                               expected == 0 ? nil : expected,
                               "\(persona.rawValue) \(pane.rawValue)")
            }
        }
    }

    func testEverySettingsPaneLaysOutAtTheFrameWidth() {
        _ = NSApplication.shared
        for persona in Persona.allCases {
            let host = SampleHost(persona: persona)
            let model = AppModel(host: host, initial: host.current)
            for pane in SettingsPane.allCases {
                let hosting = NSHostingView(rootView: KilnRoot { SettingsView(pane: pane) }.environment(model))
                hosting.layoutSubtreeIfNeeded()
                XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 840, "\(persona.rawValue) \(pane.rawValue)")
            }
        }
    }

    func testFoldersPaneOrdersNestedLocalFoldersUnderTheirParent() {
        XCTAssertEqual(FoldersPane.orderedLocalFolders(SampleData.snapshot(for: .trustedFolder)),
                       ["notes", "journal", "clips"])
        XCTAssertEqual(FoldersPane.orderedLocalFolders(SampleData.snapshot(for: .servedFolder)),
                       ["notes", "prototypes"])
    }

    func testFolderPageKeepsItsLevelsAndLaysOutAfterStoppingServe() async throws {
        _ = NSApplication.shared
        let original = SampleData.snapshot(for: .syncedWithTeams)
        guard let panphora = original.folder("panphora"),
              let prototypes = original.folder("prototypes"),
              let notes = original.folder("notes") else { return XCTFail("missing sample folders") }
        XCTAssertEqual(FolderPage.levels(for: panphora).innerKind, .sync)
        XCTAssertTrue(FolderPage.levels(for: panphora).served)
        XCTAssertEqual(FolderPage.levels(for: prototypes).innerKind, .onlyOnThisMac)
        XCTAssertEqual(FolderPage.levels(for: notes).innerKind, .none)

        let host = SampleHost(persona: .syncedWithTeams)
        let model = AppModel(host: host, initial: host.current)
        _ = await host.perform(.setServed(folderID: "panphora", on: false))
        XCTAssertEqual(model.snapshot.folder("panphora")?.served, false)

        let hosting = NSHostingView(rootView: KilnRoot { SettingsView(route: .folder("panphora")) }.environment(model))
        hosting.layoutSubtreeIfNeeded()
        XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 840)
        XCTAssertEqual(model.route, .pane(.general))
    }

    func testSyncPane() async throws {
        _ = NSApplication.shared
        let snapshot = SampleData.snapshot(for: .syncedWithTeams)
        XCTAssertEqual(SyncPane.orderedFolders(snapshot).map(\.id), ["panphora", "design-team", "marketing"])
        guard let panphora = snapshot.folder("panphora"),
              let designTeam = snapshot.folder("design-team"),
              let marketing = snapshot.folder("marketing") else { return XCTFail("missing sample folders") }
        XCTAssertEqual(SyncPane.dot(for: panphora, snapshot: snapshot), .blue)
        XCTAssertEqual(SyncPane.dot(for: designTeam, snapshot: snapshot), .amber)
        XCTAssertEqual(SyncPane.dot(for: marketing, snapshot: snapshot), .muted)
        XCTAssertEqual(SyncPane.folderSubtitle(panphora, snapshot: snapshot), "~/hyperclay/panphora · syncing")
        XCTAssertEqual(SyncPane.folderSubtitle(marketing, snapshot: snapshot), "Not on this Mac")
        XCTAssertEqual(SyncPane.conflicts(designTeam, snapshot: snapshot), 2)
        XCTAssertEqual(SyncPane.syncingLine(snapshot.sync), "Syncing 5 files… · last finished 2 minutes ago")

        XCTAssertEqual(SyncPane.folderSubtitle(designTeam, snapshot: snapshot), "~/hyperclay/Design Team · needs you")

        var away = panphora
        away.disksAway = ["clients/acme"]
        XCTAssertEqual(SyncPane.folderSubtitle(away, snapshot: snapshot), "~/hyperclay/panphora · syncing · " + Strings.Sync.diskAway("clients/acme"))

        var stopped = panphora
        stopped.syncState = "paused"
        XCTAssertEqual(SyncPane.dot(for: stopped, snapshot: snapshot), .muted)
        XCTAssertEqual(SyncPane.folderSubtitle(stopped, snapshot: snapshot), "~/hyperclay/panphora · paused")
        stopped.syncState = "up-to-date"
        XCTAssertEqual(SyncPane.dot(for: stopped, snapshot: snapshot), .green)
        XCTAssertEqual(SyncPane.folderSubtitle(stopped, snapshot: snapshot), "~/hyperclay/panphora · up to date")
        var team = designTeam
        team.syncState = "syncing"
        team.download = FirstDownload(done: 3, total: 40)
        XCTAssertEqual(SyncPane.dot(for: team, snapshot: snapshot), .blue)
        XCTAssertEqual(SyncPane.folderSubtitle(team, snapshot: snapshot), "~/hyperclay/Design Team · downloading 3 of 40")

        var paused = snapshot
        paused.sync.paused = true
        XCTAssertEqual(SyncPane.dot(for: panphora, snapshot: paused), .muted)
        XCTAssertEqual(SyncPane.syncingLine(paused.sync), "Syncing paused")

        let host = SampleHost(persona: .newPerson)
        XCTAssertFalse(host.current.sync.connected)
        _ = await host.perform(.connectSample)
        XCTAssertTrue(host.current.sync.connected)
        XCTAssertEqual(SyncPane.orderedFolders(host.current).map(\.id), ["panphora"])
        _ = await host.perform(.disconnect)
        XCTAssertFalse(host.current.sync.connected)

        for persona in [Persona.newPerson, .syncedWithTeams] {
            let other = SampleHost(persona: persona)
            let model = AppModel(host: other, initial: other.current)
            let hosting = NSHostingView(rootView: KilnRoot { SettingsView(pane: .sync) }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 840, persona.rawValue)
        }
    }

    func testNoPaneIsAStub() throws {
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let sources = root.appendingPathComponent("Sources")
        let files = (FileManager.default.enumerator(at: sources, includingPropertiesForKeys: nil)?.allObjects as? [URL] ?? []).filter { $0.pathExtension == "swift" }
        XCTAssertGreaterThan(files.count, 20)
        for file in files {
            let text = try String(contentsOf: file, encoding: .utf8)
            XCTAssertFalse(text.contains("PaneStub"), file.lastPathComponent)
            XCTAssertFalse(text.contains("notYet"), file.lastPathComponent)
        }
    }

    func testUtilityPanes() async throws {
        _ = NSApplication.shared
        XCTAssertEqual(GeneralPane.mode(SampleData.snapshot(for: .newPerson)), .off)
        XCTAssertEqual(GeneralPane.mode(SampleData.snapshot(for: .syncedWithTeams)), .account)

        let localHost = SampleHost(persona: .newPerson)
        _ = try await localHost.perform(.setUseName(true))
        XCTAssertEqual(GeneralPane.mode(localHost.current), .local)

        XCTAssertEqual(UpdatesPane.short("2.1.0"), "2.1")
        XCTAssertEqual(UpdatesPane.short("2.0.3"), "2.0.3")
        XCTAssertEqual(UpdatesPane.short("2.0.0"), "2.0")

        let updateHost = SampleHost(persona: .newPerson)
        _ = try await updateHost.perform(.setAutoUpdate(false))
        XCTAssertFalse(updateHost.current.update.automatic)

        for persona in [Persona.newPerson, .syncedWithTeams] {
            let host = SampleHost(persona: persona)
            let model = AppModel(host: host, initial: host.current)
            for pane in [SettingsPane.aiEditing, .updates, .advanced] {
                let hosting = NSHostingView(rootView: KilnRoot { SettingsView(pane: pane) }.environment(model))
                hosting.layoutSubtreeIfNeeded()
                XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 840, persona.rawValue + " " + pane.rawValue)
            }
        }

        let offlineHost = SampleHost(persona: .syncedWithTeams)
        let offlineModel = AppModel(host: offlineHost, initial: offlineHost.current)
        let fullPolicy = OfflinePolicy(mode: .full, space: .gb2, limited: true, images: false, video: true, audio: false, limitMB: 5000)
        _ = await offlineHost.perform(.setOfflinePolicy(fullPolicy))
        XCTAssertEqual(offlineModel.snapshot.preferences.offlinePolicy, fullPolicy)
        let fullHosting = NSHostingView(rootView: KilnRoot { SettingsView(pane: .advanced) }.environment(offlineModel))
        fullHosting.layoutSubtreeIfNeeded()
        XCTAssertGreaterThanOrEqual(fullHosting.fittingSize.width, 840)

        let welcomeHost = SampleHost(persona: .newPerson)
        let welcomeModel = AppModel(host: welcomeHost, initial: welcomeHost.current)
        let welcomeHosting = NSHostingView(rootView: KilnRoot { WelcomeView(film: nil, menuBarIcon: nil) }.environment(welcomeModel))
        welcomeHosting.layoutSubtreeIfNeeded()
        XCTAssertEqual(welcomeHosting.fittingSize.width, 600, accuracy: 1)
    }

    func testSettingsRendersTheRealHostsSnapshot() throws {
        _ = NSApplication.shared
        let fixture = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appendingPathComponent("PreviewCoreTests/Fixtures/v1/servedFolder.snapshot.json")
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: Data(contentsOf: fixture))
        let snapshot = HostSnapshotAdapter.snapshot(from: wire)
        let model = AppModel(host: SampleHost(persona: .servedFolder), initial: snapshot)
        XCTAssertFalse(model.isSample)
        XCTAssertFalse(SettingsControls.showsPane(.sync, in: snapshot))

        let settings = NSHostingView(rootView: KilnRoot { SettingsView() }.environment(model))
        settings.layoutSubtreeIfNeeded()
        XCTAssertGreaterThanOrEqual(settings.fittingSize.width, 840)
    }

    func testFolderSheets() {
        _ = NSApplication.shared
        XCTAssertEqual(FoldersPane.orderedLocalFolders(SampleReducer.apply(.trustFolder(name: "Documents", path: "~/Documents"), to: SampleData.snapshot(for: .trustedFolder))),
                       ["documents", "notes", "journal", "clips"])
        let sheets: [PreviewSheet] = SampleData.trustCandidates.map { .trustFolder(name: $0.name, path: $0.path) }
        for persona in [Persona.trustedFolder, .syncedWithTeams] {
            let host = SampleHost(persona: persona)
            let model = AppModel(host: host, initial: host.current)
            model.folderChooser = SampleFolderChooser()
            for sheet in sheets {
                let hosting = NSHostingView(rootView: KilnRoot { SettingsSheetView(sheet: sheet, actions: SettingsActions()) }.environment(model))
                hosting.layoutSubtreeIfNeeded()
                XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 410, persona.rawValue + " " + sheet.id)
                XCTAssertGreaterThan(hosting.fittingSize.height, 120, persona.rawValue + " " + sheet.id)
            }
            let addFolder = PreviewSheet.addFolder(path: "/Users/sam/Dropbox/Notes", service: "Dropbox")
            let addHosting = NSHostingView(rootView: KilnRoot { SettingsSheetView(sheet: addFolder, actions: SettingsActions()) }.environment(model))
            addHosting.layoutSubtreeIfNeeded()
            XCTAssertGreaterThanOrEqual(addHosting.fittingSize.width, 410, persona.rawValue + " " + addFolder.id)
            XCTAssertGreaterThan(addHosting.fittingSize.height, 120, persona.rawValue + " " + addFolder.id)
        }
    }

    func testASharedFolderPageIsTallerThanAPlainOne() {
        _ = NSApplication.shared
        func pageHeight(shared: FolderShared?) -> CGFloat {
            var folder = Folder(id: "f1", name: "notes", path: "/tmp/notes",
                                served: true, address: "notes.htmlclay.localhost:1212")
            folder.shared = shared
            let model = AppModel(host: SampleHost(persona: .localUser), initial: HostSnapshot(folders: [folder]))
            let hosting = NSHostingView(rootView: KilnRoot { FolderPage(folderID: "f1", actions: SettingsActions()) }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            return hosting.fittingSize.height
        }
        XCTAssertGreaterThan(pageHeight(shared: FolderShared(service: "Dropbox", on: true)),
                             pageHeight(shared: nil))
    }

    func testSyncSheetsLayOut() throws {
        _ = NSApplication.shared
        for persona in [Persona.newPerson, Persona.syncedWithTeams] {
            let host = SampleHost(persona: persona)
            let model = AppModel(host: host, initial: host.current)
            var sheets: [PreviewSheet] = [.connect, .accountFolder(username: "panphora")]
            if persona == .syncedWithTeams {
                sheets.append(.teamSetup(folderID: "marketing"))
            }
            for sheet in sheets {
                let hosting = NSHostingView(rootView: KilnRoot { SettingsSheetView(sheet: sheet, actions: SettingsActions()) }.environment(model))
                hosting.layoutSubtreeIfNeeded()
                XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 460, "\(persona.rawValue) \(sheet.id)")
                XCTAssertGreaterThan(hosting.fittingSize.height, 120, "\(persona.rawValue) \(sheet.id)")
            }
        }
        XCTAssertEqual(AccountFolderSheet.path("panphora"), "~/hyperclay/panphora")

        let fixture = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appendingPathComponent("PreviewCoreTests/Fixtures/v1/servedFolder.snapshot.json")
        let wire = try HostWireCoding.decoder().decode(WireSnapshot.self, from: Data(contentsOf: fixture))
        let liveModel = AppModel(host: SampleHost(persona: .servedFolder), initial: HostSnapshotAdapter.snapshot(from: wire))
        XCTAssertFalse(liveModel.isSample)
        let liveSheets: [PreviewSheet] = [.connect, .customCommand, .changePort]
        for sheet in liveSheets {
            let hosting = NSHostingView(rootView: KilnRoot(fillsWindow: false) { SettingsSheetView(sheet: sheet, actions: SettingsActions()) }.environment(liveModel))
            hosting.layoutSubtreeIfNeeded()
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 410, sheet.id)
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.height, 120, sheet.id)
        }
    }

    func testMoveSheetsAndNotificationCardLayOut() {
        _ = NSApplication.shared
        let host = SampleHost(persona: .localUser)
        let model = AppModel(host: host, initial: host.current)
        for sheet in [PreviewSheet.moveFromLocal, PreviewSheet.movedFromLocal] {
            let hosting = NSHostingView(rootView: KilnRoot { SettingsSheetView(sheet: sheet, actions: SettingsActions()) }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 460, sheet.id)
            XCTAssertGreaterThan(hosting.fittingSize.height, 120, sheet.id)
        }
        for note in SampleNotification.allCases {
            let hosting = NSHostingView(rootView: KilnRoot { NotificationCard(note: note) }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.width, 368, note.rawValue)
            XCTAssertGreaterThanOrEqual(hosting.fittingSize.height, 50, note.rawValue)
        }
    }

    /// Behaviour guarded: the Apps pane and one app's page lay out at `>= 840` pt
    /// width. The pane renders the `stopNotice` warning card. The app's page renders
    /// `codeState`, `clipboardReads` (only when `> 0`), and `claimSection` ONLY when
    /// `AppsControls.showsClaim` is true (an `"elsewhere"` app with
    /// `claimable: true` adds vertical height for the claim row, whereas a
    /// `"yours"` app with `claimable: true` adds zero height), and submitting
    /// `.claimFile` and `.stopRun` sends the exact `app.claimFile` and
    /// `app.stop` wire actions.
    /// Bugs that fail it: omitting `codeStateSection`, `clipboardReadsSection` or `commandsSection` in
    /// `AppPage.swift` or `stopNoticeRuns` in `AppsPane.swift`, rendering `clipboardReads` when
    /// `0`, or gating `claimSection` on `app.claimable == true` alone so a
    /// `"yours"` app renders `"I made this…"`.
    func testAppsPaneRendersTrustFactsStopCardAndSendsClaimAction() async throws {
        _ = NSApplication.shared
        final class RecordingHost: HostClient {
            var current: HostSnapshot
            var actions: [HostAction] = []
            init(_ snapshot: HostSnapshot) { self.current = snapshot }
            func load() async throws -> HostSnapshot { current }
            func perform(_ action: HostAction) async -> HostOutcome {
                actions.append(action)
                return .done(current)
            }
            func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> { .success(HostCheckAnswer()) }
            func subscribe(_ onChange: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription { HostSubscription {} }
        }

        func size(_ snapshot: HostSnapshot, at route: SettingsRoute) -> NSSize {
            let model = AppModel(host: RecordingHost(snapshot), initial: snapshot)
            let hosting = NSHostingView(rootView: KilnRoot { SettingsView(route: route) }.environment(model))
            hosting.layoutSubtreeIfNeeded()
            return hosting.fittingSize
        }
        func paneSize(_ snapshot: HostSnapshot) -> NSSize { size(snapshot, at: .pane(.apps)) }
        func pageSize(_ snapshot: HostSnapshot) -> NSSize { size(snapshot, at: .app("app-1")) }

        var base = SampleData.snapshot(for: .newPerson)
        base.isSample = false
        base.host.appsAvailable = true
        base.host.can = [
            HostActionType.appClaimFile: true,
            HostActionType.appStop: true,
            HostActionType.appOpen: true,
        ]
        base.installedApps = [
            InstalledApp(id: "app-1", name: "Daily Notes", path: "~/Notes/daily.htmlclay",
                         origin: "mine", launcher: "~/Applications/Hyperclay Desktop Apps/Daily Notes.app",
                         owner: "yours"),
        ]
        // Enough apps, and commands below, that both screens are taller than the window's least height, so a new row shows in their size.
        base.installedApps += (2...6).map {
            InstalledApp(id: "app-\($0)", name: "Notes \($0)", path: "~/Notes/\($0).htmlclay",
                         origin: "mine", launcher: "~/Applications/Hyperclay Desktop Apps/Notes \($0).app",
                         owner: "yours")
        }
        XCTAssertGreaterThanOrEqual(paneSize(base).width, 840)
        let withoutCommands = pageSize(base)
        base.installedApps[0].commands = (1...12).map {
            AppCommand(id: "command-\($0)", command: "/usr/bin/make step\($0)", dir: "/Users/me/Notes", answer: "always")
        }
        let bareSize = pageSize(base)
        XCTAssertGreaterThan(bareSize.height, withoutCommands.height + 35,
                             "each command answer must render a row in commandsSection")
        XCTAssertGreaterThanOrEqual(bareSize.width, 840)

        var withZeroReads = base
        withZeroReads.installedApps[0].clipboardReads = 0
        XCTAssertEqual(pageSize(withZeroReads).height, bareSize.height, accuracy: 1,
                       "0 clipboard reads must not add a row")

        var withReads = base
        withReads.installedApps[0].clipboardReads = 4
        XCTAssertGreaterThan(pageSize(withReads).height, bareSize.height + 25,
                             "clipboardReads > 0 must render clipboardReadsSection")

        var withPendingCode = base
        withPendingCode.installedApps[0].codeState = "pending"
        XCTAssertGreaterThan(pageSize(withPendingCode).height, bareSize.height + 35,
                             "pending codeState must render codeStateSection with its subtitle")

        var yoursMarkedClaimable = base
        yoursMarkedClaimable.installedApps[0].claimable = true
        XCTAssertEqual(pageSize(yoursMarkedClaimable).height, bareSize.height, accuracy: 1,
                       "an app whose owner is yours must never render I made this")

        var elsewhereUnclaimable = base
        elsewhereUnclaimable.installedApps[0].owner = "elsewhere"
        elsewhereUnclaimable.installedApps[0].origin = "unknown"
        elsewhereUnclaimable.installedApps[0].claimable = false
        let elsewhereBaseSize = pageSize(elsewhereUnclaimable)

        var elsewhereClaimable = elsewhereUnclaimable
        elsewhereClaimable.installedApps[0].claimable = true
        XCTAssertGreaterThan(pageSize(elsewhereClaimable).height, elsewhereBaseSize.height + 35,
                             "a claimable app from elsewhere must render claimSection")

        var withPlainRun = base
        withPlainRun.runningNow = [
            RunningItem(id: "run-1", appID: "app-1", appName: "Daily Notes", kind: "command",
                        started: "2026-12-03T09:00:00Z", label: "/usr/local/bin/sync-notes", stopNotice: false),
        ]
        let plainRunSize = paneSize(withPlainRun)

        var withStopNotice = withPlainRun
        withStopNotice.runningNow[0].stopNotice = true
        XCTAssertGreaterThan(paneSize(withStopNotice).height, plainRunSize.height + 35,
                             "stopNotice == true must render the warning card above Running now")

        let host = RecordingHost(elsewhereClaimable)
        let model = AppModel(host: host, initial: elsewhereClaimable)
        _ = await model.submit(.claimFile(id: "app-1"))
        _ = await model.submit(.stopRun(id: "app-1", run: "run-1"))
        XCTAssertEqual(host.actions, [.claimFile(id: "app-1"), .stopRun(id: "app-1", run: "run-1")])
        XCTAssertEqual(HostActionWire.wire(.claimFile(id: "app-1"))?.type, HostActionType.appClaimFile)
    }
}

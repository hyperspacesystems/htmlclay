import XCTest
@testable import PreviewCore

@MainActor
final class PanelControlsTests: XCTestCase {
    private func sampleModel(_ persona: Persona = .fiveDocuments) -> AppModel {
        let host = SampleHost(persona: persona)
        return AppModel(host: host, initial: host.current)
    }

    /// A followed app's code change shows for a day; an old or unfollowed one
    /// never does, nor one whose full access the person since turned off.
    func testFollowedCodeChangesLastADay() {
        let now = ISO8601DateFormatter().date(from: "2026-11-28T12:00:00Z")!
        let fresh = InstalledApp(id: "a1", name: "Fresh", path: "/tmp/a.htmlclay",
                                 activity: [AppActivity(at: "2026-11-28T11:00:00Z", kind: "code-change", follow: true)], fullAccess: "allowed", follows: true)
        let old = InstalledApp(id: "a2", name: "Old", path: "/tmp/b.htmlclay",
                               activity: [AppActivity(at: "2026-11-27T11:00:00Z", kind: "code-change", follow: true)], fullAccess: "allowed", follows: true)
        let unfollowed = InstalledApp(id: "a3", name: "Unfollowed", path: "/tmp/c.htmlclay",
                                      activity: [AppActivity(at: "2026-11-28T11:00:00Z", kind: "code-change", follow: false)], fullAccess: "allowed", follows: true)
        let revoked = InstalledApp(id: "a4", name: "Revoked", path: "/tmp/d.htmlclay",
                                   activity: [AppActivity(at: "2026-11-28T11:00:00Z", kind: "code-change", follow: true)])
        let smallPower = InstalledApp(id: "a5", name: "Small Power", path: "/tmp/e.htmlclay",
                                      activity: [AppActivity(at: "2026-11-28T11:00:00Z", kind: "code-change", follow: true)], follows: true)
        XCTAssertEqual(PanelControls.followedCodeChanges([fresh, old, unfollowed, revoked, smallPower], now: now).map(\.id), ["a1"],
                       "only an app holding full access earns the 24-hour notice")
    }

    func testAppNoticeNamesTheNoEngineCode() {
        XCTAssertEqual(PanelControls.appNotice("new-app-no-engine"), Strings.Panel.newAppNoEngine)
        XCTAssertNil(PanelControls.appNotice(nil))
    }

    /// Where apps replaced programs the host names the question itself; only
    /// an app question keeps that title when the Mac still has programs.
    func testWaitingTitleUsesTheHostTitleWhereAppsReplacedPrograms() {
        let item = WaitingItem(id: "w1", kind: .programRequest, title: "todo.html wants to read your files", subjectID: "r1")
        let plain = ProgramRequest(id: "r1", kind: .unknownDocument, document: "todo.html", program: "file-search")
        let app = ProgramRequest(id: "r1", kind: .installApp, document: "todo.html", program: "")
        let line = Strings.Panel.wantsProgram(document: "todo.html")

        XCTAssertEqual(PanelControls.waitingTitle(item, request: plain, appsAvailable: true, programLine: line), item.title)
        XCTAssertEqual(PanelControls.waitingTitle(item, request: plain, appsAvailable: false, programLine: line), line)
        XCTAssertEqual(PanelControls.waitingTitle(item, request: app, appsAvailable: false, programLine: line), item.title)
    }

    func testSampleDataShowsEveryControl() {
        let model = sampleModel()
        XCTAssertTrue(model.isSample)
        XCTAssertTrue(PanelControls.showsDocumentAction(HostActionType.documentOpen, in: model.snapshot))
        XCTAssertTrue(PanelControls.showsDocumentAction(HostActionType.documentReveal, in: model.snapshot))
        XCTAssertTrue(PanelControls.showsDocumentAction(HostActionType.documentForget, in: model.snapshot))
        XCTAssertTrue(PanelControls.showsExport(isSample: model.isSample))
        XCTAssertTrue(PanelControls.asksAnotherDestination(for: "destination-exists"))
        XCTAssertFalse(PanelControls.asksAnotherDestination(for: "failed"))
        XCTAssertTrue(PanelControls.showsUpdate(can: model.can(HostActionType.updateStart)))
        XCTAssertTrue(PanelControls.showsSyncPause(can: model.can(HostActionType.syncSetPaused)))
        XCTAssertTrue(PanelControls.showsAnswer(can: model.can(HostActionType.requestAnswer)))
        XCTAssertTrue(PanelControls.showsAppLog(isSample: model.isSample))
    }

    func testTheRealHostShowsOnlyWhatItCanDo() {
        var snapshot = SampleData.snapshot(for: .fiveDocuments)
        snapshot.host.can = [
            HostActionType.documentOpen: true,
            HostActionType.updateStart: false,
            HostActionType.syncSetPaused: false,
            HostActionType.requestAnswer: false,
        ]
        let model = AppModel(host: SampleHost(persona: .fiveDocuments), initial: snapshot)
        XCTAssertFalse(model.isSample)

        XCTAssertTrue(PanelControls.showsDocumentAction(HostActionType.documentOpen, in: model.snapshot))
        XCTAssertFalse(PanelControls.showsUpdate(can: model.can(HostActionType.updateStart)))
        XCTAssertFalse(PanelControls.showsSyncPause(can: model.can(HostActionType.syncSetPaused)))
        XCTAssertFalse(PanelControls.showsAnswer(can: model.can(HostActionType.requestAnswer)))
        XCTAssertFalse(PanelControls.showsExport(isSample: model.isSample))
    }

    func testARealHostWithNoSnapshotYetIsNotSample() {
        let relay = RelayHostClient()
        let model = AppModel(host: relay, initial: relay.last)

        XCTAssertFalse(model.isSample)
        XCTAssertFalse(PanelControls.showsExport(isSample: model.isSample))
        XCTAssertFalse(PanelControls.showsAppLog(isSample: model.isSample))
        XCTAssertTrue(PanelControls.showsDocumentAction(HostActionType.documentOpen, in: model.snapshot))
    }

    func testADecodedSnapshotIsNotSampleData() throws {
        var sample = SampleData.snapshot(for: .fiveDocuments)
        sample.isSample = true
        let data = try JSONEncoder().encode(sample)

        XCTAssertFalse(try JSONDecoder().decode(HostSnapshot.self, from: data).isSample)
    }

    func testRecoveredChangesShowsOnlyWhenThereAreSome() {
        var input = MenuInput(syncConnected: false, canPause: false, waitingTotal: 0,
                              waitingIDs: [], documentIDs: [], recoveredChanges: 0)
        XCTAssertFalse(MenuModel.rows(input, phase: MenuUpdatePhase()).contains { $0.id == "recoveredChanges" })

        input.recoveredChanges = 2
        XCTAssertTrue(MenuModel.rows(input, phase: MenuUpdatePhase()).contains { $0.id == "recoveredChanges" })
    }

    /// copy.md section 11: an empty panel offers Open a file… and New from
    /// template; with documents it offers Open a file… and Pause syncing.
    func testTheFooterButtonsFollowTheDocumentsAndSync() {
        XCTAssertTrue(PanelControls.showsNewFromTemplate(documents: 0))
        XCTAssertFalse(PanelControls.showsNewFromTemplate(documents: 2))
        XCTAssertFalse(PanelControls.showsFooterSyncPause(documents: 0, connected: true, can: true))
        XCTAssertTrue(PanelControls.showsFooterSyncPause(documents: 2, connected: true, can: true))
        XCTAssertFalse(PanelControls.showsFooterSyncPause(documents: 2, connected: false, can: true))
        XCTAssertFalse(PanelControls.showsFooterSyncPause(documents: 2, connected: true, can: false))
    }

    func testTheRealHostHidesADocumentActionItsCanListRefuses() {
        var snapshot = SampleData.snapshot(for: .fiveDocuments)
        snapshot.host.can = [HostActionType.documentOpen: true, HostActionType.documentForget: false]
        let model = AppModel(host: SampleHost(persona: .fiveDocuments), initial: snapshot)

        XCTAssertTrue(PanelControls.showsDocumentAction(HostActionType.documentOpen, in: model.snapshot))
        XCTAssertFalse(PanelControls.showsDocumentAction(HostActionType.documentForget, in: model.snapshot))
    }

    /// Behaviour guarded: `PanelControls.showsInstallApp` offers the panel's
    /// install button only when `preferences.htmlFileApps` is on and the host
    /// supports `app.install` (or sample data), and `AppModel.chooseAppToInstall`
    /// sends `.installApp(path:)` when a file is chosen and sends nothing when
    /// the picker is cancelled, and hands a host refusal to `onInstallRefused`
    /// (an alert) because the panel's note is gone once the picker opened.
    /// Bugs that fail it: offering install when HTML file apps are turned off or
    /// `app.install` is unavailable, sending `.openFile` instead of `.installApp`,
    /// sending an empty path on cancel, or a refusal written only to the note.
    func testPanelInstallAppVisibilityAndChooserAction() async {
        let sample = sampleModel()
        XCTAssertTrue(PanelControls.showsInstallApp(in: sample.snapshot))
        sample.chooseAppToInstall()
        XCTAssertEqual(sample.note, Strings.Preview.wouldInstallApp)

        var snapshot = SampleData.snapshot(for: .fiveDocuments)
        snapshot.preferences.htmlFileApps = true
        snapshot.host.can = [HostActionType.appInstall: true]
        let recorder = RecordingHostClient(initial: snapshot)
        let model = AppModel(host: recorder, initial: snapshot)
        let chooser = StubInstallChooser()
        model.folderChooser = chooser

        XCTAssertTrue(PanelControls.showsInstallApp(in: model.snapshot))

        chooser.nextInstallPath = nil
        model.chooseAppToInstall()
        try? await Task.sleep(nanoseconds: 30_000_000)
        XCTAssertEqual(recorder.performed, [])

        chooser.nextInstallPath = "/Users/sam/Apps/budget.html"
        model.chooseAppToInstall()
        try? await Task.sleep(nanoseconds: 30_000_000)
        XCTAssertEqual(recorder.performed, [.installApp(path: "/Users/sam/Apps/budget.html")])

        var refused: [String] = []
        model.onInstallRefused = { name, refusal in refused.append("\(name) \(refusal.code)") }
        recorder.refusal = HostRefusal(code: "file-outside-home", text: "Hyperclay Desktop only installs files in your home folder.")
        chooser.nextInstallPath = "/Volumes/USB/timer.html"
        model.chooseAppToInstall()
        try? await Task.sleep(nanoseconds: 30_000_000)
        XCTAssertEqual(refused, ["timer.html file-outside-home"], "a refused install must reach an alert, not only the closed panel's note")

        var appsOff = snapshot
        appsOff.preferences.htmlFileApps = false
        XCTAssertFalse(PanelControls.showsInstallApp(in: appsOff))

        var cantInstall = snapshot
        cantInstall.host.can = [HostActionType.appInstall: false]
        XCTAssertFalse(PanelControls.showsInstallApp(in: cantInstall))
    }
}

@MainActor
private final class StubInstallChooser: FolderChooser {
    var nextInstallPath: String?
    func first(in snapshot: HostSnapshot) -> String? { nil }
    func choose(after current: String?, in snapshot: HostSnapshot) async -> String? { nil }
    func chooseToTrust(after current: String?, in snapshot: HostSnapshot) async -> String? { nil }
    func chooseFile() async -> String? { "/Users/sam/wrong-chooser.html" }
    func chooseFileToInstall() async -> String? { nextInstallPath }
}

@MainActor
private final class RecordingHostClient: HostClient {
    let current: HostSnapshot
    var performed: [HostAction] = []
    var refusal: HostRefusal?
    init(initial: HostSnapshot) { self.current = initial }
    func load() async throws -> HostSnapshot { current }
    func subscribe(_ handler: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription {
        HostSubscription {}
    }
    func perform(_ action: HostAction) async -> HostOutcome {
        performed.append(action)
        if let refusal { return .refused(refusal) }
        return .done(current)
    }
    func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> {
        .success(HostCheckAnswer())
    }
}

@MainActor
final class PanelWaitingKindsTests: XCTestCase {
    /// 08-sync.md 8.46: conflicts group by the folder they are in, whatever the
    /// item's detail holds, and a held removal earns the dot in the Folders pane.
    func testConflictsGroupByTheirFolderAndAHeldRemovalEarnsTheDot() {
        var snapshot = SampleData.snapshot(for: .syncedWithTeams)
        let folder = snapshot.folders[0]
        snapshot.waiting = [
            WaitingItem(id: "w-1", kind: .conflict, title: "a.html changed in both places", detail: "both-edited", subjectID: folder.id),
            WaitingItem(id: "w-2", kind: .conflict, title: "b.html changed in both places", detail: "remote-deleted", subjectID: folder.id),
        ]
        let groups = PanelControls.conflictGroups(in: snapshot)
        XCTAssertEqual(groups.map(\.folder), [folder.name])
        XCTAssertEqual(groups.map(\.count), [2])
        XCTAssertTrue(WaitingItem.Kind.removalHeld.earnsDot)
        XCTAssertEqual(WaitingItem.Kind.removalHeld.pane, .folders)
    }

    func testSyncedFolderWaitingKindsDecodeToFoldersWithoutADot() throws {
        let kinds = try JSONDecoder().decode([WaitingItem.Kind].self, from: Data(#"["fileNotText","nameClash"]"#.utf8))
        XCTAssertEqual(kinds, [.fileNotText, .nameClash])
        for kind in kinds {
            XCTAssertFalse(kind.earnsDot, kind.rawValue)
            XCTAssertEqual(kind.pane, .folders, kind.rawValue)
        }
    }
}

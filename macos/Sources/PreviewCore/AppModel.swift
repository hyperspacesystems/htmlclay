import Foundation
import Observation

@MainActor
@Observable
public final class AppModel {
    public private(set) var snapshot: HostSnapshot
    public private(set) var seenWaiting: Set<String> = []
    public var route: SettingsRoute = .pane(.general)
    public var sheet: PreviewSheet?
    public private(set) var note: String?
    public private(set) var lastRefusal: HostRefusal?
    /// How sheets pick folders: the preview cycles sample folders, the real app opens a folder panel.
    public var folderChooser: FolderChooser?
    /// The real app opens files through this; the preview sends straight from sample data.
    public var fileOpener: FileOpener?
    /// The real app shows an alert here when an install from the panel is refused,
    /// because the panel has closed by then and its note would go unseen.
    public var onInstallRefused: ((_ name: String, _ refusal: HostRefusal) -> Void)?
    /// The Mac app's file type: the .htmlclay files pane reads and changes it here.
    public var fileTypes: FileTypeSettings?
    /// The Mac app's own updater: the Updates pane and the one menu read Sparkle here.
    public var updater: UpdateCoordinator?
    /// The updater's last change, so a view that reads it redraws.
    public private(set) var updaterRev = 0

    public func updaterChanged() { updaterRev += 1 }
    private var noteToken = 0
    private var inFlight: [String: HostAction] = [:]
    private var queued: [String: HostAction] = [:]
    private var generation = 0
    private let host: HostClient

    /// The folder history page's model, reading from this model's host.
    public func historyModel(folderID: String) -> FolderHistoryModel {
        FolderHistoryModel(folderID: folderID, host: host)
    }
    private var subscription: HostSubscription?

    public init(host: HostClient, initial: HostSnapshot) {
        self.host = host
        self.snapshot = initial
        subscription = host.subscribe { [weak self] in self?.receive($0) }
    }

    public var settingsPane: SettingsPane {
        get { route.pane }
        set { route = .pane(newValue) }
    }

    /// The setting an action changes, when it is one: the newest value wins.
    public static func slot(of action: HostAction) -> String? {
        switch action {
        case .setOpenAtLogin: return "prefs.openAtLogin"
        case .setAIEditing: return "prefs.aiEditing"
        case .setHTMLFileApps: return "prefs.htmlFileApps"
        case .setAIReadApps: return "prefs.aiReadApps"
        case .setDangerApps: return "prefs.dangerApps"
        case .setOfflineCopies: return "prefs.offlineCopies"
        case .setAgentSessions: return "prefs.agentSessions"
        case .setOfflinePolicy: return "prefs.offlinePolicy"
        case .setAppearance: return "prefs.appearance"
        case .setYourName: return "prefs.yourName"
        case .setUseName: return "prefs.useName"
        case .setAutoUpdate: return "prefs.autoUpdate"
        case .setSyncPaused: return "sync.paused"
        // A slot keeps the key out of the in-flight key, which names the action otherwise.
        case .connect: return "sync.connect"
        case let .setServed(id, _): return "folder.served." + id
        case let .setSynced(id, _): return "folder.synced." + id
        case let .setShared(id, _): return "folder.shared." + id
        case let .setRemoteSend(id, rel, _): return "folder.remoteSend." + id + "/" + rel
        case let .setRemotePasskey(id, key, _, _): return "folder.remotePasskey." + id + "/" + key
        case let .setAppShared(id, _): return "app.shared." + id
        default: return nil
        }
    }

    public func send(_ action: HostAction) {
        Task { _ = await self.run(action, announce: true) }
    }

    /// Whether the host runs an action type at all. Sample data runs everything.
    public func can(_ type: String) -> Bool { snapshot.hostCan(type) }

    /// The newest served value a folder's switch is waiting on, if any.
    public func pendingServed(_ folderID: String) -> HostAction? { pending("folder.served." + folderID) }

    /// The newest synced value a folder's switch is waiting on, if any.
    public func pendingSynced(_ folderID: String) -> HostAction? { pending("folder.synced." + folderID) }

    /// The newest shared value a folder's switch is waiting on, if any.
    public func pendingShared(_ folderID: String) -> HostAction? { pending("folder.shared." + folderID) }

    /// The newest Send from hyperclay.com value a folder's switch is waiting on, if any.
    public func pendingRemoteSend(_ folderID: String, rel: String) -> HostAction? { pending("folder.remoteSend." + folderID + "/" + rel) }

    /// The newest Trust value a passkey's switch is waiting on, if any.
    public func pendingRemotePasskey(_ folderID: String, key: String) -> HostAction? { pending("folder.remotePasskey." + folderID + "/" + key) }

    /// The newest shared value an app's switch is waiting on, if any.
    public func pendingAppShared(_ appID: String) -> HostAction? { pending("app.shared." + appID) }

    /// The newest frames value a folder's switch is waiting on, if any.

    /// True for the preview's sample data: only sample data carries no host can list.
    public var isSample: Bool { snapshot.isSample }

    /// Asks the real app's chooser for one file, then asks the host to open it.
    /// The preview's sample data has no chooser, so it says what would happen.
    public func chooseAFile() {
        guard !isSample else { return say(Strings.Preview.wouldOpenFile) }
        Task {
            guard let path = await folderChooser?.chooseFile(), !path.isEmpty else { return }
            if let fileOpener = self.fileOpener {
                fileOpener.open([path])
            } else {
                send(.openFile(path: path))
            }
        }
    }

    /// Asks the real app's chooser for an HTML file, then asks the host to
    /// install it as an app (`app.install`). Sample data says what would happen.
    public func chooseAppToInstall() {
        guard !isSample else { return say(Strings.Preview.wouldInstallApp) }
        Task {
            guard let path = await folderChooser?.chooseFileToInstall(), !path.isEmpty else { return }
            guard case let .refused(refusal) = await submit(.installApp(path: path)),
                  refusal.code != "duplicate", refusal.code != "queued" else { return }
            let name = (path as NSString).lastPathComponent
            if let onInstallRefused {
                onInstallRefused(name, refusal)
            } else {
                say(refusal.text)
            }
        }
    }

    /// Asks the real app where a missing document should be recovered, and asks
    /// again for another name when a file is already there. Nothing is ever
    /// removed to make room.
    public func recoverDocument(_ document: RecentDocument) {
        Task {
            guard var destination = await folderChooser?.chooseDestination(suggestedName: document.name),
                  !destination.isEmpty else { return }
            while true {
                let outcome = await run(.recoverDocument(id: document.id, destination: destination), announce: true)
                switch outcome {
                case .done:
                    return
                case let .refused(refusal):
                    guard PanelControls.asksAnotherDestination(for: refusal.code),
                          let next = await folderChooser?.chooseDestination(suggestedName: document.name),
                          !next.isEmpty else { return }
                    destination = next
                }
            }
        }
    }

    /// The value a control should show while its setting is pending: the newest the person chose.
    public func pending(_ slot: String) -> HostAction? {
        queued[slot] ?? inFlight[slot]
    }

    /// True while this exact action (or, for a setting, any value of its slot) is in flight.
    public func isPending(_ action: HostAction) -> Bool {
        inFlight[key(action)] != nil
    }

    /// Sends an action and waits for the host's answer. Sheets call this, close on .done,
    /// and keep their input and show the refusal otherwise.
    public func submit(_ action: HostAction) async -> HostOutcome {
        await run(action, announce: false)
    }

    /// Asks the host whether an action would work, without doing it.
    public func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> { await host.check(action) }

    /// Ends every pending action as interrupted; nothing is resent. The live app calls this
    /// from LoopbackHostClient.onNewEpoch.
    public func hostRestarted() {
        generation += 1
        let wasPending = !inFlight.isEmpty || !queued.isEmpty
        inFlight = [:]
        queued = [:]
        if wasPending { say(Self.interruptedText) }
    }

    private static let interruptedText = "Hyperclay Desktop restarted before that finished. Try again."

    private func key(_ action: HostAction) -> String {
        Self.slot(of: action) ?? String(describing: action)
    }

    private func run(_ action: HostAction, announce: Bool) async -> HostOutcome {
        let k = key(action)
        if inFlight[k] != nil {
            if Self.slot(of: action) != nil {
                queued[k] = action
                return .refused(HostRefusal(code: "queued", text: ""))
            }
            return .refused(HostRefusal(code: "duplicate", text: ""))
        }
        inFlight[k] = action
        let gen = generation
        let outcome = await host.perform(action)
        if generation != gen {
            return .refused(HostRefusal(code: "interrupted", text: Self.interruptedText, retryable: true))
        }
        inFlight[k] = nil
        switch outcome {
        case let .done(next):
            receive(next)
        case let .refused(refusal):
            lastRefusal = refusal
            if announce { say(refusal.text) }
        }
        if let next = queued[k] {
            queued[k] = nil
            if next != action {
                Task { _ = await self.run(next, announce: announce) }
            }
        }
        return outcome
    }

    public func say(_ text: String) {
        note = text
        noteToken += 1
        let token = noteToken
        Task { [weak self] in
            try? await Task.sleep(nanoseconds: 6_000_000_000)
            if self?.noteToken == token { self?.note = nil }
        }
    }

    public func resetPreviewState() {
        seenWaiting = []
        note = nil
        sheet = nil
        route = .pane(route.pane)
    }

    private func receive(_ next: HostSnapshot) {
        let previous = snapshot
        snapshot = next
        switch route {
        case let .folder(id) where next.folder(id) == nil:
            route = sameFolder(id, from: previous, in: next).map(SettingsRoute.folder) ?? .pane(.folders)
        case let .folderHistory(id) where next.folder(id) == nil:
            route = sameFolder(id, from: previous, in: next).map(SettingsRoute.folderHistory) ?? .pane(.folders)
        case let .app(id) where !next.installedApps.contains(where: { $0.id == id }):
            route = .pane(.apps)
        default: break
        }
    }

    /// The host gives a folder a new id when it starts being served, so an open
    /// folder page follows the folder at the same place on disk.
    private func sameFolder(_ id: String, from previous: HostSnapshot, in next: HostSnapshot) -> String? {
        guard let old = previous.folder(id), !old.fullPath.isEmpty else { return nil }
        return next.folders.first { $0.fullPath == old.fullPath }?.id
    }

    public var showsDot: Bool {
        if let counts = snapshot.hostCounts { return counts.dot }
        return snapshot.waiting.contains { $0.earnsDot && !seenWaiting.contains($0.id) }
    }

    public func markWaitingSeen() {
        seenWaiting.formUnion(snapshot.waiting.map(\.id))
        if !snapshot.waiting.isEmpty { send(.markSeen(waitingIDs: snapshot.waiting.map(\.id))) }
    }
}

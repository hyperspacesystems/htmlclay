import Foundation

/// The panel and menu bar decisions, away from the views: sample data shows every
/// control, and the real host shows the ones it says it can run.
public enum PanelControls {
    /// The panel's conflict rows: one per folder, in the order they first wait,
    /// named by the folder the item is about. The live host puts the conflict's
    /// kind in detail, so detail names the folder only when no folder matches.
    public static func conflictGroups(in snapshot: HostSnapshot) -> [(folder: String, count: Int)] {
        var order: [String] = []
        var counts: [String: Int] = [:]
        for item in snapshot.waiting where item.kind == .conflict && item.earnsDot {
            let folder = item.subjectID.flatMap { snapshot.folder($0)?.name } ?? item.detail
            if counts[folder] == nil { order.append(folder) }
            counts[folder, default: 0] += 1
        }
        return order.map { (folder: $0, count: counts[$0] ?? 0) }
    }

    /// Whether a recent document's menu item is shown: the real host shows the
    /// ones its can list allows, and sample data shows them all.
    public static func showsDocumentAction(_ type: String, in snapshot: HostSnapshot) -> Bool {
        snapshot.isSample || snapshot.hostCan(type)
    }

    /// Exporting as a zip: sample data offers it, and so does a real host whose
    /// can list runs document.export.
    public static func showsExport(isSample: Bool, can: Bool = false) -> Bool {
        isSample || can
    }

    /// Whether a refused recovery means the person should pick another name: only
    /// the host's destination-exists answer does, and no file is ever removed first.
    public static func asksAnotherDestination(for code: String) -> Bool {
        code == "destination-exists"
    }

    /// Install an update, or restart to finish one.
    public static func showsUpdate(can: Bool) -> Bool { can }

    /// Pause or resume syncing.
    public static func showsSyncPause(can: Bool) -> Bool { can }

    /// New from template sits in the footer only while there is no document to list.
    public static func showsNewFromTemplate(documents: Int) -> Bool { documents == 0 }

    /// Pause syncing sits beside Open a file… only once a document is open and
    /// sync is connected.
    public static func showsFooterSyncPause(documents: Int, connected: Bool, can: Bool) -> Bool {
        documents > 0 && connected && showsSyncPause(can: can)
    }

    /// Answer a program request on the panel.
    public static func showsAnswer(can: Bool) -> Bool { can }

    /// Install an HTML file as an app from the panel: offered when HTML file
    /// apps are enabled and the host supports app.install (or in sample data).
    public static func showsInstallApp(in snapshot: HostSnapshot) -> Bool {
        snapshot.preferences.htmlFileApps && (snapshot.isSample || snapshot.hostCan(HostActionType.appInstall))
    }

    /// The app log has no host action yet, so only sample data offers it.
    public static func showsAppLog(isSample: Bool) -> Bool { isSample }

    /// The panel's title for a waiting request: the host's own title where apps
    /// replaced programs, and for app requests anywhere; the program line otherwise.
    public static func waitingTitle(_ item: WaitingItem, request: ProgramRequest?, appsAvailable: Bool, programLine: String) -> String {
        if appsAvailable { return item.title }
        switch request?.kind {
        case .installApp, .appPower, .appCodeChange, .appFullAccess, .appUnpinned, .claimDocument, .runCommand: return item.title
        default: return programLine
        }
    }

    /// The panel's one-line app notice for a host notice code, or nil.
    public static func appNotice(_ code: String?) -> String? {
        switch code {
        case "ask-ai-no-engine": return Strings.Panel.askAINoEngineNotice
        case "new-app-no-engine": return Strings.Panel.newAppNoEngine
        default: return nil
        }
    }

    /// Apps whose code changed in the last day while they followed their file,
    /// for any power they hold (end question 97).
    public static func followedCodeChanges(_ apps: [InstalledApp], now: Date = Date()) -> [InstalledApp] {
        let formatter = ISO8601DateFormatter()
        return apps.filter { app in
            guard app.follows == true && app.fullAccess == "allowed",
                  let record = app.activity.first(where: { $0.kind == "code-change" && $0.follow == true }),
                  let at = formatter.date(from: record.at) else { return false }
            return now.timeIntervalSince(at) < 24 * 60 * 60
        }
    }
}

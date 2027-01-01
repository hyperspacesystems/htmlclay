import Foundation

public enum HostSnapshotAdapter {
    /// Maps the host's snapshot onto the view model. now and calendar format times.
    public static func snapshot(from wire: WireSnapshot, now: Date = Date(), calendar: Calendar = .current) -> HostSnapshot {
        let times = SnapshotTimes(now: now, calendar: calendar)
        let documents: [RecentDocument] = wire.documents.map { document($0, times: times) }
        let folders: [Folder] = wire.folders.compactMap { folder($0, times: times) }
        let programs: [Program] = wire.programs.map { program($0) }
        let requests: [ProgramRequest] = wire.requests.compactMap { request($0) }
        let waitingItems: [WaitingItem] = wire.waiting.compactMap { waiting($0) }
        let syncState: SyncState = sync(wire.sync, times: times)
        let updateState: UpdateState = update(wire.update, times: times)
        let preferences: PreferenceState = preferences(wire.preferences)
        let apps: [InstalledApp] = (wire.installedApps ?? []).map { installedApp($0) }
        let running: [RunningItem] = (wire.runningNow ?? []).map { item in
            RunningItem(id: item.id, appID: item.appID, appName: item.appName, kind: item.kind, engine: item.engine ?? "", started: item.started, label: item.label, stopNotice: item.stopNotice)
        }
        return HostSnapshot(
            documents: documents,
            folders: folders,
            programs: programs,
            requests: requests,
            waiting: waitingItems,
            sync: syncState,
            update: updateState,
            preferences: preferences,
            localMoveOffer: wire.move?.state == "offered",
            hostStopped: wire.host.stopped,
            rev: wire.rev,
            epoch: wire.epoch,
            host: host(wire.host),
            hostCounts: WaitCounts(
                total: wire.counts.total,
                byPane: wire.counts.byPane,
                dot: wire.counts.dot
            ),
            moveFolders: (wire.move?.folders ?? []).map {
                MoveFolderInfo(id: $0.id, name: $0.name, port: $0.port, address: $0.address, synced: $0.synced ?? false, skip: $0.skip ?? "")
            },
            moveBlockers: MoveBlockers(localRunning: wire.move?.localRunning ?? false, needsKey: wire.move?.needsKey ?? false),
            recoveredChanges: wire.recoveredChanges ?? 0,
            readAccess: (wire.readAccess ?? []).map { ReadAccess(id: $0.id, place: $0.place, pages: $0.pages) },
            deniedDocuments: wire.deniedDocuments ?? [],
            installedApps: apps,
            runningNow: running,
            pageGrants: (wire.pageGrants ?? []).map { PageGrant(id: $0.id, name: $0.name, path: $0.path, answer: $0.answer, command: $0.command, dir: $0.dir, folder: $0.folder, tree: $0.tree) },
            serviceGrants: (wire.serviceGrants ?? []).map {
                ServiceGrant(id: $0.id, serviceID: $0.serviceID, serviceName: $0.serviceName,
                             callerOrigin: $0.callerOrigin, callerLabel: $0.callerLabel, answer: $0.answer, at: $0.at)
            },
            newApp: wire.newApp.map { NewAppRun(sentence: $0.sentence, started: $0.started) },
            notice: wire.notice,
            offline: wire.offline.map { OfflineState(available: $0.available, bytes: $0.bytes, files: $0.files) } ?? OfflineState(),
            programsRetiredNotice: wire.programsRetiredNotice ?? false,
            servicesRetiredNotice: wire.servicesRetiredNotice ?? false,
            linkedFiles: (wire.linkedFiles ?? []).map {
                LinkedFile(id: $0.id, path: $0.path, name: $0.name, kind: $0.kind,
                           programLabel: $0.programLabel, sessionLabel: $0.sessionLabel,
                           createdAt: $0.createdAt)
            }
        )
    }

    private static func installedApp(_ wire: WireInstalledApp) -> InstalledApp {
        var app = InstalledApp(
            id: wire.id,
            name: wire.name,
            path: wire.path,
            missing: wire.missing,
            origin: wire.origin,
            launcher: wire.launcher,
            kept: (wire.kept ?? []).map { KeptRoot(root: $0.root, name: $0.name, path: $0.path, kind: $0.kind) },
            never: wire.never ?? [],
            activity: (wire.activity ?? []).map {
                AppActivity(at: $0.at, kind: $0.kind, power: $0.power, root: $0.root, reads: $0.reads,
                            writes: $0.writes, trashed: $0.trashed, files: $0.files, engine: $0.engine, end: $0.end,
                            typed: $0.typed, follow: $0.follow, run: $0.run, phase: $0.phase, argv: $0.argv, exit: $0.exit, ms: $0.ms)
            },
            fullAccess: wire.fullAccess,
            fullAccessTyped: wire.fullAccessTyped,
            follows: wire.follows,
            claimable: wire.claimable,
            owner: wire.owner,
            codeState: wire.codeState,
            clipboardReads: wire.clipboardReads,
            allowed: wire.allowed?.map { AllowedPower(power: $0.power, scope: $0.scope) },
            windowless: wire.windowless,
            serviceName: wire.serviceName,
            serviceStatus: wire.serviceStatus,
            serviceSummary: wire.serviceSummary,
            serviceOps: wire.serviceOps,
            serviceKeepRunning: wire.serviceKeepRunning,
            serviceError: wire.serviceError
        )
        app.shared = wire.shared.map { FolderShared(service: $0.service, on: $0.on) }
        app.commands = (wire.commands ?? []).map { AppCommand(id: $0.id, command: $0.command, dir: $0.dir, answer: $0.answer) }
        return app
    }

    private static func host(_ wire: WireHostState) -> HostInfo {
        HostInfo(
            version: wire.version,
            os: wire.os,
            port: wire.port,
            dashboardURL: wire.dashboardURL,
            service: wire.service,
            can: wire.can,
            appsAvailable: wire.appsAvailable ?? false
        )
    }

    private static func document(_ wire: WireDocument, times: SnapshotTimes) -> RecentDocument {
        RecentDocument(
            id: wire.id,
            name: wire.name,
            place: wire.place,
            fileMissing: wire.fileMissing,
            versionsKept: wire.versionsKept,
            openNow: wire.openNow,
            opened: times.text(wire.openedAt),
            url: wire.url,
            folderID: wire.folderID,
            openedAt: wire.openedAt
        )
    }

    private static func folder(_ wire: WireFolder, times: SnapshotTimes) -> Folder? {
        let origin: FolderOrigin
        switch wire.origin.kind {
        case "local": origin = .local
        case "account": origin = .account(username: wire.origin.username ?? "")
        case "team": origin = .team(name: wire.origin.team ?? "")
        default: return nil
        }
        var folder = Folder(
            id: wire.id,
            name: wire.name,
            path: wire.displayPath,
            origin: origin,
            parentID: wire.parentID,
            served: wire.served,
            synced: wire.synced,
            address: wire.address,
            documentCount: wire.documentCount,
            status: wire.displayPath,
            onThisMac: wire.state != "not-on-this-computer",
            missingOnDisk: wire.state == "missing",
            versionsSize: wire.storageBytes > 0 ? ByteCountFormatter.string(fromByteCount: Int64(wire.storageBytes), countStyle: .file) : "",
            lastSync: times.text(wire.sync.lastFinishedAt),
            becameViewer: wire.state == "viewer",
            fullPath: wire.path,
            url: wire.url,
            state: wire.state,
            can: FolderCan(
                serve: wire.can.serve,
                stopServing: wire.can.stopServing,
                sync: wire.can.sync,
                stopSyncing: wire.can.stopSyncing,
                stopTrusting: wire.can.stopTrusting,
                merge: wire.can.merge,
                openWorkspace: wire.can.openWorkspace
            ),
            why: FolderWhy(
                serve: reason(wire.why.serve),
                sync: reason(wire.why.sync),
                stopTrusting: reason(wire.why.stopTrusting),
                merge: reason(wire.why.merge)
            ),
            storageBytes: wire.storageBytes
        )
        folder.download = wire.sync.download
        folder.syncState = wire.sync.state
        folder.setUpFailed = wire.sync.setUpFailed
        folder.disksAway = (wire.sync.disksAway ?? []).map(\.folder)
        folder.shared = wire.shared.map { FolderShared(service: $0.service, on: $0.on) }
        folder.remoteSend = (wire.remoteSend ?? []).map { FolderRemoteSend(rel: $0.rel, state: $0.state, code: $0.code, waiting: $0.waiting) }
        folder.remotePasskeys = (wire.remotePasskeys ?? []).map {
            FolderRemotePasskey(id: $0.id, name: $0.name, added: $0.added, trusted: $0.trusted, changed: $0.changed, firstSeen: $0.firstSeen)
        }
        return folder
    }

    private static func reason(_ wire: WireReason?) -> HostReason? {
        guard let wire else { return nil }
        return HostReason(code: wire.code, text: wire.text)
    }

    private static func program(_ wire: WireProgram) -> Program {
        Program(
            id: wire.id,
            name: wire.name,
            path: wire.path,
            fileMissing: wire.fileMissing,
            allowedDocuments: wire.allowedDocuments,
            allTrustedFolders: wire.allTrustedFolders,
            removedDocuments: wire.removedDocuments,
            isBuiltin: wire.builtin ?? false,
            isOn: wire.on ?? false
        )
    }

    private static func request(_ wire: WireRequest) -> ProgramRequest? {
        guard let kind = ProgramRequest.Kind(rawValue: wire.kind) else { return nil }
        return ProgramRequest(
            id: wire.id,
            kind: kind,
            document: wire.document,
            program: wire.program,
            folder: wire.folder,
            path: wire.path,
            detail: wire.detail,
            revision: wire.revision,
            answers: wire.answers,
            documentID: wire.documentID,
            attention: wire.attention,
            origin: wire.origin,
            owner: wire.owner,
            mayAskFor: wire.mayAskFor,
            addresses: wire.addresses,
            clipboardBackground: wire.clipboardBackground,
            power: wire.power,
            target: wire.target,
            loads: wire.loads,
            codeChange: wire.codeChange,
            typed: wire.typed,
            action: wire.action,
            dir: wire.dir,
            fixes: wire.fixes,
            service: wire.service,
            serviceName: wire.serviceName,
            serviceSummary: wire.serviceSummary,
            serviceOps: wire.serviceOps,
            replaceService: wire.replaceService,
            preferFile: wire.preferFile,
            serviceWarning: wire.serviceWarning,
            aiRead: wire.aiRead
        )
    }

    private static func waiting(_ wire: WireWaitingItem) -> WaitingItem? {
        guard let kind = WaitingItem.Kind(rawValue: wire.kind) else { return nil }
        return WaitingItem(
            id: wire.id,
            kind: kind,
            title: wire.title,
            detail: wire.detail,
            subjectID: wire.subjectID,
            seen: wire.seen,
            hostPane: SettingsPane(rawValue: wire.pane),
            hostEarnsDot: wire.earnsDot
        )
    }

    private static func sync(_ wire: WireSyncState, times: SnapshotTimes) -> SyncState {
        SyncState(
            connected: wire.connected,
            username: wire.username,
            keySuffix: wire.keySuffix,
            syncingFiles: wire.syncingFiles,
            paused: wire.paused,
            viewOnlyTeams: wire.viewOnlyTeams,
            lastFinished: times.text(wire.lastFinishedAt),
            fullName: wire.fullName,
            offlineChanges: wire.offlineChanges,
            keyInFile: wire.keyStore == "file",
            everOn: wire.everOn ?? false,
            server: wire.server ?? "",
            serverURL: wire.serverURL ?? ""
        )
    }

    private static func update(_ wire: WireUpdateState, times: SnapshotTimes) -> UpdateState {
        UpdateState(
            current: wire.current,
            ready: wire.ready,
            checked: times.text(wire.checkedAt),
            automatic: wire.automatic,
            finishing: wire.finishing,
            checking: wire.checking ?? false
        )
    }

    private static func preferences(_ wire: WirePreferences) -> PreferenceState {
        PreferenceState(
            openAtLogin: wire.openAtLogin,
            aiEditing: wire.aiEditing,
            appearance: Appearance(rawValue: wire.appearance) ?? .system,
            yourName: wire.yourName,
            useName: wire.useName,
            openAtLoginChosen: wire.openAtLoginChosen,
            aiEditTool: wire.aiEditTool ?? "",
            aiEditTools: (wire.aiEditTools ?? []).map {
                AIEditTool(id: $0.id, custom: $0.custom ?? false, found: $0.found ?? false,
                           model: $0.model ?? "", defaultModel: $0.defaultModel ?? "",
                           models: $0.models ?? [], effort: $0.effort ?? "",
                           defaultEffort: $0.defaultEffort ?? "", efforts: $0.efforts ?? [],
                           modelEfforts: $0.modelEfforts,
                           command: $0.command ?? "")
            },
            htmlFileApps: wire.htmlFileApps ?? true,
            offlineCopies: wire.offlineCopies ?? true,
            offlinePolicy: offlinePolicy(wire.offlinePolicy),
            agentSessions: wire.agentSessions ?? true,
            aiReadApps: wire.aiReadApps ?? false,
            dangerApps: wire.dangerApps ?? false
        )
    }

    private static func offlinePolicy(_ wire: WireOfflinePolicy?) -> OfflinePolicy {
        guard let wire else { return OfflinePolicy() }
        if wire.mode.isEmpty && wire.space.isEmpty && !wire.limited && !wire.images && !wire.video && !wire.audio && wire.limitMB == 0 {
            return OfflinePolicy()
        }
        return OfflinePolicy(
            mode: OfflineMode(rawValue: wire.mode) ?? .default,
            space: OfflineSpace(rawValue: wire.space) ?? .mb500,
            limited: wire.limited,
            images: wire.images,
            video: wire.video,
            audio: wire.audio,
            limitMB: max(0, wire.limitMB)
        )
    }
}

/// Says when things happened, for one snapshot. It keeps its two formatters for every row.
private struct SnapshotTimes {
    let now: Date
    let calendar: Calendar
    private let yesterday: Date?
    private let time: DateFormatter
    private let day: DateFormatter

    init(now: Date, calendar: Calendar) {
        self.now = now
        self.calendar = calendar
        yesterday = calendar.date(byAdding: .day, value: -1, to: now)
        time = Self.formatter(calendar, date: .none, time: .short)
        day = Self.formatter(calendar, date: .medium, time: .none)
    }

    func text(_ date: Date?) -> String {
        guard let date else { return "" }
        if calendar.isDate(date, inSameDayAs: now) { return "Today at " + time.string(from: date) }
        if let yesterday, calendar.isDate(date, inSameDayAs: yesterday) { return "Yesterday at " + time.string(from: date) }
        return day.string(from: date)
    }

    private static func formatter(_ calendar: Calendar, date: DateFormatter.Style, time: DateFormatter.Style) -> DateFormatter {
        let formatter = DateFormatter()
        formatter.calendar = calendar
        formatter.timeZone = calendar.timeZone
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateStyle = date
        formatter.timeStyle = time
        return formatter
    }
}

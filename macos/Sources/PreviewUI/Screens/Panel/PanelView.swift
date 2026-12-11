import SwiftUI
import PreviewCore

enum PanelSection: Hashable {
    case openDashboard, hostStopped, keyRefused, update, finishing, waiting, syncLine, offline
    case downloading(String)
}

enum PanelFocus: Hashable {
    case openDashboard, openFile, template
}

public struct PanelView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    private let actions: PanelActions
    @FocusState private var focus: PanelFocus?
    public init(actions: PanelActions = PanelActions()) { self.actions = actions }

    public var body: some View {
        let _ = model.updaterRev
        VStack(alignment: .leading, spacing: 10) {
            if model.snapshot.programsRetiredNotice {
                KilnCard {
                    VStack(alignment: .leading, spacing: 10) {
                        Text(Strings.Apps.retiredBanner)
                            .font(.system(size: 13))
                            .foregroundStyle(kiln.ink)
                            .fixedSize(horizontal: false, vertical: true)
                        HStack {
                            Spacer()
                            Button(Strings.Apps.retiredDismiss) { model.send(.dismissProgramsRetiredNotice) }
                                .buttonStyle(KilnButtonStyle(.primary))
                        }
                    }
                    .padding(12)
                }
            }
            ForEach(Self.topSections(model.snapshot, prepared: model.updater?.prepared,
                                     downloading: model.updater?.downloading), id: \.self) {
                section(for: $0)
            }
            if let line = PanelControls.appNotice(model.snapshot.notice) {
                KilnCard {
                    KilnRow(title: line) {
                        Button(Strings.Panel.openAIEditingSettings) { actions.openSettings(.aiEditing) }
                            .buttonStyle(KilnButtonStyle(.plain))
                    }
                }
            }
            ForEach(PanelControls.followedCodeChanges(model.snapshot.installedApps)) { app in
                KilnCard {
                    KilnRow(title: Strings.Panel.followedCodeChanged(app.name)) {
                        Button(Strings.Panel.followedShowActivity) { actions.openSettings(.apps) }
                            .buttonStyle(KilnButtonStyle(.plain))
                    }
                }
            }
            if !model.snapshot.runningNow.isEmpty {
                KilnGroupTitle(Strings.Panel.panelRunningNowTitle)
                runningCard
            }
            if model.snapshot.preferences.htmlFileApps {
                newAppCard
            }
            if !model.snapshot.installedApps.filter({ $0.windowless != true }).isEmpty || PanelControls.showsInstallApp(in: model.snapshot) {
                KilnGroupTitle(Strings.Panel.appsTitle)
                appsCard
            }
            if model.snapshot.documents.isEmpty {
                KilnCard {
                    KilnRow(title: Strings.Panel.noDocumentsTitle, subtitle: Strings.Panel.noDocumentsSub) { EmptyView() }
                }
            } else {
                KilnGroupTitle(Strings.Panel.recentDocuments)
                documentsCard
            }
            footer
            if let note = model.note {
                PreviewNote(note)
            }
        }
        .padding(12)
        .frame(width: 382)
        .task { focus = nil }
    }

    /// `prepared` is the version Sparkle has ready on the Mac, where the host's own
    /// update state stays empty.
    static func topSections(_ s: HostSnapshot, prepared: String? = nil, downloading: String? = nil) -> [PanelSection] {
        var sections: [PanelSection] = [s.hostStopped ? .hostStopped : .openDashboard]
        let refused = s.waiting.contains { $0.kind == .syncKeyRefused }
        if refused { sections.append(.keyRefused) }
        if prepared != nil {
            sections.append(.update)
        } else if s.update.ready != nil, PanelControls.showsUpdate(can: s.hostCan(HostActionType.updateStart)) {
            sections.append(s.update.finishing ? .finishing : .update)
        } else if let downloading {
            sections.append(.downloading(downloading))
        }
        if s.waiting.contains(where: { $0.earnsDot && $0.kind != .syncKeyRefused }) { sections.append(.waiting) }
        if s.sync.connected && !refused { sections.append(s.sync.offlineChanges > 0 ? .offline : .syncLine) }
        return sections
    }

    @ViewBuilder private func section(for section: PanelSection) -> some View {
        switch section {
        case .openDashboard:
            Button(Strings.Panel.openDashboard, action: actions.openDashboard)
                .buttonStyle(KilnButtonStyle(.openDashboard))
                .focused($focus, equals: .openDashboard)
                .focusEffectDisabled()
                .focusRing(focused: focus == .openDashboard, cornerRadius: 9)
                .padding(.bottom, 10)
        case .hostStopped:
            KilnCard(kind: .err) {
                KilnRow(title: Strings.Panel.hostStopped, subtitle: Strings.Panel.hostStoppedSub) {
                    Button(Strings.Panel.restart) {
                        model.send(.restartHost)
                    }
                    .buttonStyle(KilnButtonStyle(.primary))
                } trailing: {
                    EmptyView()
                }
            }
        case .keyRefused:
            KilnCard(kind: .err) {
                KilnRow(title: Strings.Panel.keyRefused) {
                    Button(Strings.Sync.reconnect) {
                        model.sheet = .connect
                        actions.openSettings(.sync)
                    }
                    .buttonStyle(KilnButtonStyle(.plain))
                }
            }
        case .update:
            let sparkle = model.updater?.prepared
            let ready = sparkle ?? model.snapshot.update.ready ?? model.snapshot.update.current
            KilnCard {
                KilnRow(title: Strings.Panel.updateReady(UpdatesPane.short(ready))) {
                    Squircle(.jade, symbol: Symbols.update)
                } trailing: {
                    Button(Strings.Panel.restart) {
                        if sparkle != nil { model.updater?.restartToUpdate() } else { model.send(.startUpdate) }
                    }
                    .buttonStyle(KilnButtonStyle(.primary))
                }
            }
        case let .downloading(version):
            KilnCard {
                KilnRow(title: Strings.Updates.downloading(UpdatesPane.short(version))) {
                    Squircle(.jade, symbol: Symbols.update)
                } trailing: {
                    ProgressView()
                        .controlSize(.small)
                }
            }
        case .finishing:
            KilnCard {
                KilnRow(title: Strings.Panel.finishing, subtitle: Strings.Panel.restartsSoon) {
                    Image(systemName: Symbols.versions)
                        .font(.system(size: 15))
                        .foregroundStyle(kiln.muted)
                        .frame(width: 24)
                } trailing: {
                    EmptyView()
                }
            }
            .task {
                try? await Task.sleep(nanoseconds: 3_000_000_000)
                if Task.isCancelled { return }
                if let ready = model.snapshot.update.ready {
                    model.say(Strings.Updates.wouldRestart(ready))
                }
                model.send(.finishUpdate)
            }
        case .waiting:
            waitingCard
        case .syncLine:
            syncLine
        case .offline:
            HStack(spacing: 6) {
                Image(systemName: Symbols.offline)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(kiln.muted)
                Text(Strings.Panel.offline(model.snapshot.sync.offlineChanges))
                    .font(.system(size: 12.5))
                    .foregroundStyle(kiln.muted)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private var waitingItems: [WaitingItem] {
        model.snapshot.waiting.filter(\.earnsDot)
    }

    private var conflictGroups: [(folder: String, count: Int)] {
        PanelControls.conflictGroups(in: model.snapshot)
    }

    private var settingsKinds: [WaitingItem.Kind] { [.folderMissing, .serviceFailed] }

    private var waitingRows: [AnyView] {
        var rows: [AnyView] = []
        for group in conflictGroups {
            rows.append(AnyView(
                KilnRow(title: Strings.Panel.conflicts(folder: group.folder, count: group.count)) {
                    Button(Strings.Panel.review, action: actions.openDashboard)
                        .buttonStyle(KilnButtonStyle(.plain))
                }
            ))
        }
        // A held removal is answered on the dashboard's Needs you page.
        for item in waitingItems where item.kind == .removalHeld {
            rows.append(AnyView(
                KilnRow(title: item.title) {
                    Button(Strings.Panel.review, action: actions.openDashboard)
                        .buttonStyle(KilnButtonStyle(.plain))
                }
            ))
        }
        for item in waitingItems where item.kind == .programRequest {
            rows.append(AnyView(
                KilnRow(title: PanelControls.waitingTitle(item,
                                                          request: model.snapshot.requests.first(where: { $0.id == item.subjectID }),
                                                          appsAvailable: model.snapshot.host.appsAvailable,
                                                          programLine: Strings.Panel.wantsProgram(document: documentName(for: item)))) {
                    if PanelControls.showsAnswer(can: model.can(HostActionType.requestAnswer)) {
                        Button(Strings.Panel.answer) { actions.answer(item) }
                            .buttonStyle(KilnButtonStyle(.plain))
                    }
                }
            ))
        }
        for item in waitingItems where settingsKinds.contains(item.kind) {
            rows.append(AnyView(
                KilnRow(title: item.title) {
                    Button(Strings.Panel.review) { actions.openSettings(item.pane) }
                        .buttonStyle(KilnButtonStyle(.plain))
                }
            ))
        }
        return rows
    }

    private var waitingCard: some View {
        let rows = waitingRows
        return KilnCard(kind: .warn) {
            ForEach(rows.indices, id: \.self) { index in
                if index > 0 { KilnRowDivider() }
                rows[index]
            }
        }
    }

    private func documentName(for item: WaitingItem) -> String {
        if let request = model.snapshot.requests.first(where: { $0.id == item.subjectID }) {
            return RequestControls.documentName(request)
        }
        if let range = item.title.range(of: Strings.Panel.wantsSuffix) {
            return String(item.title[..<range.lowerBound])
        }
        return item.title
    }

    private var syncLine: some View {
        HStack(spacing: 6) {
            StatusDot(.blue)
            Text(Strings.Panel.syncLine(model.snapshot.sync))
                .font(.system(size: 12.5))
                .foregroundStyle(kiln.muted)
        }
    }

    private var runningCard: some View {
        let runs = model.snapshot.runningNow
        return KilnCard {
            ForEach(Array(runs.enumerated()), id: \.element.id) { index, run in
                if index > 0 { KilnRowDivider() }
                KilnRow(title: run.appName,
                        subtitle: AppsControls.runningSubtitle(run)) {
                    Image(systemName: AppsControls.runningIcon(run))
                        .font(.system(size: 15))
                        .foregroundStyle(kiln.muted)
                        .frame(width: 24)
                } trailing: {
                    Button(Strings.Panel.panelStop) {
                        model.send(.stopRun(id: run.appID, run: run.id))
                    }
                    .buttonStyle(KilnButtonStyle(.plain))
                }
            }
            if runs.contains(where: { $0.kind == "agent-turn" }) {
                KilnRowDivider()
                KilnNoteRow(Strings.AgentSessions.runningTurnStopNote)
            }
        }
    }

    @State private var newAppText = ""
    @State private var newAppFolder: String?

    @ViewBuilder private var newAppCard: some View {
        KilnGroupTitle(Strings.Panel.newAppTitle)
        KilnCard {
            if let run = model.snapshot.newApp {
                KilnRow(title: run.sentence, subtitle: Strings.Panel.runningNewAppRow(duration: AppsControls.duration(since: run.started))) {
                    Image(systemName: "wand.and.stars")
                        .font(.system(size: 15))
                        .foregroundStyle(kiln.muted)
                        .frame(width: 24)
                } trailing: {
                    Button(Strings.Panel.panelStop) { model.send(.stopNewApp) }
                        .buttonStyle(KilnButtonStyle(.plain))
                }
            } else {
                HStack(spacing: 8) {
                    KilnInput(text: $newAppText, placeholder: Strings.Panel.newAppPlaceholder)
                        .onSubmit(createNewApp)
                    Button(Strings.Panel.newAppButton, action: createNewApp)
                        .buttonStyle(KilnButtonStyle(.primary))
                        .disabled(newAppText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                if let selected = NewAppControls.folderID(NewAppControls.places(model.snapshot.folders), chosen: newAppFolder) {
                    Picker("Choose a location", selection: Binding(get: { selected }, set: { newAppFolder = $0 })) {
                        ForEach(model.snapshot.folders.filter(\.served), id: \.id) { folder in
                            Text(folder.name).tag(folder.id)
                        }
                    }
                    .pickerStyle(.menu)
                    .padding(.horizontal, 12)
                    .padding(.bottom, 8)
                }
                KilnNoteRow(Strings.Panel.newAppNote)
            }
        }
        // The sentence stays until the host starts the run, so a refusal (no
        // AI engine set up) leaves it there to send again.
        .onChange(of: model.snapshot.newApp != nil) { _, started in
            if started { newAppText = "" }
        }
    }

    private func createNewApp() {
        let sentence = newAppText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !sentence.isEmpty else { return }
        model.send(.newApp(prompt: sentence, folder: NewAppControls.folderID(NewAppControls.places(model.snapshot.folders), chosen: newAppFolder)))
    }

    private var appsCard: some View {
        let apps = model.snapshot.installedApps.filter { $0.windowless != true }
        let shown = Array(apps.prefix(5))
        return KilnCard {
            ForEach(Array(shown.enumerated()), id: \.element.id) { index, app in
                if index > 0 { KilnRowDivider() }
                Button {
                    if model.snapshot.isSample {
                        model.say(Strings.Preview.wouldOpen(app.name))
                    } else {
                        model.send(.openApp(id: app.id))
                    }
                } label: {
                    KilnRow(title: app.name, subtitle: app.missing ? Strings.Apps.missingBadge : nil) {
                        Image(systemName: "app.badge")
                            .font(.system(size: 15))
                            .foregroundStyle(app.missing ? kiln.warnFg : kiln.muted)
                    } trailing: { EmptyView() }
                }
                .buttonStyle(.plain)
            }
            if apps.count > shown.count {
                KilnRowDivider()
                Button(Strings.Panel.moreApps(apps.count - shown.count)) { actions.openSettings(.apps) }
                    .buttonStyle(KilnButtonStyle(.plain))
                    .padding(.vertical, 6)
            }
            if PanelControls.showsInstallApp(in: model.snapshot) {
                if !shown.isEmpty { KilnRowDivider() }
                HStack(spacing: 8) {
                    Button(Strings.Panel.installAnApp) { model.chooseAppToInstall() }
                        .buttonStyle(KilnButtonStyle(.plain))
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
            }
        }
    }

    private var documentsCard: some View {
        let documents = Array(model.snapshot.documents.prefix(5))
        return KilnCard {
            ForEach(documents.indices, id: \.self) { index in
                if index > 0 { KilnRowDivider() }
                documentRow(documents[index])
            }
        }
    }

    private func documentRow(_ document: RecentDocument) -> some View {
        let snapshot = model.snapshot
        return KilnRow(title: document.name, subtitle: subtitle(for: document)) {
            Image(systemName: Symbols.doc)
                .font(.system(size: 15))
                .foregroundStyle(document.fileMissing ? kiln.warnFg : kiln.muted)
        } trailing: {
            Menu {
                if PanelControls.showsDocumentAction(HostActionType.documentOpen, in: snapshot) {
                    Button(Strings.Menu.rowOpen) {
                        if snapshot.isSample {
                            model.say(Strings.Preview.wouldOpen(document.name))
                        } else {
                            model.send(.openDocument(id: document.id))
                        }
                    }
                }
                if PanelControls.showsDocumentAction(HostActionType.documentVersions, in: snapshot) {
                    Button(Strings.Menu.versionHistory) {
                        if snapshot.isSample {
                            actions.openDashboard()
                        } else {
                            model.send(.openVersions(id: document.id))
                        }
                    }
                }
                if document.fileMissing, PanelControls.showsDocumentAction(HostActionType.documentRecover, in: snapshot) {
                    Button(Strings.Menu.recoverMissing) {
                        if snapshot.isSample {
                            model.say(Strings.Preview.wouldRecover(document.name))
                        } else {
                            model.recoverDocument(document)
                        }
                    }
                }
                if PanelControls.showsDocumentAction(HostActionType.documentReveal, in: snapshot) {
                    Button(Strings.Menu.showInFinder) {
                        if snapshot.isSample {
                            model.say(Strings.Preview.wouldShowInFinder(document.name))
                        } else {
                            model.send(.revealDocument(id: document.id))
                        }
                    }
                }
                if PanelControls.showsExport(isSample: snapshot.isSample, can: model.can(HostActionType.documentExport)) {
                    Button(Strings.Menu.exportZip) {
                        if snapshot.isSample {
                            model.say(Strings.Preview.wouldExport(document.name))
                        } else {
                            model.send(.exportDocument(id: document.id))
                        }
                    }
                }
                if PanelControls.showsDocumentAction(HostActionType.documentForget, in: snapshot) {
                    Divider()
                    Button(Strings.Menu.removeFromRecent) {
                        model.send(.forgetDocument(id: document.id))
                    }
                }
            } label: {
                Image(systemName: Symbols.more)
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
        }
    }

    private func subtitle(for document: RecentDocument) -> String {
        document.fileMissing
            ? Strings.Panel.fileMissing(versions: document.versionsKept)
            : Strings.Panel.documentSubtitle(place: document.place, opened: document.opened)
    }

    private var footer: some View {
        HStack(spacing: 8) {
            Button(Strings.Panel.openAFile) { model.chooseAFile() }
            .buttonStyle(KilnButtonStyle(.plain))
            .focused($focus, equals: .openFile)
            .focusEffectDisabled()
            .focusRing(focused: focus == .openFile, cornerRadius: 7)
            if PanelControls.showsNewFromTemplate(documents: model.snapshot.documents.count) {
                Button(Strings.Panel.startFromTemplate, action: actions.openDashboard)
                    .buttonStyle(KilnButtonStyle(.plain))
                    .focused($focus, equals: .template)
                    .focusEffectDisabled()
                    .focusRing(focused: focus == .template, cornerRadius: 7)
            } else if PanelControls.showsFooterSyncPause(documents: model.snapshot.documents.count,
                                                        connected: model.snapshot.sync.connected,
                                                        can: model.can(HostActionType.syncSetPaused)) {
                Button(model.snapshot.sync.paused ? Strings.Panel.resumeSyncing : Strings.Panel.pauseSyncing) {
                    model.send(.setSyncPaused(!model.snapshot.sync.paused))
                }
                .buttonStyle(KilnButtonStyle(.plain))
            }
            Spacer()
            Button(action: actions.openMenu) {
                Image(systemName: Symbols.gear)
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
                    .frame(width: 24, height: 24)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(Strings.Menu.gear)
        }
    }
}

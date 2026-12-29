import SwiftUI
import UniformTypeIdentifiers
import PreviewCore

struct AppsPane: View {
    let actions: SettingsActions
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    @State private var renaming: InstalledApp?
    @State private var newName = ""
    @State private var uninstalling: InstalledApp?
    @State private var locating: InstalledApp?
    @State private var revoking: InstalledApp?
    @State private var removingPage: PageGrant?
    @State private var removingGrant: ServiceGrant?
    @State private var sharedOffApp: InstalledApp?
    @State private var dangerAsk = false
    @State private var activityFilter: Set<String> = []

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(Strings.Settings.title(.apps))
                .font(.system(size: 18, weight: .bold))
                .foregroundStyle(kiln.ink)
                .padding(.bottom, 12)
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
                .padding(.bottom, 12)
            }
            WaitingRequestsGroup(pane: .apps, actions: actions)
            KilnCard {
                KilnRow(title: Strings.Apps.showInstall, subtitle: Strings.Apps.showInstallSub) {
                    Toggle(isOn: Binding(
                        get: { model.snapshot.preferences.htmlFileApps },
                        set: { model.send(.setHTMLFileApps($0)) }
                    )) {
                        Text(Strings.Apps.showInstall)
                    }
                    .toggleStyle(KilnSwitchStyle())
                }
                if model.snapshot.preferences.htmlFileApps {
                    KilnRowDivider()
                    KilnRow(title: Strings.Apps.aiRead, subtitle: Strings.Apps.aiReadSub) {
                        Toggle(isOn: Binding(
                            get: { model.snapshot.preferences.aiReadApps },
                            set: { model.send(.setAIReadApps($0)) }
                        )) {
                            Text(Strings.Apps.aiRead)
                        }
                        .toggleStyle(KilnSwitchStyle())
                    }
                }
                KilnRowDivider()
                KilnRow(title: Strings.Apps.dangerTitle, subtitle: Strings.Apps.dangerSub) {
                    Toggle(isOn: Binding(
                        get: { model.snapshot.preferences.dangerApps },
                        set: { on in
                            if AppsControls.dangerQuestion(on: on) != nil {
                                dangerAsk = true
                            } else {
                                model.send(.setDangerApps(false))
                            }
                        }
                    )) {
                        Text(Strings.Apps.dangerTitle)
                    }
                    .toggleStyle(KilnSwitchStyle())
                }
            }
            if model.snapshot.preferences.dangerApps {
                KilnCard(kind: .warn) {
                    KilnNoteRow(Strings.Apps.dangerOnNotice)
                }
                .padding(.top, 10)
            }
            ForEach(AppsControls.stopNoticeRuns(model.snapshot)) { run in
                KilnCard(kind: .warn) {
                    KilnRow(title: AppsControls.stopNoticeText(run)) {
                        Image(systemName: Symbols.warning)
                            .font(.system(size: 14))
                            .foregroundStyle(kiln.warnFg)
                    } trailing: {
                        Button(Strings.Apps.stop) { model.send(.stopRun(id: run.appID, run: run.id)) }
                            .buttonStyle(KilnButtonStyle(.plain))
                    }
                }
                .padding(.top, 10)
            }
            if !model.snapshot.runningNow.isEmpty {
                KilnGroupTitle(Strings.Apps.runningNowTitle)
                KilnCard {
                    ForEach(Array(model.snapshot.runningNow.enumerated()), id: \.element.id) { index, run in
                        if index > 0 { KilnRowDivider() }
                        KilnRow(title: AppsControls.runName(run), subtitle: AppsControls.runningSubtitle(run)) {
                            Image(systemName: AppsControls.runningIcon(run))
                                .font(.system(size: 14))
                                .foregroundStyle(kiln.muted)
                        } trailing: {
                            Button(Strings.Apps.stop) { model.send(.stopRun(id: run.appID, run: run.id)) }
                                .buttonStyle(KilnButtonStyle(.plain))
                        }
                    }
                    if model.snapshot.runningNow.contains(where: { $0.kind == "agent-turn" }) {
                        KilnRowDivider()
                        KilnNoteRow(Strings.AgentSessions.runningTurnStopNote)
                    }
                }
            }
            let windowedApps = model.snapshot.installedApps.filter { $0.windowless != true }
            let services = model.snapshot.installedApps.filter { $0.windowless == true }
            KilnGroupTitle(Strings.Apps.installedTitle)
            KilnCard {
                if windowedApps.isEmpty {
                    KilnNoteRow(Strings.Apps.empty)
                }
                ForEach(Array(windowedApps.enumerated()), id: \.element.id) { index, app in
                    if index > 0 { KilnRowDivider() }
                    row(app)
                }
            }
            KilnGroupTitle(Strings.Apps.servicesTitle)
            KilnCard {
                if services.isEmpty {
                    KilnNoteRow(Strings.Apps.servicesEmpty)
                }
                ForEach(Array(services.enumerated()), id: \.element.id) { index, app in
                    if index > 0 { KilnRowDivider() }
                    serviceRow(app)
                }
            }
            if !model.snapshot.serviceGrants.isEmpty {
                KilnGroupTitle(Strings.Apps.serviceGrantsTitle)
                KilnCard {
                    ForEach(Array(model.snapshot.serviceGrants.enumerated()), id: \.element.id) { index, grant in
                        if index > 0 { KilnRowDivider() }
                        KilnRow(title: "\(RequestControls.cleanText(grant.callerLabel)) → \(RequestControls.cleanText(grant.serviceName))", subtitle: AppsControls.serviceCallerSubtitle(grant)) {
                            if AppsControls.canRemoveServiceGrant(model.snapshot) {
                                Button(Strings.Apps.removeKept) { removingGrant = grant }
                                    .buttonStyle(KilnButtonStyle(.plain))
                            }
                        }
                    }
                }
            }
            if !model.snapshot.pageGrants.isEmpty {
                KilnGroupTitle(Strings.Apps.pagesTitle)
                KilnCard {
                    ForEach(Array(model.snapshot.pageGrants.enumerated()), id: \.element.id) { index, page in
                        if index > 0 { KilnRowDivider() }
                        KilnRow(title: page.name, subtitle: AppsControls.pageSubtitle(page)) {
                            if AppsControls.canRevokePage(model.snapshot) {
                                Button(Strings.Apps.pageRemove) { removingPage = page }
                                    .buttonStyle(KilnButtonStyle(.plain))
                            }
                        }
                    }
                }
            }
        }
        .alert(Strings.Apps.renameTitle(renaming.map(AppsControls.appName) ?? String()), isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
            TextField(Strings.Apps.renameField, text: $newName)
            Button(Strings.Apps.renameConfirm) {
                if let app = renaming { model.send(.renameApp(id: app.id, name: newName)) }
                renaming = nil
            }
            Button(Strings.Apps.renameCancel, role: .cancel) { renaming = nil }
        } message: {
            Text(Strings.Apps.renameNote)
        }
        .alert(uninstallTitle, isPresented: Binding(get: { uninstalling != nil }, set: { if !$0 { uninstalling = nil } })) {
            Button(Strings.Apps.uninstallConfirm, role: .destructive) {
                if let app = uninstalling { model.send(.uninstallApp(id: app.id)) }
                uninstalling = nil
            }
            Button(Strings.Apps.uninstallCancel, role: .cancel) { uninstalling = nil }
        } message: {
            Text(uninstalling?.windowless == true ? Strings.Apps.serviceUninstallBody : Strings.Apps.uninstallLead)
        }
        .alert(Strings.Apps.serviceGrantRemoveTitle(caller: RequestControls.cleanText(removingGrant?.callerLabel ?? String()),
                                                    service: RequestControls.cleanText(removingGrant?.serviceName ?? String())),
               isPresented: Binding(get: { removingGrant != nil }, set: { if !$0 { removingGrant = nil } })) {
            Button(Strings.Apps.pageRemoveConfirm, role: .destructive) {
                if let grant = removingGrant { model.send(.removeServiceGrant(id: grant.id)) }
                removingGrant = nil
            }
            Button(Strings.Apps.pageRemoveCancel, role: .cancel) { removingGrant = nil }
        } message: {
            Text(Strings.Apps.serviceGrantRemoveBody)
        }
        .alert(Strings.Apps.revokeAllTitle(revoking.map(AppsControls.appName) ?? String()), isPresented: Binding(get: { revoking != nil }, set: { if !$0 { revoking = nil } })) {
            Button(Strings.Apps.revokeAllConfirm, role: .destructive) {
                if let app = revoking { model.send(.revokeAll(id: app.id)) }
                revoking = nil
            }
            Button(Strings.Apps.revokeAllCancel, role: .cancel) { revoking = nil }
        } message: {
            Text(Strings.Apps.revokeAllBody)
        }
        .alert(sharedOffAppQuestion?.title ?? String(), isPresented: Binding(get: { sharedOffApp != nil }, set: { if !$0 { sharedOffApp = nil } })) {
            Button(Strings.FolderPage.cancel, role: .cancel) { sharedOffApp = nil }
            Button(sharedOffAppQuestion?.confirm ?? String()) {
                if let app = sharedOffApp { model.send(.setAppShared(id: app.id, on: false)) }
                sharedOffApp = nil
            }
        } message: {
            Text(sharedOffAppQuestion?.message ?? String())
        }
        .alert(dangerQuestion?.title ?? String(), isPresented: $dangerAsk) {
            Button(Strings.FolderPage.cancel, role: .cancel) { dangerAsk = false }
            Button(dangerQuestion?.confirm ?? String(), role: .destructive) {
                model.send(.setDangerApps(true))
                dangerAsk = false
            }
        } message: {
            Text(dangerQuestion?.message ?? String())
        }
        .alert(Strings.Apps.pageRemoveTitle(removingPage?.name ?? String()), isPresented: Binding(get: { removingPage != nil }, set: { if !$0 { removingPage = nil } })) {
            Button(Strings.Apps.pageRemoveConfirm, role: .destructive) {
                if let page = removingPage { model.send(.revokePage(id: page.id)) }
                removingPage = nil
            }
            Button(Strings.Apps.pageRemoveCancel, role: .cancel) { removingPage = nil }
        } message: {
            Text(AppsControls.pageRemoveBody(removingPage))
        }
        .fileImporter(isPresented: Binding(get: { locating != nil }, set: { if !$0 { locating = nil } }),
                      allowedContentTypes: AppsControls.htmlTypes) { result in
            if let app = locating, case .success(let url) = result {
                model.send(.locateApp(id: app.id, path: url.path))
            }
            locating = nil
        }
    }

    private func row(_ app: InstalledApp) -> some View {
        HStack(spacing: 0) {
            mainRow(app)
            Button { model.route = .app(app.id) } label: {
                Image(systemName: Symbols.chevronRight)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(kiln.muted)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(Text(AppsControls.appName(app)))
            .padding(.trailing, 12)
        }
    }

    @ViewBuilder private func codeStateSection(_ app: InstalledApp) -> some View {
        if let info = AppsControls.codeStateRow(app) {
            KilnRow(title: info.title, subtitle: info.subtitle) {
                Image(systemName: info.isPending ? Symbols.warning : Symbols.check)
                    .font(.system(size: 13))
                    .foregroundStyle(info.isPending ? kiln.warnFg : kiln.muted)
            } trailing: {
                if info.isPending {
                    KilnPill(.warn, text: info.status)
                } else {
                    Text(info.status)
                        .font(.system(size: 13))
                        .foregroundStyle(kiln.muted)
                }
            }
        }
    }

    @ViewBuilder private func clipboardReadsSection(_ app: InstalledApp) -> some View {
        if let reads = AppsControls.clipboardReadsRow(app) {
            KilnRow(title: reads.title) {
                Image(systemName: Symbols.copy)
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
            } trailing: {
                Text(reads.value)
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
            }
        }
    }

    @ViewBuilder private func keptSection(_ app: InstalledApp) -> some View {
        if !app.kept.isEmpty {
            subHeader(Strings.Apps.keptTitle)
            ForEach(app.kept) { kept in
                KilnRow(title: RequestControls.cleanText(kept.name), subtitle: RequestControls.cleanText((kept.path as NSString).abbreviatingWithTildeInPath)) {
                    Image(systemName: kept.kind == "file" ? Symbols.doc : Symbols.folder)
                        .font(.system(size: 13))
                        .foregroundStyle(kiln.muted)
                } trailing: {
                    Button(Strings.Apps.removeKept) { model.send(.removeFolder(id: app.id, root: kept.root)) }
                        .buttonStyle(KilnButtonStyle(.plain))
                }
            }
        }
        if app.kept.isEmpty {
            subHeader(Strings.Apps.keptTitle)
            KilnNoteRow(Strings.Apps.keptEmpty)
        }
    }

    private func askAISection(_ app: InstalledApp) -> some View {
        KilnRow(title: Strings.Apps.askAITitle, subtitle: AppsControls.askAISub(app)) {
            Toggle(isOn: Binding(
                get: { !app.never.contains("ai") },
                set: { model.send(.setAskAI(id: app.id, on: $0)) }
            )) {
                Text(Strings.Apps.askAITitle)
            }
            .toggleStyle(KilnSwitchStyle())
        }
    }

    private var dangerQuestion: SharedOffQuestion? { AppsControls.dangerQuestion(on: true) }

    private var sharedOffAppQuestion: SharedOffQuestion? {
        sharedOffApp.flatMap { AppsControls.sharedOffQuestion($0, on: false) }
    }

    @ViewBuilder private func sharedSection(_ app: InstalledApp) -> some View {
        if let shared = app.shared,
           let toggle = FolderControls.shared(shared, pending: model.pendingAppShared(app.id),
                                              hostCan: model.isSample || model.can(HostActionType.appSetShared)) {
            SharedSwitchRow(shared: shared, toggle: toggle, subtitle: Strings.FolderPage.sharedAppSub) { on in
                if AppsControls.sharedOffQuestion(app, on: on) != nil {
                    sharedOffApp = app
                } else {
                    model.send(.setAppShared(id: app.id, on: on))
                }
            }
        }
    }

    /// One line while the app follows its HTML file, with the way to end it.
    @ViewBuilder private func followSection(_ app: InstalledApp) -> some View {
        if app.follows == true {
            KilnRow(title: Strings.Apps.followsRow) {
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
            } trailing: {
                Button(Strings.Apps.askAgainOnCodeChanges) { model.send(.unfollow(id: app.id)) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
    }

    @ViewBuilder private func claimSection(_ app: InstalledApp) -> some View {
        if AppsControls.showsClaim(app, in: model.snapshot) {
            KilnRow(title: Strings.Apps.claimTitle, subtitle: Strings.Apps.claimSub) {
                Image(systemName: Symbols.person)
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
            } trailing: {
                Button(Strings.Apps.claimButton) { model.send(.claimFile(id: app.id)) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
    }

    /// Full access the app holds: one line, and the way to take it back.
    @ViewBuilder private func fullAccessSection(_ app: InstalledApp) -> some View {
        if let fullAccess = app.fullAccess, !fullAccess.isEmpty {
            KilnRow(title: Strings.Apps.fullAccessAllowedRow(typed: app.fullAccessTyped == true)) {
                Image(systemName: "lock.open")
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
            } trailing: {
                Button(Strings.Apps.revoke) { model.send(.revokePower(id: app.id, key: "full-access")) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
    }

    /// The smaller powers the app may use, each with Revoke. Shortcuts share
    /// one row, because Revoke takes back every shortcut at once.
    @ViewBuilder private func allowedSection(_ app: InstalledApp) -> some View {
        let allowed = AppsControls.allowedRows(app)
        ForEach(allowed.filter { $0.power != "shortcuts" }, id: \.power) { item in
            KilnRow(title: Strings.Apps.smallPowerAllowedRow(item.power)) {
                Button(Strings.Apps.revoke) { model.send(.revokePower(id: app.id, key: item.power)) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
        let combos = allowed.filter { $0.power == "shortcuts" }.compactMap(\.scope)
        if !combos.isEmpty {
            KilnRow(title: Strings.Apps.shortcutAllowedRow(combos.joined(separator: ", "))) {
                Button(Strings.Apps.revoke) { model.send(.revokePower(id: app.id, key: "shortcuts")) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
    }

    @ViewBuilder private func neverSection(_ app: InstalledApp) -> some View {
        ForEach(app.never.filter { $0 != "ai" }, id: \.self) { power in
            KilnRow(title: Strings.Apps.neverLine(power)) {
                Button(Strings.Apps.allowAsking) { model.send(.allowAsking(id: app.id, power: power)) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
        KilnRow(title: Strings.Apps.revokeAll) {
            Button(Strings.Apps.revokeAll) { revoking = app }
                .buttonStyle(KilnButtonStyle(.plain))
        }
    }

    @ViewBuilder private func activitySection(_ app: InstalledApp) -> some View {
        subHeader(Strings.Apps.activityTitle) {
            HStack(spacing: 10) {
                filterToggle(Strings.Apps.filterCommands, key: "commands")
                filterToggle(Strings.Apps.filterFiles, key: "files")
                filterToggle(Strings.Apps.filterAskAI, key: "askAI")
                Button(Strings.Apps.clearActivity) { model.send(.clearActivity(id: app.id)) }
                    .buttonStyle(KilnButtonStyle(.plain))
            }
        }
        let shown = app.activity.prefix(20).filter { AppsControls.activityMatches($0, filter: activityFilter) }
        if shown.isEmpty {
            KilnNoteRow(Strings.Apps.activityEmpty)
        }
        ForEach(Array(shown.enumerated()), id: \.offset) { _, record in
            KilnNoteRow(AppsControls.activity(record, app: app))
        }
    }

    private func filterToggle(_ title: String, key: String) -> some View {
        Toggle(title, isOn: Binding(
            get: { activityFilter.contains(key) },
            set: { on in
                if on { activityFilter.insert(key) } else { activityFilter.remove(key) }
            }
        ))
        .toggleStyle(.checkbox)
        .font(.system(size: 11.5))
    }

    private func subHeader<C: View>(_ title: String, @ViewBuilder trailing: () -> C = { EmptyView() }) -> some View {
        HStack(spacing: 0) {
            Text(title)
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(kiln.muted)
            Spacer()
            trailing()
        }
        .padding(.horizontal, 14)
        .padding(.top, 10)
        .padding(.bottom, 4)
    }

    private var uninstallTitle: String {
        guard let app = uninstalling else { return String() }
        let name = AppsControls.appName(app)
        return app.windowless == true ? Strings.Apps.serviceUninstallTitle(name) : Strings.Apps.uninstallTitle(name)
    }

    private func serviceSubtitle(_ app: InstalledApp) -> String {
        var parts: [String] = []
        let name = RequestControls.cleanText(app.serviceName ?? String())
        if !name.isEmpty { parts.append(name) }
        let path = RequestControls.cleanText((app.path as NSString).abbreviatingWithTildeInPath)
        if !path.isEmpty { parts.append(path) }
        let error = RequestControls.cleanText(app.serviceError ?? String())
        if !error.isEmpty { parts.append(error) }
        return parts.joined(separator: " · ")
    }

    private func serviceRow(_ app: InstalledApp) -> some View {
        let displayName = AppsControls.appName(app)
        let status = app.serviceStatus ?? String()
        let running = status == "running" || status == "starting" || status == "restarting"
        return VStack(alignment: .leading, spacing: 0) {
            KilnRow(title: displayName, subtitle: serviceSubtitle(app)) {
                Image(systemName: "gearshape.2")
                    .font(.system(size: 14))
                    .foregroundStyle(app.missing ? kiln.warnFg : kiln.muted)
            } trailing: {
                HStack(spacing: 8) {
                    KilnPill(status == "failed" ? .err : (running ? .trusted : .served), text: AppsControls.serviceStatusLabel(status))
                    Menu {
                        if running {
                            Button(Strings.Apps.serviceStopButton) { send(.stopService(id: app.id), name: displayName) }
                        }
                        Button(Strings.Apps.serviceRestartButton) { send(.restartHeadlessService(id: app.id), name: displayName) }
                        Divider()
                        Button(Strings.Apps.serviceOpenFile) { send(.openApp(id: app.id), name: displayName) }
                        if app.missing {
                            Button(Strings.Apps.locate) { locating = app }
                        } else {
                            Button(Strings.Apps.showHTMLFile) { send(.revealAppFile(id: app.id), sample: Strings.Preview.wouldShowInFinder(displayName)) }
                        }
                        Divider()
                        Button(Strings.Apps.rename) { newName = app.name; renaming = app }
                        Button(Strings.Apps.uninstall) { uninstalling = app }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                    }
                    .menuStyle(.borderlessButton)
                    .fixedSize()
                    .accessibilityLabel(Text(displayName))
                }
            }
            codeStateSection(app)
            clipboardReadsSection(app)
            followSection(app)
            if !app.kept.isEmpty { keptSection(app) }
            askAISection(app)
            sharedSection(app)
            fullAccessSection(app)
            allowedSection(app)
            neverSection(app)
            serviceCallersSection(app)
            activitySection(app)
        }
    }

    @ViewBuilder private func serviceCallersSection(_ app: InstalledApp) -> some View {
        let grants = model.snapshot.serviceGrants.filter { $0.serviceID == app.id }
        subHeader(Strings.Apps.serviceCallersTitle)
        if grants.isEmpty {
            KilnNoteRow(Strings.Apps.serviceCallersEmpty)
        }
        ForEach(grants) { grant in
            KilnRow(title: RequestControls.cleanText(grant.callerLabel), subtitle: AppsControls.serviceCallerSubtitle(grant)) {
                if AppsControls.canRemoveServiceGrant(model.snapshot) {
                    Button(Strings.Apps.removeKept) { removingGrant = grant }
                        .buttonStyle(KilnButtonStyle(.plain))
                }
            }
        }
    }

    private func mainRow(_ app: InstalledApp) -> some View {
        let displayName = AppsControls.appName(app)
        return KilnRow(title: displayName, subtitle: AppsControls.subtitle(app)) {
            Image(systemName: "app.badge")
                .font(.system(size: 14))
                .foregroundStyle(app.missing ? kiln.warnFg : kiln.muted)
        } trailing: {
            HStack(spacing: 8) {
                if app.missing {
                    Text(Strings.Apps.missingBadge)
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(kiln.warnFg)
                }
                Menu {
                    Button(Strings.Apps.open) { send(.openApp(id: app.id), name: displayName) }
                    if app.missing {
                        Button(Strings.Apps.locate) { locating = app }
                    } else {
                        Button(Strings.Apps.showHTMLFile) { send(.revealAppFile(id: app.id), sample: Strings.Preview.wouldShowInFinder(displayName)) }
                    }
                    Button(Strings.Apps.showInFinder) { send(.revealApp(id: app.id), sample: Strings.Preview.wouldShowInFinder(displayName)) }
                    Divider()
                    Button(Strings.Apps.rename) { newName = app.name; renaming = app }
                    Button(Strings.Apps.uninstall) { uninstalling = app }
                } label: {
                    Image(systemName: "ellipsis.circle")
                }
                .menuStyle(.borderlessButton)
                .fixedSize()
                .accessibilityLabel(Text(displayName))
            }
        }
    }

    private func send(_ action: HostAction, name: String) {
        send(action, sample: Strings.Preview.wouldOpen(name))
    }

    private func send(_ action: HostAction, sample: String) {
        if model.snapshot.isSample {
            model.say(sample)
        } else {
            model.send(action)
        }
    }
}

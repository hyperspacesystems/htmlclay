import SwiftUI
import PreviewCore

/// One installed app's page: its permissions, code state and activity, with its own activity filter.
struct AppPage: View {
    let appID: String
    let actions: SettingsActions
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    @State private var revoking: InstalledApp?
    @State private var sharedOffApp: InstalledApp?
    @State private var activityFilter: Set<String> = []

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if let app = model.snapshot.installedApps.first(where: { $0.id == appID }) {
                HStack(spacing: 10) {
                    KilnBackButton { model.route = .pane(.apps) }
                    Text(AppsControls.appName(app))
                        .font(.system(size: 18, weight: .bold))
                        .foregroundStyle(kiln.ink)
                    Spacer(minLength: 0)
                }
                .padding(.bottom, 12)
                KilnCard {
                    VStack(alignment: .leading, spacing: 0) {
                        codeStateSection(app)
                        clipboardReadsSection(app)
                        followSection(app)
                        claimSection(app)
                        keptSection(app)
                        askAISection(app)
                        sharedSection(app)
                        fullAccessSection(app)
                        commandsSection(app)
                        allowedSection(app)
                        neverSection(app)
                        activitySection(app)
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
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

    /// The answers about one exact command, each with Remove. A command that is
    /// running stops when its answer goes.
    @ViewBuilder private func commandsSection(_ app: InstalledApp) -> some View {
        ForEach(app.commands ?? []) { answer in
            let row = AppsControls.commandRow(answer)
            KilnRow(title: row.title, subtitle: row.subtitle) {
                Image(systemName: "terminal")
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.muted)
            } trailing: {
                Button(Strings.Apps.removeKept) { model.send(.removeCommand(id: app.id, key: answer.id)) }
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
        KilnRow(title: Strings.Apps.revokeAllRow) {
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

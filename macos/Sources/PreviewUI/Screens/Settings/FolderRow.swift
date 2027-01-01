import AppKit
import SwiftUI
import PreviewCore

struct FolderRow: View {
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    @Environment(\.openURL) private var openURL
    @State private var expanded = false
    @State private var hoveringAddress = false
    @State private var alert: FolderAlert?
    private let folder: Folder
    private let parent: Folder?
    private let waiting: Int
    private let actions: SettingsActions

    init(folder: Folder, parent: Folder? = nil, waiting: Int = 0, actions: SettingsActions = SettingsActions()) {
        self.folder = folder
        self.parent = parent
        self.waiting = waiting
        self.actions = actions
    }

    var body: some View {
        if folder.onThisMac {
            VStack(alignment: .leading, spacing: 0) {
                HStack(alignment: .top, spacing: 11) {
                    leading
                    VStack(alignment: .leading, spacing: 0) {
                        HStack(spacing: 6) {
                            Text(folder.name)
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(kiln.ink)
                            Button {
                                copyFullPath()
                            } label: {
                                CopyPathIcon()
                                    .fill(kiln.muted, style: FillStyle(eoFill: true))
                                    .frame(width: 14, height: 14)
                                    .padding(2)
                                    .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .help(Strings.Folders.copyPathHelp(folder.path))
                            .accessibilityLabel(Text(Strings.Folders.copyPathLabel(folder.name)))
                        }
                        subtitleView
                        Button {
                            expanded.toggle()
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: expanded ? Symbols.chevronDown : Symbols.chevronRight)
                                    .font(.system(size: 10, weight: .semibold))
                                Text(Strings.Folders.more)
                            }
                        }
                        .buttonStyle(KilnButtonStyle(.plain))
                        .padding(.top, 10)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    HStack(alignment: .top, spacing: 8) {
                        badge
                        VStack(alignment: .trailing, spacing: 6) {
                            Button {
                                openFolder()
                            } label: {
                                Text(Strings.Folders.openInDashboard)
                                    .frame(maxWidth: .infinity)
                            }
                            .buttonStyle(KilnButtonStyle(.plain))
                            if model.isSample || model.can(HostActionType.reveal) {
                                Button {
                                    revealFolder()
                                } label: {
                                    Text(Strings.Folders.openInFinder)
                                        .frame(maxWidth: .infinity)
                                }
                                .buttonStyle(KilnButtonStyle(.plain))
                            }
                        }
                        .fixedSize(horizontal: true, vertical: false)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
                if expanded {
                    inlineDetails
                }
            }
            .onReceive(NotificationCenter.default.publisher(for: NSWindow.willCloseNotification)) { _ in
                clearHoverCursor()
            }
            .onReceive(NotificationCenter.default.publisher(for: NSWindow.didResignKeyNotification)) { _ in
                clearHoverCursor()
            }
            .folderConfirmations(folder: folder, alert: $alert)
        } else {
            KilnRow(title: folder.name, subtitle: folder.status) {
                Squircle(.slate, symbol: Symbols.folder)
            } trailing: {
                if folder.cannotSetUp {
                    Text(Strings.Sync.viewOnly)
                        .font(.system(size: 13))
                        .foregroundStyle(kiln.muted)
                } else {
                    Button(Strings.Folders.setUp) {
                        model.sheet = ConnectSheetModel.setUpSheet(for: folder)
                    }
                    .buttonStyle(KilnButtonStyle(.plain))
                }
            }
        }
    }

    private var inlineDetails: some View {
        VStack(alignment: .leading, spacing: 0) {
            KilnRowDivider()
            if folder.missingOnDisk {
                missingRow
                KilnRowDivider()
            } else if folder.becameViewer {
                viewerRow
                KilnRowDivider()
            }
            if folder.served {
                syncRow
                KilnRowDivider()
            }
            sharedRow
            let children = model.snapshot.children(of: folder.id)
            if !children.isEmpty {
                childrenSection(children)
                KilnRowDivider()
            }
            removeRow
        }
        .background(kiln.card2)
    }

    private var missingRow: some View {
        KilnRow(title: Strings.FolderPage.missingTitle(folder.path), subtitle: model.snapshot.sync.text(Strings.FolderPage.missingSub)) {
            StatusDot(.red)
        } trailing: {
            if model.isSample {
                Button(Strings.Programs.findIt) {
                    model.say(Strings.Programs.wouldFind(folder.name))
                }
                .buttonStyle(KilnButtonStyle(.plain))
            } else if FolderControls.canRelink(model.snapshot) {
                Button(Strings.Programs.findIt) {
                    FolderFlow.findIt(folder, model: model)
                }
                .buttonStyle(KilnButtonStyle(.plain))
            }
        }
    }

    private var viewerRow: some View {
        KilnRow(title: Strings.FolderPage.askOwner, subtitle: Strings.FolderPage.viewerSub(folder.name)) {
            StatusDot(.amber)
        } trailing: {
            EmptyView()
        }
    }

    private var removeRow: some View {
        let removable = FolderControls.trusted(folder: folder)
        return HStack(spacing: 10) {
            Button(Strings.Folders.removeFolder) {
                alert = FolderAlert(kind: folder.synced ? .stopTrustingSync : .stopTrusting)
            }
            .buttonStyle(KilnButtonStyle(.danger))
            .disabled(!removable.enabled)
            if let note = removable.note {
                Text(note)
                    .font(.system(size: 12))
                    .foregroundStyle(kiln.muted)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
    }

    @ViewBuilder private var sharedRow: some View {
        if let shared = folder.shared,
           let toggle = FolderControls.shared(shared, pending: model.pendingShared(folder.id),
                                              hostCan: model.isSample || model.can(HostActionType.setShared)) {
            SharedSwitchRow(shared: shared, toggle: toggle, subtitle: Strings.FolderPage.sharedSub) { on in
                if FolderControls.questionBeforeShared(on: on, folderPath: folder.path, service: shared.service) != nil {
                    alert = FolderAlert(kind: .sharedOff)
                } else {
                    model.send(.setShared(folderID: folder.id, on: on))
                }
            }
            KilnRowDivider()
        }
    }

    @ViewBuilder private var syncRow: some View {
        switch folder.origin {
        case .local:
            KilnRow(title: model.snapshot.sync.text(Strings.FolderPage.sync), subtitle: Strings.FolderPage.onlyOnThisMacSub) {
                Button(Strings.Folders.connectHyperclay) {
                    model.route = .pane(.sync)
                }
                .buttonStyle(KilnButtonStyle(.plain))
            }
        case .account, .team:
            let synced = FolderControls.synced(folder: folder,
                                               pending: model.pendingSynced(folder.id),
                                               hostCan: model.can(HostActionType.setSynced))
            let sub = synced.note ?? (folder.synced ? FolderPage.syncStatus(folder, snapshot: model.snapshot).line : Strings.FolderPage.syncSub)
            KilnRow(title: model.snapshot.sync.text(Strings.FolderPage.sync), subtitle: sub) {
                HStack(spacing: 8) {
                    if folder.synced {
                        Button(Strings.FolderPage.folderHistory) {
                            model.route = .folderHistory(folder.id)
                        }
                        .buttonStyle(KilnButtonStyle(.plain))
                    }
                    Toggle(isOn: Binding(
                        get: { synced.value },
                        set: { on in
                            if on {
                                model.send(.setSynced(folderID: folder.id, on: true))
                            } else {
                                alert = FolderAlert(kind: .disconnect)
                            }
                        }
                    )) {
                        Text(model.snapshot.sync.text(Strings.FolderPage.sync))
                    }
                    .toggleStyle(KilnSwitchStyle())
                    .disabled(!synced.enabled)
                }
            }
        }
    }

    private func childrenSection(_ children: [Folder]) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(children.enumerated()), id: \.element.id) { index, child in
                if index > 0 {
                    KilnRowDivider()
                }
                KilnRow(title: child.name, subtitle: Strings.FolderPage.pathLine(path: child.path, documents: child.documentCount)) {
                    HStack(spacing: 4) {
                        Text(Strings.Folders.elbow)
                            .font(.system(size: 13))
                            .foregroundStyle(kiln.faint)
                        Squircle(.sky, symbol: Symbols.folder)
                    }
                } trailing: {
                    if FolderControls.showsMerge(child: child, hostCan: model.can(HostActionType.merge)) {
                        Button(Strings.FolderPage.mergeButton(parent: folder.name)) {
                            MergeFlow.open(childID: child.id, model: model)
                        }
                        .buttonStyle(KilnButtonStyle(.plain))
                    }
                }
            }
        }
    }

    private func openFolder() {
        if model.isSample {
            actions.openDashboard()
        } else if folder.served {
            model.send(.openDashboard(route: Strings.Folders.rootRoute(folder.id)))
        } else {
            model.send(.openDashboard(route: Strings.Folders.trustedRoute(folder.id)))
        }
    }

    private func revealFolder() {
        if model.isSample {
            model.say(Strings.Preview.wouldShowInFinder(folder.path))
        } else {
            model.send(.revealFolder(id: folder.id))
        }
    }

    private func copyAddress() {
        if model.isSample {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(folder.address, forType: .string)
        } else {
            model.send(.copyAddress(folderID: folder.id))
        }
        model.say(Strings.Folders.copied(folder.address))
    }

    private func copyFullPath() {
        let target = folder.fullPath.isEmpty ? folder.path : folder.fullPath
        guard !target.isEmpty else { return }
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(target, forType: .string)
        model.say(Strings.Folders.copiedPath(folder.path.isEmpty ? target : folder.path))
    }

    private var addressURL: URL? {
        Strings.Folders.addressURL(url: folder.url, address: folder.address)
    }

    private func clearHoverCursor() {
        if hoveringAddress {
            NSCursor.pop()
            hoveringAddress = false
        }
    }

    @ViewBuilder private var subtitleView: some View {
        if let parent {
            Text(Strings.Folders.insideParent(parent.name))
                .font(.system(size: 13))
                .foregroundStyle(kiln.muted)
                .padding(.top, 4)
        }
        if folder.served && !folder.address.isEmpty {
            if let url = addressURL {
                Link(destination: url) {
                    Text(folder.address)
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(kiln.link)
                        .underline(hoveringAddress)
                }
                .buttonStyle(.plain)
                .onHover { inside in
                    guard inside != hoveringAddress else { return }
                    hoveringAddress = inside
                    if inside {
                        NSCursor.pointingHand.push()
                    } else {
                        NSCursor.pop()
                    }
                }
                .onDisappear {
                    clearHoverCursor()
                }
                .contextMenu {
                    Button(Strings.Folders.openLink) {
                        openURL(url)
                    }
                    Button(Strings.Folders.copyAddress) {
                        copyAddress()
                    }
                }
                .padding(.top, 5)
            } else {
                Text(folder.address)
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(kiln.link)
                    .padding(.top, 5)
            }
        } else if folder.origin != .local && !folder.status.isEmpty {
            Text(folder.status)
                .font(.system(size: 13))
                .foregroundStyle(kiln.muted)
                .padding(.top, 4)
        }
    }

    private var leading: some View {
        HStack(spacing: 4) {
            if parent != nil {
                Text(Strings.Folders.elbow)
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.faint)
            }
            Squircle(squircleColor, symbol: Symbols.folder)
                .overlay(alignment: .bottomTrailing) {
                    if folder.synced { syncBadge }
                }
        }
    }

    // David (2026-11-30): a synced folder shows the sync icon on a blue circle at the
    // bottom right of its folder icon, in place of the Trusted, Served and Synced tags.
    private var syncBadge: some View {
        Image(systemName: Symbols.sync)
            .font(.system(size: 6.5, weight: .bold))
            .foregroundStyle(KilnFixed.squircleInk)
            .frame(width: 13, height: 13)
            .background(Circle().fill(KilnFixed.squircleSky[0]))
            .overlay(Circle().stroke(kiln.card2, lineWidth: 1.5))
            .offset(x: 4, y: 4)
            .accessibilityLabel(Text(Strings.Levels.synced))
    }

    @ViewBuilder private var badge: some View {
        if waiting > 0 {
            KilnBadge(waiting)
        }
    }

    private var squircleColor: SquircleColor {
        switch folder.origin {
        case .local: return folder.served ? .teal : .sky
        case .account: return .cobalt
        case .team: return .plum
        }
    }
}

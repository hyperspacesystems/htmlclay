import SwiftUI
import UniformTypeIdentifiers
import PreviewCore

struct AppsPane: View {
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    @State private var renaming: InstalledApp?
    @State private var newName = ""
    @State private var uninstalling: InstalledApp?
    @State private var locating: InstalledApp?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(Strings.Settings.title(.apps))
                .font(.system(size: 18, weight: .bold))
                .foregroundStyle(kiln.ink)
                .padding(.bottom, 12)
            KilnCard {
                KilnRow(title: Strings.Apps.showInstall, subtitle: Strings.Apps.showInstallSub) {
                    Toggle(isOn: Binding(
                        get: { model.snapshot.preferences.documentApps },
                        set: { model.send(.setDocumentApps($0)) }
                    )) {
                        Text(Strings.Apps.showInstall)
                    }
                    .toggleStyle(KilnSwitchStyle())
                }
            }
            KilnGroupTitle(Strings.Apps.installedTitle)
            KilnCard {
                if model.snapshot.installedApps.isEmpty {
                    KilnNoteRow(Strings.Apps.empty)
                }
                ForEach(Array(model.snapshot.installedApps.enumerated()), id: \.element.id) { index, app in
                    if index > 0 { KilnRowDivider() }
                    row(app)
                }
            }
        }
        .alert(Strings.Apps.renameTitle(renaming?.name ?? ""), isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
            TextField(Strings.Apps.renameField, text: $newName)
            Button(Strings.Apps.renameConfirm) {
                if let app = renaming { model.send(.renameApp(id: app.id, name: newName)) }
                renaming = nil
            }
            Button(Strings.Apps.renameCancel, role: .cancel) { renaming = nil }
        } message: {
            Text(Strings.Apps.renameNote)
        }
        .alert(Strings.Apps.uninstallTitle(uninstalling?.name ?? ""), isPresented: Binding(get: { uninstalling != nil }, set: { if !$0 { uninstalling = nil } })) {
            Button(Strings.Apps.uninstallConfirm, role: .destructive) {
                if let app = uninstalling { model.send(.uninstallApp(id: app.id)) }
                uninstalling = nil
            }
            Button(Strings.Apps.uninstallCancel, role: .cancel) { uninstalling = nil }
        } message: {
            Text(Strings.Apps.uninstallLead)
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
        KilnRow(title: app.name, subtitle: AppsControls.subtitle(app)) {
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
                    Button(Strings.Apps.open) { send(.openApp(id: app.id), name: app.name) }
                    if app.missing {
                        Button(Strings.Apps.locate) { locating = app }
                    } else {
                        Button(Strings.Apps.showHTMLFile) { send(.revealAppFile(id: app.id), sample: Strings.Preview.wouldShowInFinder(app.name)) }
                    }
                    Button(Strings.Apps.showInFinder) { send(.revealApp(id: app.id), sample: Strings.Preview.wouldShowInFinder(app.name)) }
                    Divider()
                    Button(Strings.Apps.rename) { newName = app.name; renaming = app }
                    Button(Strings.Apps.uninstall) { uninstalling = app }
                } label: {
                    Image(systemName: "ellipsis.circle")
                }
                .menuStyle(.borderlessButton)
                .fixedSize()
                .accessibilityLabel(Text(app.name))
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

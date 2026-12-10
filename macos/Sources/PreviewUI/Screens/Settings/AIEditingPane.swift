import SwiftUI
import PreviewCore

struct AIEditingPane: View {
    let actions: SettingsActions
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    @State private var confirmingUnlinkAll = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(Strings.Settings.title(.aiEditing))
                .font(.system(size: 18, weight: .bold))
                .foregroundStyle(kiln.ink)
                .padding(.bottom, 12)
            WaitingRequestsGroup(pane: .aiEditing, actions: actions)
            KilnCard {
                KilnRow(title: Strings.General.aiEnableTitle, subtitle: Strings.General.aiSub) {
                    Toggle(isOn: Binding(
                        get: { model.snapshot.preferences.aiEditing },
                        set: { model.send(.setAIEditing($0)) }
                    )) {
                        Text(Strings.General.aiEnableTitle)
                    }
                    .toggleStyle(KilnSwitchStyle())
                }
            }
            if model.snapshot.preferences.aiEditing {
                toolsTable
                    .padding(.top, 18)
                if SettingsControls.showsNoToolsNote(model.snapshot.preferences) {
                    Text(Strings.General.aiNoTools)
                        .font(.system(size: 12.5))
                        .foregroundStyle(kiln.muted)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.top, 14)
                }
            }
            agentSessionsGroup
            allowedTeamFiles
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.bottom, 32)
        .alert(Strings.AgentSessions.unlinkAllTitle, isPresented: $confirmingUnlinkAll) {
            Button(Strings.AgentSessions.cancel, role: .cancel) {}
            Button(Strings.AgentSessions.unlinkAllConfirm, role: .destructive) { model.send(.unlinkAllAgentFiles) }
        } message: {
            Text(Strings.AgentSessions.unlinkAllBody)
        }
    }

    @ViewBuilder private var agentSessionsGroup: some View {
        KilnCard {
            KilnRow(title: Strings.AgentSessions.title, subtitle: Strings.AgentSessions.help) {
                Toggle(isOn: Binding(
                    get: { model.snapshot.preferences.agentSessions },
                    set: { model.send(.setAgentSessions($0)) }
                )) {
                    Text(Strings.AgentSessions.title)
                }
                .toggleStyle(KilnSwitchStyle())
            }
        }
        .padding(.top, 18)

        KilnGroupTitle(Strings.AgentSessions.linkedHeading)
        KilnCard {
            KilnNoteRow(Strings.AgentSessions.linkedHelp)
            if model.snapshot.linkedFiles.isEmpty {
                KilnRowDivider()
                KilnRow(title: Strings.AgentSessions.linkedEmpty) {
                    EmptyView()
                }
            } else {
                ForEach(Array(model.snapshot.linkedFiles.enumerated()), id: \.element.id) { _, file in
                    KilnRowDivider()
                    KilnRow(title: file.name, subtitle: linkedSubtitle(file), leading: {
                        Image(systemName: Symbols.doc)
                            .font(.system(size: 14))
                            .foregroundStyle(kiln.muted)
                    }, trailing: {
                        if model.can(HostActionType.agentUnlink) {
                            Button(Strings.AgentSessions.unlink) { model.send(.unlinkAgentFile(id: file.id)) }
                                .buttonStyle(KilnButtonStyle(.plain))
                        }
                    })
                }
                if model.can(HostActionType.agentUnlinkAll) && model.snapshot.linkedFiles.count > 1 {
                    KilnRowDivider()
                    KilnRow(title: Strings.AgentSessions.unlinkAll) {
                        Button(Strings.AgentSessions.unlinkAll) { confirmingUnlinkAll = true }
                            .buttonStyle(KilnButtonStyle(.plain))
                    }
                }
            }
        }
    }

    private func linkedSubtitle(_ file: LinkedFile) -> String {
        file.sessionLabel.isEmpty ? file.programLabel : "\(file.programLabel) · \(file.sessionLabel)"
    }

    @ViewBuilder private var allowedTeamFiles: some View {
        let allowed = SettingsControls.aiEditAllowedDocuments(model.snapshot)
        if !allowed.isEmpty {
            KilnGroupTitle(allowed.count == 1
                ? Strings.Programs.aiEditAllowedFor(ProgramControls.documentLabel(allowed[0]))
                : Strings.Programs.aiEditAllowedCount(allowed.count))
            KilnCard {
                ForEach(Array(allowed.enumerated()), id: \.element) { index, document in
                    if index > 0 {
                        KilnRowDivider()
                    }
                    KilnRow(title: ProgramControls.documentLabel(document), subtitle: document, leading: {
                        Image(systemName: Symbols.doc)
                            .font(.system(size: 14))
                            .foregroundStyle(kiln.muted)
                    }, trailing: {
                        if model.can(HostActionType.programRemoveAccess) {
                            Button(Strings.ProgramPage.removeAccess) {
                                model.send(.removeProgramAccess(programID: ProgramControls.aiEditID, document: document))
                            }
                            .buttonStyle(KilnButtonStyle(.plain))
                        }
                    })
                }
            }
        }
    }

    @ViewBuilder private var toolsTable: some View {
        let rows = SettingsControls.aiToolRows(model.snapshot.preferences)
        let builtins = rows.filter { !$0.custom }
        let custom = rows.first { $0.custom }
        Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 10) {
            GridRow {
                Text(Strings.General.aiColTool)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(kiln.muted)
                    .frame(minWidth: 168, maxWidth: .infinity, alignment: .leading)
                Text(Strings.General.aiColModel)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(kiln.muted)
                    .frame(minWidth: 170, alignment: .leading)
                Text(Strings.General.aiColEffort)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(kiln.muted)
                    .frame(minWidth: 115, alignment: .leading)
            }
            hairline
            ForEach(builtins, id: \.id) { row in
                GridRow(alignment: .center) {
                    toolCell(row)
                    modelPicker(row)
                    effortPicker(row)
                }
                .padding(.vertical, 2)
                hairline
            }
            if let custom {
                GridRow(alignment: .center) {
                    HStack(spacing: 10) {
                        Button {
                            if !custom.selected {
                                model.send(.setAIEditTool(custom.id))
                            }
                        } label: {
                            KilnRadio(on: custom.selected)
                        }
                        .buttonStyle(.plain)
                        .disabled(!custom.selectable)
                        .accessibilityLabel(Text(custom.title))
                        .accessibilityAddTraits(custom.selected ? .isSelected : [])
                        Text(custom.title)
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(kiln.ink)
                    }
                    Text(custom.subtitle)
                        .font(custom.found ? .system(size: 12.5, design: .monospaced) : .system(size: 12.5))
                        .foregroundStyle(custom.found ? kiln.ink2 : kiln.muted)
                        .lineLimit(custom.found ? 1 : nil)
                        .truncationMode(.middle)
                        .fixedSize(horizontal: false, vertical: !custom.found)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Button(Strings.General.aiCustomButton) {
                        model.sheet = .customCommand
                    }
                    .buttonStyle(KilnButtonStyle(.plain))
                }
                .padding(.vertical, 2)
            }
        }
    }

    private var hairline: some View {
        Rectangle()
            .fill(kiln.rowSep)
            .frame(height: 1)
            .gridCellUnsizedAxes(.horizontal)
    }

    private func toolCell(_ row: AIToolRow) -> some View {
        HStack(spacing: 10) {
            Button {
                if !row.selected {
                    model.send(.setAIEditTool(row.id))
                }
            } label: {
                KilnRadio(on: row.selected)
            }
            .buttonStyle(.plain)
            .disabled(!row.selectable)
            .accessibilityLabel(Text(row.title))
            .accessibilityAddTraits(row.selected ? .isSelected : [])
            VStack(alignment: .leading, spacing: 2) {
                Text(row.title)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(row.found ? kiln.ink : kiln.muted)
                Text(row.subtitle)
                    .font(.system(size: 12))
                    .foregroundStyle(kiln.muted)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func modelPicker(_ row: AIToolRow) -> some View {
        Picker(Strings.General.aiModelLabel(row.title), selection: Binding(
            get: { row.selectedModel },
            set: { next in
                if next != row.selectedModel {
                    model.send(.setAIEditModel(tool: row.id, model: next))
                }
            }
        )) {
            ForEach(row.models, id: \.self) { id in
                Text(Strings.General.aiModelDisplayName(id)).tag(id)
            }
        }
        .labelsHidden()
        .pickerStyle(.menu)
        .frame(minWidth: 170, alignment: .leading)
        .disabled(row.models.isEmpty)
    }

    private func effortPicker(_ row: AIToolRow) -> some View {
        Picker(Strings.General.aiEffort, selection: Binding(
            get: { row.selectedEffort },
            set: { next in
                if next != row.selectedEffort {
                    model.send(.setAIEditEffort(tool: row.id, effort: next))
                }
            }
        )) {
            ForEach(row.efforts, id: \.self) { effort in
                Text(Strings.General.aiEffortName(effort)).tag(effort)
            }
        }
        .labelsHidden()
        .pickerStyle(.menu)
        .frame(minWidth: 115, alignment: .leading)
        .disabled(row.efforts.isEmpty)
    }
}

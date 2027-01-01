import AppKit
import SwiftUI
import Foundation
import PreviewCore

struct RequestTitleBar: View {
    let position: Int
    let total: Int
    @Environment(\.kiln) private var kiln
    var body: some View {
        ZStack {
            Text(Strings.Request.windowTitle)
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(kiln.ink2)
            if let counter = RequestQueue.counter(position: position, total: total) {
                HStack(spacing: 0) {
                    Spacer()
                    Text(counter)
                        .font(.system(size: 12, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(kiln.muted)
                        .padding(.trailing, 12)
                }
            }
        }
        .frame(maxWidth: .infinity)
        .frame(height: 28)
    }
}

struct RequestBody: View {
    let request: ProgramRequest
    let item: WaitingItem
    let position: Int
    let total: Int
    let actions: RequestActions
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    @State private var expanded = false
    @State private var chosen = String()
    @State private var showDiff = false
    @State private var followMine = false
    @State private var phrase = ""
    @StateObject private var arming = RequestArming()
    @State private var focusCount = 0

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            RequestTitleBar(position: position, total: total)
            VStack(alignment: .leading, spacing: 0) {
                variant
            }
            .padding(.top, 10)
            .padding(.horizontal, 22)
            .padding(.bottom, 18)
        }
        .frame(width: 460)
        .task(id: "\(request.id)#\(request.revision)#\(focusCount)") { await arming.rearm() }
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didBecomeKeyNotification)) { _ in focusCount += 1 }
    }

    @ViewBuilder private var variant: some View {
        switch request.kind {
        case .found: foundContent
        case .noFile: noFileContent
        case .teamDocument: teamDocumentContent
        case .riskyFile: riskyFileContent
        case .folderRead: folderReadContent
        case .folderReadAgain: folderReadAgainContent
        case .builtinProgram: builtinProgramContent
        case .unknownDocument: unknownDocumentContent
        case .claimDocument: claimDocumentContent
        case .aiTools: aiToolsContent
        case .installApp: installAppContent
        case .serviceCaller: serviceCallerContent
        case .runCommand: runCommandContent
        case .appPower: appPowerContent
        case .appCodeChange: appCodeChangeContent
        case .appFullAccess: appFullAccessContent
        case .appUnpinned: appUnpinnedContent
        }
    }

    /// An installed app asks for a smaller power, or to keep using a folder or file the person just picked.
    private var appPowerContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Self.powerTitle(request))
            leadLine(Self.powerBody(request))
            let loads = RequestControls.cleanList(request.loads)
            if !loads.isEmpty {
                noteLine(Strings.Request.loadsCodeFrom(loads))
            }
            if showsFollowCheckbox { followRow }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let never = choice(RequestAnswer.never) { button(never) }
                if let allow = choice(RequestAnswer.allow) {
                    Button(allow.title) { send(allowedAnswer, text: phrase) }
                        .buttonStyle(KilnButtonStyle(.plain))
                        .disabled(isAnswerDelayed(allowedAnswer))
                }
            }
        }
    }

    /// An installed app's code changed. The answer covers everything the app
    /// held, and the disclosure shows what changed.
    private var appCodeChangeContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            let change = request.codeChange
            let app = RequestControls.appName(request)
            titleLine(Strings.Request.codeChangeTitle(app))
            if let counts = change.map({ Strings.Request.codeChangeCounts(scripts: $0.scripts, handlers: $0.handlers, other: $0.other) }), !counts.isEmpty {
                leadLine(counts)
            }
            if let added = change.map({ Strings.Request.codeChangeAdded($0.added) }), !added.isEmpty { noteLine(added) }
            if let removed = change.map({ Strings.Request.codeChangeRemoved($0.removed) }), !removed.isEmpty { noteLine(removed) }
            if change?.valuesOnly == true { noteLine(Strings.Request.codeChangeValuesOnly) }
            if let covers = change.map({ Strings.Request.codeChangeCovers($0.held) }), !covers.isEmpty { noteLine(covers) }
            let loads = RequestControls.cleanList(request.loads)
            if !loads.isEmpty { noteLine(Strings.Request.loadsCodeFrom(loads)) }
            if let change, !change.diff.isEmpty {
                diffDisclosure(change)
            }
            if change?.diffCut == true { noteLine(Strings.Request.diffCutNote) }
            if change?.noBefore == true { noteLine(Strings.Request.noBeforeNote) }
            if let reach = AppsControls.codeChangeReachLine(request) { noteLine(reach) }
            if RequestControls.needsPhrase(request) {
                noteLine(Strings.Request.codeChangeNeedsPhrase)
                phraseField
            } else if showsFollowCheckbox {
                followRow
            }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny).keyboardShortcut(.defaultAction) }
                if let allow = choice(RequestAnswer.allow) {
                    Button(allow.title) { send(allowedAnswer, text: phrase) }
                        .buttonStyle(KilnButtonStyle(.plain))
                        .disabled(isAnswerDelayed(allowedAnswer) || (needsPhrase && !RequestControls.phraseOK(phrase)))
                }
            }
        }
    }

    /// An installed app asks for full access: one click on the person's own
    /// file, with David's checkbox, or the typed warning for anyone else's.
    private var appFullAccessContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(RequestControls.fullAccessTitle(request))
            let origin = AppsControls.ownerLabel(owner: request.owner, origin: request.origin) ?? String()
            if !origin.isEmpty { noteLine(origin) }
            if needsPhrase {
                leadLine(RequestControls.fullAccessWarning(request))
                noteLine(Strings.Request.fullAccessLimit)
                phraseField
            } else if showsFollowCheckbox {
                followRow
            }
            if let change = request.codeChange, !change.diff.isEmpty {
                diffDisclosure(change, label: Strings.Request.showCode)
            } else {
                noteLine(Strings.Request.noCodeNote)
            }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny).keyboardShortcut(.defaultAction) }
                if let never = choice(RequestAnswer.never) { button(never) }
                if let allow = choice(RequestAnswer.allow) {
                    Button(allow.title) { send(allowedAnswer, text: phrase) }
                        .buttonStyle(KilnButtonStyle(.plain))
                        .disabled(isAnswerDelayed(allowedAnswer) || (needsPhrase && !RequestControls.phraseOK(phrase)))
                }
            }
        }
    }

    /// The refusal panel: outside scripts no hash covers, and, on the person's
    /// own file, one row per script with what fixing it would do.
    private var appUnpinnedContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(RequestControls.unpinnedTitle(request))
            ForEach(RequestControls.fixes(request), id: \.src) { fix in
                noteLine(fix.src)
                noteLine(Strings.Request.scriptFixStatus(action: fix.action, why: RequestControls.cleanText(fix.why ?? String())))
                if fix.noVersion == true { noteLine(Strings.Request.unpinnedNoVersionWarning) }
            }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny).keyboardShortcut(.defaultAction) }
                if RequestControls.offersFixScripts(request), let fix = choice(RequestAnswer.fixScripts) { button(fix) }
            }
        }
    }

    /// The line the person types the phrase on, with its label above it.
    private var phraseField: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(Strings.Request.typeToConfirm)
                .font(.system(size: 13))
                .foregroundStyle(kiln.muted)
            KilnInput(text: $phrase, placeholder: String(), mono: false)
        }
        .padding(.top, 12)
    }

    /// David's checkbox and, under it, what it keeps allowing.
    private var followRow: some View {
        VStack(alignment: .leading, spacing: 4) {
            Toggle(Strings.Request.followMineCheckbox, isOn: $followMine)
                .toggleStyle(.checkbox)
                .font(.system(size: 13.5))
                .foregroundStyle(kiln.ink2)
            Text(Strings.Request.followMineNote)
                .font(.system(size: 13))
                .foregroundStyle(kiln.muted)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.top, 12)
    }

    /// The answer Allow sends: the follow answer only while the box is ticked.
    private var allowedAnswer: String {
        RequestControls.allowAnswer(followChecked: followMine, request: request, isSample: isSample)
    }

    private var showsFollowCheckbox: Bool {
        RequestControls.showsFollowCheckbox(request, isSample: isSample)
    }

    private var needsPhrase: Bool {
        RequestControls.needsPhrase(request)
    }

    private func diffDisclosure(_ change: CodeChange, label: String = Strings.Request.showWhatChanged) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            Button {
                showDiff.toggle()
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: showDiff ? Symbols.chevronDown : Symbols.chevronRight)
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(kiln.ink2)
                    Text(label)
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(kiln.ink2)
                }
            }
            .buttonStyle(.plain)
            .padding(.top, 12)
            if showDiff {
                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        ForEach(Array(change.diff.enumerated()), id: \.offset) { _, line in
                            let cleaned = RequestControls.cleanDiffLine(line)
                            Text(cleaned)
                                .font(.system(size: 11.5, design: .monospaced))
                                .foregroundStyle(diffColor(cleaned))
                                .textSelection(.enabled)
                                .frame(maxWidth: .infinity, alignment: .leading)
                        }
                    }
                    .padding(10)
                }
                // A ScrollView has no height of its own, so the dialog squeezed it to
                // about two lines; size it to the code, up to 240 points.
                .frame(height: min(CGFloat(change.diff.count) * 15.5 + 20, 240))
                .background(kiln.cardSunk)
                .clipShape(RoundedRectangle(cornerRadius: 8))
                .padding(.top, 8)
            }
        }
    }

    private func diffColor(_ line: String) -> Color {
        if line.hasPrefix("+") { return kiln.link }
        if line.hasPrefix("-") { return kiln.warnFg }
        return kiln.ink2
    }

    /// A page asks to install itself as an app. Hyperclay Desktop asks here, never the
    /// page, so a page cannot install itself.
    private var installAppContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            if RequestControls.isServiceInstallClaim(request) {
                titleLine(Strings.Request.installServiceClaimTitle(RequestControls.appName(request)))
                leadLine(Strings.Request.installServiceClaimBody)
                serviceInstallDetails
                if let change = request.codeChange, !change.diff.isEmpty {
                    diffDisclosure(change, label: Strings.Request.showCode)
                }
                phraseField
                buttonsRow {
                    if let deny = choice(RequestAnswer.deny) { button(deny).keyboardShortcut(.defaultAction) }
                    if let mine = choice(RequestAnswer.installMine) {
                        Button(mine.title) { send(RequestAnswer.installMine, text: phrase) }
                            .buttonStyle(KilnButtonStyle(.plain))
                            .disabled(isAnswerDelayed(RequestAnswer.installMine) || !RequestControls.phraseOK(phrase))
                    }
                }
            } else if RequestControls.isServiceInstall(request) {
                titleLine(Strings.Request.installServiceTitle(RequestControls.appName(request)))
                leadLine(Strings.Request.installServiceBodyYours(RequestControls.appName(request),
                                                                serviceName: RequestControls.cleanText(request.serviceName ?? String())))
                serviceInstallDetails
                buttonsRow {
                    if let deny = choice(RequestAnswer.deny) { button(deny) }
                    if let install = choice(RequestAnswer.install) { button(install) }
                }
            } else {
                titleLine(Self.installTitle(request))
                leadLine(Strings.Request.installLead(RequestControls.documentName(request)))
                ForEach(AppsControls.installLines(request), id: \.self) { noteLine($0) }
                let choices = AppsControls.installChoices(request, isSample: isSample)
                let hasMine = choices.contains { $0.answer == RequestAnswer.installMine }
                buttonsRow {
                    ForEach(choices, id: \.answer) { item in
                        if hasMine && item.answer == RequestAnswer.deny {
                            button(item).keyboardShortcut(.defaultAction)
                        } else {
                            button(item)
                        }
                    }
                }
            }
        }
    }

    /// What installing a background service adds: the service it replaces, the
    /// ops it provides, and the powers it may ask for.
    @ViewBuilder private var serviceInstallDetails: some View {
        let replace = RequestControls.cleanText(request.replaceService ?? String())
        if !replace.isEmpty {
            noteLine(Strings.Request.installServiceReplaceNote(replace, serviceName: RequestControls.cleanText(request.serviceName ?? String())))
        }
        let ops = RequestControls.cleanList(request.serviceOps)
        if !ops.isEmpty {
            noteLine(Strings.Request.installServiceOpsHeading)
            ForEach(ops, id: \.self) { noteLine($0) }
        }
        ForEach((request.mayAskFor ?? []).compactMap(Strings.Apps.mayAskLine), id: \.self) { noteLine($0) }
    }

    /// A page or app asks to use a background service. The full-access warning
    /// points at this HTML file rather than the folder.
    private var serviceCallerContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.serviceCallerTitle(caller: RequestControls.callerName(request),
                                                         service: RequestControls.cleanText(request.serviceName ?? String())))
            leadLine(RequestControls.serviceCallerBody(request))
            if request.preferFile == true || !RequestControls.cleanText(request.serviceWarning ?? String()).isEmpty {
                let warning = RequestControls.cleanText(request.serviceWarning ?? String())
                card(warn: true) {
                    Text(warning.isEmpty ? Strings.Request.serviceCallerFullAccessWarning : warning)
                        .font(.system(size: 13))
                        .foregroundStyle(kiln.warnFg)
                        .fixedSize(horizontal: false, vertical: true)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 10)
                }
            }
            let ops = RequestControls.cleanList(request.serviceOps)
            if !ops.isEmpty {
                noteLine(Strings.Request.installServiceOpsHeading)
                ForEach(ops, id: \.self) { noteLine($0) }
            }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let never = choice(RequestAnswer.never) { button(never) }
                if let allow = choice(RequestAnswer.allowFile) {
                    Button(allow.title) { send(RequestAnswer.allowFile) }
                        .buttonStyle(request.preferFile == true || !offersFolder ? KilnButtonStyle(.primary) : KilnButtonStyle(.plain))
                        .disabled(isAnswerDelayed(RequestAnswer.allowFile))
                }
                if let folder = choice(RequestAnswer.allowFolder) {
                    Button(folder.title) { send(RequestAnswer.allowFolder) }
                        .buttonStyle(request.preferFile == true ? KilnButtonStyle(.plain) : KilnButtonStyle(.primary))
                        .disabled(isAnswerDelayed(RequestAnswer.allowFolder))
                }
            }
        }
    }

    /// An HTML file, in a tab or in its own window, asks to run one exact command, shown whole.
    private var runCommandContent: some View {
        let lines = RequestControls.runCommandLines(request, isSample: isSample)
        return VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.runCommandTitle(caller: RequestControls.appName(request),
                                                      program: RequestControls.cleanText(request.target ?? String())))
            card(warn: false) {
                Text(RequestControls.cleanText(request.action ?? String()))
                    .font(.system(size: 12.5, design: .monospaced))
                    .foregroundStyle(kiln.ink)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)
            }
            ForEach(lines, id: \.self) { noteLine($0) }
            if needsPhrase { phraseField }
            if let any = choice(RequestAnswer.anyCommand) {
                button(any).padding(.top, 12)
            }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let never = choice(RequestAnswer.never) { button(never) }
                if let folder = choice(RequestAnswer.allowFolder) {
                    allowCommand(folder, first: !RequestControls.offers(RequestAnswer.allowFile, in: request, isSample: isSample))
                }
                if let file = choice(RequestAnswer.allowFile) { allowCommand(file, first: true) }
            }
        }
    }

    private func allowCommand(_ allow: RequestChoice, first: Bool) -> some View {
        Button(allow.title) { send(allow.answer, text: needsPhrase ? phrase : String()) }
            .buttonStyle(first && !needsPhrase ? KilnButtonStyle(.primary) : KilnButtonStyle(.plain))
            .disabled(isAnswerDelayed(allow.answer) || (needsPhrase && !RequestControls.phraseOK(phrase)))
    }

    private var offersFolder: Bool {
        RequestControls.offers(RequestAnswer.allowFolder, in: request, isSample: isSample)
    }

    /// One warning per document nobody vouches for: what it could reach and
    /// why Hyperclay Desktop cannot vouch for it. It replaces every program question.
    private var unknownDocumentContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.unknownTitle(RequestControls.documentName(request)))
            leadLine(RequestControls.unknownReason(request))
            leadLine(Strings.Request.unknownLead)
                .padding(.top, 8)
            VStack(alignment: .leading, spacing: 8) {
                canRow(Symbols.folder) {
                    Text(Strings.Request.unknownCanFolder + " ")
                        + Text(RequestControls.unknownFolder(request)).font(.system(size: 13, design: .monospaced))
                }
                canRow(Symbols.globe) { Text(Strings.Request.unknownCanInternet) }
            }
            .padding(.top, 8)
            let program = RequestControls.cleanText(request.program)
            if !program.isEmpty { noteLine(Strings.Request.unknownProgram(program)) }
            noteLine(Strings.Request.unknownHolds)
            stackedButtons {
                if let allow = choice(RequestAnswer.allowDocument) { wideButton(allow) }
                if let trust = choice(RequestAnswer.trustDocument) { wideButton(trust) }
                if let claim = choice(RequestAnswer.claimDocument) { wideButton(claim) }
                if let deny = choice(RequestAnswer.denyDocument) { wideButton(deny) }
            }
        }
    }

    /// This File Is Mine: the typed question that makes this one HTML file the
    /// person's own, with what changed since the code Hyperclay Desktop last saw.
    private var claimDocumentContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.claimTitle(RequestControls.documentName(request)))
            if let why = request.action, !why.isEmpty {
                leadLine(why)
            }
            leadLine(Strings.Request.claimLead)
            noteLine(Strings.Request.claimLimit)
            phraseField
            if let change = request.codeChange, !change.diff.isEmpty {
                diffDisclosure(change, label: Strings.Request.showCode)
            }
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny).keyboardShortcut(.defaultAction) }
                if let allow = choice(RequestAnswer.allow) {
                    Button(allow.title) { send(allow.answer, text: phrase) }
                        .buttonStyle(KilnButtonStyle(.plain))
                        .disabled(isAnswerDelayed(allow.answer) || !RequestControls.phraseOK(phrase))
                }
            }
        }
    }

    /// A page asks which folder the person's AI agent, or one of the page's
    /// own programs, reads for it. The folder is picked here, never sent by the
    /// page.
    private var aiToolsContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Self.folderTitle(request))
            leadLine(Self.folderLead(request))
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let pick = choice(RequestAnswer.chooseFolder) { button(pick) }
            }
        }
    }

    /// A built-in program asks for one document and one folder, so there is no
    /// file row to show and no file to choose.
    private var builtinProgramContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            let program = RequestControls.cleanText(ProgramControls.programTitle(request.program))
            titleLine(Strings.Request.builtinTitle(document: RequestControls.documentName(request),
                                                   program: program))
            leadLine(Strings.Request.builtinLead(program: program,
                                                 folder: RequestControls.cleanText(request.folder)))
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let allow = choice(RequestAnswer.allowDocument) { button(allow) }
            }
        }
    }

    private var foundContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.title(RequestControls.documentName(request)))
            leadLine(Strings.Request.callsIt(RequestControls.cleanText(request.program)))
            card(warn: false) {
                RequestFileRow(color: .amber, symbol: Symbols.program, title: fileName, path: RequestControls.cleanText(request.path), extra: Strings.Request.foundHere, warn: false)
            }
            noteLine(Strings.Request.runsAsYou)
            moreOptions
                .padding(.top, 12)
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let allow = choice(RequestAnswer.allowDocument) { button(allow, sending: chosenAnswer) }
            }
        }
    }

    private var noFileContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.runNamed(document: RequestControls.documentName(request), program: RequestControls.cleanText(request.program)))
            leadLine(Strings.Request.noFileLead)
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let pick = choice(RequestAnswer.chooseFile) { button(pick) }
            }
        }
    }

    private var teamDocumentContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Self.teamTitle(request))
            leadLine(Self.teamLead(request))
            if Self.showsTeamFileCard(request) {
                card(warn: false) {
                    RequestFileRow(color: .amber, symbol: Symbols.program, title: fileName, path: RequestControls.cleanText(request.path), extra: nil, warn: false)
                }
            }
            noteLine(RequestControls.teamNote(request))
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let allow = choice(RequestAnswer.allowDocument) { button(allow) }
            }
        }
    }

    private var riskyFileContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            titleLine(Strings.Request.useThisFile)
            card(warn: true) {
                RequestFileRow(color: .amber, symbol: Symbols.program, title: fileName, path: RequestControls.cleanText(request.path),
                              extra: Strings.Request.detailText(RequestControls.cleanText(request.detail)), warn: true)
            }
            noteLine(Strings.Request.riskyNote)
            buttonsRow {
                if let pick = choice(RequestAnswer.chooseFile) { button(pick) }
                if let anyway = choice(RequestAnswer.allowAnyway) { button(anyway) }
            }
        }
    }

    private var folderReadContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            let folder = RequestControls.cleanText(request.folder)
            titleLine(Strings.Request.readFolder(RequestControls.documentName(request)))
            card(warn: false) {
                RequestFileRow(color: .sky, symbol: Symbols.folder, title: folder, path: RequestControls.cleanText(request.path), extra: nil, warn: false)
            }
            noteLine(Strings.Request.readNote(folder))
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let once = choice(RequestAnswer.allowOnce) { button(once) }
                if let trust = choice(RequestAnswer.trustFolder) { button(trust) }
            }
        }
    }

    private var folderReadAgainContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            let folder = RequestControls.cleanText(request.folder)
            titleLine(Strings.Request.trustOwnFolder(RequestControls.documentName(request)))
            card(warn: false) {
                RequestFileRow(color: .sky, symbol: Symbols.folder, title: folder,
                              path: Strings.Request.folderLine(path: RequestControls.cleanText(request.path), detail: RequestControls.cleanText(request.detail)),
                              extra: nil, warn: false)
            }
            noteLine(Strings.Request.ownFolderNote)
            buttonsRow {
                if let deny = choice(RequestAnswer.deny) { button(deny) }
                if let trust = choice(RequestAnswer.trustFolder) { button(trust) }
            }
        }
    }

    private var moreOptions: some View {
        VStack(alignment: .leading, spacing: 0) {
            if !options.isEmpty || chooseAnother {
                Button {
                    expanded.toggle()
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: expanded ? Symbols.chevronDown : Symbols.chevronRight)
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(kiln.ink2)
                        Text(Strings.Request.moreOptions)
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(kiln.ink2)
                    }
                }
                .buttonStyle(.plain)
            }
            if expanded {
                KilnCard {
                    if let only = option(RequestAnswer.allowDocument) {
                        choiceRow(on: chosenAnswer == only.answer, title: only.title) { chosen = only.answer }
                    }
                    if let trusted = option(RequestAnswer.allowAllTrusted) {
                        KilnRowDivider()
                        choiceRow(on: chosenAnswer == trusted.answer, title: trusted.title) { chosen = trusted.answer }
                    }
                    if chooseAnother {
                        KilnRowDivider()
                        HStack(spacing: 0) {
                            KilnLink(Strings.ProgramPage.chooseAnotherFile) { chooseFile() }
                            Spacer()
                        }
                        .padding(.horizontal, 14)
                        .padding(.vertical, 10)
                    }
                }
                .padding(.top, 8)
            }
        }
    }

    private func choiceRow(on: Bool, title: String, choose: @escaping () -> Void) -> some View {
        Button(action: choose) {
            HStack(spacing: 11) {
                KilnRadio(on: on)
                Text(title)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(kiln.ink)
                Spacer()
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func titleLine(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 16, weight: .bold))
            .foregroundStyle(kiln.ink)
            .fixedSize(horizontal: false, vertical: true)
    }

    private func leadLine(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 13.5))
            .foregroundStyle(kiln.ink2)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.top, 6)
    }

    /// One thing the page could do once allowed: an icon, then the words.
    private func canRow(_ symbol: String, @ViewBuilder text: () -> Text) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Image(systemName: symbol)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(kiln.warnFg)
                .frame(width: 16)
            text()
                .font(.system(size: 13.5))
                .foregroundStyle(kiln.ink)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func noteLine(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 13))
            .foregroundStyle(kiln.muted)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.top, 12)
    }

    private func card<C: View>(warn: Bool, @ViewBuilder content: () -> C) -> some View {
        KilnCard(kind: warn ? .warn : .plain) { content() }
            .padding(.top, 14)
    }

    /// The Unknown warning's answers stack full width, so the grant and the
    /// refusal cannot be mistaken for one another.
    private func stackedButtons<C: View>(@ViewBuilder content: () -> C) -> some View {
        VStack(spacing: 8) {
            content()
        }
        .padding(.top, 18)
    }

    // Buttons sit in one row while their labels fit on one line each; four long
    // labels (Allow This HTML File, Allow for Folder notes) stack instead of
    // wrapping inside their buttons.
    private func buttonsRow<C: View>(@ViewBuilder content: () -> C) -> some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 8) {
                Spacer()
                content().fixedSize()
            }
            VStack(alignment: .trailing, spacing: 8) {
                content()
            }
            .frame(maxWidth: .infinity, alignment: .trailing)
        }
        .padding(.top, 18)
    }

    private var fileName: String { RequestBody.fileName(request) }

    private var isSample: Bool { model.isSample }

    private var options: [String] { RequestControls.options(request, isSample: isSample) }

    private var chooseAnother: Bool {
        RequestControls.offers(RequestAnswer.chooseFile, in: request, isSample: isSample)
    }

    /// The answer the Allow button sends: the chosen option, or one document alone.
    private var chosenAnswer: String {
        options.contains(chosen) ? chosen : RequestAnswer.allowDocument
    }

    private func choice(_ answer: String) -> RequestChoice? {
        RequestControls.choice(answer, in: request, isSample: isSample)
    }

    private func option(_ answer: String) -> RequestChoice? {
        guard options.contains(answer) else { return nil }
        return RequestChoice(answer: answer, title: RequestControls.optionTitle(answer, in: request))
    }

    private func isAnswerDelayed(_ answer: String) -> Bool {
        !arming.allows(answer)
    }

    private func button(_ choice: RequestChoice, sending answer: String? = nil) -> some View {
        let effective = answer ?? choice.answer
        return Button(choice.title) {
            if choice.answer == RequestAnswer.chooseFile {
                chooseFile()
            } else if choice.answer == RequestAnswer.chooseFolder {
                chooseFolder()
            } else {
                send(effective)
            }
        }
        .buttonStyle(choice.look == .large ? KilnButtonStyle(.large) : KilnButtonStyle(.plain))
        .disabled(isAnswerDelayed(effective))
    }

    private func wideButton(_ choice: RequestChoice) -> some View {
        Button {
            if choice.answer == RequestAnswer.chooseFile {
                chooseFile()
            } else {
                send(choice.answer)
            }
        } label: {
            Text(choice.title)
                .frame(maxWidth: .infinity)
        }
        .buttonStyle(KilnButtonStyle(.large))
        .disabled(isAnswerDelayed(choice.answer))
    }

    private func send(_ answer: String, path: String = String(), text: String = String()) {
        guard arming.allows(answer) else { return }
        deliver(answer, path: path, text: text)
    }

    private func deliver(_ answer: String, path: String = String(), text: String = String()) {
        actions.answer(item, request, answer, path, text)
    }

    private func chooseFolder() {
        Task {
            guard let path = await model.folderChooser?.choose(after: nil, in: model.snapshot), !path.isEmpty else { return }
            deliver(RequestAnswer.chooseFolder, path: path)
        }
    }

    private func chooseFile() {
        Task {
            guard let path = await model.folderChooser?.chooseProgram(), !path.isEmpty else { return }
            deliver(RequestAnswer.chooseFile, path: path)
        }
    }

    static func fileName(_ request: ProgramRequest) -> String {
        RequestControls.fileName(request)
    }

    static func isAIEditing(_ request: ProgramRequest) -> Bool { request.program == ProgramControls.aiEditID }

    /// A team document shows the file row only when it names one: a page with
    /// no binary behind it has no path to show.
    static func showsTeamFileCard(_ request: ProgramRequest) -> Bool {
        !isAIEditing(request) && !request.path.isEmpty
    }

    static func teamTitle(_ request: ProgramRequest) -> String {
        isAIEditing(request)
            ? Strings.Request.useAIEditing(document: RequestControls.documentName(request))
            : Strings.Request.runNamed(document: RequestControls.documentName(request), program: RequestControls.cleanText(ProgramControls.programTitle(request.program)))
    }

    static func teamLead(_ request: ProgramRequest) -> String {
        let folder = RequestControls.cleanText(request.folder)
        return isAIEditing(request) ? Strings.Request.aiEditTeamLead(folder) : Strings.Request.fromTeam(folder)
    }

    static func folderTitle(_ request: ProgramRequest) -> String {
        request.program == ProgramControls.aiToolsID
            ? Strings.Request.aiToolsTitle(RequestControls.documentName(request), level: request.detail)
            : Strings.Request.programFolderTitle(program: RequestControls.cleanText(request.program), document: RequestControls.documentName(request), level: request.detail)
    }

    static func folderLead(_ request: ProgramRequest) -> String {
        request.program == ProgramControls.aiToolsID
            ? Strings.Request.aiToolsLead(level: request.detail)
            : Strings.Request.programFolderLead(level: request.detail)
    }

    static func installTitle(_ request: ProgramRequest) -> String {
        Strings.Request.installTitle(RequestControls.appName(request))
    }

    static func powerTitle(_ request: ProgramRequest) -> String {
        let target = RequestControls.cleanText(request.target ?? String())
        let app = RequestControls.appName(request)
        let power = request.power ?? String()
        return RequestControls.showsKeptTargetPower(power)
            ? Strings.Request.keepTitle(app, target)
            : Strings.Request.smallPowerTitle(power, app: app, target: target)
    }

    static func powerBody(_ request: ProgramRequest) -> String {
        let target = RequestControls.cleanText(request.target ?? String())
        let app = RequestControls.appName(request)
        let power = request.power ?? String()
        return RequestControls.showsKeptTargetPower(power)
            ? Strings.Request.keepBody(app, target)
            : Strings.Request.smallPowerBody(power, app: app, target: target, keepRunning: RequestControls.isKeepRunning(request))
    }
}

private struct RequestFileRow: View {
    let color: SquircleColor
    let symbol: String
    let title: String
    let path: String
    let extra: String?
    let warn: Bool
    @Environment(\.kiln) private var kiln
    var body: some View {
        HStack(spacing: 11) {
            Squircle(color, symbol: symbol, size: .large)
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(warn ? kiln.warnFg : kiln.ink)
                if !path.isEmpty {
                    Text(path)
                        .font(.system(size: 12.5, weight: .regular, design: .monospaced))
                        .foregroundStyle(pathColor)
                }
                if let extra {
                    Text(extra)
                        .font(.system(size: 13))
                        .foregroundStyle(pathColor)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
    }
    private var pathColor: Color { warn ? kiln.warnFg.opacity(0.88) : kiln.muted }
}

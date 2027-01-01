import Foundation

/// The answer strings the host knows, so no view writes them as text.
public enum RequestAnswer {
    public static let deny = "deny"
    /// The warning's own "Don't allow", which Hyperclay Desktop remembers. A plain deny
    /// is also what a closed or stopped question answers, so it never is.
    public static let denyDocument = "deny-document"
    public static let allowOnce = "allow-once"
    public static let trustFolder = "trust-folder"
    public static let allowDocument = "allow-document"
    public static let allowAllTrusted = "allow-all-trusted"
    public static let chooseFile = "choose-file"
    /// The folder a page's AI agent may read, which carries a path like choose-file.
    public static let chooseFolder = "choose-folder"
    public static let allowAnyway = "allow-anyway"
    public static let trustDocument = "trust-document"
    /// The HTML file warning's This File Is Mine: the typed question that makes
    /// this one file the person's own.
    public static let claimDocument = "claim-document"
    /// Installs the document as its own app.
    public static let install = "install"
    /// Installs a file from elsewhere as the person's own app: "I made this".
    public static let installMine = "installMine"
    /// An installed app's questions: Not Now stores nothing, Never turns the
    /// power off for the app, Allow grants it.
    public static let never = "never"
    public static let allow = "allow"
    /// The full-access checkbox's answer: Allow, and every code version while
    /// the file stays the person's.
    public static let allowFollow = "allow-follow"
    /// The refusal panel's offer to pin or copy the unpinned scripts.
    public static let fixScripts = "fix-scripts"
    /// A service caller question: allow this HTML file, or every HTML file in
    /// its folder.
    public static let allowFile = "allow-file"
    public static let allowFolder = "allow-folder"
    /// The one-command question's way on to the question about any command. It
    /// allows nothing by itself.
    public static let anyCommand = "any-command"
}

/// One button the request window shows: the answer it sends and what it says.
public struct RequestChoice: Equatable, Sendable {
    public enum Look: Equatable, Sendable { case plain, large }
    public let answer: String
    public let title: String
    public let look: Look

    public init(answer: String, title: String, look: Look = .plain) {
        self.answer = answer
        self.title = title
        self.look = look
    }
}

/// The request window's decisions, away from the views: which answers a request
/// offers, what each button sends, and whether one click can grant every trusted
/// folder. A host snapshot carries the list; sample data has none, so its kind
/// decides.
public enum RequestControls {
    /// The id a page's question carries in program, page scripts P2.
    static let pagePrefix = "page-"

    private static func isSpaceBreakScalar(_ scalar: Unicode.Scalar) -> Bool {
        switch scalar.value {
        case 0x0009, 0x000A, 0x000B, 0x000C, 0x000D, 0x0085, 0x2028, 0x2029:
            return true
        default:
            return false
        }
    }

    private static func isHiddenScalar(_ scalar: Unicode.Scalar) -> Bool {
        if scalar.properties.generalCategory == .control { return true }
        switch scalar.value {
        case 0x061C, 0x200B...0x200F, 0x202A...0x202E, 0x2060, 0x2066...0x2069, 0xFEFF:
            return true
        default:
            return false
        }
    }

    private static func sanitize(_ raw: String, trimEnds: Bool, expandTabs: Bool) -> String {
        let scalars = Array(raw.unicodeScalars)
        var out = String.UnicodeScalarView()
        out.reserveCapacity(scalars.count)
        var index = 0
        while index < scalars.count {
            let scalar = scalars[index]
            if expandTabs && scalar.value == 0x0009 {
                out.append(contentsOf: "    ".unicodeScalars)
                index += 1
                continue
            }
            if isSpaceBreakScalar(scalar) {
                out.append(" ")
                if scalar.value == 0x000D && index + 1 < scalars.count && scalars[index + 1].value == 0x000A {
                    index += 2
                } else {
                    index += 1
                }
                continue
            }
            if !isHiddenScalar(scalar) {
                out.append(scalar)
            }
            index += 1
        }
        let result = String(out)
        return trimEnds ? result.trimmingCharacters(in: .whitespacesAndNewlines) : result
    }

    public static func cleanText(_ raw: String) -> String {
        sanitize(raw, trimEnds: true, expandTabs: false)
    }

    public static func cleanDiffLine(_ raw: String) -> String {
        sanitize(raw, trimEnds: false, expandTabs: true)
    }

    public static func cleanList(_ items: [String]?) -> [String] {
        (items ?? []).map(cleanText).filter { !$0.isEmpty }
    }

    public static func appName(_ request: ProgramRequest) -> String {
        let cleaned = cleanText(request.detail)
        if !cleaned.isEmpty { return cleaned }
        let doc = documentName(request)
        return doc.isEmpty ? Strings.Apps.unnamedApp : doc
    }

    public static func showsKeptTargetPower(_ power: String) -> Bool {
        power.isEmpty || power == "files-keep"
    }

    public static func isKeepRunning(_ request: ProgramRequest) -> Bool {
        request.action == "keep-running"
    }

    public static func answers(_ request: ProgramRequest, isSample: Bool) -> [String] {
        isSample ? sampleAnswers(request) : request.answers
    }

    public static func offers(_ answer: String, in request: ProgramRequest, isSample: Bool) -> Bool {
        answers(request, isSample: isSample).contains(answer)
    }

    /// The choice for one answer, or nil when the request does not offer it.
    public static func choice(_ answer: String, in request: ProgramRequest, isSample: Bool) -> RequestChoice? {
        guard offers(answer, in: request, isSample: isSample) else { return nil }
        return RequestChoice(answer: answer,
                             title: title(answer, request),
                             look: request.kind == .found ? .large : .plain)
    }

    /// The answers the More options radios offer, in the order they show.
    public static func options(_ request: ProgramRequest, isSample: Bool) -> [String] {
        [RequestAnswer.allowDocument, RequestAnswer.allowAllTrusted]
            .filter { offers($0, in: request, isSample: isSample) }
    }

    /// One click grants every trusted folder only when the request offers it: a
    /// team document asks for one document at a time.
    public static func showsAllTrusted(_ request: ProgramRequest, isSample: Bool) -> Bool {
        offers(RequestAnswer.allowAllTrusted, in: request, isSample: isSample)
    }

    /// What the More options radio for one answer says.
    public static func optionTitle(_ answer: String, in request: ProgramRequest) -> String {
        answer == RequestAnswer.allowAllTrusted
            ? Strings.ProgramPage.allTrustedTitle
            : Strings.Request.only(documentName(request))
    }

    /// The note under a team document's question: one whose code changed says so,
    /// the ordinary team question says team documents ask one at a time.
    public static func teamNote(_ request: ProgramRequest) -> String {
        request.detail == "team" ? Strings.Request.teamCodeChanged : Strings.Request.teamAsksEachTime
    }

    /// The document that asks, shown by its file name: the host names it by its path.
    public static func documentName(_ request: ProgramRequest) -> String {
        cleanText(ProgramControls.documentLabel(request.document))
    }

    public static func fileName(_ request: ProgramRequest) -> String {
        let name = cleanText((request.path as NSString).lastPathComponent)
        return name.isEmpty ? cleanText(request.program) : name
    }

    /// Whether the window shows the follow checkbox: only when the host offers
    /// allow-follow, which it never does for someone else's file.
    public static func showsFollowCheckbox(_ request: ProgramRequest, isSample: Bool) -> Bool {
        offers(RequestAnswer.allowFollow, in: request, isSample: isSample)
    }

    /// The answer Allow sends: the follow answer only while the box is ticked,
    /// and only when the host offered it.
    public static func allowAnswer(followChecked: Bool, request: ProgramRequest, isSample: Bool = false) -> String {
        followChecked && showsFollowCheckbox(request, isSample: isSample) ? RequestAnswer.allowFollow : RequestAnswer.allow
    }

    /// Whether text is the typed phrase: exact and uppercase, with spaces at
    /// the ends ignored. The host checks it again.
    public static func phraseOK(_ text: String) -> Bool {
        text.trimmingCharacters(in: .whitespacesAndNewlines) == "I UNDERSTAND"
    }

    /// Whether the question takes the typed phrase, from the host or, for a
    /// sample, from the kind.
    public static func needsPhrase(_ request: ProgramRequest) -> Bool {
        request.typed == true
    }

    /// Whether the install question installs a headless service.
    public static func isServiceInstall(_ request: ProgramRequest) -> Bool {
        request.kind == .installApp && request.service == true
    }

    /// Whether a downloaded service install still needs the typed I UNDERSTAND,
    /// or the person has already typed it.
    public static func isServiceInstallClaim(_ request: ProgramRequest) -> Bool {
        isServiceInstall(request) && (request.typed == true
            || (request.answers.contains(RequestAnswer.installMine) && !request.answers.contains(RequestAnswer.install)))
    }

    /// The sentence under the service caller question, from the service's
    /// summary with any trailing period trimmed.
    public static func serviceCallerBody(_ request: ProgramRequest) -> String {
        Strings.Request.serviceCallerBody(caller: callerName(request),
                                          service: cleanText(request.serviceName ?? ""),
                                          summary: cleanText(request.serviceSummary ?? ""))
    }

    /// The lines under the one-command question, in order.
    public static func runCommandLines(_ request: ProgramRequest, isSample: Bool) -> [String] {
        var lines = [Strings.Request.runCommandBody]
        if needsPhrase(request) { lines.insert(Strings.Request.runCommandElsewhere(appName(request)), at: 0) }
        if !offers(RequestAnswer.allowFile, in: request, isSample: isSample) {
            lines.append(Strings.Request.runCommandWholeFolder(cleanText(request.folder)))
        }
        if let dir = request.dir, !dir.isEmpty { lines.insert(Strings.Request.runCommandStarts(cleanText(dir)), at: 0) }
        return lines + [Strings.Request.runCommandChange]
    }

    /// Who asks to use the service: the calling HTML file's name.
    public static func callerName(_ request: ProgramRequest) -> String {
        let name = documentName(request)
        return name.isEmpty ? fileName(request) : name
    }

    /// The full-access question's title: what the app is trying to do, a command
    /// line, or a file call (action) on a path (target).
    public static func fullAccessTitle(_ request: ProgramRequest) -> String {
        let app = appName(request)
        let action = cleanText(request.action ?? "")
        let target = cleanText(request.target ?? "")
        if !target.isEmpty {
            return Strings.Request.fullAccessQuestion(app, fileAction: Strings.Request.fullAccessFileAction(action, path: target))
        }
        return Strings.Request.fullAccessQuestion(app, command: action)
    }

    public static func fullAccessWarning(_ request: ProgramRequest) -> String {
        let app = appName(request)
        if request.owner == "yours" || request.origin == "mine" {
            return Strings.Request.fullAccessClaimedWarning(app)
        }
        return Strings.Request.fullAccessWarning(app)
    }

    public static func unpinnedTitle(_ request: ProgramRequest) -> String {
        let app = appName(request)
        let canFix = offersFixScripts(request)
        return request.origin == "mine"
            ? Strings.Request.unpinnedMineLead(app, canFix: canFix)
            : Strings.Request.unpinnedOtherLead(app)
    }

    private static func title(_ answer: String, _ request: ProgramRequest) -> String {
        if isServiceInstallClaim(request) {
            switch answer {
            case RequestAnswer.deny: return Strings.Request.installServiceDeny
            case RequestAnswer.installMine: return Strings.Request.installServiceMine
            default: break
            }
        } else if isServiceInstall(request) {
            switch answer {
            case RequestAnswer.deny: return Strings.Request.installServiceCancel
            case RequestAnswer.install: return Strings.Request.installServiceButton
            default: break
            }
        }
        switch (request.kind, answer) {
        case (.serviceCaller, RequestAnswer.deny): return Strings.Request.serviceCallerDeny
        case (.serviceCaller, RequestAnswer.never): return Strings.Request.serviceCallerNever
        case (.serviceCaller, RequestAnswer.allowFile): return Strings.Request.serviceCallerAllowFile
        case (.serviceCaller, RequestAnswer.allowFolder):
            return Strings.Request.serviceCallerAllowFolder(cleanText(request.folder))
        case (.runCommand, RequestAnswer.deny): return Strings.Request.notNow
        case (.runCommand, RequestAnswer.never): return Strings.Request.runCommandNever
        case (.runCommand, RequestAnswer.allowFile): return Strings.Request.serviceCallerAllowFile
        case (.runCommand, RequestAnswer.allowFolder):
            return Strings.Request.serviceCallerAllowFolder(cleanText(request.folder))
        case (.runCommand, RequestAnswer.anyCommand): return Strings.Request.runCommandAny
        case (.appFullAccess, RequestAnswer.deny):
            return needsPhrase(request) ? Strings.Request.keepLimited : Strings.Request.notNow
        case (.appFullAccess, RequestAnswer.never):
            if request.service == true { return Strings.Request.neverForThisService }
            return request.program.hasPrefix(pagePrefix) ? Strings.Request.neverForThisPage : Strings.Request.neverForThisApp
        case (.appFullAccess, RequestAnswer.allow): return Strings.Request.allowFullAccess
        case (.appUnpinned, RequestAnswer.deny):
            return RequestControls.offersFixScripts(request) ? Strings.Request.notNowUnpinned : Strings.Request.ok
        case (.claimDocument, RequestAnswer.deny): return Strings.Request.notNow
        case (.claimDocument, RequestAnswer.allow): return Strings.Request.thisFileIsMine
        case (.appUnpinned, RequestAnswer.fixScripts):
            return RequestControls.fixAction(request) == "copy" ? Strings.Request.copyIntoFile : Strings.Request.pinTheseScripts
        default: break
        }
        if request.kind == .appPower || request.kind == .appCodeChange {
            switch answer {
            case RequestAnswer.deny: return Strings.Request.notNow
            case RequestAnswer.never where request.kind == .appPower: return Strings.Request.neverForThisApp
            case RequestAnswer.allow:
                return request.kind == .appPower && request.power == "ai-hourly" ? Strings.Request.keepAskingToday : Strings.Request.allow
            default: return answer
            }
        }
        switch answer {
        case RequestAnswer.deny where request.kind == .installApp: return Strings.Request.installCancel
        case RequestAnswer.deny, RequestAnswer.denyDocument: return Strings.Request.dontAllow
        case RequestAnswer.allowOnce: return Strings.Request.allowOnce
        case RequestAnswer.trustFolder:
            return request.kind == .folderReadAgain
                ? Strings.Request.trustNamed(cleanText(request.folder))
                : Strings.Request.trustThisFolder
        case RequestAnswer.allowDocument:
            switch request.kind {
            case .found: return Strings.Request.allowFile(fileName(request))
            case .teamDocument, .builtinProgram, .unknownDocument: return Strings.Request.allowForThisDocument
            default: return Strings.Request.allow
            }
        case RequestAnswer.allowAllTrusted: return Strings.ProgramPage.allTrustedTitle
        case RequestAnswer.chooseFile:
            return request.kind == .noFile ? Strings.Request.chooseAFile : Strings.Request.chooseAnother
        case RequestAnswer.chooseFolder: return Strings.Request.chooseAFolder
        case RequestAnswer.allowAnyway: return Strings.Request.allowAnyway
        case RequestAnswer.trustDocument: return Strings.Request.trustLikeMine
        case RequestAnswer.claimDocument: return Strings.Request.thisFileIsMine
        case RequestAnswer.install: return Strings.Request.installApp
        case RequestAnswer.installMine: return Strings.Request.installMine
        default: return answer
        }
    }

    private static func sampleAnswers(_ request: ProgramRequest) -> [String] {
        switch request.kind {
        case .found:
            return [RequestAnswer.deny, RequestAnswer.allowDocument, RequestAnswer.allowAllTrusted, RequestAnswer.chooseFile]
        case .noFile:
            return [RequestAnswer.deny, RequestAnswer.chooseFile]
        case .teamDocument:
            return [RequestAnswer.deny, RequestAnswer.allowDocument, RequestAnswer.chooseFile]
        case .riskyFile:
            return [RequestAnswer.deny, RequestAnswer.chooseFile, RequestAnswer.allowAnyway]
        case .folderRead:
            return Strings.Request.mainFolders.contains(request.path)
                ? [RequestAnswer.deny, RequestAnswer.allowOnce]
                : [RequestAnswer.deny, RequestAnswer.allowOnce, RequestAnswer.trustFolder]
        case .folderReadAgain:
            return [RequestAnswer.deny, RequestAnswer.trustFolder]
        case .builtinProgram:
            return [RequestAnswer.deny, RequestAnswer.allowDocument]
        case .unknownDocument:
            return [RequestAnswer.denyDocument, RequestAnswer.allowDocument, RequestAnswer.claimDocument]
        case .claimDocument:
            return [RequestAnswer.deny, RequestAnswer.allow]
        case .aiTools:
            return [RequestAnswer.deny, RequestAnswer.chooseFolder]
        case .installApp:
            return request.owner == "elsewhere" || request.origin == "unknown"
                ? [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine]
                : [RequestAnswer.deny, RequestAnswer.install]
        case .appPower:
            return [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allow, RequestAnswer.allowFollow]
        case .appCodeChange:
            return [RequestAnswer.deny, RequestAnswer.allow, RequestAnswer.allowFollow]
        case .appFullAccess:
            return [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allow, RequestAnswer.allowFollow]
        case .appUnpinned:
            return [RequestAnswer.deny, RequestAnswer.fixScripts]
        case .serviceCaller:
            return [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allowFile, RequestAnswer.allowFolder]
        case .runCommand:
            return [RequestAnswer.deny, RequestAnswer.never, RequestAnswer.allowFile, RequestAnswer.allowFolder, RequestAnswer.anyCommand]
        }
    }

    /// The fixes the refusal panel lists.
    public static func fixes(_ request: ProgramRequest) -> [ScriptFix] {
        (request.fixes ?? []).map { fix in
            ScriptFix(src: cleanText(fix.src), action: fix.action, why: fix.why, noVersion: fix.noVersion)
        }
    }

    /// Whether the panel may offer to fix the scripts: every one of them can be
    /// pinned or copied.
    public static func offersFixScripts(_ request: ProgramRequest) -> Bool {
        request.answers.contains(RequestAnswer.fixScripts)
    }

    /// What the fix button says: Pin These Scripts when every script pins,
    /// Copy Into File when at least one is copied.
    public static func fixAction(_ request: ProgramRequest) -> String {
        fixes(request).contains { $0.action == "copy" } ? "copy" : "pin"
    }

    /// The folder an unknown HTML file could reach, as a person reads it:
    /// the home folder written as ~, and the folder's name when no path came.
    public static func unknownFolder(_ request: ProgramRequest) -> String {
        let raw = request.path.isEmpty ? request.folder : (request.path as NSString).abbreviatingWithTildeInPath
        return cleanText(raw)
    }

    /// Why Hyperclay Desktop cannot vouch for an unknown document, from the reason the
    /// host sends in detail.
    public static func unknownReason(_ request: ProgramRequest) -> String {
        switch request.detail {
        case "downloaded": return Strings.Request.unknownDownloaded
        case "broken-signature": return Strings.Request.unknownBrokenSignature
        default: return Strings.Request.unknownUnrecorded
        }
    }
}

/// What the window redraws on: the question and its revision.
public struct RequestIdentity: Hashable, Sendable {
    public let id: String
    public let revision: Int

    public init(_ request: ProgramRequest) {
        self.id = request.id
        self.revision = request.revision
    }
}

/// Where one click leaves the request window.
public enum RequestMove: Equatable, Sendable {
    case stay
    case next(WaitingItem?)
}

/// One click in the request window: what it sends, and whether the window moves on.
@MainActor
public enum RequestFlow {
    /// The action one click sends: the request's id and revision, and a path with
    /// choose-file only.
    public static func action(_ answer: String, path: String = String(), text: String = String(), request: ProgramRequest) -> HostAction {
        .answer(requestID: request.id, revision: request.revision, answer: answer, path: path, text: text)
    }

    /// Sends the click and answers where the window goes: it stays on this
    /// question when the host refused, and moves on only once the host accepted.
    public static func answer(_ answer: String, path: String = String(), text: String = String(), request: ProgramRequest,
                              item: WaitingItem, model: AppModel) async -> RequestMove {
        guard case .done = await model.submit(action(answer, path: path, text: text, request: request)) else { return .stay }
        return .next(RequestQueue.next(after: item.id, in: model.snapshot))
    }

    /// What closing the window sends for the question it showed. The install
    /// question settles as Don't install, so the tab hears "Not installed." at once
    /// instead of waiting; every other question stays in the waiting list, as it
    /// always has.
    public static func closeAction(itemID: String, in snapshot: HostSnapshot) -> HostAction? {
        guard let item = snapshot.waiting.first(where: { $0.id == itemID }),
              let request = snapshot.requests.first(where: { $0.id == item.subjectID }),
              request.kind == .installApp || request.kind == .appPower || request.kind == .appCodeChange
                || request.kind == .appFullAccess || request.kind == .appUnpinned || request.kind == .claimDocument
                || request.kind == .serviceCaller || request.kind == .runCommand
        else { return nil }
        return action(RequestAnswer.deny, request: request)
    }
}

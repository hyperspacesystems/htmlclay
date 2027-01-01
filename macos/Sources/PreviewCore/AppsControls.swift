import Foundation
import UniformTypeIdentifiers

public struct AppCodeStateRow: Equatable, Sendable {
    public let title: String
    public let status: String
    public let subtitle: String?
    public let isPending: Bool

    public init(title: String, status: String, subtitle: String? = nil, isPending: Bool = false) {
        self.title = title
        self.status = status
        self.subtitle = subtitle
        self.isPending = isPending
    }
}

public enum AppsControls {
    /// The question before an app's shared switch moves, naming the folder that
    /// holds the app's file as the host does; nil when it moves at once.
    public static func sharedOffQuestion(_ app: InstalledApp, on: Bool) -> SharedOffQuestion? {
        guard let shared = app.shared else { return nil }
        let folder = URL(fileURLWithPath: app.path).deletingLastPathComponent().path
        return FolderControls.questionBeforeShared(on: on, folderPath: folder, service: shared.service)
    }

    /// The question before the danger switch turns on, in the host's words
    /// (TextGrantDangerOn); nil when it turns off, which asks nothing.
    public static func dangerQuestion(on: Bool) -> SharedOffQuestion? {
        guard on else { return nil }
        return SharedOffQuestion(title: Strings.Apps.dangerOnTitle, message: Strings.Apps.dangerOnMessage,
                                 confirm: Strings.Apps.dangerOnConfirm)
    }

    public static let htmlTypes: [UTType] = [.html] + [UTType(filenameExtension: "htmlclay")].compactMap { $0 }

    /// A Running now row's subtitle: what the item does and for how long.
    public static func runningSubtitle(_ run: RunningItem, now: Date = Date()) -> String {
        let time = duration(since: run.started, now: now)
        let label = RequestControls.cleanText(run.label ?? "")
        switch run.kind {
        case "command":
            return Strings.Apps.runningCommandRow(command: label, duration: time)
        case "menu-bar":
            return Strings.Apps.runningMenuBarRow(duration: time)
        case "agent-turn":
            return label.isEmpty ? Strings.Apps.runningAIRow(engine: SettingsControls.aiToolTitle(run.engine), duration: time) : label
        case "service":
            return Strings.Apps.runningServiceRow(duration: time)
        default:
            let engine = SettingsControls.aiToolTitle(run.engine)
            if !label.isEmpty {
                return Strings.Apps.runningAskFolderRow(engine: engine, folder: label, duration: time)
            }
            return Strings.Apps.runningAIRow(engine: engine, duration: time)
        }
    }

    public static func stopNoticeRuns(_ snapshot: HostSnapshot) -> [RunningItem] {
        snapshot.runningNow.filter { $0.stopNotice == true }
    }

    public static func stopNoticeText(_ run: RunningItem) -> String {
        let label = RequestControls.cleanText(run.label ?? "")
        return Strings.Apps.stopNoticeBanner(
            name: runName(run),
            command: label.isEmpty ? RequestControls.cleanText(run.kind) : label
        )
    }

    /// The name a person reads for an installed app: its cleaned name, else its
    /// HTML file's name, so a title made only of hidden characters still names it.
    public static func appName(_ app: InstalledApp) -> String {
        let name = RequestControls.cleanText(app.name)
        if !name.isEmpty { return name }
        let file = RequestControls.cleanText((app.path as NSString).lastPathComponent)
        return file.isEmpty ? Strings.Apps.unnamedApp : file
    }

    public static func runName(_ run: RunningItem) -> String {
        let name = RequestControls.cleanText(run.appName)
        return name.isEmpty ? Strings.Apps.unnamedApp : name
    }

    /// The Ask AI switch's line: an app from elsewhere still asks once first.
    public static func askAISub(_ app: InstalledApp) -> String {
        if app.windowless == true { return Strings.Apps.askAIServiceSub }
        return isFromElsewhere(app) ? Strings.Apps.askAISubElsewhere : Strings.Apps.askAISub
    }

    /// The Allowed rows with Revoke. Ask AI is listed only for an app from
    /// elsewhere: your own apps never ask, so a leftover row there revokes nothing.
    public static func allowedRows(_ app: InstalledApp) -> [AllowedPower] {
        let allowed = app.allowed ?? []
        return isFromElsewhere(app) ? allowed : allowed.filter { $0.power != "ai" }
    }

    /// One answer about an exact command: what it allows or stops, and the
    /// folder the command starts in.
    public static func commandRow(_ answer: AppCommand) -> (title: String, subtitle: String) {
        let command = RequestControls.cleanText(answer.command)
        return (answer.answer == "never" ? Strings.Apps.pageCommandNever(command) : Strings.Apps.pageCommandAllowed(command),
                Strings.Apps.appCommandStarts(RequestControls.cleanText((answer.dir as NSString).abbreviatingWithTildeInPath)))
    }

    /// A Running now row's SF Symbol.
    public static func runningIcon(_ run: RunningItem) -> String {
        switch run.kind {
        case "command": return "terminal"
        case "menu-bar": return "menubar.rectangle"
        case "agent-turn": return "sparkles"
        case "service": return "gearshape.2"
        default: return "sparkles"
        }
    }

    public static func originLabel(_ origin: String?) -> String? {
        switch origin {
        case "mine": return Strings.Apps.originMine
        case "ecosystem", "verified": return Strings.Apps.originEcosystem
        case "team": return Strings.Apps.originTeam
        case "unknown": return Strings.Apps.originUnknown
        default: return nil
        }
    }

    public static func ownerLabel(owner: String?, origin: String?) -> String? {
        switch owner {
        case "yours": return Strings.Apps.ownerYours
        case "elsewhere": return Strings.Apps.ownerElsewhere
        case let other? where !other.isEmpty:
            return originLabel(other) ?? RequestControls.cleanText(other)
        default:
            return originLabel(origin)
        }
    }

    public static func subtitle(_ app: InstalledApp) -> String {
        let path = RequestControls.cleanText((app.path as NSString).abbreviatingWithTildeInPath)
        guard let who = ownerLabel(owner: app.owner, origin: app.origin) else { return path }
        return "\(who) · \(path)"
    }

    public static func codeStateRow(_ app: InstalledApp) -> AppCodeStateRow? {
        guard let state = app.codeState, !state.isEmpty else { return nil }
        switch state {
        case "pending":
            return AppCodeStateRow(
                title: Strings.Apps.codeStateTitle,
                status: Strings.Apps.codeStatePending,
                subtitle: Strings.Apps.codeStatePendingSub,
                isPending: true
            )
        case "accepted":
            return AppCodeStateRow(title: Strings.Apps.codeStateTitle, status: Strings.Apps.codeStateAccepted)
        default:
            return AppCodeStateRow(title: Strings.Apps.codeStateTitle, status: RequestControls.cleanText(state))
        }
    }

    public static func clipboardReadsRow(_ app: InstalledApp) -> (title: String, value: String)? {
        guard let count = app.clipboardReads, count > 0 else { return nil }
        return (Strings.Apps.clipboardReadsTitle, Strings.Apps.clipboardReadsValue(count))
    }

    public static func isFromElsewhere(_ app: InstalledApp) -> Bool {
        if let owner = app.owner, !owner.isEmpty {
            return owner == "elsewhere"
        }
        return app.origin != "mine" && !app.origin.isEmpty
    }

    public static func showsClaim(_ app: InstalledApp, in snapshot: HostSnapshot) -> Bool {
        app.claimable == true
            && !app.missing
            && isFromElsewhere(app)
            && snapshot.hostCan(HostActionType.appClaimFile)
    }

    /// How long ago an ISO 8601 stamp was, short: "12s", "3m", "2h".
    public static func duration(since start: String, now: Date = Date()) -> String {
        guard let date = ISO8601DateFormatter().date(from: start) else { return "" }
        let seconds = max(0, Int(now.timeIntervalSince(date)))
        if seconds < 60 { return "\(seconds)s" }
        if seconds < 3600 { return "\(seconds / 60)m" }
        return "\(seconds / 3600)h"
    }

    /// The folder or file name an activity record names, from its path.
    public static func keptName(_ root: String?) -> String {
        guard let root, !root.isEmpty else { return "" }
        return RequestControls.cleanText((root as NSString).lastPathComponent)
    }

    /// Whether an activity record is about an HTML file calling this service: its
    /// power is "service:<name>" and its end is the caller's origin.
    static func isServiceCaller(_ record: AppActivity) -> Bool {
        (record.power ?? "").hasPrefix("service:") && !(record.end ?? "").isEmpty
    }

    /// The caller a service activity line names: a file's name, or every HTML
    /// file in a folder.
    static func serviceCallerName(_ origin: String) -> String {
        if origin.hasPrefix("folder:") {
            return "every HTML file in \(RequestControls.cleanText((String(origin.dropFirst("folder:".count)) as NSString).lastPathComponent))"
        }
        if origin.hasPrefix("file:") {
            return RequestControls.cleanText((String(origin.dropFirst("file:".count)) as NSString).lastPathComponent)
        }
        return RequestControls.cleanText(String(origin.drop(while: { $0 != ":" }).dropFirst()))
    }

    /// One activity record, worded by its kind and timed.
    public static func activity(_ record: AppActivity, app: InstalledApp) -> String {
        let line: String
        switch record.kind {
        case "install": line = app.windowless == true ? Strings.Apps.activityServiceInstall : Strings.Apps.activityInstall
        case "service-call":
            line = Strings.Apps.activityServiceCall(caller: RequestControls.cleanText(record.root ?? String()),
                                                    op: RequestControls.cleanText(record.power ?? String()))
        case "grant" where app.windowless == true && isServiceCaller(record),
             "never" where app.windowless == true && isServiceCaller(record),
             "revoke" where app.windowless == true && isServiceCaller(record):
            let caller = serviceCallerName(record.end ?? "")
            line = record.kind == "grant" ? Strings.Apps.activityCallerAllowed(caller)
                : record.kind == "never" ? Strings.Apps.activityCallerNever(caller)
                : Strings.Apps.activityCallerRemoved(caller)
        case "grant" where record.power == "command":
            line = Strings.Apps.activityCommandGrant(commandText(record), typed: record.typed == true)
        case "never" where record.power == "command": line = Strings.Apps.activityCommandNever(commandText(record))
        case "revoke" where record.power == "command": line = Strings.Apps.activityCommandRevoke(commandText(record))
        case "grant":
            let item = keptName(record.root)
            if record.power == "ai-hourly" {
                line = Strings.Apps.activityHourlyGrant
            } else if record.follow == true {
                line = Strings.Apps.activityFollowGrant(power: record.power ?? "", item: item)
            } else if record.power == "full-access" && item.isEmpty {
                line = Strings.Apps.activityFullAccessGrant(typed: record.typed == true)
            } else {
                line = item.isEmpty ? Strings.Apps.activityGrant(power: record.power ?? "") : Strings.Apps.activityGrant(power: "files", item: item)
            }
        case "never": line = Strings.Apps.activityNever(record.power ?? "")
        case "revoke":
            let item = keptName(record.root)
            line = item.isEmpty ? Strings.Apps.activityRevoke(power: record.power ?? "") : Strings.Apps.activityRevoke(power: record.power ?? "", item: item)
        case "code-change":
            if record.follow == true {
                line = Strings.Apps.activityFollowedCode
            } else {
                line = record.follow == nil && record.typed == nil
                    ? Strings.Apps.activityCodeChange
                    : Strings.Apps.activityAllowedCode(typed: record.typed == true)
            }
        case "unfollow":
            line = record.end == "ask-again" ? Strings.Apps.activityUnfollowAskAgain : Strings.Apps.activityUnfollowNotMine
        case "claim": line = Strings.Apps.activityClaim
        case "command": line = commandLine(record)
        case "files" where record.root == "full-access":
            line = Strings.Apps.activityFullAccessFiles(reads: record.reads ?? 0, writes: record.writes ?? 0, trashed: record.trashed ?? 0)
        case "files":
            line = Strings.Apps.activityFiles(folder: keptName(record.root), reads: record.reads ?? 0, writes: record.writes ?? 0, trashed: record.trashed ?? 0)
        case "ai": line = Strings.Apps.activityAI(engine: SettingsControls.aiToolTitle(record.engine ?? ""), duration: "", end: record.end ?? "", folder: keptName(record.root), files: record.files ?? 0)
        case "clipboard-read": line = Strings.Apps.activityClipboardReads(record.reads ?? 0)
        case "stop": line = Strings.Apps.activityStop(record.power ?? "")
        default: line = RequestControls.cleanText(record.kind)
        }
        return Strings.Apps.activityTimed(line, time: clock(record.at))
    }

    /// One command record: what started, or how it ended and how long it ran.
    public static func commandLine(_ record: AppActivity) -> String {
        let command = commandText(record)
        guard record.phase != "start" else { return Strings.Apps.activityCommandStart(command) }
        return Strings.Apps.activityCommandEnd(record.end ?? "", exitCode: record.exit, duration: seconds(record.ms), command: command)
    }

    private static func commandText(_ record: AppActivity) -> String {
        RequestControls.cleanText((record.argv ?? []).joined(separator: " "))
    }

    /// A duration in milliseconds as the activity log writes it: "0.4s", "2.1s".
    public static func seconds(_ ms: Int64?) -> String {
        guard let ms, ms > 0 else { return "" }
        return String(format: "%.1fs", Double(ms) / 1000)
    }

    /// The record's clock time, in the person's own time zone.
    public static func clock(_ at: String) -> String {
        guard let date = ISO8601DateFormatter().date(from: at) else { return "" }
        let formatter = DateFormatter()
        formatter.dateStyle = .none
        formatter.timeStyle = .short
        return formatter.string(from: date)
    }

    /// Whether an activity record is one of the three a filter switch names.
    public static func activityMatches(_ record: AppActivity, filter: Set<String>) -> Bool {
        guard !filter.isEmpty else { return true }
        switch record.kind {
        case "command", "stop": return filter.contains("commands")
        case "files": return filter.contains("files")
        case "ai": return filter.contains("askAI")
        default: return true
        }
    }

    /// The install question's lines under its lead: where the file came from,
    /// what the app may ask for, and that installing grants nothing yet.
    public static func installOwnerLine(_ request: ProgramRequest) -> String? {
        switch request.owner {
        case "yours": return Strings.Request.installOwnerYours
        case "elsewhere": return Strings.Request.installOwnerElsewhere
        case let other? where !other.isEmpty:
            return originLabel(other) ?? RequestControls.cleanText(other)
        default:
            return originLabel(request.origin)
        }
    }

    /// Whether the install question is for a file from elsewhere: owner wins,
    /// and an older host's origin decides when owner is missing.
    public static func installFromElsewhere(_ request: ProgramRequest) -> Bool {
        if let owner = request.owner, !owner.isEmpty { return owner == "elsewhere" }
        return request.origin != "mine"
    }

    public static func installLines(_ request: ProgramRequest) -> [String] {
        var lines: [String] = []
        if let who = installOwnerLine(request) { lines.append(who) }
        if let reach = installReachLine(request) { lines.append(reach) }
        lines.append(contentsOf: aiReadLines(request))
        if request.clipboardBackground == true { lines.append(Strings.Request.installClipboardBackground) }
        let asks = (request.mayAskFor ?? []).compactMap(Strings.Apps.mayAskLine)
        lines.append(contentsOf: asks)
        if !asks.isEmpty { lines.append(installFromElsewhere(request) ? Strings.Apps.mayAskNoteElsewhere : Strings.Apps.mayAskNoteYours) }
        return lines
    }

    /// The install question's reach line, only for an app from elsewhere, the
    /// web sheet's rule (request-model.ts): the sites it can reach, or none.
    public static func installReachLine(_ request: ProgramRequest) -> String? {
        guard request.owner == "elsewhere" else { return nil }
        let addresses = RequestControls.cleanList(request.addresses)
        return addresses.isEmpty ? Strings.Request.installNoAddresses : Strings.Request.installAddresses(addresses)
    }

    /// The install question's AI read lines, only for an app from elsewhere,
    /// the web sheet's rule (request-model.ts aiReadLines): one line while it
    /// runs, naming the AI tool reading, or when it failed, a quiet line when
    /// the read found nothing, and Hyperclay Desktop's own sentence for each confirmed
    /// problem.
    public static func aiReadLines(_ request: ProgramRequest) -> [String] {
        guard request.owner == "elsewhere", let read = request.aiRead else { return [] }
        let engine = read.engine ?? "your AI tool"
        switch read.state {
        case "running":
            return [Strings.Request.aiReadRunning(engine)]
        case "failed":
            switch read.reason {
            case "noTool": return [Strings.Request.aiReadNoTool]
            case "tooLarge": return [Strings.Request.aiReadTooLarge]
            default: return [Strings.Request.aiReadFailed(engine)]
            }
        case "done":
            let found = (read.findings ?? []).compactMap { Strings.Request.aiReadFinding($0.kind, host: $0.host, line: $0.line) }
            return found.isEmpty ? [Strings.Request.aiReadClean(engine)] : [Strings.Request.aiReadFound(engine)] + found
        default:
            return []
        }
    }

    /// The code-change sheet's reach line: the sites the new code adds, or nil
    /// when it adds none.
    public static func codeChangeReachLine(_ request: ProgramRequest) -> String? {
        let added = RequestControls.cleanList(request.addresses)
        return added.isEmpty ? nil : Strings.Request.codeChangeAddresses(added)
    }

    /// The install question's buttons, left to right as the dashboard shows
    /// them: Cancel, Install, and "I made this" when the file is from elsewhere.
    public static func installChoices(_ request: ProgramRequest, isSample: Bool) -> [RequestChoice] {
        [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine]
            .compactMap { RequestControls.choice($0, in: request, isSample: isSample) }
    }

    /// The line under a page in Settings, Apps: its answer and where it is.
    public static func pageSubtitle(_ page: PageGrant) -> String {
        "\(pageAnswer(page)) · \(page.path)"
    }

    private static func pageAnswer(_ page: PageGrant) -> String {
        let never = page.answer == "never"
        guard let raw = page.command else { return never ? Strings.Apps.pageNever : Strings.Apps.pageAllowed }
        let command = RequestControls.cleanText(raw)
            + (page.dir.map { Strings.Apps.pageCommandStarts(RequestControls.cleanText($0)) } ?? String())
        guard page.folder == true else {
            return never ? Strings.Apps.pageCommandNever(command) : Strings.Apps.pageCommandAllowed(command)
        }
        if never { return Strings.Apps.pageFolderNever(command) }
        return page.tree == true ? Strings.Apps.pageTreeAllowed(command) : Strings.Apps.pageFolderAllowed(command)
    }

    /// What Remove does, under its question.
    public static func pageRemoveBody(_ page: PageGrant?) -> String {
        guard let command = page?.command else { return Strings.Apps.pageRemoveBody }
        return Strings.Apps.pageRemoveCommandBody(RequestControls.cleanText(command))
    }

    /// Whether the host takes Remove for a page now.
    public static func canRevokePage(_ snapshot: HostSnapshot) -> Bool {
        snapshot.host.can[HostActionType.pageRevoke] == true
    }

    /// A background service's status pill: the runner's state as a person reads it.
    public static func serviceStatusLabel(_ status: String?) -> String {
        switch status {
        case "running", "starting": return Strings.Apps.serviceStatusRunning
        case "restarting": return Strings.Apps.serviceStatusRestarting
        case "failed": return Strings.Apps.serviceStatusFailed
        default: return Strings.Apps.serviceStatusStopped
        }
    }

    /// The line under one caller of a service: the folder, app or HTML file it
    /// is, or that it never asks again.
    public static func serviceCallerSubtitle(_ grant: ServiceGrant) -> String {
        if grant.answer == "never" { return Strings.Apps.serviceCallerNever }
        if grant.callerOrigin.hasPrefix("folder:") {
            let path = String(grant.callerOrigin.dropFirst("folder:".count))
            return Strings.Apps.serviceCallerFolder(RequestControls.cleanText((path as NSString).abbreviatingWithTildeInPath))
        }
        let label = RequestControls.cleanText(grant.callerLabel)
        return grant.callerOrigin.hasPrefix("app:")
            ? Strings.Apps.serviceCallerApp(label)
            : Strings.Apps.serviceCallerFile(label)
    }

    /// Whether the host takes Remove for a service caller answer now.
    public static func canRemoveServiceGrant(_ snapshot: HostSnapshot) -> Bool {
        snapshot.hostCan(HostActionType.serviceGrantRemove)
    }
}

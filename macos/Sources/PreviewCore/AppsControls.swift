import Foundation
import UniformTypeIdentifiers

public enum AppsControls {
    public static let htmlTypes: [UTType] = [.html] + [UTType(filenameExtension: "htmlclay")].compactMap { $0 }

    /// A Running now row's subtitle: what the item does and for how long.
    public static func runningSubtitle(_ run: RunningItem, now: Date = Date()) -> String {
        let time = duration(since: run.started, now: now)
        switch run.kind {
        case "command":
            return Strings.Apps.runningCommandRow(command: run.label ?? "", duration: time)
        case "menu-bar":
            return Strings.Apps.runningMenuBarRow(duration: time)
        default:
            let engine = SettingsControls.aiToolTitle(run.engine)
            if let folder = run.label, !folder.isEmpty {
                return Strings.Apps.runningAskFolderRow(engine: engine, folder: folder, duration: time)
            }
            return Strings.Apps.runningAIRow(engine: engine, duration: time)
        }
    }

    /// A Running now row's SF Symbol.
    public static func runningIcon(_ run: RunningItem) -> String {
        switch run.kind {
        case "command": return "terminal"
        case "menu-bar": return "menubar.rectangle"
        default: return "sparkles"
        }
    }

    public static func originLabel(_ origin: String?) -> String? {
        switch origin {
        case "mine": return Strings.Apps.originMine
        case "ecosystem": return Strings.Apps.originEcosystem
        case "team": return Strings.Apps.originTeam
        case "unknown": return Strings.Apps.originUnknown
        default: return nil
        }
    }

    public static func subtitle(_ app: InstalledApp) -> String {
        let path = (app.path as NSString).abbreviatingWithTildeInPath
        guard let origin = originLabel(app.origin) else { return path }
        return "\(origin) · \(path)"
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
        return (root as NSString).lastPathComponent
    }

    /// One activity record, worded by its kind and timed.
    public static func activity(_ record: AppActivity, app: InstalledApp) -> String {
        let line: String
        switch record.kind {
        case "install": line = Strings.Apps.activityInstall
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
            let folder = ((record.root ?? "") as NSString).lastPathComponent
            line = Strings.Apps.activityFiles(folder: folder, reads: record.reads ?? 0, writes: record.writes ?? 0, trashed: record.trashed ?? 0)
        case "ai": line = Strings.Apps.activityAI(engine: SettingsControls.aiToolTitle(record.engine ?? ""), duration: "", end: record.end ?? "", folder: ((record.root ?? "") as NSString).lastPathComponent, files: record.files ?? 0)
        case "stop": line = Strings.Apps.activityStop(record.power ?? "")
        default: line = record.kind
        }
        return Strings.Apps.activityTimed(line, time: clock(record.at))
    }

    /// One command record: what started, or how it ended and how long it ran.
    public static func commandLine(_ record: AppActivity) -> String {
        let command = (record.argv ?? []).joined(separator: " ")
        guard record.phase != "start" else { return Strings.Apps.activityCommandStart(command) }
        return Strings.Apps.activityCommandEnd(record.end ?? "", exitCode: record.exit, duration: seconds(record.ms), command: command)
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
    public static func installLines(_ request: ProgramRequest) -> [String] {
        var lines: [String] = []
        if let origin = originLabel(request.origin) { lines.append(origin) }
        let asks = (request.mayAskFor ?? []).compactMap(Strings.Apps.mayAskLine)
        lines.append(contentsOf: asks)
        if !asks.isEmpty { lines.append(Strings.Apps.mayAskNote) }
        return lines
    }

    /// The install question's buttons, left to right as the dashboard shows
    /// them: Cancel, Install, and "I made this" when the file is from elsewhere.
    public static func installChoices(_ request: ProgramRequest, isSample: Bool) -> [RequestChoice] {
        [RequestAnswer.deny, RequestAnswer.install, RequestAnswer.installMine]
            .compactMap { RequestControls.choice($0, in: request, isSample: isSample) }
    }
}

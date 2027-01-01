import Foundation

public enum HostWireCoding {
    public static func decoder() -> JSONDecoder {
        let decoder = JSONDecoder()
        let dates = HostWireDates()
        decoder.dateDecodingStrategy = .custom { decoder in
            let text = try decoder.singleValueContainer().decode(String.self)
            guard let date = dates.date(from: text) else {
                throw DecodingError.dataCorruptedError(in: try decoder.singleValueContainer(), debugDescription: "not an RFC 3339 date")
            }
            return date
        }
        return decoder
    }

    public static func encoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        let dates = HostWireDates()
        encoder.dateEncodingStrategy = .custom { date, encoder in
            var container = encoder.singleValueContainer()
            try container.encode(dates.string(from: date))
        }
        return encoder
    }
}

/// The host's RFC 3339 dates, with or without fractional seconds. Make one per snapshot or page
/// and use it for every date in it: a formatter costs far more to make than to use, and one per
/// date kept the app busy enough to miss a quit.
final class HostWireDates: @unchecked Sendable {
    private let fractional = ISO8601DateFormatter()
    private let whole = ISO8601DateFormatter()

    init() {
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    }

    func date(from text: String) -> Date? {
        fractional.date(from: text) ?? whole.date(from: text)
    }

    func string(from date: Date) -> String {
        fractional.string(from: date)
    }
}

public struct WireSnapshot: Codable, Equatable, Sendable {
    public var v: Int
    public var rev: Int
    public var epoch: String
    public var host: WireHostState
    public var documents: [WireDocument]
    public var folders: [WireFolder]
    public var programs: [WireProgram]
    public var requests: [WireRequest]
    public var waiting: [WireWaitingItem]
    public var counts: WireCounts
    public var sync: WireSyncState
    public var update: WireUpdateState
    public var preferences: WirePreferences
    public var move: WireMove?
    /// How many edits Hyperclay Desktop saved aside. Nil from a host older than this round.
    public var recoveredChanges: Int?
    /// Who opens .htmlclay files on Windows and Linux. Nil on the Mac.
    public var fileTypes: WireFileTypes?
    /// The folders pages may read because the person allowed it. Nil from a host older than this round.
    public var readAccess: [WireReadAccess]?
    /// Documents with a stored Don't allow answer. Nil or omitted when empty.
    public var deniedDocuments: [String]?
    /// Every installed HTML file app. Nil from a host older than this round.
    public var installedApps: [WireInstalledApp]?
    /// What apps run now, oldest first. Nil from a host older than this round.
    public var runningNow: [WireRunningItem]?
    /// The pages the person answered about running commands. Nil from a host older than page commands.
    public var pageGrants: [WirePageGrant]? = nil
    /// The pages and apps the person answered about calling a background service. Nil from an older host.
    public var serviceGrants: [WireServiceGrant]? = nil
    /// New App writing a file, when one runs. Nil from a host older than this round.
    public var newApp: WireNewAppRun?
    /// A code for one line the panel shows about the apps. Nil when there is none.
    public var notice: String?
    /// What the offline copies take. Nil from a host older than this round.
    public var offline: WireOfflineState?
    /// True while the one-time banner saying installed HTML file apps replaced programs is due. Nil from a host older than this round.
    public var programsRetiredNotice: Bool?
    /// True while the one-time banner saying background services are being retired is due. Nil from an older host.
    public var servicesRetiredNotice: Bool? = nil
    /// The HTML files linked to agent sessions. Nil from a host older than this round.
    public var linkedFiles: [WireLinkedFile]?

    enum CodingKeys: String, CodingKey {
        case v, rev, epoch, host, documents, folders, programs, requests, waiting, counts, sync, update, preferences, move, recoveredChanges, fileTypes, readAccess, deniedDocuments, installedApps, runningNow, pageGrants, serviceGrants, newApp, notice, offline, programsRetiredNotice, servicesRetiredNotice, linkedFiles
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(v, forKey: .v)
        try container.encode(rev, forKey: .rev)
        try container.encode(epoch, forKey: .epoch)
        try container.encode(host, forKey: .host)
        try container.encode(documents, forKey: .documents)
        try container.encode(folders, forKey: .folders)
        try container.encode(programs, forKey: .programs)
        try container.encode(requests, forKey: .requests)
        try container.encode(waiting, forKey: .waiting)
        try container.encode(counts, forKey: .counts)
        try container.encode(sync, forKey: .sync)
        try container.encode(update, forKey: .update)
        try container.encode(preferences, forKey: .preferences)
        try container.encode(move, forKey: .move)
        try container.encodeIfPresent(recoveredChanges, forKey: .recoveredChanges)
        try container.encodeIfPresent(fileTypes, forKey: .fileTypes)
        try container.encodeIfPresent(readAccess, forKey: .readAccess)
        try container.encodeIfPresent(deniedDocuments, forKey: .deniedDocuments)
        try container.encodeIfPresent(installedApps, forKey: .installedApps)
        try container.encodeIfPresent(runningNow, forKey: .runningNow)
        try container.encodeIfPresent(pageGrants, forKey: .pageGrants)
        try container.encodeIfPresent(serviceGrants, forKey: .serviceGrants)
        try container.encodeIfPresent(newApp, forKey: .newApp)
        try container.encodeIfPresent(notice, forKey: .notice)
        try container.encodeIfPresent(offline, forKey: .offline)
        try container.encodeIfPresent(programsRetiredNotice, forKey: .programsRetiredNotice)
        try container.encodeIfPresent(servicesRetiredNotice, forKey: .servicesRetiredNotice)
        try container.encodeIfPresent(linkedFiles, forKey: .linkedFiles)
    }
}

public struct WireOfflineState: Codable, Equatable, Sendable {
    public var available: Bool
    public var bytes: Int64
    public var files: Int
}

public struct WireInstalledApp: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var path: String
    public var missing: Bool
    public var origin: String
    public var launcher: String
    public var kept: [WireKeptRoot]?
    public var never: [String]?
    public var activity: [WireAppActivity]?
    public var fullAccess: String?
    public var fullAccessTyped: Bool?
    public var follows: Bool?
    public var claimable: Bool?
    public var owner: String?
    public var codeState: String?
    public var clipboardReads: Int?
    public var allowed: [WireAllowedPower]?
    /// The answers about one exact command, newest first. Nil from an older host.
    public var commands: [WireAppCommand]? = nil
    public var shared: WireFolderShared?
    public var windowless: Bool?
    public var serviceName: String?
    public var serviceStatus: String?
    public var serviceSummary: String?
    public var serviceOps: [String]?
    public var serviceKeepRunning: Bool?
    public var serviceError: String?

    public init(id: String, name: String, path: String, missing: Bool = false, origin: String = "", launcher: String = "",
                kept: [WireKeptRoot]? = nil, never: [String]? = nil, activity: [WireAppActivity]? = nil,
                fullAccess: String? = nil, fullAccessTyped: Bool? = nil, follows: Bool? = nil, claimable: Bool? = nil,
                owner: String? = nil, codeState: String? = nil, clipboardReads: Int? = nil,
                allowed: [WireAllowedPower]? = nil, shared: WireFolderShared? = nil,
                windowless: Bool? = nil, serviceName: String? = nil, serviceStatus: String? = nil,
                serviceSummary: String? = nil, serviceOps: [String]? = nil, serviceKeepRunning: Bool? = nil,
                serviceError: String? = nil) {
        self.id = id; self.name = name; self.path = path; self.missing = missing; self.origin = origin
        self.launcher = launcher; self.kept = kept; self.never = never; self.activity = activity
        self.fullAccess = fullAccess; self.fullAccessTyped = fullAccessTyped; self.allowed = allowed
        self.follows = follows; self.claimable = claimable
        self.owner = owner; self.codeState = codeState; self.clipboardReads = clipboardReads; self.shared = shared
        self.windowless = windowless; self.serviceName = serviceName; self.serviceStatus = serviceStatus
        self.serviceSummary = serviceSummary; self.serviceOps = serviceOps; self.serviceKeepRunning = serviceKeepRunning
        self.serviceError = serviceError
    }

    enum CodingKeys: String, CodingKey {
        case id, name, path, missing, origin, launcher, kept, never, activity, fullAccess, fullAccessTyped, follows, claimable, owner, codeState, clipboardReads, allowed, commands, shared,
             windowless, serviceName, serviceStatus, serviceSummary, serviceOps, serviceKeepRunning, serviceError
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        name = try container.decode(String.self, forKey: .name)
        path = try container.decode(String.self, forKey: .path)
        missing = try container.decode(Bool.self, forKey: .missing)
        origin = try container.decode(String.self, forKey: .origin)
        launcher = try container.decodeIfPresent(String.self, forKey: .launcher) ?? ""
        kept = try container.decodeIfPresent([WireKeptRoot].self, forKey: .kept)
        never = try container.decodeIfPresent([String].self, forKey: .never)
        activity = try container.decodeIfPresent([WireAppActivity].self, forKey: .activity)
        fullAccess = try container.decodeIfPresent(String.self, forKey: .fullAccess)
        fullAccessTyped = try container.decodeIfPresent(Bool.self, forKey: .fullAccessTyped)
        follows = try container.decodeIfPresent(Bool.self, forKey: .follows)
        claimable = try container.decodeIfPresent(Bool.self, forKey: .claimable)
        owner = try container.decodeIfPresent(String.self, forKey: .owner)
        codeState = try container.decodeIfPresent(String.self, forKey: .codeState)
        clipboardReads = try container.decodeIfPresent(Int.self, forKey: .clipboardReads)
        allowed = try container.decodeIfPresent([WireAllowedPower].self, forKey: .allowed)
        commands = try container.decodeIfPresent([WireAppCommand].self, forKey: .commands)
        shared = try container.decodeIfPresent(WireFolderShared.self, forKey: .shared)
        windowless = try container.decodeIfPresent(Bool.self, forKey: .windowless)
        serviceName = try container.decodeIfPresent(String.self, forKey: .serviceName)
        serviceStatus = try container.decodeIfPresent(String.self, forKey: .serviceStatus)
        serviceSummary = try container.decodeIfPresent(String.self, forKey: .serviceSummary)
        serviceOps = try container.decodeIfPresent([String].self, forKey: .serviceOps)
        serviceKeepRunning = try container.decodeIfPresent(Bool.self, forKey: .serviceKeepRunning)
        serviceError = try container.decodeIfPresent(String.self, forKey: .serviceError)
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(id, forKey: .id)
        try container.encode(name, forKey: .name)
        try container.encode(path, forKey: .path)
        try container.encode(missing, forKey: .missing)
        try container.encode(origin, forKey: .origin)
        try container.encode(launcher, forKey: .launcher)
        try container.encodeIfPresent(kept, forKey: .kept)
        try container.encodeIfPresent(never, forKey: .never)
        try container.encodeIfPresent(activity, forKey: .activity)
        try container.encodeIfPresent(fullAccess, forKey: .fullAccess)
        try container.encodeIfPresent(fullAccessTyped, forKey: .fullAccessTyped)
        try container.encodeIfPresent(follows, forKey: .follows)
        try container.encodeIfPresent(claimable, forKey: .claimable)
        try container.encodeIfPresent(owner, forKey: .owner)
        try container.encodeIfPresent(codeState, forKey: .codeState)
        try container.encodeIfPresent(clipboardReads, forKey: .clipboardReads)
        try container.encodeIfPresent(allowed, forKey: .allowed)
        try container.encodeIfPresent(commands, forKey: .commands)
        try container.encode(shared, forKey: .shared)
        try container.encodeIfPresent(windowless, forKey: .windowless)
        try container.encodeIfPresent(serviceName, forKey: .serviceName)
        try container.encodeIfPresent(serviceStatus, forKey: .serviceStatus)
        try container.encodeIfPresent(serviceSummary, forKey: .serviceSummary)
        try container.encodeIfPresent(serviceOps, forKey: .serviceOps)
        try container.encodeIfPresent(serviceKeepRunning, forKey: .serviceKeepRunning)
        try container.encodeIfPresent(serviceError, forKey: .serviceError)
    }
}

public struct WireKeptRoot: Codable, Equatable, Sendable {
    public var root: String
    public var name: String
    public var path: String
    public var kind: String
}

public struct WireAppActivity: Codable, Equatable, Sendable {
    public var at: String
    public var kind: String
    public var power: String?
    public var root: String?
    public var reads: Int?
    public var writes: Int?
    public var trashed: Int?
    public var files: Int?
    public var engine: String?
    public var end: String?
    public var typed: Bool?
    public var follow: Bool?
    public var run: String?
    public var phase: String?
    public var argv: [String]?
    public var exit: Int?
    public var ms: Int64?
}

public struct WireAllowedPower: Codable, Equatable, Sendable {
    public var power: String
    public var scope: String?
}

public struct WireNewAppRun: Codable, Equatable, Sendable {
    public var sentence: String
    public var started: String
}

public struct WireAppCommand: Codable, Equatable, Sendable {
    public var id: String
    public var command: String
    public var dir: String
    public var answer: String
}

public struct WirePageGrant: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var path: String
    public var answer: String
    public var owner: String
    public var typed: Bool
    public var at: String
    public var command: String?
    public var dir: String?
    public var folder: Bool?
    public var tree: Bool?
}

public struct WireServiceGrant: Codable, Equatable, Sendable {
    public var id: String
    public var serviceID: String
    public var serviceName: String
    public var callerOrigin: String
    public var callerLabel: String
    public var answer: String
    public var at: String

    enum CodingKeys: String, CodingKey {
        case id, serviceID = "serviceId", serviceName, callerOrigin, callerLabel, answer, at
    }
}

public struct WireRunningItem: Codable, Equatable, Sendable {
    public var id: String
    public var appID: String
    public var appName: String
    public var kind: String
    public var engine: String?
    public var label: String?
    public var started: String
    public var stopNotice: Bool? = nil

    enum CodingKeys: String, CodingKey {
        case id, appID = "appId", appName, kind, engine, label, started, stopNotice
    }
}

public struct WireReadAccess: Codable, Equatable, Sendable {
    public var id: String
    public var folder: String
    public var place: String
    public var pages: [String]
}

public struct WireHostState: Codable, Equatable, Sendable {
    public var version: String
    public var os: String
    public var port: Int
    public var dashboardURL: String
    public var service: String
    public var stopped: Bool
    public var can: [String: Bool]
    public var appsAvailable: Bool? = nil
}

public struct WireDocument: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var place: String
    public var folderID: String?
    public var url: String
    public var openNow: Bool
    public var openedAt: Date?
    public var fileMissing: Bool
    public var versionsKept: Int

    enum CodingKeys: String, CodingKey {
        case id, name, place, folderID, url, openNow, openedAt, fileMissing, versionsKept
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(id, forKey: .id)
        try container.encode(name, forKey: .name)
        try container.encode(place, forKey: .place)
        try container.encode(folderID, forKey: .folderID)
        try container.encode(url, forKey: .url)
        try container.encode(openNow, forKey: .openNow)
        try container.encode(openedAt, forKey: .openedAt)
        try container.encode(fileMissing, forKey: .fileMissing)
        try container.encode(versionsKept, forKey: .versionsKept)
    }
}

public struct WireOrigin: Codable, Equatable, Sendable {
    public var kind: String
    public var username: String?
    public var team: String?
}

public struct WireFolder: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var path: String
    public var displayPath: String
    public var origin: WireOrigin
    public var parentID: String?
    public var trusted: Bool
    public var served: Bool
    public var synced: Bool
    public var address: String
    public var url: String
    public var state: String
    public var documentCount: Int
    public var storageBytes: Int
    public var sync: WireFolderSync
    public var can: WireFolderCan
    public var why: WireFolderWhy
    public var shared: WireFolderShared? = nil
    public var remoteSend: [WireFolderRemoteSend]? = nil
    public var remotePasskeys: [WireFolderRemotePasskey]? = nil

    enum CodingKeys: String, CodingKey {
        case id, name, path, displayPath, origin, parentID, trusted, served, synced, address, url, state, documentCount, storageBytes, sync, can, why, shared, remoteSend, remotePasskeys
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(id, forKey: .id)
        try container.encode(name, forKey: .name)
        try container.encode(path, forKey: .path)
        try container.encode(displayPath, forKey: .displayPath)
        try container.encode(origin, forKey: .origin)
        try container.encode(parentID, forKey: .parentID)
        try container.encode(trusted, forKey: .trusted)
        try container.encode(served, forKey: .served)
        try container.encode(synced, forKey: .synced)
        try container.encode(address, forKey: .address)
        try container.encode(url, forKey: .url)
        try container.encode(state, forKey: .state)
        try container.encode(documentCount, forKey: .documentCount)
        try container.encode(storageBytes, forKey: .storageBytes)
        try container.encode(sync, forKey: .sync)
        try container.encode(can, forKey: .can)
        try container.encode(why, forKey: .why)
        try container.encode(shared, forKey: .shared)
        try container.encodeIfPresent(remoteSend, forKey: .remoteSend)
        try container.encodeIfPresent(remotePasskeys, forKey: .remotePasskeys)
    }
}

public struct WireFolderShared: Codable, Equatable, Sendable {
    public var service: String
    public var on: Bool
}

public struct WireFolderRemoteSend: Codable, Equatable, Sendable {
    public var rel: String
    public var state: String
    public var code: String?
    public var waiting: Int
}

public struct WireFolderRemotePasskey: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var added: String
    public var trusted: Bool
    public var changed: Bool = false
    public var firstSeen: String = ""

    private enum CodingKeys: String, CodingKey {
        case id, name, added, trusted, changed, firstSeen
    }

    public init(id: String, name: String, added: String, trusted: Bool, changed: Bool = false, firstSeen: String = "") {
        self.id = id; self.name = name; self.added = added; self.trusted = trusted
        self.changed = changed; self.firstSeen = firstSeen
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        name = try container.decode(String.self, forKey: .name)
        added = try container.decode(String.self, forKey: .added)
        trusted = try container.decode(Bool.self, forKey: .trusted)
        changed = try container.decodeIfPresent(Bool.self, forKey: .changed) ?? false
        firstSeen = try container.decodeIfPresent(String.self, forKey: .firstSeen) ?? ""
    }
}

public struct WireFolderSync: Codable, Equatable, Sendable {
    public var state: String
    public var files: Int
    public var lastFinishedAt: Date?
    public var uploadedToday: Int
    public var downloadedToday: Int
    public var role: String?
    public var download: FirstDownload?
    public var setUpFailed: String?
    public var disksAway: [WireDiskAway]?

    enum CodingKeys: String, CodingKey {
        case state, files, lastFinishedAt, uploadedToday, downloadedToday, role, download, setUpFailed, disksAway
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(state, forKey: .state)
        try container.encode(files, forKey: .files)
        try container.encode(lastFinishedAt, forKey: .lastFinishedAt)
        try container.encode(uploadedToday, forKey: .uploadedToday)
        try container.encode(downloadedToday, forKey: .downloadedToday)
        try container.encodeIfPresent(role, forKey: .role)
        try container.encode(download, forKey: .download)
        try container.encodeIfPresent(disksAway, forKey: .disksAway)
    }
}

/// A disk or server mounted in a synced folder that is not there now.
public struct WireDiskAway: Codable, Equatable, Sendable {
    public var id: String
    public var folder: String
    public var files: Int
    public var replaced: Bool?
}

public struct WireFolderCan: Codable, Equatable, Sendable {
    public var serve: Bool
    public var stopServing: Bool
    public var sync: Bool
    public var stopSyncing: Bool
    public var stopTrusting: Bool
    public var merge: Bool
    public var openWorkspace: Bool
}

public struct WireFolderWhy: Codable, Equatable, Sendable {
    public var serve: WireReason?
    public var sync: WireReason?
    public var stopTrusting: WireReason?
    public var merge: WireReason?
}

public struct WireReason: Codable, Equatable, Sendable {
    public var code: String
    public var text: String
}

public struct WireProgram: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var path: String
    public var fileMissing: Bool
    public var allowedDocuments: [String]
    public var allTrustedFolders: Bool
    public var removedDocuments: [String]
    /// True for the programs Hyperclay Desktop ships. Nil from a host older than this round.
    public var builtin: Bool?
    /// Whether a built-in program is switched on. Nil from a host older than this round.
    public var on: Bool?
}

public struct WireRequest: Codable, Equatable, Sendable {
    public var id: String
    public var kind: String
    public var revision: Int
    public var documentID: String?
    public var document: String
    public var program: String
    public var folder: String
    public var path: String
    public var detail: String
    public var answers: [String]
    public var attention: Int?
    public var origin: String?
    public var owner: String? = nil
    public var mayAskFor: [String]?
    public var addresses: [String]? = nil
    public var clipboardBackground: Bool? = nil
    public var power: String?
    public var target: String?
    public var loads: [String]?
    public var codeChange: CodeChange?
    public var typed: Bool?
    public var action: String?
    public var dir: String? = nil
    public var fixes: [ScriptFix]?
    public var service: Bool?
    public var serviceName: String?
    public var serviceSummary: String?
    public var serviceOps: [String]?
    public var replaceService: String?
    public var preferFile: Bool?
    public var serviceWarning: String?
    public var aiRead: AIRead? = nil

    enum CodingKeys: String, CodingKey {
        case id, kind, revision, documentID, document, program, folder, path, detail, answers, attention, origin, owner,
             mayAskFor, addresses, clipboardBackground, power, target, loads, codeChange, typed, action, dir, fixes,
             service, serviceName, serviceSummary, serviceOps, replaceService, preferFile, serviceWarning, aiRead
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(id, forKey: .id)
        try container.encode(kind, forKey: .kind)
        try container.encode(revision, forKey: .revision)
        try container.encode(documentID, forKey: .documentID)
        try container.encode(document, forKey: .document)
        try container.encode(program, forKey: .program)
        try container.encode(folder, forKey: .folder)
        try container.encode(path, forKey: .path)
        try container.encode(detail, forKey: .detail)
        try container.encode(answers, forKey: .answers)
        try container.encodeIfPresent(attention, forKey: .attention)
        try container.encodeIfPresent(origin, forKey: .origin)
        try container.encodeIfPresent(owner, forKey: .owner)
        try container.encodeIfPresent(mayAskFor, forKey: .mayAskFor)
        try container.encodeIfPresent(addresses, forKey: .addresses)
        try container.encodeIfPresent(clipboardBackground, forKey: .clipboardBackground)
        try container.encodeIfPresent(power, forKey: .power)
        try container.encodeIfPresent(target, forKey: .target)
        try container.encodeIfPresent(loads, forKey: .loads)
        try container.encodeIfPresent(codeChange, forKey: .codeChange)
        try container.encodeIfPresent(typed, forKey: .typed)
        try container.encodeIfPresent(action, forKey: .action)
        try container.encodeIfPresent(dir, forKey: .dir)
        try container.encodeIfPresent(fixes, forKey: .fixes)
        try container.encodeIfPresent(service, forKey: .service)
        try container.encodeIfPresent(serviceName, forKey: .serviceName)
        try container.encodeIfPresent(serviceSummary, forKey: .serviceSummary)
        try container.encodeIfPresent(serviceOps, forKey: .serviceOps)
        try container.encodeIfPresent(replaceService, forKey: .replaceService)
        try container.encodeIfPresent(preferFile, forKey: .preferFile)
        try container.encodeIfPresent(serviceWarning, forKey: .serviceWarning)
        try container.encodeIfPresent(aiRead, forKey: .aiRead)
    }
}

public struct WireWaitingItem: Codable, Equatable, Sendable {
    public var id: String
    public var kind: String
    public var pane: String
    public var earnsDot: Bool
    public var seen: Bool
    public var title: String
    public var detail: String
    public var subjectID: String?

    enum CodingKeys: String, CodingKey {
        case id, kind, pane, earnsDot, seen, title, detail, subjectID
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(id, forKey: .id)
        try container.encode(kind, forKey: .kind)
        try container.encode(pane, forKey: .pane)
        try container.encode(earnsDot, forKey: .earnsDot)
        try container.encode(seen, forKey: .seen)
        try container.encode(title, forKey: .title)
        try container.encode(detail, forKey: .detail)
        try container.encode(subjectID, forKey: .subjectID)
    }
}

public struct WireCounts: Codable, Equatable, Sendable {
    public var total: Int
    public var byPane: [String: Int]
    public var dot: Bool
}

public struct WireSyncState: Codable, Equatable, Sendable {
    public var connected: Bool
    public var username: String
    public var keySuffix: String
    public var paused: Bool
    public var syncingFiles: Int
    public var offlineChanges: Int
    public var viewOnlyTeams: Int
    public var lastFinishedAt: Date?
    public var fullName: String
    /// "system" or "file"; nil from a host older than 08-sync.md 8.43.
    public var keyStore: String?
    /// Whether sync has ever been on. Nil from a host older than this round.
    public var everOn: Bool?
    /// The connected server's address and origin; nil for hyperclay.com.
    public var server: String?
    public var serverURL: String?

    enum CodingKeys: String, CodingKey {
        case connected, username, keySuffix, paused, syncingFiles, offlineChanges, viewOnlyTeams, lastFinishedAt, fullName, keyStore, everOn, server, serverURL
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(connected, forKey: .connected)
        try container.encode(username, forKey: .username)
        try container.encode(keySuffix, forKey: .keySuffix)
        try container.encode(paused, forKey: .paused)
        try container.encode(syncingFiles, forKey: .syncingFiles)
        try container.encode(offlineChanges, forKey: .offlineChanges)
        try container.encode(viewOnlyTeams, forKey: .viewOnlyTeams)
        try container.encode(lastFinishedAt, forKey: .lastFinishedAt)
        try container.encode(fullName, forKey: .fullName)
        try container.encodeIfPresent(keyStore, forKey: .keyStore)
        try container.encodeIfPresent(everOn, forKey: .everOn)
        try container.encodeIfPresent(server, forKey: .server)
        try container.encodeIfPresent(serverURL, forKey: .serverURL)
    }
}

public struct WireUpdateState: Codable, Equatable, Sendable {
    public var current: String
    public var ready: String?
    public var checkedAt: Date?
    public var automatic: Bool
    public var finishing: Bool
    /// A check is running now. Nil from a host older than this round.
    public var checking: Bool?
    /// Where to download a new version by hand. Nil from a host older than this round.
    public var downloadURL: String?
    /// The newer version being downloaded now (Windows and Linux). Nil from an older host.
    public var downloading: String?
    /// How the last finished check ended (Windows and Linux).
    public var lastCheck: WireUpdateCheck?

    enum CodingKeys: String, CodingKey {
        case current, ready, checkedAt, automatic, finishing, checking, downloadURL, downloading, lastCheck
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(current, forKey: .current)
        try container.encode(ready, forKey: .ready)
        try container.encode(checkedAt, forKey: .checkedAt)
        try container.encode(automatic, forKey: .automatic)
        try container.encode(finishing, forKey: .finishing)
        try container.encodeIfPresent(checking, forKey: .checking)
        try container.encodeIfPresent(downloadURL, forKey: .downloadURL)
        try container.encodeIfPresent(downloading, forKey: .downloading)
        try container.encode(lastCheck, forKey: .lastCheck)
    }
}

public struct WireUpdateCheck: Codable, Equatable, Sendable {
    public var at: Date
    /// latest, found or failed.
    public var result: String
}

public struct WireOfflinePolicy: Codable, Equatable, Sendable {
    public var mode: String
    public var space: String
    public var limited: Bool
    public var images: Bool
    public var video: Bool
    public var audio: Bool
    public var limitMB: Int

    public init(
        mode: String = "",
        space: String = "",
        limited: Bool = false,
        images: Bool = false,
        video: Bool = false,
        audio: Bool = false,
        limitMB: Int = 0
    ) {
        self.mode = mode
        self.space = space
        self.limited = limited
        self.images = images
        self.video = video
        self.audio = audio
        self.limitMB = limitMB
    }
}

public struct WirePreferences: Codable, Equatable, Sendable {
    public var openAtLogin: Bool
    public var openAtLoginChosen: Bool
    public var aiEditing: Bool
    public var appearance: String
    public var yourName: String
    public var useName: Bool
    /// The AI tool AI editing uses. Nil from a host older than this round.
    public var aiEditTool: String?
    /// The AI tools this Mac has. Nil from a host older than this round.
    public var aiEditTools: [WireAIEditTool]?
    /// Whether a document's menu offers to install it as an app. Nil from an older host.
    public var htmlFileApps: Bool?
    /// Whether Hyperclay Desktop keeps offline copies. Nil from a host older than this round.
    public var offlineCopies: Bool?
    /// What offline copies keep while they are on. Nil from a host older than this round.
    public var offlinePolicy: WireOfflinePolicy?
    /// Whether HTML files may send to agent sessions. Nil from a host older than this round.
    public var agentSessions: Bool?
    /// Whether installing an app from elsewhere starts an AI read of it. Nil from an older host, or off.
    public var aiReadApps: Bool?
    /// Whether the danger switch is on. Nil from a host older than this round.
    public var dangerApps: Bool?
}

public struct WireLinkedFile: Codable, Equatable, Sendable {
    public var id: String
    public var path: String
    public var name: String
    public var kind: String
    public var programLabel: String
    public var sessionLabel: String
    public var createdAt: String
}

public struct WireAIEditTool: Codable, Equatable, Sendable {
    public var id: String
    public var custom: Bool?
    public var found: Bool?
    public var model: String?
    public var defaultModel: String?
    public var models: [String]?
    public var effort: String?
    public var defaultEffort: String?
    public var efforts: [String]?
    public var modelEfforts: [String: [String]]?
    public var command: String?
}

public struct WireFileTypes: Codable, Equatable, Sendable {
    public var managed: Bool?
    public var defaultApp: String?
    public var htmlOpenWith: Bool?
    public var stopped: Bool?

    enum CodingKeys: String, CodingKey {
        case managed, htmlOpenWith, stopped
        case defaultApp = "default"
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encodeIfPresent(managed, forKey: .managed)
        try container.encodeIfPresent(defaultApp, forKey: .defaultApp)
        try container.encodeIfPresent(htmlOpenWith, forKey: .htmlOpenWith)
        try container.encodeIfPresent(stopped, forKey: .stopped)
    }
}

public struct WireMove: Codable, Equatable, Sendable {
    public var state: String
    public var folders: [WireMoveFolder]
    public var localRunning: Bool?
    public var needsKey: Bool?
}

public struct WireMoveFolder: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var port: Int
    public var address: String
    public var synced: Bool?
    public var skip: String?
}

public struct WireEvent: Decodable, Sendable {
    public var type: String
    public var rev: Int?
    public var snapshot: WireSnapshot?
    public var reason: String?
    // A notice frame's fields (08-sync.md contract C6).
    public var id: String?
    public var kind: String?
    public var folderID: String?
    public var name: String?
    public var detail: String?
}

public struct WireActionList: Codable {
    public var v: Int
    public var actions: [WireAction]
}

public struct WireAction: Codable, Equatable, Sendable {
    public var type: String
    public var `class`: String
}

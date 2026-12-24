import Foundation

/// One folder page switch: the value it shows, whether the host would move it,
/// and the host's reason when it would not.
public struct FolderToggle: Equatable, Sendable {
    public let value: Bool
    public let enabled: Bool
    public let note: String?

    public init(value: Bool, enabled: Bool, note: String? = nil) {
        self.value = value
        self.enabled = enabled
        self.note = note
    }
}

/// The question a shared switch asks before it turns off.
public struct SharedOffQuestion: Equatable, Sendable {
    public let title: String
    public let message: String
    public let confirm: String
}

/// The host action types a page or panel asks about, so no view writes them as text.
public enum HostActionType {
    public static let appOpenRecoveredChanges = "app.openRecoveredChanges"
    public static let appRevealLog = "app.revealLog"
    public static let appOpen = "app.open"
    public static let appReveal = "app.reveal"
    public static let appRevealFile = "app.revealFile"
    public static let appRename = "app.rename"
    public static let appUninstall = "app.uninstall"
    public static let appLocate = "app.locate"
    public static let appRemoveFolder = "app.removeFolder"
    public static let appRemoveCommand = "app.removeCommand"
    public static let appSetAskAI = "app.setAskAI"
    public static let appSetShared = "app.setShared"
    public static let appsSetDanger = "apps.setDanger"
    public static let appAllowAsking = "app.allowAsking"
    public static let appRevokeAll = "app.revokeAll"
    public static let appRevokePower = "app.revokePower"
    public static let appUnfollow = "app.unfollow"
    public static let appClaimFile = "app.claimFile"
    public static let appClearActivity = "app.clearActivity"
    public static let appStop = "app.stop"
    public static let appNew = "app.new"
    public static let appNewStop = "app.newStop"
    public static let appInstall = "app.install"
    public static let pageRevoke = "page.revoke"
    public static let setPort = "host.setPort"
    public static let relinkFolder = "folder.relink"
    public static let setSynced = "folder.setSynced"
    public static let setShared = "folder.setShared"
    public static let setRemoteSend = "folder.setRemoteSend"
    public static let setRemotePasskey = "folder.setRemotePasskey"
    public static let merge = "folder.merge"
    public static let reveal = "folder.reveal"
    public static let documentOpen = "document.open"
    public static let documentReveal = "document.reveal"
    public static let documentForget = "document.forget"
    public static let documentExport = "document.export"
    public static let documentDownload = "document.download"
    public static let documentRecover = "document.recover"
    public static let documentVersions = "document.versions"
    public static let updateStart = "update.start"
    public static let syncSetPaused = "sync.setPaused"
    public static let syncRevealLog = "sync.revealLog"
    public static let conflictResolve = "conflict.resolve"
    public static let folderResolveRemoval = "folder.resolveRemoval"
    public static let requestAnswer = "request.answer"
    public static let programRemoveAccess = "program.removeAccess"
    public static let programRemoveAllAccess = "program.removeAllAccess"
    public static let readAccessRemove = "readAccess.remove"
    public static let programAskAgain = "program.askAgain"
    public static let syncConnect = "sync.connect"
    public static let syncDisconnect = "sync.disconnect"
    public static let serviceRestart = "service.restart"
    public static let appStopService = "app.stopService"
    public static let appRestartService = "app.restartService"
    public static let serviceGrantRemove = "serviceGrant.remove"
    public static let prefsSet = "prefs.set"
    public static let offlineClear = "offline.clear"
    public static let agentUnlink = "agent.unlink"
    public static let agentUnlinkAll = "agent.unlinkAll"
}

/// The folder page's decisions, away from the views: what each switch shows and
/// whether the host allows the move. A folder with no `can` is sample data, and
/// every move is allowed there.
public enum StopTrustingDecision: Equatable, Sendable {
    case immediate
    case confirmSync
}

public enum FolderControls {
    public static func stopTrustingDecision(for folder: Folder) -> StopTrustingDecision {
        folder.synced ? .confirmSync : .immediate
    }

    public static func canRelink(_ snapshot: HostSnapshot) -> Bool {
        snapshot.hostCan(HostActionType.relinkFolder)
    }

    public static func trusted(folder: Folder) -> FolderToggle {
        let enabled = folder.can?.stopTrusting ?? true
        return FolderToggle(value: folder.onThisMac,
                            enabled: enabled,
                            note: enabled ? nil : reason(folder.why.stopTrusting))
    }

    public static func served(folder: Folder, pending: HostAction?) -> FolderToggle {
        let value = servedValue(folder, pending: pending)
        let enabled = folder.served ? (folder.can?.stopServing ?? true) : (folder.can?.serve ?? true)
        return FolderToggle(value: value,
                            enabled: enabled,
                            note: enabled ? nil : reason(folder.why.serve))
    }

    public static func synced(folder: Folder, pending: HostAction?, hostCan: Bool) -> FolderToggle {
        let value = syncedValue(folder, pending: pending)
        let enabled = folder.synced ? (folder.can?.stopSyncing ?? true) : (folder.can?.sync ?? true)
        return FolderToggle(value: value,
                            enabled: enabled && hostCan,
                            note: enabled ? nil : reason(folder.why.sync))
    }

    /// A shared switch, or nil when nothing shares the folder. A pending move
    /// shows until the next snapshot; the switch moves only when the host offers it.
    public static func shared(_ shared: FolderShared?, pending: HostAction?, hostCan: Bool) -> FolderToggle? {
        guard let shared else { return nil }
        var value = shared.on
        switch pending {
        case let .setShared(_, on)?: value = on
        case let .setAppShared(_, on)?: value = on
        default: break
        }
        return FolderToggle(value: value, enabled: hostCan)
    }

    /// A folder's switch for Send from hyperclay.com, with the line under it. A
    /// pending move shows until the next snapshot; the switch moves only when
    /// the host offers it.
    public static func remoteSend(_ entry: FolderRemoteSend, pending: HostAction?, hostCan: Bool) -> FolderToggle {
        var value = entry.state != FolderRemoteSendState.off
        if case let .setRemoteSend(_, _, on)? = pending { value = on }
        var parts: [String] = []
        if entry.state == FolderRemoteSendState.settingUp { parts.append(Strings.FolderPage.remoteSendSettingUp) }
        if entry.state == FolderRemoteSendState.error {
            switch entry.code {
            case "nested_folder"?: parts.append(Strings.FolderPage.remoteSendNested)
            case "not_eligible"?: parts.append(Strings.FolderPage.remoteSendNotEligible)
            case "remote_send_off"?, "http-404"?: parts.append(Strings.FolderPage.remoteSendUnavailable)
            default: parts.append(Strings.FolderPage.remoteSendError)
            }
        }
        if entry.waiting > 0 { parts.append(Strings.FolderPage.remoteSendWaiting(entry.waiting)) }
        return FolderToggle(value: value, enabled: hostCan, note: parts.isEmpty ? nil : parts.joined(separator: " · "))
    }

    /// A passkey's Trust switch, with the day it was added under it. A pending
    /// move shows until the next snapshot; the switch moves only when the host
    /// offers it.
    public static func remotePasskey(_ key: FolderRemotePasskey, pending: HostAction?, hostCan: Bool) -> FolderToggle {
        var value = key.trusted
        if case let .setRemotePasskey(_, _, on, _)? = pending { value = on }
        var parts: [String] = []
        if key.changed {
            parts.append(Strings.FolderPage.remotePasskeyChanged)
        } else {
            if let added = FolderHistoryText.date(key.added) {
                parts.append(Strings.FolderPage.remotePasskeyAdded(DateFormatter.localizedString(from: added, dateStyle: .medium, timeStyle: .none)))
            }
            if let seen = FolderHistoryText.date(key.firstSeen) {
                parts.append(Strings.FolderPage.remotePasskeyFirstSeen(DateFormatter.localizedString(from: seen, dateStyle: .medium, timeStyle: .none)))
            }
        }
        return FolderToggle(value: value, enabled: hostCan, note: parts.isEmpty ? nil : parts.joined(separator: " · "))
    }

    /// The question before a shared switch moves, or nil when it moves at once.
    /// Turning one off asks first, as the host does on Windows and Linux;
    /// turning one on runs at once.
    public static func questionBeforeShared(on: Bool, folderPath: String, service: String) -> SharedOffQuestion? {
        on ? nil : sharedOffQuestion(folderPath: folderPath, service: service)
    }

    /// The question before a shared switch turns off.
    public static func sharedOffQuestion(folderPath: String, service: String) -> SharedOffQuestion {
        SharedOffQuestion(title: Strings.FolderPage.sharedOffTitle,
                          message: Strings.FolderPage.sharedOffMessage(folderPath, service),
                          confirm: Strings.FolderPage.sharedOffConfirm)
    }

    public static func showsMerge(child: Folder, hostCan: Bool) -> Bool {
        (child.can?.merge ?? true) && hostCan
    }

    private static func servedValue(_ folder: Folder, pending: HostAction?) -> Bool {
        if case let .setServed(_, on)? = pending { return on }
        return folder.served
    }

    private static func syncedValue(_ folder: Folder, pending: HostAction?) -> Bool {
        if case let .setSynced(_, on)? = pending { return on }
        return folder.synced
    }

    private static func reason(_ why: HostReason?) -> String? {
        guard let text = why?.text, !text.isEmpty else { return nil }
        return text
    }
}

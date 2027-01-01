import Foundation

public enum WireValue: Equatable, Sendable, Encodable {
    case string(String), bool(Bool), int(Int), strings([String]), offlinePolicy(OfflinePolicy)

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case let .string(value): try container.encode(value)
        case let .bool(value): try container.encode(value)
        case let .int(value): try container.encode(value)
        case let .strings(value): try container.encode(value)
        case let .offlinePolicy(value): try container.encode(value)
        }
    }
}

public struct WireActionRequest: Equatable, Sendable {
    public let type: String
    public let args: [String: WireValue]
}

public enum HostActionWire {
    public static func wire(_ action: HostAction) -> WireActionRequest? {
        switch action {
        case let .setServed(folderID, on):
            return WireActionRequest(type: on ? "folder.serve" : "folder.stopServing", args: ["id": .string(folderID)])
        case let .serveFolder(path, name, shared):
            var args: [String: WireValue] = ["path": .string(path), "name": .string(name)]
            if shared { args["shared"] = .bool(true) }
            return WireActionRequest(type: "folder.serve", args: args)
        case let .setShared(folderID, on):
            return WireActionRequest(type: HostActionType.setShared, args: ["id": .string(folderID), "on": .bool(on)])
        case let .setRemoteSend(folderID, rel, on):
            return WireActionRequest(type: HostActionType.setRemoteSend, args: ["id": .string(folderID), "rel": .string(rel), "on": .bool(on)])
        case let .setRemotePasskey(folderID, key, on, confirmed):
            var args: [String: WireValue] = ["id": .string(folderID), "key": .string(key), "on": .bool(on)]
            if confirmed { args["confirmed"] = .bool(true) }
            return WireActionRequest(type: HostActionType.setRemotePasskey, args: args)
        case let .setSynced(folderID, on):
            return WireActionRequest(type: "folder.setSynced", args: ["id": .string(folderID), "on": .bool(on)])
        case let .stopTrusting(folderID, confirmed, force):
            var args: [String: WireValue] = ["id": .string(folderID)]
            if confirmed { args["confirmed"] = .bool(true) }
            if force { args["force"] = .bool(true) }
            return WireActionRequest(type: "folder.stopTrusting", args: args)
        case let .mergeIntoParent(folderID):
            return WireActionRequest(type: "folder.merge", args: ["id": .string(folderID)])
        case let .trustFolder(_, path, acknowledged):
            return WireActionRequest(type: "folder.trust", args: ["path": .string(path), "acknowledged": .strings(acknowledged)])
        case let .setUpTeamFolder(folderID, path, existing, confirmed):
            var args: [String: WireValue] = ["id": .string(folderID)]
            if !path.isEmpty { args["path"] = .string(path) }
            if existing { args["existing"] = .bool(true) }
            if confirmed { args["confirmed"] = .bool(true) }
            return WireActionRequest(type: "folder.setUpTeam", args: args)
        case let .resolveConflict(id, path, keep):
            return WireActionRequest(type: HostActionType.conflictResolve, args: ["id": .string(id), "path": .string(path), "keep": .string(keep)])
        case let .resolveRemoval(id, key, choice):
            return WireActionRequest(type: HostActionType.folderResolveRemoval, args: ["id": .string(id), "key": .string(key), "choice": .string(choice)])
        case let .revealFolder(id):
            return WireActionRequest(type: "folder.reveal", args: ["id": .string(id)])
        case let .copyAddress(folderID):
            return WireActionRequest(type: "folder.copyAddress", args: ["id": .string(folderID)])
        case let .openApp(id):
            return WireActionRequest(type: HostActionType.appOpen, args: ["id": .string(id)])
        case let .revealApp(id):
            return WireActionRequest(type: HostActionType.appReveal, args: ["id": .string(id)])
        case let .revealAppFile(id):
            return WireActionRequest(type: HostActionType.appRevealFile, args: ["id": .string(id)])
        case let .renameApp(id, name):
            return WireActionRequest(type: HostActionType.appRename, args: ["id": .string(id), "name": .string(name)])
        case let .uninstallApp(id):
            return WireActionRequest(type: HostActionType.appUninstall, args: ["id": .string(id)])
        case let .locateApp(id, path):
            return WireActionRequest(type: HostActionType.appLocate, args: ["id": .string(id), "path": .string(path)])
        case let .removeFolder(id, root):
            return WireActionRequest(type: HostActionType.appRemoveFolder, args: ["id": .string(id), "root": .string(root)])
        case let .removeCommand(id, key):
            return WireActionRequest(type: HostActionType.appRemoveCommand, args: ["id": .string(id), "key": .string(key)])
        case let .setAskAI(id, on):
            return WireActionRequest(type: HostActionType.appSetAskAI, args: ["id": .string(id), "on": .bool(on)])
        case let .setAppShared(id, on):
            return WireActionRequest(type: HostActionType.appSetShared, args: ["id": .string(id), "on": .bool(on)])
        case let .allowAsking(id, power):
            return WireActionRequest(type: HostActionType.appAllowAsking, args: ["id": .string(id), "power": .string(power)])
        case let .revokeAll(id):
            return WireActionRequest(type: HostActionType.appRevokeAll, args: ["id": .string(id)])
        case let .revokePower(id, key):
            return WireActionRequest(type: HostActionType.appRevokePower, args: ["id": .string(id), "key": .string(key)])
        case let .unfollow(id):
            return WireActionRequest(type: HostActionType.appUnfollow, args: ["id": .string(id)])
        case let .claimFile(id):
            return WireActionRequest(type: HostActionType.appClaimFile, args: ["id": .string(id)])
        case let .clearActivity(id):
            return WireActionRequest(type: HostActionType.appClearActivity, args: ["id": .string(id)])
        case let .stopRun(id, run):
            return WireActionRequest(type: HostActionType.appStop, args: ["id": .string(id), "run": .string(run)])
        case let .revokePage(id):
            return WireActionRequest(type: HostActionType.pageRevoke, args: ["id": .string(id)])
        case let .newApp(prompt, folder):
            if let folder {
                return WireActionRequest(type: HostActionType.appNew, args: ["prompt": .string(prompt), "folder": .string(folder)])
            }
            return WireActionRequest(type: HostActionType.appNew, args: ["prompt": .string(prompt)])
        case .stopNewApp:
            return WireActionRequest(type: HostActionType.appNewStop, args: [:])
        case let .installApp(path):
            return WireActionRequest(type: HostActionType.appInstall, args: ["path": .string(path)])
        case let .openDocument(id):
            return WireActionRequest(type: "document.open", args: ["id": .string(id)])
        case let .revealDocument(id):
            return WireActionRequest(type: "document.reveal", args: ["id": .string(id)])
        case let .forgetDocument(id):
            return WireActionRequest(type: "document.forget", args: ["id": .string(id)])
        case let .exportDocument(id):
            return WireActionRequest(type: "document.export", args: ["id": .string(id)])
        case let .downloadDocument(id):
            return WireActionRequest(type: "document.download", args: ["id": .string(id)])
        case let .recoverDocument(id, destination):
            return WireActionRequest(type: "document.recover", args: ["id": .string(id), "destination": .string(destination)])
        case let .openVersions(id):
            return WireActionRequest(type: "document.versions", args: ["id": .string(id)])
        case .openRecoveredChanges:
            return WireActionRequest(type: "app.openRecoveredChanges", args: [:])
        case .revealLog:
            return WireActionRequest(type: "app.revealLog", args: [:])
        case let .setPort(port, confirmed):
            return WireActionRequest(type: "host.setPort", args: confirmed ? ["port": .int(port), "confirmed": .bool(true)] : ["port": .int(port)])
        case let .setAIEditTool(tool):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("aiEditTool"), "value": .string(tool)])
        case let .setAIEditModel(tool, model):
            return WireActionRequest(type: "aiEdit.setModel", args: ["tool": .string(tool), "model": .string(model)])
        case let .setAIEditEffort(tool, effort):
            return WireActionRequest(type: "aiEdit.setEffort", args: ["tool": .string(tool), "effort": .string(effort)])
        case let .setAIEditCustom(command):
            return WireActionRequest(type: "aiEdit.setCustom", args: ["command": .string(command)])
        case .checkForUpdates:
            return WireActionRequest(type: "update.check", args: [:])
        case .makeDefaultFileType:
            return WireActionRequest(type: "fileTypes.makeDefault", args: [:])
        case let .setHTMLOpenWith(on):
            return WireActionRequest(type: "fileTypes.setHTMLOpenWith", args: ["on": .bool(on)])
        case .stopOpeningFiles:
            return WireActionRequest(type: "fileTypes.stopOpening", args: [:])
        case let .openFile(path):
            return WireActionRequest(type: "file.open", args: ["path": .string(path)])
        case let .openDashboard(route):
            return WireActionRequest(type: "dashboard.open", args: route.isEmpty ? [:] : ["route": .string(route)])
        case let .openSettings(pane):
            return WireActionRequest(type: "app.openSettings", args: pane.map { ["pane": .string($0.rawValue)] } ?? [:])
        case let .showRequest(requestID):
            return WireActionRequest(type: "request.show", args: ["id": .string(requestID)])
        case let .answer(requestID, revision, answer, path, text):
            var args: [String: WireValue] = ["id": .string(requestID), "revision": .int(revision), "answer": .string(answer)]
            if !path.isEmpty { args["path"] = .string(path) }
            if !text.isEmpty { args["text"] = .string(text) }
            return WireActionRequest(type: "request.answer", args: args)
        case let .setSyncPaused(paused):
            return WireActionRequest(type: "sync.setPaused", args: ["paused": .bool(paused)])
        case let .connect(username, key, server):
            var args: [String: WireValue] = ["username": .string(username), "key": .string(key)]
            if !server.isEmpty { args["server"] = .string(server) }
            return WireActionRequest(type: "sync.connect", args: args)
        case .disconnect:
            return WireActionRequest(type: "sync.disconnect", args: [:])
        case .revealSyncLog:
            return WireActionRequest(type: HostActionType.syncRevealLog, args: [:])
        case let .setOpenAtLogin(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("openAtLogin"), "value": .bool(on)])
        case let .setAIEditing(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("aiEditing"), "value": .bool(on)])
        case let .setHTMLFileApps(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("htmlFileApps"), "value": .bool(on)])
        case let .setAIReadApps(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("aiReadApps"), "value": .bool(on)])
        case let .setDangerApps(on):
            return WireActionRequest(type: HostActionType.appsSetDanger, args: ["on": .bool(on)])
        case .dismissProgramsRetiredNotice:
            return WireActionRequest(type: "prefs.set", args: ["key": .string("programsRetiredNotice"), "value": .bool(true)])
        case .dismissServicesRetiredNotice:
            return WireActionRequest(type: "prefs.set", args: ["key": .string("servicesRetiredNotice"), "value": .bool(true)])
        case let .setOfflineCopies(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("offlineCopies"), "value": .bool(on)])
        case let .setAgentSessions(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("agentSessions"), "value": .bool(on)])
        case let .unlinkAgentFile(id):
            return WireActionRequest(type: HostActionType.agentUnlink, args: ["id": .string(id)])
        case .unlinkAllAgentFiles:
            return WireActionRequest(type: HostActionType.agentUnlinkAll, args: [:])
        case let .setOfflinePolicy(policy):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("offlinePolicy"), "value": .offlinePolicy(policy)])
        case .clearOfflineCopies:
            return WireActionRequest(type: HostActionType.offlineClear, args: [:])
        case let .setUseName(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("useName"), "value": .bool(on)])
        case let .setAutoUpdate(on):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("autoUpdate"), "value": .bool(on)])
        case let .setYourName(name):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("yourName"), "value": .string(name)])
        case let .setAppearance(appearance):
            return WireActionRequest(type: "prefs.set", args: ["key": .string("appearance"), "value": .string(appearance.rawValue)])
        case let .removeProgramAccess(programID, document):
            return WireActionRequest(type: "program.removeAccess", args: ["programID": .string(programID), "documentID": .string(document)])
        case let .removeAllProgramAccess(programID):
            return WireActionRequest(type: "program.removeAllAccess", args: ["programID": .string(programID)])
        case let .removeReadAccess(id):
            return WireActionRequest(type: HostActionType.readAccessRemove, args: ["id": .string(id)])
        case let .relinkFolder(folderID, path, acknowledged):
            return WireActionRequest(type: "folder.relink", args: ["id": .string(folderID), "path": .string(path), "acknowledged": .strings(acknowledged)])
        case let .askProgramAgain(programID, documentID):
            return WireActionRequest(type: "program.askAgain", args: ["programID": .string(programID), "documentID": .string(documentID)])
        case .startUpdate:
            return WireActionRequest(type: "update.start", args: [:])
        case let .updatePrepared(version):
            return WireActionRequest(type: "update.prepared", args: ["version": .string(version)])
        // The app restarts the Go process itself, so this sends nothing.
        case .restartHost:
            return nil
        case .restartService:
            return WireActionRequest(type: "service.restart", args: [:])
        case let .stopService(id):
            return WireActionRequest(type: HostActionType.appStopService, args: ["id": .string(id)])
        case let .restartHeadlessService(id):
            return WireActionRequest(type: HostActionType.appRestartService, args: ["id": .string(id)])
        case let .removeServiceGrant(id):
            return WireActionRequest(type: HostActionType.serviceGrantRemove, args: ["id": .string(id)])
        case let .moveFromLocal(folderIDs):
            return WireActionRequest(type: "move.start", args: ["folderIDs": .strings(folderIDs)])
        case .quitLocal:
            return WireActionRequest(type: "move.quitLocal", args: [:])
        case let .markSeen(waitingIDs):
            return WireActionRequest(type: "waiting.markSeen", args: ["ids": .strings(waitingIDs)])
        case let .quit(force):
            return WireActionRequest(type: "host.quit", args: force ? ["force": .bool(true)] : [:])
        case .connectSample, .finishUpdate:
            return nil
        }
    }

    private struct Body: Encodable {
        let id: String
        let type: String
        let args: [String: WireValue]?
    }

    public static func body(id: String, _ action: WireActionRequest) throws -> Data {
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        return try encoder.encode(Body(id: id, type: action.type, args: action.args.isEmpty ? nil : action.args))
    }
}

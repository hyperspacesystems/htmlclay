import Foundation

public enum ServeRules {
    public static func addressName(_ address: String) -> String {
        address.components(separatedBy: ".").first ?? ""
    }
    public static func defaultName(for path: String) -> String {
        let base = (path as NSString).lastPathComponent.lowercased()
        var out = ""
        var pendingHyphen = false
        for scalar in base.unicodeScalars {
            let isLower = scalar.value >= 0x61 && scalar.value <= 0x7A
            let isDigit = scalar.value >= 0x30 && scalar.value <= 0x39
            if isLower || isDigit {
                if pendingHyphen && !out.isEmpty {
                    if out.count >= 39 { break }
                    out.append("-")
                }
                pendingHyphen = false
                out.append(Character(scalar))
                if out.count >= 40 { break }
            } else if !out.isEmpty {
                pendingHyphen = true
            }
        }
        while out.last == "-" { out.removeLast() }
        return out.isEmpty ? "folder" : out
    }
    public static func address(for name: String) -> String {
        name.lowercased() + SampleReducer.addressSuffix
    }
    public static func path(folderID: String?, pick: Int, in snapshot: HostSnapshot) -> String {
        if let folderID, let folder = snapshot.folder(folderID) { return folder.path }
        return SampleData.servePaths[pick % SampleData.servePaths.count]
    }
    public static func firstPick(in snapshot: HostSnapshot) -> Int {
        SampleData.servePaths.firstIndex { pathProblem($0, folderID: nil, in: snapshot) == nil } ?? 0
    }
    public static func startName(folderID: String?, in snapshot: HostSnapshot) -> String {
        if let folderID, let folder = snapshot.folder(folderID) {
            let current = addressName(folder.address)
            return current.isEmpty ? defaultName(for: folder.path) : current
        }
        return defaultName(for: path(folderID: nil, pick: firstPick(in: snapshot), in: snapshot))
    }
    public static func pathProblem(_ path: String, folderID: String?, in snapshot: HostSnapshot) -> String? {
        if snapshot.localMoveOffer && SampleData.hyperclayLocalPaths.contains(path) { return Strings.ServeSheet.localStillServing }
        for folder in snapshot.folders where folder.served && folder.id != folderID && !folder.path.isEmpty {
            if folder.path == path { return Strings.ServeSheet.alreadyServed(folder.name) }
            if path.hasPrefix(folder.path + "/") { return Strings.ServeSheet.insideServed(folder.name) }
        }
        return nil
    }
    public static func nameProblem(_ name: String, folderID: String?, in snapshot: HostSnapshot) -> String? {
        let wanted = name.lowercased()
        guard !wanted.isEmpty else { return nil }
        let taken = snapshot.folders.contains { $0.id != folderID && $0.served && addressName($0.address) == wanted }
        return taken ? Strings.Sheets.taken(name) : nil
    }
    public static func canServe(path: String, name: String, folderID: String?, in snapshot: HostSnapshot) -> Bool {
        !name.isEmpty && pathProblem(path, folderID: folderID, in: snapshot) == nil && nameProblem(name, folderID: folderID, in: snapshot) == nil
    }
}

/// The refusals a person can simply try again: the host was not there, or it was
/// interrupted. Those keep the sheet's button live; anything else keeps the sheet open.
public enum SheetRules {
    public static func isRetryable(_ refusal: HostRefusal) -> Bool {
        refusal.retryable || ["interrupted", "unreachable", "host-error"].contains(refusal.code)
    }
}

public enum MoveRules {
    public static func ordered(_ folders: [MoveFolderInfo], checked: Set<String>) -> [String] {
        folders.map(\.id).filter { checked.contains($0) }
    }
    /// The key is asked for only when a folder syncs and the app has no working key.
    public static func canMove(blockers: MoveBlockers, checked: Set<String>, key: String) -> Bool {
        !blockers.localRunning && !checked.isEmpty && (!blockers.needsKey || !key.isEmpty)
    }
}

public enum TrustRules {
    /// The host's code for a folder inside a trusted folder: the one trust warning the person has to accept.
    public static let insideTrusted = "inside-trusted"
    public static func isMainFolder(_ path: String) -> Bool {
        Strings.Request.mainFolders.contains(path)
    }
    public static func trustedInside(_ path: String, in snapshot: HostSnapshot) -> Int {
        snapshot.localFolders.filter { $0.path.hasPrefix(path + "/") }.count
    }
    public static func firstPick(in snapshot: HostSnapshot) -> TrustCandidate? {
        SampleData.trustCandidates.first { candidate in !snapshot.folders.contains { $0.path == candidate.path } }
    }
    public static func pick(after path: String, in snapshot: HostSnapshot) -> TrustCandidate? {
        SampleData.trustCandidates.first { candidate in
            candidate.path != path && !isMainFolder(candidate.path) && !snapshot.folders.contains { $0.path == candidate.path }
        }
    }
}

public enum ConnectRules {
    public static func accepts(_ key: String) -> Bool {
        key.hasPrefix("hcsk_") && key.count >= 12
    }

    public static let hyperclay = "hyperclay.com"

    /// A server's origin as a person types it: https is understood.
    static func typed(_ origin: String) -> String {
        if origin.isEmpty { return hyperclay }
        return origin.hasPrefix("https://") ? String(origin.dropFirst("https://".count)) : origin
    }

    /// The address of what was typed, or nil when it is none. The host decides what
    /// it connects to (parseSyncServer); this only finds the page with the keys.
    static func address(_ server: String) -> URLComponents? {
        let text = server.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let parts = URLComponents(string: text.contains("://") ? text : "https://" + text),
              let host = parts.host?.lowercased(), !host.isEmpty, parts.user == nil, ["https", "http"].contains(parts.scheme) else { return nil }
        var address = URLComponents()
        address.scheme = parts.scheme
        address.host = host
        address.port = parts.port
        return address
    }

    static func name(server: String) -> String {
        guard let address = address(server), let host = address.host, host != hyperclay, host != "www." + hyperclay else { return "" }
        return address.port.map { "\(host):\($0)" } ?? host
    }

    static func keyPage(server: String) -> URL? {
        guard var address = address(server) else { return nil }
        if name(server: server).isEmpty { return URL(string: Strings.Connect.keyPageURL) }
        address.path = "/sync-keys"
        return address.url
    }
}

public enum TeamSetupRules {
    public static func samplePaths(for folder: Folder) -> [String] {
        ["~/hyperclay/" + folder.name, "~/Documents", "~/hyperclay/panphora/" + ServeRules.defaultName(for: folder.name)]
    }
    public static func address(for folder: Folder) -> String {
        ServeRules.address(for: ServeRules.defaultName(for: folder.name))
    }
    public static func problem(_ path: String, in snapshot: HostSnapshot) -> String? {
        if TrustRules.isMainFolder(path) { return Strings.TeamSetup.notEmpty }
        if let outer = snapshot.folders.first(where: { !$0.path.isEmpty && path.hasPrefix($0.path + "/") }) { return Strings.TeamSetup.inside(outer.name) }
        return nil
    }
}

public enum ProgramNameProblem: Equatable, Sendable { case invalid, taken }

public enum ProgramRules {
    public static func defaultName(for path: String) -> String {
        ((path as NSString).lastPathComponent as NSString).deletingPathExtension.lowercased()
    }
    public static func nameProblem(_ name: String, in snapshot: HostSnapshot) -> ProgramNameProblem? {
        let allowed = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyz0123456789-")
        if name.isEmpty || name.unicodeScalars.contains(where: { !allowed.contains($0) }) { return .invalid }
        if snapshot.programs.contains(where: { $0.name == name }) { return .taken }
        return nil
    }
}

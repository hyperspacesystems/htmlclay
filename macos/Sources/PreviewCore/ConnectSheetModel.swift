import Foundation
import Observation

/// What the Connect sheet holds and asks (08-sync.md 8.41). The key lives only
/// in the field: a refusal or a close clears it, so it is never kept in the
/// sheet's state or the model's after the host has answered.
@MainActor
@Observable
public final class ConnectSheetModel {
    /// The server's address as the person types it, filled in with hyperclay.com
    /// or the server this Mac is connected to.
    public var server: String {
        didSet { if server != oldValue { refusal = nil } }
    }
    public var username: String
    public var key = String() {
        didSet { if !key.isEmpty { refusal = nil } }
    }
    public private(set) var refusal: String?
    public private(set) var connecting = false
    private let model: AppModel

    public init(model: AppModel) {
        self.model = model
        self.username = model.snapshot.sync.username
        self.server = ConnectRules.typed(model.snapshot.sync.serverURL)
    }

    /// Where Get a sync key goes, and the server as a sentence names it: empty for
    /// hyperclay.com and for an address that does not read as one yet.
    public var keyPageURL: URL? { ConnectRules.keyPage(server: server) }
    public var serverName: String { ConnectRules.name(server: server) }

    public var ready: Bool { !username.isEmpty && !key.isEmpty && !connecting }

    /// Sends sync.connect. True when the host connected; otherwise the refusal's
    /// line shows under the key field.
    public func connect() async -> Bool {
        guard ready else { return false }
        let sent = key
        key = ""
        connecting = true
        let outcome = await model.submit(.connect(username: username, key: sent, server: server))
        connecting = false
        switch outcome {
        case .done:
            refusal = nil
            return true
        case let .refused(answer):
            // Only the username or the address was wrong, so the key the person pasted
            // stays. It goes back first: setting the key clears the refusal.
            if Self.keepsKey.contains(answer.code) { key = sent }
            refusal = answer.text.isEmpty ? answer.code : answer.text
            return false
        }
    }

    static let keepsKey: Set<String> = ["sync-wrong-account", "sync-server-address", "sync-server-unknown"]

    /// What opens after a connect: the sheet that places the person's own
    /// account folder, when that folder is not on this Mac yet. A new key for the
    /// server that was already connected opens nothing. The username is
    /// the host's, since the one typed may differ in case or carry an @.
    public static func nextSheet(after snapshot: HostSnapshot, before: HostSnapshot) -> PreviewSheet? {
        guard !before.sync.connected || before.sync.serverURL != snapshot.sync.serverURL else { return nil }
        let username = snapshot.sync.username
        let waiting = snapshot.folders.contains { $0.origin == .account(username: username) && !$0.onThisMac }
        return waiting ? .accountFolder(username: username) : nil
    }

    /// What Set up… opens: the person's own folder may have files in it already, a
    /// team's starts empty.
    public static func setUpSheet(for folder: Folder) -> PreviewSheet {
        if case let .account(username) = folder.origin { return .accountFolder(username: username) }
        return .teamSetup(folderID: folder.id)
    }

    /// The sheet closed: nothing typed is kept.
    public func close() {
        key = ""
        refusal = nil
    }
}

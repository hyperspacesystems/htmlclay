import Foundation

/// The program decisions the screens still make, away from the views: which
/// control the host can run, what a program row says, and how a file warning
/// reads. Sample data answers every `can` with true.
public enum ProgramControls {
    public static func canAskAgain(_ snapshot: HostSnapshot) -> Bool {
        snapshot.hostCan(HostActionType.programAskAgain)
    }

    public static func canRemoveAccess(_ snapshot: HostSnapshot) -> Bool {
        snapshot.hostCan(HostActionType.programRemoveAccess)
    }

    /// Remove all access shows only when there is access to remove.
    public static func showsRemoveAllAccess(_ program: Program, _ snapshot: HostSnapshot) -> Bool {
        (!program.allowedDocuments.isEmpty || program.allTrustedFolders)
            && snapshot.hostCan(HostActionType.programRemoveAllAccess)
    }

    /// The codes a sheet shows, which are the codes the action acknowledges.
    public static func acknowledged(_ warnings: [HostWarning]) -> [String] {
        var codes: [String] = []
        for warning in warnings where !codes.contains(warning.code) {
            codes.append(warning.code)
        }
        return codes
    }

    /// What one warning says: the host's sentence, or the sentence for its code.
    public static func warningLine(_ warning: HostWarning) -> String? {
        if !warning.text.isEmpty { return warning.text }
        return Strings.Request.detailText(warning.code)
    }

    public static func warningLines(_ warnings: [HostWarning]) -> [String] {
        warnings.compactMap(warningLine)
    }

    /// The id the built-in AI editing goes by wherever a program would appear.
    public static let aiEditID = "ai-edit"
    /// The program a folder question names when the page's AI agent asks;
    /// any other name is one of the page's own carried programs.
    public static let aiToolsID = "ai-tools"
    /// The programID passed to program.askAgain when clearing a stored Don't allow.
    public static let documentTrustID = "document-trust"

    public static func isAIEditing(_ program: Program) -> Bool { program.id == aiEditID }

    /// The title a built-in program's id stands for, and the id itself for any
    /// other program: a request never shows `file-search` to a person.
    public static func programTitle(_ id: String) -> String {
        switch id {
        case aiToolsID: return Strings.Programs.aiAgent
        default: return id
        }
    }

    /// A document the host lists by path, shown by its file name.
    public static func documentLabel(_ document: String) -> String {
        document.contains("/") ? (document as NSString).lastPathComponent : document
    }
}

import AppKit
import UniformTypeIdentifiers
import PreviewCore

/// The real app's chooser: a new sheet starts empty, and Choose… opens a folder panel.
@MainActor
public final class OpenPanelFolderChooser: FolderChooser {
    public init() {}

    public func first(in snapshot: HostSnapshot) -> String? { nil }

    public func choose(after current: String?, in snapshot: HostSnapshot) async -> String? { pickFolder() }

    public func chooseToTrust(after current: String?, in snapshot: HostSnapshot) async -> String? { pickFolder() }

    public func chooseFile() async -> String? { pickFile(extensions: ["html", "htm", "htmlclay"]) }

    public func chooseFileToInstall() async -> String? {
        pickFile(extensions: ["html", "htmlclay"], exact: true,
                 message: Strings.Apps.installPickerMessage, inWorkspace: true)
    }

    public func chooseProgram() async -> String? { pickProgram() }

    public func chooseDestination(suggestedName: String) async -> String? { pickDestination(suggestedName) }

    private func pickProgram() -> String? {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = false
        panel.canChooseFiles = true
        panel.allowsMultipleSelection = false
        guard panel.runModal() == .OK else { return nil }
        return panel.url?.path
    }

    private func pickFile(extensions: [String], exact: Bool = false,
                          message: String? = nil, inWorkspace: Bool = false) -> String? {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = false
        panel.canChooseFiles = true
        panel.allowsMultipleSelection = false
        panel.allowedContentTypes = extensions.compactMap { UTType(filenameExtension: $0) }
        if let message { panel.message = message }
        if inWorkspace { panel.directoryURL = Self.workspaceFolder() }
        let filter = exact ? ExtensionFilter(extensions) : nil
        panel.delegate = filter
        NSApp.activate(ignoringOtherApps: true)
        guard withExtendedLifetime(filter, { panel.runModal() }) == .OK else { return nil }
        return panel.url?.path
    }

    /// The folder a person keeps their HTML files in, when it is there.
    private static func workspaceFolder() -> URL? {
        let url = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("htmlclay/workspace", isDirectory: true)
        var isFolder: ObjCBool = false
        guard FileManager.default.fileExists(atPath: url.path, isDirectory: &isFolder), isFolder.boolValue else { return nil }
        return url
    }

    /// Allows exactly the named extensions: a content type such as `public.html`
    /// also matches `.htm` and `.shtml`, which the host refuses to install.
    final class ExtensionFilter: NSObject, NSOpenSavePanelDelegate {
        let extensions: Set<String>

        init(_ extensions: [String]) {
            self.extensions = Set(extensions.map { $0.lowercased() })
        }

        func panel(_ sender: Any, shouldEnable url: URL) -> Bool {
            url.hasDirectoryPath || extensions.contains(url.pathExtension.lowercased())
        }
    }

    private func pickDestination(_ suggestedName: String) -> String? {
        let panel = NSSavePanel()
        panel.title = Strings.Recover.title
        panel.prompt = Strings.Recover.save
        panel.nameFieldStringValue = suggestedName
        panel.canCreateDirectories = true
        panel.allowedContentTypes = ["html", "htm", "htmlclay"].compactMap { UTType(filenameExtension: $0) }
        guard panel.runModal() == .OK else { return nil }
        return panel.url?.path
    }

    private func pickFolder() -> String? {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        guard panel.runModal() == .OK else { return nil }
        return panel.url?.path
    }
}

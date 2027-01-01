import Foundation
import UniformTypeIdentifiers

/// The endings the file of a page can have: the Mac app's only list of them. The host
/// has the same list in internal/pagename, and Info.plist registers appEndings.
public enum PageName {
    /// Hyperclay Desktop's own endings. The first is what a new file gets.
    public static let appEndings = ["hyperclay", "htmlclay"]
    public static let endings = appEndings + ["html"]
    /// What the app opens: a page, or a .htm file.
    public static let openable = endings + ["htm"]

    public static func isPage(_ path: String) -> Bool { endings.contains(ending(path)) }
    public static func isOpenable(_ path: String) -> Bool { openable.contains(ending(path)) }

    public static func types(_ endings: [String]) -> [UTType] {
        endings.compactMap { UTType(filenameExtension: $0) }
    }

    /// "a.hyperclay/" names a folder, and pathExtension would drop the slash.
    private static func ending(_ path: String) -> String {
        path.hasSuffix("/") ? "" : (path as NSString).pathExtension.lowercased()
    }
}

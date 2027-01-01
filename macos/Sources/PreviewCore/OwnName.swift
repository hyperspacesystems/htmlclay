import Foundation

/// The bundle's own file name. An update always installs at the path the app has, so a version that
/// still sits at the old name takes the new one itself; the host does it (cmd/htmlclay/ownfile_darwin.go).
public enum OwnName {
    public static let oldBundle = "HTMLClay.app"

    public enum Answer: Equatable, Sendable {
        case stay
        /// The app is at this path now, so this process goes on from there.
        case moved(String)
        /// This newer copy should run instead.
        case open(String)
    }

    public static func answer(_ line: String) -> Answer {
        for (verb, make) in [("moved ", Answer.moved), ("open ", Answer.open)] where line.hasPrefix(verb) {
            let path = String(line.dropFirst(verb.count))
            if path.hasPrefix("/"), path.hasSuffix(".app") { return make(path) }
        }
        return .stay
    }

    /// Whether this copy hands over to an older-named one that is running. Of two copies with one version
    /// the old name goes: it may be closing already because it opened this one.
    public static func yields(version: String, to theirs: String) -> Bool {
        UpdateGate.isNewer(theirs, than: version)
    }

    /// The copies that still have the old name: beside this one, and in the Applications folders when
    /// this one is installed there. A link is not a copy, so isBundle answers false for one.
    public static func oldCopies(bundlePath: String, home: String, isBundle: (String) -> Bool) -> [String] {
        let own = (bundlePath as NSString).deletingLastPathComponent
        let installed = ["/Applications", (home as NSString).appendingPathComponent("Applications")]
        let folders = installed.contains(own) ? installed : [own]
        return folders.map { ($0 as NSString).appendingPathComponent(oldBundle) }.filter { $0 != bundlePath && isBundle($0) }
    }
}

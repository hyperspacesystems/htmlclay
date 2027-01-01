import Foundation

/// The bundle's own file name. An update always installs at the path the app has, so a version that
/// still sits at the old name takes the new one itself; the host does it (cmd/htmlclay/ownfile_darwin.go).
public enum OwnName {
    public static let oldBundle = "HTMLClay.app"

    public enum Answer: Equatable, Sendable {
        case stay
        /// The app is at this path now, so this process goes on from there.
        case moved(String)
    }

    public static func answer(_ line: String) -> Answer {
        let verb = "moved "
        let path = String(line.dropFirst(verb.count))
        guard line.hasPrefix(verb), path.hasPrefix("/"), path.hasSuffix(".app") else { return .stay }
        return .moved(path)
    }

    /// Whether this copy hands over to an older-named one that is running. Of two copies with one version
    /// the old name goes.
    public static func yields(version: String, to theirs: String) -> Bool {
        UpdateGate.isNewer(theirs, than: version)
    }

    /// Whether a path to open is the app itself. macOS starts a login item by the path it was registered
    /// with, and when that is the old name, a link now, the app gets the link as a file to open.
    public static func isItself(_ path: String, bundlePath: String) -> Bool {
        let real = { (path: String) in URL(fileURLWithPath: path).resolvingSymlinksInPath().path }
        return real(path) == real(bundlePath)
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

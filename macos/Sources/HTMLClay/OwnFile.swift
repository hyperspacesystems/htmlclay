import AppKit
import PreviewCore

/// Runs before anything else in an ordinary start: an app that still has the old file name takes the new
/// one, and an older copy beside this one is closed and goes to the Trash.
@MainActor
enum OwnFile {
    static func settle(opening paths: [String]) {
        guard AppIdentity.of(bundleID: Bundle.main.bundleIdentifier) == .product else { return }
        let bundle = Bundle.main.bundleURL.resolvingSymlinksInPath().path
        let hasOldName = (bundle as NSString).lastPathComponent == OwnName.oldBundle
        let oldPaths = OwnName.oldPaths(bundlePath: bundle, home: NSHomeDirectory())
        // A link is not a copy.
        let older = oldPaths.filter(isRealFolder)
        guard hasOldName || !older.isEmpty else { return moveDockIcon(from: oldPaths, to: bundle) }
        if !hasOldName { close(older, opening: paths) }
        // macOS keeps the old path of the login item, or loses the item (LoginItemReconciler).
        switch OwnName.answer(ask(["take-new-name"])) {
        case .stay:
            if !older.isEmpty { LoginItemReconciler.checkAgain(.standard) }
        case let .moved(path):
            LoginItemReconciler.checkAgain(.standard)
            replace(with: path)
        }
    }

    /// After an update: starts the host that opens this app again once it has quit.
    static func reopenAfterQuit(host: URL) -> Bool {
        let waiter = Process()
        waiter.executableURL = host
        waiter.arguments = ["--after-pid=\(getpid())"]
        waiter.standardInput = FileHandle.nullDevice
        waiter.standardOutput = FileHandle.nullDevice
        waiter.standardError = FileHandle.nullDevice
        return (try? waiter.run()) != nil
    }

    /// Once for each person, because it restarts the Dock: a Dock whose icons somebody else manages takes no change.
    private static func moveDockIcon(from old: [String], to bundle: String) {
        let done = "dockIconMoved", dock = "com.apple.dock" as CFString
        guard !UserDefaults.standard.bool(forKey: done) else { return }
        for list in DockIcon.lists {
            guard let icons = CFPreferencesCopyAppValue(list as CFString, dock) as? [DockIcon.Tile],
                  let moved = DockIcon.moved(icons, from: old, to: bundle) else { continue }
            CFPreferencesSetAppValue(list as CFString, moved as CFArray, dock)
            UserDefaults.standard.set(true, forKey: done)
        }
        guard UserDefaults.standard.bool(forKey: done) else { return }
        CFPreferencesAppSynchronize(dock)
        // The Dock reads its icons only when it starts, and macOS starts it again at once.
        _ = try? Process.run(URL(fileURLWithPath: "/usr/bin/killall"), arguments: ["Dock"])
    }

    private static func isRealFolder(_ path: String) -> Bool {
        (try? FileManager.default.attributesOfItem(atPath: path)[.type] as? FileAttributeType) == .typeDirectory
    }

    /// Asks a running older copy to quit the ordinary way, which saves first and asks about unsaved work.
    private static func close(_ older: [String], opening paths: [String]) {
        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? ""
        for other in NSRunningApplication.runningApplications(withBundleIdentifier: AppDelegate.bundleID) {
            guard other.processIdentifier != getpid(), let url = other.bundleURL,
                  older.contains(url.resolvingSymlinksInPath().path) else { continue }
            let theirs = Bundle(url: url)?.infoDictionary?["CFBundleShortVersionString"] as? String ?? ""
            guard !OwnName.yields(version: version, to: theirs) else {
                HandOff.give(paths, to: other)
                exit(0)
            }
            guard quit(other) else {
                NSApplication.shared.setActivationPolicy(.accessory)
                HandOff.alertOlderStillRunning()
                exit(0)
            }
        }
    }

    /// `htmlclay quit-copy <pid>`: asks another copy of this app to quit.
    static func askToQuit(_ pid: pid_t) -> Bool {
        guard let other = NSRunningApplication(processIdentifier: pid), other.bundleIdentifier == AppDelegate.bundleID else { return false }
        return other.terminate()
    }

    /// Another process asks. Sending the request from this one makes macOS deliver the file this launch was
    /// asked to open here, where `replace` would lose it.
    private static func quit(_ other: NSRunningApplication, within: TimeInterval = 60) -> Bool {
        let pid = other.processIdentifier
        let asker = Process()
        asker.executableURL = Bundle.main.executableURL
        asker.arguments = ["quit-copy", String(pid)]
        asker.standardInput = FileHandle.nullDevice
        guard (try? asker.run()) != nil else { return false }
        asker.waitUntilExit()
        let deadline = Date().addingTimeInterval(within)
        while kill(pid, 0) == 0, Date() < deadline { Thread.sleep(forTimeInterval: 0.1) }
        return kill(pid, 0) != 0
    }

    private static func ask(_ arguments: [String]) -> String {
        let host = Process()
        host.executableURL = URL(fileURLWithPath: HostExec.hostPath())
        host.arguments = arguments
        host.standardInput = FileHandle.nullDevice
        let output = Pipe()
        host.standardOutput = output
        guard (try? host.run()) != nil else { return "" }
        let data = output.fileHandleForReading.readDataToEndOfFile()
        host.waitUntilExit()
        return String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Becomes the program at the new path, in this same process, so a file this launch was asked to open
    /// still arrives. On failure this run goes on: the old path is a link to the app.
    private static func replace(with bundle: String) {
        let program = (bundle as NSString).appendingPathComponent("Contents/MacOS/htmlclay")
        var argv: [UnsafeMutablePointer<CChar>?] = ([program] + CommandLine.arguments.dropFirst()).map { strdup($0) }
        argv.append(nil)
        execv(program, &argv)
        FileHandle.standardError.write(Data("Hyperclay Desktop: cannot run \(program): \(String(cString: strerror(errno)))\n".utf8))
    }
}

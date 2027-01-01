import AppKit

/// What the window library answers the loader in an installed app's bundle.
enum Entry {
    /// The oldest loader this library runs under. A loader older than this
    /// gets loaderTooOld, and Hyperclay Desktop rebuilds its bundle at its next start.
    static let minimumLoader: Int32 = 1
    static let loaderTooOld: Int32 = 3

    static func accepts(loaderVersion: Int32) -> Bool { loaderVersion >= minimumLoader }
}

/// The loader calls this once, on the main thread, after it checked this
/// library's signature. It runs the app and returns only when it was refused.
/// appJSONPath is the bundle's app.json; this library reads the bundle's
/// Info.plist, so a later library can add fields to app.json without a new loader.
@_cdecl("HTMLFileAppMain")
public func HTMLFileAppMain(_ loaderVersion: Int32, _ appJSONPath: UnsafePointer<CChar>?) -> Int32 {
    MainActor.assumeIsolated {
        let app = NSApplication.shared
        app.setActivationPolicy(.regular)
        guard Entry.accepts(loaderVersion: loaderVersion) else {
            let name = Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "App"
            let (title, lead) = Words.loaderTooOld(name)
            let alert = NSAlert()
            alert.messageText = title
            alert.informativeText = lead
            NSApp.activate()
            alert.runModal()
            return Entry.loaderTooOld
        }
        let delegate = LauncherApp(info: LauncherInfo.read())
        app.delegate = delegate
        withExtendedLifetime(delegate) { app.run() }
        return 0
    }
}

import AppKit
import WebKit

/// What HTML Clay wrote into this launcher's Info.plist when it installed it.
struct LauncherInfo {
    let installID: String
    let socketPath: String
    let hostBundleID: String
    let hostAppPath: String
    /// The user ID of the account that installed this app; empty in launchers made before it was recorded.
    let ownerUID: String

    static func read(_ bundle: Bundle = .main) -> LauncherInfo? {
        func value(_ key: String) -> String { bundle.object(forInfoDictionaryKey: key) as? String ?? "" }
        let info = LauncherInfo(installID: value("HTMLClayInstallID"), socketPath: value("HTMLClaySocket"),
                                hostBundleID: value("HTMLClayHostBundleID"), hostAppPath: value("HTMLClayHostAppPath"),
                                ownerUID: value("HTMLClayOwnerUID"))
        return info.installID.isEmpty || info.socketPath.isEmpty ? nil : info
    }
}

/// The host's one answer to a hello.
struct Launch: Decodable {
    let type: String
    let url: String?
    let origin: String?
    let path: String?
    let title: String?
    let code: String?
}

enum LauncherError: Error {
    case noHost
    case protocolError
}

/// One connection to the host's launcher socket. The host verifies this process
/// by its code hash before it answers, and keeps the connection open while the
/// window is up.
final class HostLink: @unchecked Sendable {
    private let fd: Int32

    init(path: String) throws {
        let sock = socket(AF_UNIX, SOCK_STREAM, 0)
        guard sock >= 0 else { throw LauncherError.noHost }
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(path.utf8)
        guard bytes.count < MemoryLayout.size(ofValue: addr.sun_path) else {
            close(sock)
            throw LauncherError.noHost
        }
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            raw.copyBytes(from: bytes)
            raw[bytes.count] = 0
        }
        let rc = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(sock, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard rc == 0 else {
            close(sock)
            throw LauncherError.noHost
        }
        var timeout = timeval(tv_sec: 10, tv_usec: 0)
        setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
        fd = sock
    }

    deinit { close(fd) }

    func hello(id: String) throws -> Launch {
        let line = Data(#"{"type":"hello","v":1,"id":"\#(id)"}"#.utf8) + Data([0x0A])
        let sent = line.withUnsafeBytes { write(fd, $0.baseAddress, $0.count) }
        guard sent == line.count else { throw LauncherError.protocolError }
        var reply = Data()
        var byte: UInt8 = 0
        while reply.count < 65_536 {
            guard read(fd, &byte, 1) == 1 else { throw LauncherError.protocolError }
            if byte == 0x0A { break }
            reply.append(byte)
        }
        var forever = timeval(tv_sec: 0, tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &forever, socklen_t(MemoryLayout<timeval>.size))
        return try JSONDecoder().decode(Launch.self, from: reply)
    }

    /// Calls done on the main queue when the host closes the connection.
    func watch(_ done: @escaping @Sendable () -> Void) {
        let fd = self.fd
        DispatchQueue.global(qos: .utility).async {
            var buffer = [UInt8](repeating: 0, count: 256)
            while read(fd, &buffer, buffer.count) > 0 {}
            DispatchQueue.main.async(execute: done)
        }
    }
}

/// Sentences the launcher shows. COPY: placeholders until Carbon writes them.
enum Words {
    static func openInBrowser() -> String { "Open in Browser" }
    static func showInFinder() -> String { "Show in Finder" }
    static func refusal(_ code: String, name: String, path: String) -> (String, String) {
        switch code {
        case "missing":
            return ("\(name) can't find its HTML file", "It was at \(path). Move it back, or install the app again from the HTML file's menu.")
        case "unknown", "untrusted":
            return ("\(name) isn't an app HTML Clay installed", "Install it again from the HTML file's menu.")
        case "noHost":
            return ("\(name) can't open", "HTML Clay didn't start. Open HTML Clay, then try again.")
        case "otherAccount":
            return ("\(name) belongs to another account on this Mac", "Only the account that installed it can open it. To use it here, open the HTML file in HTML Clay and install it from your own account.")
        default:
            return ("\(name) can't open", "HTML Clay couldn't open the HTML file. Try again, or open it from HTML Clay.")
        }
    }
    static let unsavedTitle = "Your last changes aren't saved"
    static let unsavedLead = "HTML Clay couldn't save them. Close anyway and lose them?"
    static let closeAnyway = "Close Anyway"
    static let keepOpen = "Keep Open"
    static let reloadLead = "HTML Clay couldn't save them. Reload anyway and lose them?"
    static let reloadAnyway = "Reload Anyway"
    static let starting = "Starting HTML Clay…"
    static func crashedTitle(_ name: String) -> String { "\(name) stopped working" }
    static let crashedLead = "The page stopped twice in a minute. Reload it, or close the window."
    static let reload = "Reload"
    static let close = "Close"
}

@MainActor
final class DocApp: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
    private let info: LauncherInfo?
    private var link: HostLink?
    private var launch: Launch?
    private var window: NSWindow?
    private var webView: WKWebView?
    private var origin = ""
    private var documentPath = ""
    private var lastCrash: Date?
    private var closingChecked = false
    private var hostGone = false
    private var connecting = false

    init(info: LauncherInfo?) {
        self.info = info
    }

    private var name: String {
        Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "App"
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.mainMenu = menu()
        guard let info else { return refuse("failed", path: "") }
        if !info.ownerUID.isEmpty && info.ownerUID != String(getuid()) { return refuse("otherAccount", path: "") }
        Task { await connect(info, startHost: true) }
    }

    /// Asks the host for the document, starting HTML Clay first when it is not
    /// running. It starts with --no-welcome and without taking focus, so only this
    /// window comes forward.
    private func connect(_ info: LauncherInfo, startHost: Bool) async {
        guard !connecting else { return }
        connecting = true
        defer { connecting = false }
        var reached = await Self.reach(info.socketPath)
        if reached == nil && startHost {
            showStarting()
            await openHost(info)
            for _ in 0..<80 where reached == nil {
                try? await Task.sleep(for: .milliseconds(250))
                reached = await Self.reach(info.socketPath)
            }
        }
        guard let link = reached else { return hostGone ? () : refuse("noHost", path: "") }
        guard let answer = await Self.hello(link, id: info.installID) else { return refuse("failed", path: "") }
        guard answer.type == "launch", let target = answer.url.flatMap(URL.init(string:)) else {
            return refuse(answer.code ?? "failed", path: answer.path ?? "")
        }
        self.link = link
        launch = answer
        origin = answer.origin ?? ""
        documentPath = target.path
        hostGone = false
        link.watch { [weak self] in Task { @MainActor in self?.lostHost() } }
        show(target, title: answer.title ?? name)
    }

    nonisolated private static func reach(_ path: String) async -> HostLink? {
        await Task.detached { try? HostLink(path: path) }.value
    }

    nonisolated private static func hello(_ link: HostLink, id: String) async -> Launch? {
        await Task.detached { try? link.hello(id: id) }.value
    }

    private func openHost(_ info: LauncherInfo) async {
        let config = NSWorkspace.OpenConfiguration()
        config.arguments = ["--no-welcome"]
        config.activates = false
        config.addsToRecentItems = false
        var url: URL? = info.hostAppPath.isEmpty ? nil : URL(fileURLWithPath: info.hostAppPath)
        if url == nil || !FileManager.default.fileExists(atPath: url!.path) {
            url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: info.hostBundleID)
        }
        guard let url else { return }
        _ = try? await NSWorkspace.shared.openApplication(at: url, configuration: config)
    }

    /// The host quit or restarted. The page keeps working on what it has; when the
    /// person comes back to the window, the launcher asks again and reloads if the
    /// document moved to another address.
    private func lostHost() {
        link = nil
        hostGone = true
    }

    func applicationDidBecomeActive(_ notification: Notification) {
        guard hostGone, let info else { return }
        let before = launch?.url
        Task {
            await connect(info, startHost: true)
            if let now = launch?.url, now != before, let url = URL(string: now),
               await flushed() || askLoseChanges(lead: Words.reloadLead, button: Words.reloadAnyway) {
                webView?.load(URLRequest(url: url))
            }
        }
    }

    private func documentWindow() -> NSWindow {
        if let window { return window }
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1100, height: 760),
                              styleMask: [.titled, .closable, .miniaturizable, .resizable],
                              backing: .buffered, defer: false)
        window.title = name
        window.contentMinSize = NSSize(width: 360, height: 280)
        window.delegate = self
        window.isReleasedWhenClosed = false
        window.center()
        window.setFrameAutosaveName("DocumentWindow")
        self.window = window
        return window
    }

    /// Puts the window up while HTML Clay starts, so the click is never met with
    /// a Dock icon and nothing else.
    private func showStarting() {
        guard window == nil else { return }
        let label = NSTextField(labelWithString: Words.starting)
        label.translatesAutoresizingMaskIntoConstraints = false
        let holder = NSView()
        holder.addSubview(label)
        NSLayoutConstraint.activate([
            label.centerXAnchor.constraint(equalTo: holder.centerXAnchor),
            label.centerYAnchor.constraint(equalTo: holder.centerYAnchor),
        ])
        let window = documentWindow()
        window.contentView = holder
        window.makeKeyAndOrderFront(nil)
        NSApp.activate()
    }

    private func show(_ url: URL, title: String) {
        if webView != nil {
            window?.makeKeyAndOrderFront(nil)
            return
        }
        let config = WKWebViewConfiguration()
        config.applicationNameForUserAgent = "HTMLClayApp/1"
        config.preferences.isElementFullscreenEnabled = true
        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsBackForwardNavigationGestures = false
        let window = documentWindow()
        window.title = title
        window.contentView = web
        webView = web
        web.load(URLRequest(url: url))
        window.makeKeyAndOrderFront(nil)
        NSApp.activate()
    }

    /// An open window keeps its page when a later reconnect fails or is refused: the page still holds the person's work, and the next time the app comes forward it asks again.
    private func refuse(_ code: String, path: String) {
        if webView != nil { return }
        let (title, lead) = Words.refusal(code, name: name, path: path)
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = lead
        NSApp.activate()
        alert.runModal()
        NSApp.terminate(nil)
    }

    /// Only this document stays in the window: the same origin and the same path,
    /// with any query or fragment. A sibling document on the same origin opens in
    /// the browser, so it never shows under this app's name.
    private func isDocument(_ url: URL?) -> Bool {
        guard let url, let scheme = url.scheme, let host = url.host else { return false }
        let port = url.port.map { ":\($0)" } ?? ""
        return "\(scheme)://\(host)\(port)" == origin && url.path == documentPath
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
        guard let url = action.request.url else { return .cancel }
        if action.shouldPerformDownload { return .download }
        if action.targetFrame?.isMainFrame == false { return .allow }
        if isDocument(url) || url.absoluteString == "about:blank" { return .allow }
        if url.scheme == "http" || url.scheme == "https" || url.scheme == "mailto" {
            NSWorkspace.shared.open(url)
        }
        return .cancel
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse) async -> WKNavigationResponsePolicy {
        response.canShowMIMEType ? .allow : .download
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        download.delegate = self
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        download.delegate = self
    }

    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse,
                  suggestedFilename: String) async -> URL? {
        let folder = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
        let name = (suggestedFilename as NSString).lastPathComponent
        let base = (name as NSString).deletingPathExtension
        let ext = (name as NSString).pathExtension
        for n in 1...999 {
            let candidate = n == 1 ? name : (ext.isEmpty ? "\(base) \(n)" : "\(base) \(n).\(ext)")
            let url = folder.appendingPathComponent(candidate.isEmpty ? "download" : candidate)
            if !FileManager.default.fileExists(atPath: url.path) { return url }
        }
        return nil
    }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = action.request.url, url.scheme == "http" || url.scheme == "https" {
            NSWorkspace.shared.open(url)
        }
        return nil
    }

    /// Reloads a page whose web process stopped, once. A second stop within a
    /// minute asks instead, so a page that crashes on load never loops.
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        let now = Date()
        defer { lastCrash = now }
        guard let last = lastCrash, now.timeIntervalSince(last) < 60 else {
            webView.reload()
            return
        }
        let alert = NSAlert()
        alert.messageText = Words.crashedTitle(name)
        alert.informativeText = Words.crashedLead
        alert.addButton(withTitle: Words.reload)
        alert.addButton(withTitle: Words.close)
        if alert.runModal() == .alertFirstButtonReturn {
            webView.reload()
        } else {
            closingChecked = true
            window?.close()
        }
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo) async {
        let alert = NSAlert()
        alert.messageText = message
        alert.runModal()
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo) async -> Bool {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        return alert.runModal() == .alertFirstButtonReturn
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String,
                 defaultText: String?, initiatedByFrame frame: WKFrameInfo) async -> String? {
        let alert = NSAlert()
        alert.messageText = prompt
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 260, height: 24))
        field.stringValue = defaultText ?? ""
        alert.accessoryView = field
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        return alert.runModal() == .alertFirstButtonReturn ? field.stringValue : nil
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo) async -> [URL]? {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        return panel.runModal() == .OK ? panel.urls : nil
    }

    /// Asks ClayJS to save what is pending before the window closes. A page
    /// without ClayJS, or with nothing pending, closes at once.
    private func flushed() async -> Bool {
        guard let webView else { return true }
        let script = """
        if (!window.clay || !window.clay.save || typeof window.clay.save.flush !== "function") return true;
        try { await window.clay.save.flush({ timeoutMs: 4000 }); return true; } catch (e) { return false; }
        """
        let result = try? await webView.callAsyncJavaScript(script, contentWorld: .page)
        return (result as? Bool) ?? true
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if closingChecked { return true }
        Task {
            if await flushed() || askLoseChanges(lead: Words.unsavedLead, button: Words.closeAnyway) {
                closingChecked = true
                sender.close()
            }
        }
        return false
    }

    private func askLoseChanges(lead: String, button: String) -> Bool {
        let alert = NSAlert()
        alert.messageText = Words.unsavedTitle
        alert.informativeText = lead
        alert.addButton(withTitle: Words.keepOpen)
        alert.addButton(withTitle: button)
        return alert.runModal() == .alertSecondButtonReturn
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard webView != nil, !closingChecked else { return .terminateNow }
        Task {
            let ok = await flushed() || askLoseChanges(lead: Words.unsavedLead, button: Words.closeAnyway)
            if ok { closingChecked = true }
            sender.reply(toApplicationShouldTerminate: ok)
        }
        return .terminateLater
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        window?.makeKeyAndOrderFront(nil)
        return true
    }

    @objc private func openInBrowser(_ sender: Any?) {
        guard let url = webView?.url ?? launch?.url.flatMap(URL.init(string:)) else { return }
        NSWorkspace.shared.open(url)
    }

    @objc private func showInFinder(_ sender: Any?) {
        guard let path = launch?.path, !path.isEmpty else { return }
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
    }

    @objc private func reload(_ sender: Any?) {
        Task {
            if await flushed() || askLoseChanges(lead: Words.reloadLead, button: Words.reloadAnyway) {
                webView?.reload()
            }
        }
    }

    private func menu() -> NSMenu {
        let main = NSMenu()
        let app = NSMenu()
        app.addItem(withTitle: "About \(name)", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        app.addItem(.separator())
        app.addItem(withTitle: "Hide \(name)", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let others = app.addItem(withTitle: "Hide Others", action: #selector(NSApplication.hideOtherApplications(_:)), keyEquivalent: "h")
        others.keyEquivalentModifierMask = [.command, .option]
        app.addItem(withTitle: "Show All", action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        app.addItem(.separator())
        app.addItem(withTitle: "Quit \(name)", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        main.addItem(submenu(app, title: name))

        let file = NSMenu(title: "File")
        file.addItem(withTitle: Words.openInBrowser(), action: #selector(openInBrowser(_:)), keyEquivalent: "")
        file.addItem(withTitle: Words.showInFinder(), action: #selector(showInFinder(_:)), keyEquivalent: "")
        file.addItem(.separator())
        file.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        main.addItem(submenu(file, title: "File"))

        let edit = NSMenu(title: "Edit")
        edit.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
        let redo = edit.addItem(withTitle: "Redo", action: Selector(("redo:")), keyEquivalent: "z")
        redo.keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(.separator())
        edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        main.addItem(submenu(edit, title: "Edit"))

        let view = NSMenu(title: "View")
        view.addItem(withTitle: "Reload", action: #selector(reload(_:)), keyEquivalent: "r")
        let full = view.addItem(withTitle: "Enter Full Screen", action: #selector(NSWindow.toggleFullScreen(_:)), keyEquivalent: "f")
        full.keyEquivalentModifierMask = [.command, .control]
        main.addItem(submenu(view, title: "View"))

        let windows = NSMenu(title: "Window")
        windows.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        windows.addItem(withTitle: "Zoom", action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        main.addItem(submenu(windows, title: "Window"))
        NSApp.windowsMenu = windows
        return main
    }

    private func submenu(_ menu: NSMenu, title: String) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        menu.title = title
        item.submenu = menu
        return item
    }
}

let app = NSApplication.shared
let delegate = MainActor.assumeIsolated { DocApp(info: LauncherInfo.read()) }
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()

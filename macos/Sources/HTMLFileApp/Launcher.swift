import AppKit
import Network
import UniformTypeIdentifiers
import WebKit

/// What Hyperclay Desktop wrote into this launcher's Info.plist when it installed it.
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
    let window: WindowSpec?
    let worker: String?
    let owner: String?
    let address: String?
    let reach: [String]?
    let windowKey: String?
}

struct WindowSpec: Decodable {
    let width: Int?
    let height: Int?
    let minWidth: Int?
    let minHeight: Int?
    let resizable: Bool?
}

/// A line the launcher sends after its hello.
struct Outgoing: Encodable {
    let type: String
    var path: String? = nil
    var ok: Bool? = nil
}

/// A line the host sends after its answer.
struct Incoming: Decodable {
    let type: String
    let name: String?
    let code: String?
    let path: String?
    let url: String?
    let file: String?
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
        var noSigPipe: Int32 = 1
        setsockopt(sock, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))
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
        guard send(#"{"type":"hello","v":3,"id":"\#(id)","pid":\#(getpid())}"#) else { throw LauncherError.protocolError }
        let reply = try readLine()
        var forever = timeval(tv_sec: 0, tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &forever, socklen_t(MemoryLayout<timeval>.size))
        return try JSONDecoder().decode(Launch.self, from: reply)
    }

    /// Sends one line and reads the host's one answer.
    func ask(_ message: Outgoing) throws -> Launch {
        guard send(message) else { throw LauncherError.protocolError }
        return try JSONDecoder().decode(Launch.self, from: readLine())
    }

    func send(_ message: Outgoing) -> Bool {
        guard let data = try? JSONEncoder().encode(message), let text = String(data: data, encoding: .utf8) else { return false }
        return send(text)
    }

    private func send(_ text: String) -> Bool {
        let line = Data(text.utf8) + Data([0x0A])
        return line.withUnsafeBytes { raw -> Bool in
            var offset = 0
            while offset < raw.count {
                let n = write(fd, raw.baseAddress! + offset, raw.count - offset)
                if n <= 0 { return false }
                offset += n
            }
            return true
        }
    }

    func send(object: [String: Any]) -> Bool {
        guard JSONSerialization.isValidJSONObject(object),
              let data = try? JSONSerialization.data(withJSONObject: object),
              let text = String(data: data, encoding: .utf8) else { return false }
        return send(text)
    }

    private func readLine() throws -> Data {
        var reply = Data()
        var byte: UInt8 = 0
        while reply.count < 65_536 {
            guard read(fd, &byte, 1) == 1 else { throw LauncherError.protocolError }
            if byte == 0x0A { return reply }
            reply.append(byte)
        }
        throw LauncherError.protocolError
    }

    /// Calls onLine on the main queue with each line the host sends, then with
    /// nil when the host closes the connection.
    func listen(_ onLine: @escaping @Sendable (Data?) -> Void) {
        let fd = self.fd
        DispatchQueue.global(qos: .utility).async {
            var pending = Data()
            var buffer = [UInt8](repeating: 0, count: 4096)
            while true {
                let n = read(fd, &buffer, buffer.count)
                if n <= 0 { break }
                pending.append(contentsOf: buffer[0..<n])
                if pending.count > 32 << 20 { break }
                while let end = pending.firstIndex(of: 0x0A) {
                    let line = Data(pending[pending.startIndex..<end])
                    pending.removeSubrange(pending.startIndex...end)
                    DispatchQueue.main.async { onLine(line) }
                }
            }
            DispatchQueue.main.async { onLine(nil) }
        }
    }
}

/// Sentences the launcher shows.
enum Words {
    static func openInBrowser() -> String { "Open in Browser" }
    static func showInFinder() -> String { "Show in Finder" }
    static func refusal(_ code: String, name: String, path: String) -> (String, String) {
        switch code {
        case "missing":
            return ("\(name) can't find its HTML file", "It was at \(path). Choose Locate File… if it moved, or uninstall the app if the file is gone for good.")
        case "unknown", "untrusted":
            return ("\(name) isn't an app Hyperclay Desktop installed", "Install it again from the HTML file's menu.")
        case "appsOff":
            return ("\(name) cannot open: HTML file apps are off", "Turn on Allow HTML file apps in Hyperclay Desktop Settings, Apps to open this app.")
        case "noHost":
            return ("\(name) can't open", "Hyperclay Desktop didn't start. Open Hyperclay Desktop, then try again.")
        case "otherAccount":
            return ("\(name) belongs to another account on this Mac", "Only the account that installed it can open it. To use it here, open the HTML file in Hyperclay Desktop and install it from your own account.")
        default:
            return ("\(name) can't open", "Hyperclay Desktop couldn't open the HTML file. Try again, or open it from Hyperclay Desktop.")
        }
    }
    static let hostGoneBar = "Hyperclay Desktop stopped, so this app cannot save or use its powers until Hyperclay Desktop is open again. It will reconnect on its own."
    static let openHTMLClay = "Open Hyperclay Desktop"
    static func downloadFailed(_ name: String) -> String { "\(name) couldn't be downloaded." }
    static let unsavedTitle = "Your last changes aren't saved"
    static let unsavedLead = "Hyperclay Desktop couldn't save them. Close anyway and lose them?"
    static let closeAnyway = "Close Anyway"
    static let keepOpen = "Keep Open"
    static let reloadLead = "Hyperclay Desktop couldn't save them. Reload anyway and lose them?"
    static let reloadAnyway = "Reload Anyway"
    static let starting = "Starting Hyperclay Desktop…"
    static func crashedTitle(_ name: String) -> String { "\(name) stopped working" }
    static let crashedLead = "The page stopped twice in a minute. Reload it, or close the window."
    static let reload = "Reload"
    static let close = "Close"
    static let print = "Print…"
    static let findMenu = "Find"
    static let findShow = "Find…"
    static let findNext = "Find Next"
    static let findPrevious = "Find Previous"
    static let findUseSelection = "Use Selection for Find"
    static let findPlaceholder = "Find"
    static let findDone = "Done"
    static let findNone = "No matches"
    static let actualSize = "Actual Size"
    static let zoomIn = "Zoom In"
    static let zoomOut = "Zoom Out"
    static let uninstallLead = "This removes the app and its permissions, and deletes data it stored in its own window outside the HTML file. The HTML file and its versions stay where they are."
    static let uninstallConfirm = "Uninstall"
    static let uninstallCancel = "Cancel"
    static let locateFile = "Locate File…"
    static let uninstallApp = "Uninstall App"
    static let quit = "Quit"
    static let locateNotHTML = "Hyperclay Desktop can't open that file. Choose an HTML file."
    static let locateFailed = "Hyperclay Desktop couldn't use that file for this app. Try again."
    static let uninstallFailed = "Hyperclay Desktop couldn't uninstall this app. Try again."
    static func uninstallMenu(_ name: String) -> String { "Uninstall \(name)…" }
    static func uninstallTitle(_ name: String) -> String { "Uninstall \(name)?" }
    static let actionsMenu = "Actions"
    static func statusOpen(_ app: String) -> String { "Open \(app)" }
    static func statusQuit(_ app: String) -> String { "Quit \(app)" }
    static let shortcutTaken = "Another app or macOS already uses this shortcut, so choose a different key combination."
    static let notificationsOff = "Notifications for this app are off in macOS System Settings, so turn them on there or show the message in the app instead."
    static func keepPanel(_ app: String, folder: Bool) -> String { "\(app) keeps access to this \(folder ? "folder" : "file") until you remove it in Settings." }
    static func loaderTooOld(_ app: String) -> (String, String) {
        ("\(app) needs to be set up again", "Open Hyperclay Desktop, which updates \(app), then open \(app) again.")
    }
    static let askOpenTitle = "Open this address in your browser?"
    static let askOpenConfirm = "Open in Browser"
    static func askOpenLead(_ app: String, url: String) -> String {
        var clean = ""
        var count = 0
        for scalar in url.unicodeScalars {
            if CharacterSet.controlCharacters.contains(scalar) ||
               (0x202A...0x202E).contains(scalar.value) ||
               (0x2066...0x2069).contains(scalar.value) {
                continue
            }
            if count >= 200 {
                clean.append("…")
                break
            }
            clean.unicodeScalars.append(scalar)
            count += 1
        }
        return "\(app) wants to open \(clean) in your default browser."
    }
}

@MainActor
final class LauncherApp: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
    private let info: LauncherInfo?
    private var link: HostLink?
    private var launch: Launch?
    private var launchURL = ""
    private var window: NSWindow?
    private var webView: WKWebView?
    private var origin = ""
    private var documentPath = ""
    private var movedFile: String?
    /// The HTML file Show in Finder reveals: the newest path a moved message
    /// gave, else the one the launch line gave.
    var revealPath: String? { movedFile ?? launch?.path }
    private var owner = ""
    private var reach: [String] = []
    private var askingOpen = false
    private var lastInput: Date?
    private var webRTCOff = false
    private var lastCrash: Date?
    private var closingChecked = false
    private var decidingQuit = false
    private var hostGone = false
    private var hostBar: NSTitlebarAccessoryViewController?
    private var hostWatch: Timer?
    private var connecting = false
    private var findBar: FindBar?
    private let bridge = Bridge()
    private var webAtTop: NSLayoutConstraint?
    private var webBelowBar: NSLayoutConstraint?
    private var frameWasSaved = false
    private static let zoomSteps: [CGFloat] = [0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3]
    private static let zoomKey = "PageZoom"

    init(info: LauncherInfo?) {
        self.info = info
    }

    private var name: String {
        Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "App"
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        signal(SIGPIPE, SIG_IGN)
        NSApp.mainMenu = menu()
        guard let info else { return refuse("failed", path: "") }
        if !info.ownerUID.isEmpty && info.ownerUID != String(getuid()) { return refuse("otherAccount", path: "") }
        Task { await connect(info, startHost: true) }
    }

    /// Asks the host for the document, starting Hyperclay Desktop first when it is not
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
        if answer.type == "refuse", answer.code == "missing" {
            return await missing(link, path: answer.path ?? "")
        }
        guard answer.type == "launch", let target = answer.url.flatMap(URL.init(string:)) else {
            return refuse(answer.code ?? "failed", path: answer.path ?? "")
        }
        started(link, answer, target)
    }

    func applyLaunch(_ answer: Launch, target: URL) {
        launch = answer
        launchURL = answer.url ?? target.absoluteString
        origin = answer.origin ?? ""
        documentPath = Navigation.cleanDocumentPath(target.path)
        owner = answer.owner ?? ""
        reach = answer.reach ?? []
        movedFile = nil
    }

    private func started(_ link: HostLink, _ answer: Launch, _ target: URL) {
        self.link = link
        applyLaunch(answer, target: target)
        hostGone = false
        hideHostBar()
        link.listen { [weak self] line in MainActor.assumeIsolated { self?.heard(line) } }
        bridge.origin = origin
        bridge.appName = name
        bridge.workerPath = answer.worker
        bridge.isDocument = { [weak self] in self?.isDocument($0) ?? false }
        bridge.send = { [weak link] in link?.send(object: $0) ?? false }
        bridge.connected = { [weak self] in self.map { !$0.hostGone } ?? false }
        bridge.recentInput = { [weak self] in Navigation.recentInput(self?.lastInput, now: Date()) }
        bridge.reload = { [weak self] in await self?.reloadWhenSaved(fromOrigin: true) }
        bridge.keepMessage = Words.keepPanel
        bridge.powers.appName = name
        bridge.powers.signal = { [weak bridge] name, id in bridge?.signal(name, id) }
        bridge.powers.quit = { [weak self] in self?.requestQuit() }
        bridge.powers.open = { [weak self] in self?.showWindow() }
        show(target, title: answer.title ?? name)
        applyWindowSpec(answer.window)
    }

    nonisolated private static func ask(_ link: HostLink, _ message: Outgoing) async -> Launch? {
        await Task.detached { try? link.ask(message) }.value
    }

    /// The host's lines while the window is up: save now, close now, or the
    /// answer to this app's own Uninstall.
    private func heard(_ line: Data?) {
        guard let line else { return lostHost() }
        handleHostMessage(line)
    }

    func handleHostMessage(_ line: Data) {
        if let object = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any], bridge.heard(object) { return }
        guard let message = try? JSONDecoder().decode(Incoming.self, from: line) else { return }
        switch (message.type, message.name) {
        case ("push", "flush"):
            Task {
                let ok = await flushed()
                _ = link?.send(Outgoing(type: "flushed", ok: ok))
            }
        case ("push", "quit"):
            // Stop in Running now: save first, as Quit does; the worker stops
            // only once the app really quits.
            requestQuit()
        case ("moved", _):
            if let path = message.path, !path.isEmpty {
                applyMoved(path)
            }
            if let file = message.file, !file.isEmpty {
                movedFile = file
            }
        case ("done", _):
            closingChecked = true
            bridge.stopWorker()
            DispatchQueue.main.async { NSApp.terminate(nil) }
        case ("refuse", _):
            notice(Words.uninstallFailed)
        default:
            break
        }
    }

    func applyMoved(_ nextPath: String) {
        let oldPath = documentPath
        let newPath = Navigation.cleanDocumentPath(nextPath)
        documentPath = newPath
        if let updated = Navigation.rewriteDocumentURL(launchURL, origin: origin, from: oldPath, to: newPath) {
            launchURL = updated
        }
        if let webView {
            webView.evaluateJavaScript(Navigation.replacePathScript(from: oldPath, to: newPath)) { _, _ in }
        }
    }

    private enum MissingChoice { case locate, uninstall, quit }

    /// The app's HTML file is gone: say where it was, and let the person point
    /// the app at the file, uninstall the app, or quit.
    private func missing(_ link: HostLink, path: String) async {
        var path = path
        while true {
            switch askMissing(path: path) {
            case .locate:
                guard let picked = pickHTMLFile(near: path) else { continue }
                guard let answer = await Self.ask(link, Outgoing(type: "locate", path: picked.path)) else {
                    return refuse("failed", path: "")
                }
                if answer.type == "launch", let target = answer.url.flatMap(URL.init(string:)) {
                    return started(link, answer, target)
                }
                switch answer.code {
                case "notHTML": notice(Words.locateNotHTML)
                case "missing": path = answer.path ?? path
                default: notice(Words.locateFailed)
                }
            case .uninstall:
                guard confirmUninstall() else { continue }
                if await Self.ask(link, Outgoing(type: "uninstall"))?.type == "done" {
                    closingChecked = true
                    NSApp.terminate(nil)
                    return
                }
                notice(Words.uninstallFailed)
            case .quit:
                NSApp.terminate(nil)
                return
            }
        }
    }

    private func askMissing(path: String) -> MissingChoice {
        let (title, lead) = Words.refusal("missing", name: name, path: path)
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = lead
        alert.addButton(withTitle: Words.locateFile)
        alert.addButton(withTitle: Words.uninstallApp)
        alert.addButton(withTitle: Words.quit)
        NSApp.activate()
        switch alert.runModal() {
        case .alertFirstButtonReturn: return .locate
        case .alertSecondButtonReturn: return .uninstall
        default: return .quit
        }
    }

    private func pickHTMLFile(near path: String) -> URL? {
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = false
        panel.allowsMultipleSelection = false
        panel.allowedContentTypes = [.html] + ["hyperclay", "htmlclay"].compactMap { UTType(filenameExtension: $0) }
        let folder = URL(fileURLWithPath: path).deletingLastPathComponent()
        if FileManager.default.fileExists(atPath: folder.path) { panel.directoryURL = folder }
        NSApp.activate()
        return panel.runModal() == .OK ? panel.url : nil
    }

    private func confirmUninstall() -> Bool {
        let alert = NSAlert()
        alert.messageText = Words.uninstallTitle(name)
        alert.informativeText = Words.uninstallLead
        alert.addButton(withTitle: Words.uninstallConfirm)
        alert.addButton(withTitle: Words.uninstallCancel)
        alert.buttons[0].hasDestructiveAction = true
        NSApp.activate()
        return alert.runModal() == .alertFirstButtonReturn
    }

    private func notice(_ text: String) {
        let alert = NSAlert()
        alert.messageText = text
        alert.runModal()
    }

    @objc private func uninstallApp(_ sender: Any?) {
        guard confirmUninstall() else { return }
        guard let link else { return notice(Words.uninstallFailed) }
        Task {
            guard await flushed() || askLoseChanges(lead: Words.unsavedLead, button: Words.closeAnyway) else { return }
            if !link.send(Outgoing(type: "uninstall")) { notice(Words.uninstallFailed) }
        }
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

    /// The host quit or restarted. The page keeps working on what it has, a bar
    /// says Hyperclay Desktop stopped, and the window reconnects as soon as Hyperclay Desktop
    /// answers, or when the person presses Open Hyperclay Desktop or comes back to the
    /// window.
    private func lostHost() {
        _ = bridge.hostLost()
        link = nil
        hostGone = true
        showHostBar()
        watchHost()
        // A window already in front gets no "became active", so its saves would
        // fail until the person switched away and back. Start Hyperclay Desktop again
        // once the one that quit has had time to finish.
        guard NSApp.isActive else { return }
        DispatchQueue.main.asyncAfter(deadline: .now() + 2) { [weak self] in
            guard let self, self.hostGone, NSApp.isActive else { return }
            self.comeBack()
        }
    }

    /// After Hyperclay Desktop stops, a bar under the title says so and offers to open it.
    private func showHostBar() {
        guard hostBar == nil, let window else { return }
        let label = NSTextField(labelWithString: Words.hostGoneBar)
        label.lineBreakMode = .byTruncatingTail
        label.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let button = NSButton(title: Words.openHTMLClay, target: self, action: #selector(openHTMLClayPressed(_:)))
        button.setContentCompressionResistancePriority(.required, for: .horizontal)
        button.bezelStyle = .rounded
        button.controlSize = .small
        let stack = NSStackView(views: [label, button])
        stack.orientation = .horizontal
        stack.spacing = 8
        stack.edgeInsets = NSEdgeInsets(top: 4, left: 12, bottom: 4, right: 12)
        stack.frame = NSRect(x: 0, y: 0, width: 480, height: 30)
        let bar = NSTitlebarAccessoryViewController()
        bar.layoutAttribute = .bottom
        bar.view = stack
        window.addTitlebarAccessoryViewController(bar)
        hostBar = bar
    }

    private func hideHostBar() {
        hostWatch?.invalidate()
        hostWatch = nil
        defer { hostBar = nil }
        guard let bar = hostBar, let window, let index = window.titlebarAccessoryViewControllers.firstIndex(of: bar) else { return }
        window.removeTitlebarAccessoryViewController(at: index)
    }

    /// While Hyperclay Desktop is gone, look for it every 2 seconds and reconnect once it answers.
    private func watchHost() {
        hostWatch?.invalidate()
        hostWatch = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated { self?.comeBack(startHost: false) }
        }
    }

    @objc private func openHTMLClayPressed(_ sender: Any?) { comeBack() }

    func applicationDidBecomeActive(_ notification: Notification) {
        comeBack()
    }

    /// The person is back in the window after Hyperclay Desktop stopped: start it, save
    /// what waits, and reload so the new Hyperclay Desktop serves the page.
    private func comeBack(startHost: Bool = true) {
        guard hostGone, let info else { return }
        let before = launchURL
        Task {
            await connect(info, startHost: startHost)
            guard !hostGone, !launchURL.isEmpty, let url = URL(string: launchURL) else { return }
            // A new Hyperclay Desktop knows nothing of this window's load, so the bridge
            // works again only after a load it served.
            guard await flushed() || askLoseChanges(lead: Words.reloadLead, button: Words.reloadAnyway) else { return }
            if let webView {
                await Self.setWindowCookie(on: webView.configuration.websiteDataStore, for: url, windowKey: launch?.windowKey)
            }
            if launchURL != before {
                webView?.load(URLRequest(url: url))
            } else if let webView {
                reloadDocument(webView, fromOrigin: true)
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
        frameWasSaved = UserDefaults.standard.object(forKey: "NSWindow Frame DocumentWindow") != nil
        window.setFrameAutosaveName("DocumentWindow")
        self.window = window
        return window
    }

    /// Puts the window up while Hyperclay Desktop starts, so the click is never met with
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

    private static func configureLocalhostProxy(_ store: WKWebsiteDataStore, for url: URL) {
        guard let host = url.host?.lowercased(), host.hasSuffix(".localhost"),
              let rawPort = url.port, rawPort > 0, rawPort <= Int(UInt16.max),
              let port = NWEndpoint.Port(rawValue: UInt16(rawPort))
        else { return }
        var proxy = ProxyConfiguration(httpCONNECTProxy: .hostPort(host: .ipv4(.loopback), port: port), tlsOptions: nil)
        proxy.matchDomains = [host]
        proxy.allowFailover = false
        store.proxyConfigurations = [proxy]
    }

    private static func setWindowCookie(on store: WKWebsiteDataStore, for url: URL, windowKey: String?) async {
        guard let cookie = WindowCookie.make(url: url, windowKey: windowKey) else { return }
        await store.httpCookieStore.setCookie(cookie)
    }

    private func show(_ url: URL, title: String) {
        if let webView {
            Self.configureLocalhostProxy(webView.configuration.websiteDataStore, for: url)
            if owner == "elsewhere" && !webRTCOff {
                WebRTC.apply(to: webView.configuration, owner: owner)
                webRTCOff = true
            }
            window?.makeKeyAndOrderFront(nil)
            return
        }
        let config = WKWebViewConfiguration()
        Self.configureLocalhostProxy(config.websiteDataStore, for: url)
        config.applicationNameForUserAgent = "HTMLClayApp/2"
        config.preferences.isElementFullscreenEnabled = true
        WebRTC.apply(to: config, owner: owner)
        webRTCOff = owner == "elsewhere"
        NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .keyDown]) { [weak self] event in
            MainActor.assumeIsolated {
                if let self, event.window === self.window { self.lastInput = Date() }
            }
            return event
        }
        config.userContentController.addScriptMessageHandler(bridge, contentWorld: .page, name: "clay")
        config.userContentController.add(PrintRequest { [weak self] in
            guard let self, self.window?.attachedSheet == nil else { return }
            self.printPage(nil)
        }, contentWorld: .page, name: PrintRequest.name)
        config.userContentController.addUserScript(
            WKUserScript(source: PrintRequest.script, injectionTime: .atDocumentStart, forMainFrameOnly: true, in: .page)
        )
        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsBackForwardNavigationGestures = false
        let window = documentWindow()
        window.title = title
        let bar = FindBar()
        bar.isHidden = true
        bar.onFind = { [weak self] text, backwards in self?.find(text, backwards: backwards) }
        bar.onClose = { [weak self] in self?.setFindBar(visible: false) }
        let container = NSView()
        for view in [bar, web] as [NSView] {
            view.translatesAutoresizingMaskIntoConstraints = false
            container.addSubview(view)
        }
        let atTop = web.topAnchor.constraint(equalTo: container.topAnchor)
        let belowBar = web.topAnchor.constraint(equalTo: bar.bottomAnchor)
        NSLayoutConstraint.activate([
            bar.topAnchor.constraint(equalTo: container.topAnchor),
            bar.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            bar.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            web.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            web.bottomAnchor.constraint(equalTo: container.bottomAnchor),
            atTop,
        ])
        findBar = bar
        webAtTop = atTop
        webBelowBar = belowBar
        window.contentView = container
        let zoom = UserDefaults.standard.double(forKey: Self.zoomKey)
        if zoom > 0 { web.pageZoom = zoom }
        webView = web
        bridge.webView = web
        bridge.window = window
        bridge.powers.window = window
        window.makeKeyAndOrderFront(nil)
        NSApp.activate()
        let key = launch?.windowKey
        if WindowCookie.make(url: url, windowKey: key) != nil {
            Task {
                await Self.setWindowCookie(on: config.websiteDataStore, for: url, windowKey: key)
                web.load(URLRequest(url: url))
            }
        } else {
            web.load(URLRequest(url: url))
        }
    }

    /// The size the HTML file's declaration asks for: the declared size applies
    /// once, on the window's first launch, each side on its own, never larger
    /// than the screen. The minimum and resizable rule always apply.
    private func applyWindowSpec(_ spec: WindowSpec?) {
        guard let spec, let window else { return }
        let minWidth = CGFloat(spec.minWidth ?? 0), minHeight = CGFloat(spec.minHeight ?? 0)
        if minWidth > 0 || minHeight > 0 {
            window.contentMinSize = NSSize(width: max(minWidth, 200), height: max(minHeight, 200))
        }
        if spec.resizable == false { window.styleMask.remove(.resizable) }
        guard !frameWasSaved, spec.width != nil || spec.height != nil else { return }
        frameWasSaved = true
        let current = window.contentRect(forFrameRect: window.frame).size
        var size = NSSize(width: spec.width.map { CGFloat($0) } ?? current.width,
                          height: spec.height.map { CGFloat($0) } ?? current.height)
        if let visible = (window.screen ?? NSScreen.main)?.visibleFrame {
            let chrome = window.frameRect(forContentRect: .zero).size
            size.width = min(size.width, visible.width - chrome.width)
            size.height = min(size.height, visible.height - chrome.height)
        }
        size.width = max(size.width, window.contentMinSize.width)
        size.height = max(size.height, window.contentMinSize.height)
        window.setContentSize(size)
        window.center()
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

    /// Only this HTML file (including pushState sub-paths) stays in the window.
    func isDocument(_ url: URL?) -> Bool {
        Navigation.matchesDocument(url, origin: origin, documentPath: documentPath)
    }

    private func decideNavigation(_ url: URL, mainFrame: Bool, gesture: Bool) -> Bool {
        switch Navigation.decide(NavRequest(
            origin: origin,
            documentPath: documentPath,
            owner: owner,
            reach: reach,
            target: url,
            mainFrame: mainFrame,
            gesture: gesture
        )) {
        case .allowInWindow:
            return true
        case .openInBrowser:
            NSWorkspace.shared.open(url)
            return false
        case .askOpenInBrowser:
            askOpenInBrowser(url)
            return false
        case .cancel:
            return false
        }
    }

    private func askOpenInBrowser(_ url: URL) {
        guard !askingOpen else { return }
        askingOpen = true
        let appName = name
        let targetText = url.absoluteString
        Task { @MainActor [weak self] in
            defer { self?.askingOpen = false }
            let alert = NSAlert()
            alert.messageText = Words.askOpenTitle
            alert.informativeText = Words.askOpenLead(appName, url: targetText)
            alert.addButton(withTitle: Words.uninstallCancel)
            alert.addButton(withTitle: Words.askOpenConfirm)
            NSApp.activate()
            if alert.runModal() == .alertSecondButtonReturn {
                NSWorkspace.shared.open(url)
            }
        }
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
        guard let url = action.request.url else { return .cancel }
        let mainFrame = action.targetFrame?.isMainFrame != false
        let gesture = Navigation.isUserGesture(action, navigationType: action.navigationType)
            || Navigation.recentInput(lastInput, now: Date())
        if action.shouldPerformDownload && Navigation.downloadStaysLocal(url, origin: origin) { return .download }
        return decideNavigation(url, mainFrame: mainFrame, gesture: gesture) ? .allow : .cancel
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse) async -> WKNavigationResponsePolicy {
        bridge.response(response)
        return response.canShowMIMEType ? .allow : .download
    }

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        bridge.committed(webView.url)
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
        let destination = Self.downloadDestination(in: folder, suggestedFilename: suggestedFilename, response: response)
        if destination == nil { notice(Words.downloadFailed((suggestedFilename as NSString).lastPathComponent)) }
        return destination
    }

    /// Where a download lands: its name in folder, numbered past files already
    /// there. Nil for an answer the server refused (4xx or 5xx), so the error's
    /// text never lands in Downloads under the name of the file the person wanted.
    static func downloadDestination(in folder: URL, suggestedFilename: String, response: URLResponse?) -> URL? {
        if let http = response as? HTTPURLResponse, http.statusCode >= 400 { return nil }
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
        if let url = action.request.url {
            let gesture = Navigation.isUserGesture(action, navigationType: action.navigationType)
                || Navigation.recentInput(lastInput, now: Date())
            _ = decideNavigation(url, mainFrame: true, gesture: gesture)
        }
        return nil
    }

    /// Reloads a page whose web process stopped, once. A second stop within a
    /// minute asks instead, so a page that crashes on load never loops.
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        let now = Date()
        defer { lastCrash = now }
        guard let last = lastCrash, now.timeIntervalSince(last) < 60 else {
            reloadDocument(webView)
            return
        }
        let alert = NSAlert()
        alert.messageText = Words.crashedTitle(name)
        alert.informativeText = Words.crashedLead
        alert.addButton(withTitle: Words.reload)
        alert.addButton(withTitle: Words.close)
        if alert.runModal() == .alertFirstButtonReturn {
            reloadDocument(webView)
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
    /// without ClayJS, or with nothing pending, closes at once. A page WebKit
    /// cannot reach counts as not saved, so the person is asked.
    private func flushed() async -> Bool {
        guard let webView, webView.url != nil else { return true }
        let script = """
        if (!window.clay || !window.clay.save || typeof window.clay.save.flush !== "function") return true;
        try { await window.clay.save.flush({ timeoutMs: 4000 }); return true; } catch (e) { return false; }
        """
        guard let result = try? await webView.callAsyncJavaScript(script, contentWorld: .page) else { return false }
        return (result as? Bool) ?? false
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if closingChecked { return true }
        if bridge.powers.keepRunning {
            // The menu bar app keeps its page loaded: save, then hide.
            Task {
                _ = await flushed()
                bridge.powers.hide(sender)
            }
            return false
        }
        Task {
            if await flushed() || askLoseChanges(lead: Words.unsavedLead, button: Words.closeAnyway) {
                closingChecked = true
                sender.close()
            }
        }
        return false
    }

    private func askLoseChanges(lead: String, button: String) -> Bool {
        // A menu bar app's hidden window comes back, so the alert is in front
        // and the person sees what they would lose.
        if bridge.powers.hiddenInMenuBar { showWindow() }
        let alert = NSAlert()
        alert.messageText = Words.unsavedTitle
        alert.informativeText = lead
        alert.addButton(withTitle: Words.keepOpen)
        alert.addButton(withTitle: button)
        return alert.runModal() == .alertSecondButtonReturn
    }

    /// A menu bar app hides its window instead of closing it, so an alert or
    /// panel closing while it is hidden must not quit it.
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { !bridge.powers.keepRunning }

    /// Flushes pending edits on the normal run loop before calling terminate,
    /// so socket pushes never spin AppKit's modal termination loop inside a Task.
    private func requestQuit() {
        guard webView != nil, !closingChecked else {
            bridge.stopWorker()
            DispatchQueue.main.async { NSApp.terminate(nil) }
            return
        }
        if decidingQuit { return }
        decidingQuit = true
        Task {
            let ok = await flushed() || askLoseChanges(lead: Words.unsavedLead, button: Words.closeAnyway)
            decidingQuit = false
            if ok {
                closingChecked = true
                bridge.stopWorker()
                DispatchQueue.main.async { NSApp.terminate(nil) }
            }
        }
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard webView != nil, !closingChecked else {
            bridge.stopWorker()
            return .terminateNow
        }
        Task {
            let ok = await flushed() || askLoseChanges(lead: Words.unsavedLead, button: Words.closeAnyway)
            if ok {
                closingChecked = true
                bridge.stopWorker()
            }
            sender.reply(toApplicationShouldTerminate: ok)
        }
        return .terminateLater
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        showWindow()
        return true
    }

    /// Brings the window back from the menu bar, with its Dock icon.
    private func showWindow() {
        bridge.powers.hiddenInMenuBar = false
        NSApp.setActivationPolicy(.regular)
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate()
    }

    @objc private func openInBrowser(_ sender: Any?) {
        guard let url = webView?.url ?? (launchURL.isEmpty ? nil : URL(string: launchURL)) else { return }
        NSWorkspace.shared.open(url)
    }

    @objc private func showInFinder(_ sender: Any?) {
        guard let path = revealPath, !path.isEmpty else { return }
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
    }

    @objc private func reload(_ sender: Any?) {
        Task { await reloadWhenSaved() }
    }

    /// Saves the page, or asks before losing what could not be saved, then
    /// reloads it. The menu's Reload and the host's reload both come here.
    private func reloadWhenSaved(fromOrigin: Bool = false) async {
        if await flushed() || askLoseChanges(lead: Words.reloadLead, button: Words.reloadAnyway), let webView {
            reloadDocument(webView, fromOrigin: fromOrigin)
        }
    }

    /// Reloads the page, or loads the HTML file itself when the page is on a
    /// pushState route, which the server has no file for.
    private func reloadDocument(_ webView: WKWebView, fromOrigin: Bool = false) {
        if Navigation.onRoute(webView.url, documentPath: documentPath), let url = URL(string: launchURL) {
            webView.load(URLRequest(url: url))
        } else if fromOrigin {
            webView.reloadFromOrigin()
        } else {
            webView.reload()
        }
    }

    @objc private func printPage(_ sender: Any?) {
        guard let webView, let window else { return }
        let info = (NSPrintInfo.shared.copy() as? NSPrintInfo) ?? NSPrintInfo.shared
        info.horizontalPagination = .fit
        info.verticalPagination = .automatic
        let operation = webView.printOperation(with: info)
        operation.view?.frame = webView.bounds
        operation.runModal(for: window, delegate: nil, didRun: nil, contextInfo: nil)
    }

    private func setFindBar(visible: Bool) {
        findBar?.isHidden = !visible
        webAtTop?.isActive = !visible
        webBelowBar?.isActive = visible
        if visible {
            if let field = findBar?.field { window?.makeFirstResponder(field) }
        } else {
            findBar?.show(found: nil)
            window?.makeFirstResponder(webView)
        }
    }

    @objc private func showFind(_ sender: Any?) { setFindBar(visible: true) }
    @objc private func findNext(_ sender: Any?) { find(findBar?.field.stringValue ?? "", backwards: false) }
    @objc private func findPrevious(_ sender: Any?) { find(findBar?.field.stringValue ?? "", backwards: true) }

    @objc private func useSelectionForFind(_ sender: Any?) {
        Task {
            guard let text = try? await webView?.evaluateJavaScript("String(window.getSelection())") as? String,
                  !text.isEmpty else { return }
            findBar?.field.stringValue = text
            setFindBar(visible: true)
            find(text, backwards: false)
        }
    }

    private func find(_ text: String, backwards: Bool) {
        guard let webView, !text.isEmpty else { return findBar?.show(found: nil) ?? () }
        let config = WKFindConfiguration()
        config.backwards = backwards
        config.wraps = true
        config.caseSensitive = false
        webView.find(text, configuration: config) { [weak self] result in
            self?.findBar?.show(found: result.matchFound)
        }
    }

    @objc private func zoomIn(_ sender: Any?) {
        let now = webView?.pageZoom ?? 1
        setZoom(Self.zoomSteps.first { $0 > now + 0.001 } ?? Self.zoomSteps.last!)
    }

    @objc private func zoomOut(_ sender: Any?) {
        let now = webView?.pageZoom ?? 1
        setZoom(Self.zoomSteps.last { $0 < now - 0.001 } ?? Self.zoomSteps.first!)
    }

    @objc private func actualSize(_ sender: Any?) { setZoom(1) }

    private func setZoom(_ zoom: CGFloat) {
        webView?.pageZoom = zoom
        UserDefaults.standard.set(Double(zoom), forKey: Self.zoomKey)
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
        file.addItem(withTitle: Words.print, action: #selector(printPage(_:)), keyEquivalent: "p")
        file.addItem(.separator())
        file.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        file.addItem(.separator())
        file.addItem(withTitle: Words.uninstallMenu(name), action: #selector(uninstallApp(_:)), keyEquivalent: "")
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
        edit.addItem(.separator())
        let find = NSMenu(title: Words.findMenu)
        find.addItem(withTitle: Words.findShow, action: #selector(showFind(_:)), keyEquivalent: "f")
        find.addItem(withTitle: Words.findNext, action: #selector(findNext(_:)), keyEquivalent: "g")
        let previous = find.addItem(withTitle: Words.findPrevious, action: #selector(findPrevious(_:)), keyEquivalent: "g")
        previous.keyEquivalentModifierMask = [.command, .shift]
        find.addItem(withTitle: Words.findUseSelection, action: #selector(useSelectionForFind(_:)), keyEquivalent: "e")
        edit.addItem(submenu(find, title: Words.findMenu))
        main.addItem(submenu(edit, title: "Edit"))

        let view = NSMenu(title: "View")
        view.addItem(withTitle: Words.actualSize, action: #selector(actualSize(_:)), keyEquivalent: "0")
        view.addItem(withTitle: Words.zoomIn, action: #selector(zoomIn(_:)), keyEquivalent: "+")
        let zoomInPlain = view.addItem(withTitle: Words.zoomIn, action: #selector(zoomIn(_:)), keyEquivalent: "=")
        zoomInPlain.isHidden = true
        zoomInPlain.allowsKeyEquivalentWhenHidden = true
        view.addItem(withTitle: Words.zoomOut, action: #selector(zoomOut(_:)), keyEquivalent: "-")
        view.addItem(.separator())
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

@MainActor
final class FindBar: NSView, NSSearchFieldDelegate {
    let field = NSSearchField()
    private let status = NSTextField(labelWithString: "")
    var onFind: (String, Bool) -> Void = { _, _ in }
    var onClose: () -> Void = {}

    init() {
        super.init(frame: .zero)
        field.placeholderString = Words.findPlaceholder
        field.sendsWholeSearchString = false
        field.target = self
        field.action = #selector(search(_:))
        field.delegate = self
        let previous = NSButton(image: NSImage(systemSymbolName: "chevron.left", accessibilityDescription: Words.findPrevious) ?? NSImage(),
                                target: self, action: #selector(findPrevious(_:)))
        let next = NSButton(image: NSImage(systemSymbolName: "chevron.right", accessibilityDescription: Words.findNext) ?? NSImage(),
                            target: self, action: #selector(findNext(_:)))
        let done = NSButton(title: Words.findDone, target: self, action: #selector(close(_:)))
        status.textColor = .secondaryLabelColor
        let row = NSStackView(views: [field, previous, next, status, done])
        row.orientation = .horizontal
        row.spacing = 6
        row.edgeInsets = NSEdgeInsets(top: 6, left: 10, bottom: 6, right: 10)
        row.translatesAutoresizingMaskIntoConstraints = false
        addSubview(row)
        NSLayoutConstraint.activate([
            row.leadingAnchor.constraint(equalTo: leadingAnchor),
            row.trailingAnchor.constraint(equalTo: trailingAnchor),
            row.topAnchor.constraint(equalTo: topAnchor),
            row.bottomAnchor.constraint(equalTo: bottomAnchor),
            field.widthAnchor.constraint(greaterThanOrEqualToConstant: 220),
        ])
    }

    required init?(coder: NSCoder) { nil }

    func show(found: Bool?) { status.stringValue = found == false ? Words.findNone : "" }

    @objc private func search(_ sender: Any?) { onFind(field.stringValue, false) }
    @objc private func findNext(_ sender: Any?) { onFind(field.stringValue, false) }
    @objc private func findPrevious(_ sender: Any?) { onFind(field.stringValue, true) }
    @objc private func close(_ sender: Any?) { onClose() }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy selector: Selector) -> Bool {
        if selector == #selector(NSResponder.cancelOperation(_:)) {
            onClose()
            return true
        }
        if selector == #selector(NSResponder.insertNewline(_:)) {
            onFind(field.stringValue, NSApp.currentEvent?.modifierFlags.contains(.shift) == true)
            return true
        }
        return false
    }
}

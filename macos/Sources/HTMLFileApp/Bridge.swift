import AppKit
import UniformTypeIdentifiers
import WebKit

/// The page's door to Hyperclay Desktop. Every check here runs before a call reaches
/// the host, and the host checks again. The page talks to `window.webkit.
/// messageHandlers.clay`; this object answers with a value, never an error
/// string, so the page can read the code (spike 2).
@MainActor
final class Bridge: NSObject, WKScriptMessageHandlerWithReply {
    /// Set by the launcher once the host answered.
    var origin = ""
    var isDocument: (URL?) -> Bool = { _ in false }
    var send: ([String: Any]) -> Bool = { _ in false }
    var connected: () -> Bool = { false }
    var recentInput: () -> Bool = { false }
    /// The host's reload: the launcher saves the page, or asks the person
    /// whether to lose what could not be saved, then reloads by its route rule.
    var reload: () async -> Void = {}
    var appName = ""
    var workerPath: String?
    weak var webView: WKWebView?
    weak var window: NSWindow?
    /// The panel's line when an app asks to keep what the person picks.
    var keepMessage: (String, Bool) -> String = { _, _ in "" }

    typealias Reply = @MainActor @Sendable (Any?, String?) -> Void

    private static let idShape = try! NSRegularExpression(pattern: "^[A-Za-z0-9_-]{1,24}$")
    private static let powerShape = try! NSRegularExpression(pattern: "^(?:[a-z][a-z-]{0,31}|service:[a-z][a-z0-9-]{1,30}[a-z0-9])$")
    private static let methodShape = try! NSRegularExpression(pattern: "^[A-Za-z]{1,32}$")
    private static let maxInFlight = 8
    private static let pickMethods: Set<String> = ["chooseFolder", "chooseFile", "saveFile"]
    private static let windowMethods: Set<String> = ["setTitle", "getBounds", "setBounds", "setBadge", "focus"]

    private var load = 0
    private var reported = false
    private var pending: [String: Reply] = [:]
    private var execs = Set<String>()
    private var calls: [String: (power: String, method: String, args: [String: Any])] = [:]
    private var lastResponse: (url: URL, served: String)?
    private var lastRestoreReload = Date.distantPast

    /// The URL without its #fragment: a navigation response never carries one.
    private static func withoutFragment(_ url: URL?) -> URL? {
        guard let url, var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return url }
        parts.fragment = nil
        return parts.url
    }
    private var panelOpen = false
    private var worker: Worker?
    let powers = Powers()

    // MARK: the page's calls

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage,
                               replyHandler: @escaping Reply) {
        let deny: (String) -> Void = { replyHandler(["ok": false, "code": $0], nil) }
        // 1. Only the top-level page. A same-origin iframe reports the very
        //    same origin (spike 2), so the origin check alone is not enough.
        guard message.frameInfo.isMainFrame else { return deny("permission_denied") }
        // 2. The page's origin is the one Hyperclay Desktop launched.
        let o = message.frameInfo.securityOrigin
        let port = o.port == 0 ? "" : ":\(o.port)"
        guard "\(o.protocol)://\(o.host)\(port)" == origin else { return deny("permission_denied") }
        // 3. The window still shows this HTML file.
        guard isDocument(message.webView?.url) else { return deny("permission_denied") }
        guard let body = message.body as? [String: Any] else { return deny("invalid") }
        if let cancel = body["cancel"] as? String {
            let key = "\(load).\(cancel)"
            if pending[key] != nil { _ = send(["type": "cancel", "id": key]) }
            return replyHandler(["ok": true], nil)
        }
        // 4. The host knows this load and is still there.
        guard reported, connected() else { return deny("host_gone") }
        // 5. Shapes and sizes.
        guard let id = body["id"] as? String, Self.matches(Self.idShape, id),
              let power = body["power"] as? String, Self.matches(Self.powerShape, power),
              let method = body["method"] as? String, Self.matches(Self.methodShape, method)
        else { return deny("invalid") }
        let args = body["args"] as? [String: Any] ?? [:]
        guard JSONSerialization.isValidJSONObject(args),
              let encoded = try? JSONSerialization.data(withJSONObject: args) else { return deny("invalid") }
        let big = method == "writeBytes" || method == "writeText" || (power == "ai" && method == "ask")
        let limit = power.hasPrefix("service:") && method == "invoke" ? 4 * 1024 * 1024 + 64 * 1024 : (big ? 22 << 20 : 1 << 20)
        guard encoded.count <= limit else { return deny("too_large") }
        let key = "\(load).\(id)"
        guard pending[key] == nil else { return deny("invalid") }
        // 6. A page that bypasses ClayJS's queue.
        guard pending.count < Self.maxInFlight else { return deny("busy") }
        pending[key] = replyHandler
        calls[key] = (power, method, args)
        guard send(["type": "call", "id": key, "power": power, "method": method, "args": args, "user": recentInput()]) else {
            finish(key, ["ok": false, "code": "host_gone"])
            return
        }
    }

    private static func matches(_ shape: NSRegularExpression, _ text: String) -> Bool {
        shape.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)) != nil
    }

    private func finish(_ key: String, _ value: [String: Any]) {
        guard let reply = pending.removeValue(forKey: key) else { return }
        calls[key] = nil
        reply(value, nil)
    }

    // MARK: loads

    /// The main frame's navigation response: remember its served nonce.
    func response(_ response: WKNavigationResponse) {
        guard response.isForMainFrame, let http = response.response as? HTTPURLResponse, let url = http.url else { return }
        lastResponse = (url, http.value(forHTTPHeaderField: "X-Clay-Served") ?? "")
    }

    /// Every main frame commit is a new load: the old load's calls end, and the
    /// host learns which code this load runs. A commit with no response of its
    /// own came from the back and forward cache, so it reloads from Hyperclay Desktop
    /// (at most once every 10 seconds, so a host that never names a load cannot
    /// make the window reload forever).
    func committed(_ url: URL?) {
        powers.dropAll()
        for key in Array(pending.keys) { finish(key, ["ok": false, "code": "stopped"]) }
        load += 1
        let matched = lastResponse.map { Self.withoutFragment($0.url) == Self.withoutFragment(url) } ?? false
        let served = matched ? lastResponse?.served ?? "" : ""
        lastResponse = nil
        reported = send(["type": "page", "id": String(load), "served": served])
        if !matched, isDocument(url), Date().timeIntervalSince(lastRestoreReload) > 10 {
            lastRestoreReload = Date()
            webView?.reloadFromOrigin()
        }
    }

    // MARK: the host's lines

    /// Handles one host line meant for the bridge and reports whether it was one.
    func heard(_ line: [String: Any]) -> Bool {
        switch line["type"] as? String {
        case "reply":
            guard let key = line["id"] as? String, pending[key] != nil else { return true }
            if line["native"] as? Bool == true {
                native(key, message: line["message"] as? String ?? "")
            } else if line["ok"] as? Bool == true {
                finish(key, ["ok": true, "value": line["value"] ?? NSNull()])
            } else {
                finish(key, ["ok": false, "code": line["code"] as? String ?? "io_error",
                             "message": line["message"] as? String ?? "", "url": line["url"] as? String ?? ""])
            }
            return true
        case "event":
            guard let key = line["id"] as? String, pending[key] != nil,
                  let name = line["name"] as? String, let dot = key.firstIndex(of: ".") else { return true }
            deliver(["kind": "event", "id": String(key[key.index(after: dot)...]), "name": name, "data": line["data"] ?? NSNull()])
            return true
        case "push":
            switch line["name"] as? String {
            case "revoke":
                let revoked = line["powers"] as? [String] ?? []
                powers.drop(revoked)
                deliver(["kind": "revoke", "powers": revoked])
                return true
            case "reload":
                Task { await reload() }
                return true
            default:
                return false
            }
        case "worker":
            relayToWorker(line["data"])
            return true
        default:
            return false
        }
    }

    /// Delivers to the top-level page only, with the data as an argument, so no
    /// script text is ever built from it (spike 2).
    private func deliver(_ detail: [String: Any]) {
        webView?.callAsyncJavaScript("window.dispatchEvent(new CustomEvent('clayapp', {detail}))",
                                     arguments: ["detail": detail], in: nil, in: .page) { _ in }
    }

    /// Delivers one launcher signal (a menu, menu bar or notification click, or
    /// a shortcut press) to the page.
    func signal(_ name: String, _ id: String) {
        deliver(["kind": "signal", "name": name, "id": id])
    }

    // MARK: native steps the host approved

    /// The host said yes to this call id. The launcher acts only on the method
    /// it recorded for that id, never on anything the host line carries.
    private func native(_ key: String, message: String = "") {
        guard let call = calls[key] else { return }
        if call.power == "files", Self.pickMethods.contains(call.method) {
            return pick(key, call.method, call.args, refusal: message)
        }
        if Powers.calls.contains("\(call.power).\(call.method)") {
            Task { finish(key, await powers.act(call.power, call.method, call.args)) }
            return
        }
        guard call.power == "app", Self.windowMethods.contains(call.method), let window else {
            return finish(key, ["ok": false, "code": "invalid"])
        }
        switch call.method {
        case "setTitle":
            let title = (call.args["title"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            window.title = title.isEmpty ? appName : String(title.prefix(200))
            finish(key, ["ok": true, "value": NSNull()])
        case "getBounds":
            let f = window.frame
            finish(key, ["ok": true, "value": ["x": f.minX, "y": f.minY, "width": f.width, "height": f.height]])
        case "setBounds":
            var f = window.frame
            func number(_ name: String) -> CGFloat? {
                guard let v = call.args[name] as? Double, v.isFinite else { return nil }
                return CGFloat(v)
            }
            if let x = number("x") { f.origin.x = x }
            if let y = number("y") { f.origin.y = y }
            if let w = number("width") { f.size.width = min(max(w, 100), 20_000) }
            if let h = number("height") { f.size.height = min(max(h, 100), 20_000) }
            window.setFrame(f, display: true, animate: false)
            finish(key, ["ok": true, "value": NSNull()])
        case "setBadge":
            let text = call.args["text"] as? String
            NSApp.dockTile.badgeLabel = text.map { String($0.prefix(8)) }
            finish(key, ["ok": true, "value": NSNull()])
        default:
            // focus never takes the keyboard from another app on a timer; right
            // after a shortcut or menu bar item of this app, it brings the window forward.
            if powers.consumeUserGesture() {
                powers.open()
            } else if NSApp.isActive {
                window.makeKeyAndOrderFront(nil)
            } else {
                NSApp.requestUserAttention(.informationalRequest)
            }
            finish(key, ["ok": true, "value": NSNull()])
        }
    }

    /// Shows the system panel for a pick the host approved and reports the
    /// person's choice back; the host checks the path and answers the page. When
    /// the host refused the last choice, refusal says why at the panel's top.
    private func pick(_ key: String, _ method: String, _ args: [String: Any], refusal: String = "") {
        guard !panelOpen, let window else { return finish(key, ["ok": false, "code": "busy"]) }
        let panel: NSSavePanel
        if method == "saveFile" {
            let save = NSSavePanel()
            let name = (args["suggestedName"] as? String ?? "").replacingOccurrences(of: "/", with: "-")
            save.nameFieldStringValue = String(name.prefix(255))
            panel = save
        } else {
            let open = NSOpenPanel()
            open.canChooseDirectories = method == "chooseFolder"
            open.canChooseFiles = method == "chooseFile"
            open.allowsMultipleSelection = false
            open.canCreateDirectories = method == "chooseFolder"
            if let exts = args["extensions"] as? [String], !exts.isEmpty {
                open.allowedContentTypes = exts.prefix(32).compactMap { UTType(filenameExtension: $0) }
            }
            panel = open
        }
        if let title = args["title"] as? String { panel.title = String(title.prefix(80)) }
        if args["keep"] as? Bool == true { panel.message = keepMessage(appName, method == "chooseFolder") }
        if !refusal.isEmpty { panel.message = String(refusal.prefix(400)) }
        panelOpen = true
        panel.beginSheetModal(for: window) { [weak self] result in
            guard let self else { return }
            self.panelOpen = false
            guard self.pending[key] != nil else { return }
            let path: Any = result == .OK ? (panel.url.map { ["path": $0.path] } ?? NSNull()) : NSNull()
            if !self.send(["type": "native", "id": key, "value": path]) {
                self.finish(key, ["ok": false, "code": "host_gone"])
            }
        }
    }

    // MARK: the worker

    private func relayToWorker(_ data: Any?) {
        guard let op = data as? [String: Any], JSONSerialization.isValidJSONObject(op),
              let line = try? JSONSerialization.data(withJSONObject: op) else { return }
        if op["op"] as? String == "exec", let id = op["id"] as? String { execs.insert(id) }
        if worker == nil {
            guard let path = workerPath, let started = Worker(path: path, onLine: { [weak self] result in
                if let done = result["done"] as? Bool, done, let id = result["id"] as? String {
                    self?.execs.remove(id)
                }
                _ = self?.send(["type": "worker", "data": result])
            }, onExit: { [weak self] in
                self?.worker = nil
                self?.execs.removeAll()
                _ = self?.send(["type": "worker", "name": "gone"])
            }) else {
                _ = send(["type": "worker", "name": "gone"])
                return
            }
            worker = started
        }
        if worker?.write(line) != true {
            worker?.stop()
        }
    }

    /// Hyperclay Desktop went away: every waiting call answers host_gone and the worker
    /// stops, which stops every command and what it started. Returns whether a
    /// command was running, so the window can say so.
    @discardableResult
    func hostLost() -> Bool {
        for key in Array(pending.keys) { finish(key, ["ok": false, "code": "host_gone"]) }
        reported = false
        let hadCommands = !execs.isEmpty
        execs.removeAll()
        stopWorker()
        return hadCommands
    }

    /// Stops the worker; the launcher calls it when it quits.
    func stopWorker() {
        worker?.stop()
        worker = nil
    }
}

/// The app's worker: Hyperclay Desktop's own binary, started by this launcher so macOS
/// judges its file access as this app's (spike 1). It reads one op per line
/// and exits when its input closes, so it never outlives the window, even if
/// the launcher crashes.
@MainActor
final class Worker {
    private let process = Process()
    private let input = Pipe()
    private let output = Pipe()
    private let writes = DispatchQueue(label: "com.htmlclay.htmlfileapp.worker-input")

    init?(path: String, onLine: @escaping @MainActor ([String: Any]) -> Void, onExit: @escaping @MainActor () -> Void) {
        guard path.hasPrefix("/"), FileManager.default.isExecutableFile(atPath: path) else { return nil }
        process.executableURL = URL(fileURLWithPath: path)
        process.arguments = ["--app-worker"]
        var environment = ["PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "HOME": NSHomeDirectory(), "TMPDIR": NSTemporaryDirectory()]
        // A test on a shared Mac limits what the worker's sweep may stop
        // (internal/procsweep, TestMarkerEnv). A person never sets it.
        if let marker = ProcessInfo.processInfo.environment["HTMLCLAY_SWEEP_TEST_MARKER"], !marker.isEmpty {
            environment["HTMLCLAY_SWEEP_TEST_MARKER"] = marker
        }
        process.environment = environment
        process.currentDirectoryURL = URL(fileURLWithPath: "/")
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        process.terminationHandler = { _ in DispatchQueue.main.async { MainActor.assumeIsolated { onExit() } } }
        do { try process.run() } catch { return nil }
        let reader = output.fileHandleForReading
        DispatchQueue.global(qos: .utility).async {
            var pending = Data()
            while true {
                let chunk = reader.availableData
                if chunk.isEmpty { break }
                pending.append(chunk)
                if pending.count > 32 << 20 { break }
                while let end = pending.firstIndex(of: 0x0A) {
                    let line = Data(pending[pending.startIndex..<end])
                    pending.removeSubrange(pending.startIndex...end)
                    guard let object = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any] else { continue }
                    nonisolated(unsafe) let result = object
                    DispatchQueue.main.async { MainActor.assumeIsolated { onLine(result) } }
                }
            }
        }
    }

    /// Queues one line for the worker. The write happens off the main thread,
    /// so a worker stuck on a slow disk never freezes the window; a worker that
    /// died ends its waiting calls through onExit.
    func write(_ line: Data) -> Bool {
        guard process.isRunning else { return false }
        let handle = input.fileHandleForWriting
        let data = line + Data([0x0A])
        writes.async { try? handle.write(contentsOf: data) }
        return true
    }

    func stop() {
        let handle = input.fileHandleForWriting
        writes.async { try? handle.close() }
        if process.isRunning { process.terminate() }
    }
}

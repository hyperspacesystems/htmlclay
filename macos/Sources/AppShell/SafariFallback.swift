import AppKit
import Darwin
import Foundation
import Network
import PreviewCore
import WebKit

/// Four-way navigation outcome shared with W1 (`Navigation.decide`).
public enum SafariNavAction: String, Equatable, Decodable, Sendable {
    case allowInWindow = "AllowInWindow"
    case openInBrowser = "OpenInBrowser"
    case askOpenInBrowser = "AskOpenInBrowser"
    case cancel = "Cancel"
}

public struct SafariNavRequest: Sendable {
    public var origin: String
    public var documentPath: String
    public var owner: String
    public var reach: [String]
    public var target: URL?
    public var mainFrame: Bool
    public var gesture: Bool

    public init(origin: String, documentPath: String, owner: String, reach: [String],
                target: URL?, mainFrame: Bool, gesture: Bool) {
        self.origin = origin
        self.documentPath = documentPath
        self.owner = owner
        self.reach = reach
        self.target = target
        self.mainFrame = mainFrame
        self.gesture = gesture
    }
}

/// W1's navigation rule (`Navigation.decide`) applied to Hyperclay Desktop's Safari
/// fallback window on macOS 14 and 15, without touching `HTMLFileApp`.
public enum SafariNavigation {
    public static func decide(_ r: SafariNavRequest) -> SafariNavAction {
        guard let url = r.target, url.user == nil, url.password == nil, !hasBackslashPath(url),
              let scheme = url.scheme?.lowercased()
        else { return .cancel }

        switch scheme {
        case "about":
            switch aboutName(url) {
            case "blank":
                return .allowInWindow
            case "srcdoc":
                return r.mainFrame ? .cancel : .allowInWindow
            default:
                return .cancel
            }
        case "data", "blob":
            return r.mainFrame ? .cancel : .allowInWindow
        case "mailto":
            guard r.mainFrame, r.gesture, url.host == nil,
                  !url.path.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            else { return .cancel }
            return isElsewhere(r.owner) ? .askOpenInBrowser : .openInBrowser
        case "http", "https":
            guard let targetOrigin = normalizedOrigin(url) else { return .cancel }
            let appOrigin = normalizedOriginString(r.origin)
            let sameOrigin = appOrigin != nil && targetOrigin == appOrigin
            if !r.mainFrame {
                if sameOrigin {
                    return matchesDocumentPath(url, documentPath: r.documentPath) ? .allowInWindow : .cancel
                }
                if !isElsewhere(r.owner) || inReach(targetOrigin, reach: r.reach) {
                    return .allowInWindow
                }
                return .cancel
            }
            if sameOrigin, matchesDocumentPath(url, documentPath: r.documentPath) {
                return .allowInWindow
            }
            guard r.gesture else { return .cancel }
            if !isElsewhere(r.owner) || (!sameOrigin && inReach(targetOrigin, reach: r.reach)) {
                return .openInBrowser
            }
            return .askOpenInBrowser
        default:
            return .cancel
        }
    }

    /// Applies W1's `decide` to Hyperclay Desktop's Safari fallback window:
    /// - Any clean `http://*.localhost:<port>`, `http://127.0.0.1:<port>`, or
    ///   `http://localhost:<port>` address served by Hyperclay Desktop stays inside the
    ///   window (`.allowInWindow`), because handing a `*.localhost` address back
    ///   to Safari on macOS 14 or 15 would fail to resolve.
    /// - Outside `http:`, `https:`, and `mailto:` addresses follow W1 with
    ///   `owner: "yours"`: main-frame navigations open in Safari only on a user
    ///   click (`.openInBrowser`), uninitiated top-level redirects cancel, and
    ///   embedded `http`/`https` subframes load in place.
    public static func decideInSafariWindow(target: URL?, port: Int, mainFrame: Bool, gesture: Bool) -> SafariNavAction {
        if let url = target, isHTMLClayHostAndPort(url, port: port) {
            guard isHTMLClayLocal(url, port: port), let targetOrigin = normalizedOrigin(url) else {
                return .cancel
            }
            return decide(SafariNavRequest(
                origin: targetOrigin,
                documentPath: cleanDocumentPath(url.path),
                owner: "yours",
                reach: [],
                target: url,
                mainFrame: mainFrame,
                gesture: gesture
            ))
        }
        return decide(SafariNavRequest(
            origin: "http://htmlclay.localhost:\(max(port, 1))",
            documentPath: "/",
            owner: "yours",
            reach: [],
            target: target,
            mainFrame: mainFrame,
            gesture: gesture
        ))
    }

    private static func isHTMLClayHostAndPort(_ url: URL, port: Int) -> Bool {
        guard port > 0, url.scheme?.lowercased() == "http", url.port == port,
              let host = cleanHost(url.host)
        else { return false }
        if host == "127.0.0.1" || host == "localhost" { return true }
        return host.hasSuffix(".localhost") && host.count > ".localhost".count
    }

    public static func cleanHost(_ raw: String?) -> String? {
        guard var host = raw?.lowercased(), !host.isEmpty else { return nil }
        if host.hasSuffix(".") { host.removeLast() }
        return host.isEmpty ? nil : host
    }

    public static func isHTMLClayLocalhost(_ url: URL, port: Int) -> Bool {
        guard port > 0, url.user == nil, url.password == nil,
              !hasBackslashPath(url), !hasEncodedSlash(url),
              url.scheme?.lowercased() == "http", url.port == port,
              let host = cleanHost(url.host)
        else { return false }
        return host.hasSuffix(".localhost") && host.count > ".localhost".count
    }

    public static func isHTMLClayLocal(_ url: URL, port: Int) -> Bool {
        if isHTMLClayLocalhost(url, port: port) { return true }
        guard port > 0, url.user == nil, url.password == nil,
              !hasBackslashPath(url), !hasEncodedSlash(url),
              url.scheme?.lowercased() == "http", url.port == port,
              let host = cleanHost(url.host)
        else { return false }
        return host == "127.0.0.1" || host == "localhost"
    }

    public static func isDashboardHost(_ rawHost: String?) -> Bool {
        guard let host = cleanHost(rawHost) else { return false }
        return host == "htmlclay.localhost" || host == "dashboard.htmlclay.localhost"
    }

    /// A window's address may still carry Hyperclay Desktop's former port for a moment
    /// after a port change, so window reuse compares hosts, not ports.
    public static func reusesDashboardWindow(target: URL, current: URL?, port: Int) -> Bool {
        guard isHTMLClayLocalhost(target, port: port), isDashboardHost(target.host),
              let current, isHTMLClayLocalhost(current, port: current.port ?? port)
        else { return false }
        return isDashboardHost(current.host)
    }

    public static func matchesOpenDocument(target: URL, current: URL?, port: Int) -> Bool {
        guard isHTMLClayLocalhost(target, port: port), !isDashboardHost(target.host),
              let current, isHTMLClayLocalhost(current, port: current.port ?? port),
              cleanHost(target.host) == cleanHost(current.host)
        else { return false }
        let targetDoc = cleanDocumentPath(target.path)
        let curDoc = cleanDocumentPath(current.path)
        if isDownloadPage(target) { return isDownloadPage(current) && target.query == current.query }
        if targetDoc == curDoc { return true }
        return targetDoc != "/" && curDoc.hasPrefix(targetDoc + "/")
    }

    /// The page behind "Download as one HTML file…" (internal/downloadpage). Its query names the HTML file.
    public static func isDownloadPage(_ url: URL) -> Bool {
        cleanDocumentPath(url.path) == "/_/download"
    }

    /// The same Hyperclay Desktop address on the new port, or nil when url is not on
    /// Hyperclay Desktop's former port.
    public static func moved(_ url: URL, from old: Int, to new: Int) -> URL? {
        guard isHTMLClayLocal(url, port: old),
              var parts = URLComponents(url: url, resolvingAgainstBaseURL: false)
        else { return nil }
        parts.port = new
        return parts.url
    }

    public static func downloadStaysLocal(_ url: URL, port: Int) -> Bool {
        switch url.scheme?.lowercased() {
        case "blob", "data":
            return true
        case "http":
            return isHTMLClayLocal(url, port: port)
        default:
            return false
        }
    }

    /// Returns the committed HTML file URL when `currentURL` is on a client-side
    /// `pushState` sub-route beneath a page (which the
    /// file server has no route for), or `nil` when `webView.reload()` should
    /// reload `currentURL` directly (including Dashboard SPA routes).
    public static func reloadTarget(currentURL: URL?, lastCommittedURL: URL?, port: Int) -> URL? {
        guard let current = currentURL, current.absoluteString.lowercased() != "about:blank" else {
            return lastCommittedURL
        }
        guard let committed = lastCommittedURL,
              isHTMLClayLocal(committed, port: port),
              normalizedOrigin(current) == normalizedOrigin(committed)
        else { return nil }
        let committedClean = cleanDocumentPath(committed.path)
        guard PageName.isPage(committedClean) else { return nil }
        let currentClean = cleanDocumentPath(current.path)
        if currentClean != committedClean, currentClean.hasPrefix(committedClean + "/") {
            return committed
        }
        return nil
    }

    /// Address placed on the clipboard by Copy Address, stripping any transient
    /// `/enter?ticket=...` one-time sign-in query on the dashboard host.
    public static func copyableAddress(currentURL: URL?, fallbackURL: URL?) -> String? {
        let candidate: URL?
        if let currentURL, !currentURL.absoluteString.isEmpty,
           currentURL.absoluteString.lowercased() != "about:blank" {
            candidate = currentURL
        } else {
            candidate = fallbackURL
        }
        guard let url = candidate else { return nil }
        if isDashboardHost(url.host), cleanDocumentPath(url.path) == "/enter",
           var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) {
            parts.path = "/"
            parts.queryItems = nil
            parts.fragment = nil
            return parts.url?.absoluteString ?? url.absoluteString
        }
        return url.absoluteString
    }

    public static func initialTitle(for url: URL) -> String {
        if isDashboardHost(url.host) { return "Hyperclay Desktop" }
        let name = (cleanDocumentPath(url.path) as NSString).lastPathComponent
        if !name.isEmpty, name != "/" { return name }
        return cleanHost(url.host) ?? "Hyperclay Desktop"
    }

    public static func isElsewhere(_ owner: String) -> Bool {
        !owner.isEmpty && owner != "yours"
    }

    public static func isUserGesture(_ action: AnyObject, navigationType: WKNavigationType) -> Bool {
        let sel = NSSelectorFromString("_isUserInitiated")
        if action.responds(to: sel), let imp = action.method?(for: sel) {
            typealias Getter = @convention(c) (AnyObject, Selector) -> Bool
            return unsafeBitCast(imp, to: Getter.self)(action, sel)
        }
        return navigationType == .linkActivated
    }

    public static func recentInput(_ at: Date?, now: Date) -> Bool {
        guard let at else { return false }
        return now.timeIntervalSince(at) < 5
    }

    public static func normalizedOrigin(_ url: URL) -> String? {
        guard url.user == nil, url.password == nil, let scheme = url.scheme?.lowercased() else { return nil }
        let defaultPort: Int
        switch scheme {
        case "http", "ws":
            defaultPort = 80
        case "https", "wss":
            defaultPort = 443
        default:
            return nil
        }
        guard var host = url.host?.lowercased() else { return nil }
        if host.hasSuffix(".") { host.removeLast() }
        guard !host.isEmpty else { return nil }
        if host.contains(":") { host = "[\(host)]" }
        if let port = url.port, port != defaultPort {
            return "\(scheme)://\(host):\(port)"
        }
        return "\(scheme)://\(host)"
    }

    public static func normalizedOriginString(_ raw: String) -> String? {
        guard !raw.isEmpty, let url = URL(string: raw) else { return nil }
        return normalizedOrigin(url)
    }

    public static func cleanDocumentPath(_ path: String) -> String {
        var stack: [String] = []
        for seg in path.split(separator: "/", omittingEmptySubsequences: false) {
            switch seg {
            case "", ".":
                continue
            case "..":
                if !stack.isEmpty { stack.removeLast() }
            default:
                stack.append(String(seg))
            }
        }
        return "/" + stack.joined(separator: "/")
    }

    public static func matchesDocumentPath(_ url: URL, documentPath: String) -> Bool {
        guard !documentPath.isEmpty, !hasBackslashPath(url), !hasEncodedSlash(url) else { return false }
        let cleanDoc = cleanDocumentPath(documentPath)
        let cleanTarget = cleanDocumentPath(url.path)
        if cleanTarget == cleanDoc { return true }
        return cleanDoc != "/" && cleanTarget.hasPrefix(cleanDoc + "/")
    }

    private static func hasEncodedSlash(_ url: URL) -> Bool {
        let rawPath = URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedPath.lowercased() ?? ""
        return rawPath.contains("%2f")
    }

    private static func hasBackslashPath(_ url: URL) -> Bool {
        if url.path.contains("\\") { return true }
        let rawPath = URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedPath.lowercased() ?? ""
        return rawPath.contains("\\") || rawPath.contains("%5c")
    }

    private static func aboutName(_ url: URL) -> String? {
        guard url.host == nil else { return nil }
        let raw = url.absoluteString
        guard raw.lowercased().hasPrefix("about:") else { return nil }
        let after = raw.dropFirst("about:".count)
        let end = after.firstIndex(where: { $0 == "?" || $0 == "#" }) ?? after.endIndex
        let name = String(after[..<end]).lowercased()
        return name.hasPrefix("/") ? nil : name
    }

    private static func inReach(_ targetOrigin: String, reach: [String]) -> Bool {
        reach.contains { normalizedOriginString($0) == targetOrigin || underPattern(targetOrigin, $0) }
    }

    /// A pattern origin, scheme://*.base[:port], covers every host under base
    /// (the same rule as Go's netlimit.Allows and HTMLFileApp's Navigation).
    private static func underPattern(_ targetOrigin: String, _ entry: String) -> Bool {
        guard let star = entry.range(of: "://*."), let sep = targetOrigin.range(of: "://") else { return false }
        let rest = entry[star.upperBound...]
        guard !rest.contains("*"), targetOrigin[..<sep.lowerBound] == entry[..<star.lowerBound] else { return false }
        let base = rest.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
        let host = targetOrigin[sep.upperBound...].split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
        let basePort = base.count > 1 ? base[1] : ""
        let hostPort = host.count > 1 ? host[1] : ""
        return basePort == hostPort && host[0].hasSuffix("." + base[0])
    }
}

final class ResolverContinuationGate: @unchecked Sendable {
    private let lock = NSLock()
    private var done = false
    private let continuation: CheckedContinuation<Bool, Never>

    init(_ continuation: CheckedContinuation<Bool, Never>) {
        self.continuation = continuation
    }

    func finish(_ value: Bool) {
        lock.lock()
        let first = !done
        done = true
        lock.unlock()
        if first { continuation.resume(returning: value) }
    }
}

/// Detects when Hyperclay Desktop must use its own `WKWebView` window instead of
/// Safari (default browser is Safari AND the system resolver cannot resolve the
/// `*.localhost` name to a loopback address) and configures the loopback proxy.
public enum SafariFallback {
    public static let safariBundleIDs: Set<String> = [
        "com.apple.safari",
        "com.apple.safaritechnologypreview",
    ]

    public static func isSafariBundleID(_ bundleID: String?) -> Bool {
        guard let id = bundleID?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(), !id.isEmpty else {
            return false
        }
        return safariBundleIDs.contains(id)
    }

    public static func liveDefaultBrowserBundleID() -> String? {
        guard let probe = URL(string: "http://example.com"),
              let appURL = NSWorkspace.shared.urlForApplication(toOpen: probe)
        else { return nil }
        if let id = Bundle(url: appURL)?.bundleIdentifier, !id.isEmpty {
            return id
        }
        if appURL.deletingPathExtension().lastPathComponent.lowercased() == "safari" {
            return "com.apple.Safari"
        }
        return nil
    }

    public static func isLoopbackIPv4(_ networkOrderAddr: UInt32) -> Bool {
        (UInt32(bigEndian: networkOrderAddr) >> 24) == 127
    }

    public static func isLoopbackIPv6(_ addr: in6_addr) -> Bool {
        withUnsafeBytes(of: addr) { raw in
            guard raw.count == 16 else { return false }
            for i in 0..<15 where raw[i] != 0 { return false }
            return raw[15] == 1
        }
    }

    public static func resolvesToLoopbackSync(_ rawHost: String) -> Bool {
        guard let host = SafariNavigation.cleanHost(rawHost) else { return false }
        var hints = addrinfo()
        hints.ai_family = AF_UNSPEC
        hints.ai_socktype = SOCK_STREAM
        var result: UnsafeMutablePointer<addrinfo>?
        let rc = getaddrinfo(host, nil, &hints, &result)
        guard rc == 0, let first = result else { return false }
        defer { freeaddrinfo(first) }
        var cur: UnsafeMutablePointer<addrinfo>? = first
        while let info = cur {
            if info.pointee.ai_family == AF_INET, let sa = info.pointee.ai_addr {
                let addr = sa.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { $0.pointee.sin_addr.s_addr }
                if isLoopbackIPv4(addr) { return true }
            } else if info.pointee.ai_family == AF_INET6, let sa = info.pointee.ai_addr {
                let addr = sa.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { $0.pointee.sin6_addr }
                if isLoopbackIPv6(addr) { return true }
            }
            cur = info.pointee.ai_next
        }
        return false
    }

    public static func resolvesToLoopback(_ rawHost: String, timeout: TimeInterval = 0.4) async -> Bool {
        guard let host = SafariNavigation.cleanHost(rawHost) else { return false }
        return await withCheckedContinuation { continuation in
            let gate = ResolverContinuationGate(continuation)
            DispatchQueue.global(qos: .userInitiated).async {
                gate.finish(resolvesToLoopbackSync(host))
            }
            let wait = max(timeout, 0.05)
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + wait) {
                gate.finish(false)
            }
        }
    }

    public static func shouldUseWindow(
        for url: URL,
        hostPort: Int,
        defaultBrowserBundleID: () -> String?,
        resolvesHost: (String) async -> Bool
    ) async -> Bool {
        guard SafariNavigation.isHTMLClayLocalhost(url, port: hostPort),
              let host = SafariNavigation.cleanHost(url.host)
        else { return false }
        guard isSafariBundleID(defaultBrowserBundleID()) else { return false }
        return !(await resolvesHost(host))
    }

    public static func makeProxyConfiguration(port: Int) -> ProxyConfiguration? {
        guard port > 0, port <= Int(UInt16.max),
              let nwPort = NWEndpoint.Port(rawValue: UInt16(port))
        else { return nil }
        var proxy = ProxyConfiguration(
            httpCONNECTProxy: .hostPort(host: .ipv4(.loopback), port: nwPort),
            tlsOptions: nil
        )
        proxy.matchDomains = [".localhost"]
        proxy.allowFailover = false
        return proxy
    }

    @MainActor
    public static func configureLocalhostProxy(_ store: WKWebsiteDataStore, port: Int) {
        guard let proxy = makeProxyConfiguration(port: port) else { return }
        store.proxyConfigurations = [proxy]
    }
}

/// Safari-style download detection and collision-numbered destination naming in
/// `~/Downloads` without prompting.
public enum SafariDownload {
    /// An answer the server refused (4xx or 5xx). Saving it would leave the
    /// error's text in Downloads under the name of the file the person wanted.
    public static func refused(_ response: URLResponse?) -> Bool {
        ((response as? HTTPURLResponse)?.statusCode ?? 200) >= 400
    }

    /// Marks a finished download the way Safari does, so Gatekeeper asks before
    /// a downloaded program or script runs.
    public static func markDownloaded(_ file: URL, from source: URL?) {
        var properties: [String: Any] = [
            kLSQuarantineTypeKey as String: kLSQuarantineTypeWebDownload as String,
            kLSQuarantineAgentNameKey as String: "Hyperclay Desktop",
        ]
        if let source, let scheme = source.scheme?.lowercased(), scheme == "http" || scheme == "https" {
            properties[kLSQuarantineDataURLKey as String] = source
        }
        var values = URLResourceValues()
        values.quarantineProperties = properties
        var target = file
        try? target.setResourceValues(values)
    }

    public static func isAttachment(_ response: URLResponse?) -> Bool {
        guard let http = response as? HTTPURLResponse,
              let raw = http.value(forHTTPHeaderField: "Content-Disposition")
        else { return false }
        let kind = raw.split(separator: ";", maxSplits: 1, omittingEmptySubsequences: false)
            .first?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() ?? ""
        return kind == "attachment"
    }

    public static func headerFilename(_ response: URLResponse?) -> String? {
        guard let http = response as? HTTPURLResponse,
              let raw = http.value(forHTTPHeaderField: "Content-Disposition")
        else { return nil }
        var fallback: String?
        for part in raw.split(separator: ";").dropFirst() {
            let trimmed = part.trimmingCharacters(in: .whitespacesAndNewlines)
            guard let eq = trimmed.firstIndex(of: "=") else { continue }
            let key = trimmed[..<eq].trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            var value = String(trimmed[trimmed.index(after: eq)...]).trimmingCharacters(in: .whitespacesAndNewlines)
            if value.hasPrefix("\""), value.hasSuffix("\""), value.count >= 2 {
                value.removeFirst()
                value.removeLast()
            }
            if key == "filename*" {
                if let quoteRange = value.range(of: "''") {
                    let encoded = String(value[quoteRange.upperBound...])
                    if let decoded = encoded.removingPercentEncoding, !decoded.isEmpty {
                        return decoded
                    }
                }
            } else if key == "filename", !value.isEmpty {
                fallback = value
            }
        }
        return fallback
    }

    public static func sanitizeFilename(_ raw: String) -> String {
        let normalized = raw.replacingOccurrences(of: "\\", with: "/")
        let last = (normalized as NSString).lastPathComponent
        var cleaned = ""
        for scalar in last.unicodeScalars {
            if CharacterSet.controlCharacters.contains(scalar) ||
               (0x202A...0x202E).contains(scalar.value) ||
               (0x2066...0x2069).contains(scalar.value) {
                continue
            }
            cleaned.unicodeScalars.append(scalar)
        }
        var trimmed = cleaned.trimmingCharacters(in: .whitespacesAndNewlines)
        while trimmed.hasPrefix(".") { trimmed.removeFirst() }
        trimmed = trimmed.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "download" : trimmed
    }

    public static func resolvedFilename(suggested: String, response: URLResponse?) -> String {
        let trimmed = suggested.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty, trimmed.lowercased() != "unknown",
           let fromSuggested = Optional(sanitizeFilename(trimmed)), fromSuggested != "download" || trimmed.lowercased() == "download" {
            return fromSuggested
        }
        if let fromHeader = headerFilename(response) {
            return sanitizeFilename(fromHeader)
        }
        return sanitizeFilename(trimmed)
    }

    public static func destination(
        in folder: URL,
        suggestedFilename: String,
        response: URLResponse? = nil,
        excluding taken: Set<URL> = [],
        fileManager: FileManager = .default
    ) -> URL? {
        if refused(response) { return nil }
        try? fileManager.createDirectory(at: folder, withIntermediateDirectories: true)
        let name = resolvedFilename(suggested: suggestedFilename, response: response)
        let base = (name as NSString).deletingPathExtension
        let ext = (name as NSString).pathExtension
        for n in 1...999 {
            let candidate = n == 1 ? name : (ext.isEmpty ? "\(base) \(n)" : "\(base) \(n).\(ext)")
            let url = folder.appendingPathComponent(candidate)
            if !fileManager.fileExists(atPath: url.path), !taken.contains(url) { return url }
        }
        return nil
    }
}

import Foundation
import WebKit

enum NavAction: String, Equatable, Decodable {
    case allowInWindow = "AllowInWindow"
    case openInBrowser = "OpenInBrowser"
    case askOpenInBrowser = "AskOpenInBrowser"
    case cancel = "Cancel"
}

struct NavRequest {
    var origin: String
    var documentPath: String
    var owner: String
    var reach: [String]
    var target: URL?
    var mainFrame: Bool
    var gesture: Bool
}

enum Navigation {
    static func decide(_ r: NavRequest) -> NavAction {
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

    static func isElsewhere(_ owner: String) -> Bool {
        !owner.isEmpty && owner != "yours"
    }

    static func isUserGesture(_ action: AnyObject, navigationType: WKNavigationType) -> Bool {
        let sel = NSSelectorFromString("_isUserInitiated")
        if action.responds(to: sel), let imp = action.method?(for: sel) {
            typealias Getter = @convention(c) (AnyObject, Selector) -> Bool
            return unsafeBitCast(imp, to: Getter.self)(action, sel)
        }
        return navigationType == .linkActivated
    }

    /// A real mouse-down or key-down in the window in the last 5 seconds counts
    /// as a click, so a page that opens a window after awaiting a fetch (ClayJS's
    /// New and Duplicate) still opens it, as Chromium's user activation allows.
    static func recentInput(_ at: Date?, now: Date) -> Bool {
        guard let at else { return false }
        return now.timeIntervalSince(at) < 5
    }

    /// A download the window saves itself: a blob or data URL, or a file on the
    /// app's own origin. Any other address follows the navigation rule.
    static func downloadStaysLocal(_ url: URL, origin: String) -> Bool {
        switch url.scheme?.lowercased() {
        case "blob", "data":
            return true
        case "http", "https":
            guard let own = normalizedOriginString(origin) else { return false }
            return normalizedOrigin(url) == own
        default:
            return false
        }
    }

    /// The page is on its own document's pushState route, not the document.
    static func onRoute(_ url: URL?, documentPath: String) -> Bool {
        guard let url, !documentPath.isEmpty else { return false }
        return cleanDocumentPath(url.path) != documentPath
    }

    static func normalizedOrigin(_ url: URL) -> String? {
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

    static func normalizedOriginString(_ raw: String) -> String? {
        guard !raw.isEmpty, let url = URL(string: raw) else { return nil }
        return normalizedOrigin(url)
    }

    static func cleanDocumentPath(_ path: String) -> String {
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

    static func matchesDocumentPath(_ url: URL, documentPath: String) -> Bool {
        guard !documentPath.isEmpty, !hasBackslashPath(url) else { return false }
        let rawPath = URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedPath.lowercased() ?? ""
        if rawPath.contains("%2f") { return false }
        let cleanDoc = cleanDocumentPath(documentPath)
        let cleanTarget = cleanDocumentPath(url.path)
        if cleanTarget == cleanDoc { return true }
        return cleanDoc != "/" && cleanTarget.hasPrefix(cleanDoc + "/")
    }

    static func matchesDocument(_ url: URL?, origin: String, documentPath: String) -> Bool {
        guard let url, let appOrigin = normalizedOriginString(origin),
              normalizedOrigin(url) == appOrigin
        else { return false }
        return matchesDocumentPath(url, documentPath: documentPath)
    }

    static func rewriteDocumentURL(_ rawURL: String, origin: String, from oldDocPath: String, to newDocPath: String) -> String? {
        guard let url = URL(string: rawURL),
              matchesDocument(url, origin: origin, documentPath: oldDocPath),
              var parts = URLComponents(url: url, resolvingAgainstBaseURL: false)
        else { return nil }
        let oldClean = cleanDocumentPath(oldDocPath)
        let newClean = cleanDocumentPath(newDocPath)
        let curClean = cleanDocumentPath(url.path)
        let suffix: String
        if oldClean != "/", curClean.hasPrefix(oldClean + "/") {
            suffix = String(curClean.dropFirst(oldClean.count))
        } else {
            suffix = ""
        }
        parts.path = newClean + suffix
        return parts.url?.absoluteString
    }

    static func replacePathScript(from oldDocPath: String, to newDocPath: String) -> String {
        let oldClean = cleanDocumentPath(oldDocPath)
        var newParts = URLComponents()
        newParts.path = cleanDocumentPath(newDocPath)
        let oldLit = jsonStringLiteral(oldClean)
        let newEsc = jsonStringLiteral(newParts.percentEncodedPath)
        return """
        (() => {
          if (window !== window.top) return;
          const prev = \(oldLit), next = \(newEsc);
          const cur = window.location.pathname;
          const dec = (s) => { try { return decodeURIComponent(s); } catch (_) { return s; } };
          let suffix = "";
          if (prev !== "/" && cur.startsWith("/")) {
            const prevSegs = prev.slice(1).split("/");
            const curSegs = cur.slice(1).split("/");
            if (curSegs.length > prevSegs.length && prevSegs.every((seg, i) => dec(curSegs[i]) === seg)) {
              suffix = "/" + curSegs.slice(prevSegs.length).join("/");
            }
          }
          window.history.replaceState(window.history.state, "", next + suffix + window.location.search + window.location.hash);
        })();
        """
    }

    private static func jsonStringLiteral(_ value: String) -> String {
        guard let data = try? JSONEncoder().encode(value),
              let text = String(data: data, encoding: .utf8)
        else { return "\"\"" }
        return text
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
    /// (the same rule as Go's netlimit.Allows).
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

enum WebRTC {
    static let disableScript = #"(() => { for (const n of ["RTCPeerConnection", "webkitRTCPeerConnection"]) { try { delete window[n]; } catch (_) {} } })();"#

    @MainActor
    static func apply(to configuration: WKWebViewConfiguration, owner: String?) {
        apply(to: configuration.preferences, userContentController: configuration.userContentController, owner: owner)
    }

    @MainActor
    static func apply(to preferences: AnyObject, userContentController: WKUserContentController?, owner: String?) {
        guard owner == "elsewhere" else { return }
        let sel = NSSelectorFromString("_setPeerConnectionEnabled:")
        if preferences.responds(to: sel), let imp = preferences.method?(for: sel) {
            typealias Setter = @convention(c) (AnyObject, Selector, Bool) -> Void
            unsafeBitCast(imp, to: Setter.self)(preferences, sel, false)
        }
        userContentController?.addUserScript(
            WKUserScript(source: disableScript, injectionTime: .atDocumentStart, forMainFrameOnly: false)
        )
    }
}

enum WindowCookie {
    static func make(url: URL, windowKey: String?) -> HTTPCookie? {
        guard let key = windowKey, !key.isEmpty,
              url.user == nil, url.password == nil,
              let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https",
              var host = url.host?.lowercased()
        else { return nil }
        if host.hasSuffix(".") { host.removeLast() }
        guard !host.isEmpty else { return nil }
        var originParts = URLComponents()
        originParts.scheme = scheme
        originParts.host = host.contains(":") ? "[\(host)]" : host
        originParts.port = url.port
        originParts.path = "/"
        guard let originURL = originParts.url else { return nil }
        return HTTPCookie(properties: [
            .name: "clay-window",
            .value: key,
            .originURL: originURL,
            .path: "/",
            HTTPCookiePropertyKey("HttpOnly"): "TRUE",
        ])
    }
}

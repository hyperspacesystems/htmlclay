import CoreServices
import Darwin
import Foundation
import WebKit
import XCTest
@testable import AppShell

private struct W1FixtureCase: Decodable {
    let name: String
    let origin: String
    let documentPath: String
    let owner: String
    let reach: [String]
    let target: String
    let mainFrame: Bool
    let gesture: Bool
    let want: SafariNavAction
}

final class SafariFallbackTests: XCTestCase {
    private static var w1FixtureURL: URL {
        URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appendingPathComponent("HTMLFileAppTests/Fixtures/navigation-cases.json")
    }

    /// Behaviour guarded: `SafariNavigation.decide` answers the exact four
    /// actions for every case in W1's `navigation-cases.json` fixture without
    /// touching `HTMLFileApp`.
    /// Bugs that fail it: drift between `SafariNavigation.decide` and W1's
    /// navigation rule on schemes, gestures, subframes, `reach`, `%2f`, or `%5c`.
    func testNavigationCasesMatchW1Fixture() throws {
        let data = try Data(contentsOf: Self.w1FixtureURL)
        let cases = try JSONDecoder().decode([W1FixtureCase].self, from: data)
        XCTAssertFalse(cases.isEmpty)
        for c in cases {
            let target = c.target.isEmpty ? nil : URL(string: c.target)
            let got = SafariNavigation.decide(SafariNavRequest(
                origin: c.origin,
                documentPath: c.documentPath,
                owner: c.owner,
                reach: c.reach,
                target: target,
                mainFrame: c.mainFrame,
                gesture: c.gesture
            ))
            XCTAssertEqual(got, c.want, "\(c.name) (\(c.target))")
        }
    }

    /// Behaviour guarded: `SafariNavigation.decideInSafariWindow` keeps all
    /// Hyperclay Desktop `*.localhost:<port>` and local loopback pages inside the
    /// fallback window (even without a user gesture, for `/enter` and detour
    /// redirects), hands user-initiated outside `http`/`https`/`mailto` links
    /// to Safari (`.openInBrowser`), cancels uninitiated outside top-level
    /// redirects and unsafe schemes/paths, and restricts local downloads to
    /// `blob:`, `data:`, and Hyperclay Desktop's port.
    /// Bugs that fail it: sending a cross-origin `*.localhost` file link out to
    /// Safari (where it fails on macOS 14/15), cancelling a dashboard 302
    /// redirect with `gesture: false`, opening an outside `https://` popup
    /// without a click, or allowing `https://evil.test` in `downloadStaysLocal`.
    func testSafariWindowNavigationKeepsHTMLClayPagesAndSendsExternalClicksToSafari() throws {
        func u(_ raw: String) throws -> URL { try XCTUnwrap(URL(string: raw)) }
        let port = 1212

        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://htmlclay.localhost:1212/enter?ticket=abc"), port: port, mainFrame: true, gesture: false), .allowInWindow)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://dashboard.htmlclay.localhost:1212/"), port: port, mainFrame: true, gesture: false), .allowInWindow)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://notes.htmlclay.localhost:1212/todo.html"), port: port, mainFrame: true, gesture: false), .allowInWindow)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://htmlclay-fig.localhost:1212/app.htmlclay"), port: port, mainFrame: true, gesture: true), .allowInWindow)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://127.0.0.1:1212/programs"), port: port, mainFrame: true, gesture: false), .allowInWindow)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://notes.htmlclay.localhost:1212/embed.html"), port: port, mainFrame: false, gesture: false), .allowInWindow)

        // Outside addresses go to real Safari only on a user click; another local port is outside Hyperclay Desktop.
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("https://hyperclay.com/docs"), port: port, mainFrame: true, gesture: true), .openInBrowser)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("https://hyperclay.com/docs"), port: port, mainFrame: true, gesture: false), .cancel)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://other.localhost:3000/"), port: port, mainFrame: true, gesture: true), .openInBrowser)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("mailto:team@example.com"), port: port, mainFrame: true, gesture: true), .openInBrowser)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("mailto:team@example.com"), port: port, mainFrame: true, gesture: false), .cancel)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("https://player.example.com/embed"), port: port, mainFrame: false, gesture: false), .allowInWindow)

        // Traversal, userinfo, and dangerous schemes cancel even on Hyperclay Desktop's host.
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://htmlclay.localhost:1212/a%2fb"), port: port, mainFrame: true, gesture: true), .cancel)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://htmlclay.localhost:1212/a%5cb"), port: port, mainFrame: true, gesture: true), .cancel)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("http://user@htmlclay.localhost:1212/"), port: port, mainFrame: true, gesture: true), .cancel)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("javascript:alert(1)"), port: port, mainFrame: true, gesture: true), .cancel)
        XCTAssertEqual(SafariNavigation.decideInSafariWindow(target: try u("file:///etc/passwd"), port: port, mainFrame: true, gesture: true), .cancel)

        XCTAssertTrue(SafariNavigation.downloadStaysLocal(try u("blob:http://htmlclay1.localhost:1212/123"), port: port))
        XCTAssertTrue(SafariNavigation.downloadStaysLocal(try u("data:text/plain,hello"), port: port))
        XCTAssertTrue(SafariNavigation.downloadStaysLocal(try u("http://htmlclay.localhost:1212/api/workspace/r1/download?path=a.html"), port: port))
        XCTAssertFalse(SafariNavigation.downloadStaysLocal(try u("https://evil.example/exfil"), port: port))
        XCTAssertFalse(SafariNavigation.downloadStaysLocal(try u("http://htmlclay.localhost:9999/other"), port: port))
    }

    /// Behaviour guarded: `SafariFallback.shouldUseWindow` activates only when
    /// (A) the URL is a Hyperclay Desktop `http://*.localhost:<port>` address, (B) the
    /// default browser is Safari or Safari Technology Preview, AND (C) the
    /// system resolver does not resolve that host to a loopback IP (`127.0.0.0/8`
    /// or `::1`).
    /// Bugs that fail it: opening the fallback window for Chrome/Firefox users,
    /// opening the fallback window on macOS 26 where `*.localhost` resolves to
    /// loopback, treating a captive-portal public IP (`198.51.100.5`) as
    /// loopback, or routing non-localhost URLs into the fallback window.
    func testFallbackTriggersOnlyForSafariWhenLocalhostDoesNotResolveToLoopback() async throws {
        let dash = try XCTUnwrap(URL(string: "http://HTMLCLAY.LOCALHOST.:1212/enter?ticket=t1"))
        let external = try XCTUnwrap(URL(string: "https://hyperclay.com"))
        let recovered = try XCTUnwrap(URL(string: "http://127.0.0.1:1212/recovered"))

        var queriedHost: String?
        let safariUnresolved = await SafariFallback.shouldUseWindow(
            for: dash,
            hostPort: 1212,
            defaultBrowserBundleID: { "com.apple.Safari" },
            resolvesHost: { host in queriedHost = host; return false }
        )
        XCTAssertTrue(safariUnresolved)
        XCTAssertEqual(queriedHost, "htmlclay.localhost")

        let stpUnresolved = await SafariFallback.shouldUseWindow(
            for: dash,
            hostPort: 1212,
            defaultBrowserBundleID: { "com.apple.SafariTechnologyPreview" },
            resolvesHost: { _ in false }
        )
        XCTAssertTrue(stpUnresolved)

        let safariResolvedOnMacOS26 = await SafariFallback.shouldUseWindow(
            for: dash,
            hostPort: 1212,
            defaultBrowserBundleID: { "com.apple.Safari" },
            resolvesHost: { _ in true }
        )
        XCTAssertFalse(safariResolvedOnMacOS26)

        let chromeUnresolved = await SafariFallback.shouldUseWindow(
            for: dash,
            hostPort: 1212,
            defaultBrowserBundleID: { "com.google.Chrome" },
            resolvesHost: { _ in false }
        )
        XCTAssertFalse(chromeUnresolved)

        let externalOnSafari = await SafariFallback.shouldUseWindow(
            for: external,
            hostPort: 1212,
            defaultBrowserBundleID: { "com.apple.Safari" },
            resolvesHost: { _ in false }
        )
        XCTAssertFalse(externalOnSafari)

        let recoveredOnSafari = await SafariFallback.shouldUseWindow(
            for: recovered,
            hostPort: 1212,
            defaultBrowserBundleID: { "com.apple.Safari" },
            resolvesHost: { _ in false }
        )
        XCTAssertFalse(recoveredOnSafari)

        XCTAssertTrue(SafariFallback.isLoopbackIPv4(inet_addr("127.0.0.1")))
        XCTAssertTrue(SafariFallback.isLoopbackIPv4(inet_addr("127.42.0.9")))
        XCTAssertFalse(SafariFallback.isLoopbackIPv4(inet_addr("198.51.100.5")))

        var v6Loop = in6_addr()
        _ = inet_pton(AF_INET6, "::1", &v6Loop)
        XCTAssertTrue(SafariFallback.isLoopbackIPv6(v6Loop))
        var v6Public = in6_addr()
        _ = inet_pton(AF_INET6, "2001:db8::1", &v6Public)
        XCTAssertFalse(SafariFallback.isLoopbackIPv6(v6Public))

        XCTAssertTrue(SafariFallback.resolvesToLoopbackSync("localhost"))
    }

    /// Behaviour guarded: `SafariDownload` detects `Content-Disposition:
    /// attachment` (both bare and RFC 5987 `filename*=UTF-8''...` as sent by
    /// dashboard downloads and server upload routes), strips path components,
    /// leading dots, and bidi overrides from filenames, and numbers collisions
    /// (`name.ext`, `name 2.ext`, `name 3.ext`) in the target folder.
    /// Bugs that fail it: ignoring `Content-Disposition: attachment` when WebKit
    /// can render the MIME type (`text/html`, `image/svg+xml`), allowing hidden
    /// `.zshrc` dotfiles or `../` traversal into `~/Downloads`, or overwriting
    /// an existing file instead of numbering `name 2.ext`.
    func testAttachmentDetectionDotfileSanitizationAndCollisionNumbering() throws {
        let baseURL = try XCTUnwrap(URL(string: "http://htmlclay.localhost:1212/api/workspace/r1/download?path=my%20notes.htmlclay"))
        let attachUTF8 = HTTPURLResponse(
            url: baseURL,
            statusCode: 200,
            httpVersion: "HTTP/1.1",
            headerFields: ["Content-Disposition": "attachment; filename*=UTF-8''my%20notes.htmlclay"]
        )
        let attachBare = HTTPURLResponse(
            url: baseURL,
            statusCode: 200,
            httpVersion: "HTTP/1.1",
            headerFields: ["Content-Disposition": "ATTACHMENT"]
        )
        let inlineResp = HTTPURLResponse(
            url: baseURL,
            statusCode: 200,
            httpVersion: "HTTP/1.1",
            headerFields: ["Content-Disposition": "inline; filename=\"notes.html\""]
        )
        XCTAssertTrue(SafariDownload.isAttachment(attachUTF8))
        XCTAssertTrue(SafariDownload.isAttachment(attachBare))
        XCTAssertFalse(SafariDownload.isAttachment(inlineResp))
        XCTAssertFalse(SafariDownload.isAttachment(nil))

        XCTAssertEqual(SafariDownload.resolvedFilename(suggested: "Unknown", response: attachUTF8), "my notes.htmlclay")
        XCTAssertEqual(SafariDownload.sanitizeFilename("../../.zshrc"), "zshrc")
        XCTAssertEqual(SafariDownload.sanitizeFilename("..\\..\\evil.html"), "evil.html")
        XCTAssertEqual(SafariDownload.sanitizeFilename("report\u{202E}lmth.command"), "reportlmth.command")
        XCTAssertEqual(SafariDownload.sanitizeFilename("..."), "download")

        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("safari-dl-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let first = try XCTUnwrap(SafariDownload.destination(in: tempDir, suggestedFilename: "notes.htmlclay"))
        XCTAssertEqual(first.lastPathComponent, "notes.htmlclay")
        try Data("one".utf8).write(to: first)

        let second = try XCTUnwrap(SafariDownload.destination(in: tempDir, suggestedFilename: "notes.htmlclay"))
        XCTAssertEqual(second.lastPathComponent, "notes 2.htmlclay")
        try Data("two".utf8).write(to: second)

        let third = try XCTUnwrap(SafariDownload.destination(in: tempDir, suggestedFilename: "notes.htmlclay"))
        XCTAssertEqual(third.lastPathComponent, "notes 3.htmlclay")

        // A download still in progress has no file yet; a second one with the
        // same name must not be given the same destination.
        let parallel = try XCTUnwrap(SafariDownload.destination(in: tempDir, suggestedFilename: "notes.htmlclay", excluding: [third]))
        XCTAssertEqual(parallel.lastPathComponent, "notes 4.htmlclay")

        // A refused answer (403 for a file outside the page's folder) gets no
        // destination, so WebKit cancels it instead of saving the error's JSON
        // as plain-dl.txt. Fails if destination ignores the status.
        let refused = HTTPURLResponse(url: baseURL, statusCode: 403, httpVersion: "HTTP/1.1", headerFields: nil)
        XCTAssertNil(SafariDownload.destination(in: tempDir, suggestedFilename: "plain-dl.txt", response: refused))

        // A finished download carries Safari's web-download mark, so Gatekeeper
        // asks before a script a page dropped into Downloads runs. Fails if
        // markDownloaded writes nothing.
        let source = try XCTUnwrap(URL(string: "http://notes.localhost:1212/tool.command"))
        SafariDownload.markDownloaded(first, from: source)
        let marked = try first.resourceValues(forKeys: [.quarantinePropertiesKey]).quarantineProperties
        XCTAssertEqual(marked?[kLSQuarantineTypeKey as String] as? String, kLSQuarantineTypeWebDownload as String)
        XCTAssertEqual(marked?[kLSQuarantineAgentNameKey as String] as? String, "Hyperclay Desktop")
    }

    /// Behaviour guarded: `reloadTarget` reloads the underlying `.html`/`.htmlclay`
    /// file when the page is on a client-side `pushState` sub-route while
    /// leaving Dashboard SPA routes (`/needs-you`) on normal reload;
    /// `copyableAddress` strips `/enter?ticket=...` credentials; and window
    /// reuse matches Dashboard-to-Dashboard and same-document opens while
    /// keeping distinct HTML files separate.
    /// Bugs that fail it: replaying a consumed `/enter?ticket=...` URL on
    /// Dashboard reload, 404ing on `⌘R` after `pushState` in a loose HTML file,
    /// copying a secret ticket into the clipboard, or replacing an open HTML
    /// file window when opening a second HTML file.
    func testReloadTargetCopyableAddressAndWindowReuseRules() throws {
        func u(_ raw: String) throws -> URL { try XCTUnwrap(URL(string: raw)) }
        let port = 1212

        // Loose HTML file on pushState route reloads the HTML file itself.
        let fileURL = try u("http://htmlclay1.localhost:1212/notes.htmlclay")
        let pushedURL = try u("http://htmlclay1.localhost:1212/notes.htmlclay/today?tab=2")
        XCTAssertEqual(SafariNavigation.reloadTarget(currentURL: pushedURL, lastCommittedURL: fileURL, port: port), fileURL)
        XCTAssertNil(SafariNavigation.reloadTarget(currentURL: fileURL, lastCommittedURL: fileURL, port: port))

        // Dashboard SPA route (/needs-you) reloads in place (nil -> webView.reload()), never replaying /enter.
        let dashRoot = try u("http://htmlclay.localhost:1212/")
        let dashNeedsYou = try u("http://htmlclay.localhost:1212/needs-you")
        XCTAssertNil(SafariNavigation.reloadTarget(currentURL: dashNeedsYou, lastCommittedURL: dashRoot, port: port))

        // Copy Address strips /enter?ticket=... but keeps normal addresses intact.
        let dashTicket = try u("http://htmlclay.localhost:1212/enter?ticket=topsecret")
        XCTAssertEqual(SafariNavigation.copyableAddress(currentURL: dashTicket, fallbackURL: nil), "http://htmlclay.localhost:1212/")
        XCTAssertEqual(SafariNavigation.copyableAddress(currentURL: dashNeedsYou, fallbackURL: dashTicket), "http://htmlclay.localhost:1212/needs-you")
        XCTAssertEqual(SafariNavigation.copyableAddress(currentURL: fileURL, fallbackURL: nil), "http://htmlclay1.localhost:1212/notes.htmlclay")

        // Window reuse: Dashboard reuses Dashboard; same document (even on pushState) reuses its window; different file does not.
        XCTAssertTrue(SafariNavigation.reusesDashboardWindow(target: dashTicket, current: dashNeedsYou, port: port))
        XCTAssertFalse(SafariNavigation.reusesDashboardWindow(target: fileURL, current: dashNeedsYou, port: port))
        XCTAssertTrue(SafariNavigation.matchesOpenDocument(target: fileURL, current: pushedURL, port: port))
        XCTAssertFalse(SafariNavigation.matchesOpenDocument(target: try u("http://htmlclay2.localhost:1212/other.htmlclay"), current: fileURL, port: port))

        // "Download as one HTML file…" has one address for every HTML file of a folder, and only the query tells them apart.
        let downloadNotes = try u("http://htmlclay1.localhost:1212/_/download?page=%2Fnotes.htmlclay")
        let downloadTodo = try u("http://htmlclay1.localhost:1212/_/download?page=%2Ftodo.htmlclay")
        XCTAssertTrue(SafariNavigation.matchesOpenDocument(target: downloadNotes, current: downloadNotes, port: port))
        XCTAssertFalse(SafariNavigation.matchesOpenDocument(target: downloadTodo, current: downloadNotes, port: port))
        XCTAssertFalse(SafariNavigation.matchesOpenDocument(target: downloadNotes, current: fileURL, port: port))
        XCTAssertFalse(SafariNavigation.matchesOpenDocument(target: fileURL, current: downloadNotes, port: port))
    }
}

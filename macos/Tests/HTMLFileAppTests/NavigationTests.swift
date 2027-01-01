import Foundation
import JavaScriptCore
import WebKit
import XCTest
@testable import HTMLFileApp

private struct NavigationCase: Decodable {
    let name: String
    let origin: String
    let documentPath: String
    let owner: String
    let reach: [String]
    let target: String
    let mainFrame: Bool
    let gesture: Bool
    let want: NavAction
}

private final class GestureActionDouble: NSObject {
    let userInitiated: Bool
    init(_ userInitiated: Bool) { self.userInitiated = userInitiated }
    @objc(_isUserInitiated) func isUserInitiated() -> Bool { userInitiated }
}

private final class PlainActionDouble: NSObject {}

private final class PreferencesSwitchDouble: NSObject {
    var values: [Bool] = []
    @objc(_setPeerConnectionEnabled:) func setPeerConnectionEnabled(_ enabled: Bool) {
        values.append(enabled)
    }
}

final class NavigationTests: XCTestCase {
    private static var fixtureURL: URL {
        URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .appendingPathComponent("Fixtures/navigation-cases.json")
    }

    // Navigation.decide answers the four actions for every case in the shared
    // navigation-cases.json fixture, and refuses a nil target. Bugs that fail
    // it: opening an outside address without a click, letting a subframe load a
    // same-origin sibling or an unlisted origin in an elsewhere app, opening an
    // unlisted address in an elsewhere app without asking, rejecting pushState
    // sub-paths, or allowing dot-segment / %2f / %5c traversal onto a sibling.
    func testNavigationCasesMatchTheHost() throws {
        let data = try Data(contentsOf: Self.fixtureURL)
        let cases = try JSONDecoder().decode([NavigationCase].self, from: data)
        XCTAssertFalse(cases.isEmpty)
        for c in cases {
            let target = c.target.isEmpty ? nil : URL(string: c.target)
            let got = Navigation.decide(NavRequest(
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
        let nilGot = Navigation.decide(NavRequest(
            origin: "http://htmlclay-fig.localhost:1212",
            documentPath: "/notes.html",
            owner: "yours",
            reach: [],
            target: nil,
            mainFrame: true,
            gesture: true
        ))
        XCTAssertEqual(nilGot, .cancel)
    }

    // Navigation.isUserGesture reads WebKit's _isUserInitiated bit when the
    // action answers to it (blocking synthetic a.click() that reports
    // .linkActivated without a real click) and falls back to .linkActivated
    // when the selector is absent. Bugs that fail it: trusting .linkActivated
    // over _isUserInitiated == false, or returning true on .other when the
    // selector is absent.
    func testUserGesturePrefersWebKitFlagAndFallsBackToLinkActivated() {
        XCTAssertFalse(Navigation.isUserGesture(GestureActionDouble(false), navigationType: .linkActivated))
        XCTAssertTrue(Navigation.isUserGesture(GestureActionDouble(true), navigationType: .other))
        XCTAssertTrue(Navigation.isUserGesture(PlainActionDouble(), navigationType: .linkActivated))
        XCTAssertFalse(Navigation.isUserGesture(PlainActionDouble(), navigationType: .other))
    }

    // WebRTC turns off only for owner == "elsewhere", setting both the private
    // _setPeerConnectionEnabled: switch and an all-frames document-start user
    // script deleting RTCPeerConnection and webkitRTCPeerConnection, while
    // leaving yours windows untouched. Bugs that fail it: disabling WebRTC on
    // yours, injecting the script for mainFrameOnly: true, or skipping the
    // private switch.
    @MainActor
    func testWebRTCDisabledOnlyForAppsFromElsewhere() {
        let yoursPrefs = PreferencesSwitchDouble()
        let yoursController = WKUserContentController()
        WebRTC.apply(to: yoursPrefs, userContentController: yoursController, owner: "yours")
        XCTAssertEqual(yoursPrefs.values, [])
        XCTAssertEqual(yoursController.userScripts.count, 0)

        let elsewherePrefs = PreferencesSwitchDouble()
        let elsewhereController = WKUserContentController()
        WebRTC.apply(to: elsewherePrefs, userContentController: elsewhereController, owner: "elsewhere")
        XCTAssertEqual(elsewherePrefs.values, [false])
        XCTAssertEqual(elsewhereController.userScripts.count, 1)
        if let script = elsewhereController.userScripts.first {
            XCTAssertFalse(script.isForMainFrameOnly)
            XCTAssertEqual(script.injectionTime, .atDocumentStart)
            XCTAssertTrue(script.source.contains(#""RTCPeerConnection""#))
            XCTAssertTrue(script.source.contains(#""webkitRTCPeerConnection""#))
        }
    }

    // Launch decodes owner, address, reach and windowKey, WindowCookie builds a
    // host-only HttpOnly clay-window cookie at "/" only when windowKey is set,
    // and LauncherApp follows pushState sub-paths and moved messages. Bugs that
    // fail it: Launch missing any of the four JSON keys, setting a dot-prefixed
    // or non-HttpOnly cookie, setting a cookie when windowKey is empty, or
    // LauncherApp ignoring moved or pushState sub-paths, or Show in Finder
    // keeping the old file after a moved message that names the new one.
    @MainActor
    func testLaunchFieldsWindowCookieAndMovedFollowTheDocument() throws {
        let launchJSON = Data(#"{"type":"launch","url":"http://htmlclay-fig.localhost:1212/notes.html","origin":"http://htmlclay-fig.localhost:1212","path":"/Users/sam/notes.html","title":"Notes","owner":"elsewhere","address":"htmlclay-fig","reach":["https://api.example.com"],"windowKey":"0123456789abcdef0123456789abcdef"}"#.utf8)
        let launch = try JSONDecoder().decode(Launch.self, from: launchJSON)
        XCTAssertEqual(launch.owner, "elsewhere")
        XCTAssertEqual(launch.address, "htmlclay-fig")
        XCTAssertEqual(launch.reach, ["https://api.example.com"])
        XCTAssertEqual(launch.windowKey, "0123456789abcdef0123456789abcdef")

        let url = try XCTUnwrap(URL(string: "http://HTMLCLAY-FIG.LOCALHOST.:1212/notes.html"))
        XCTAssertNil(WindowCookie.make(url: url, windowKey: nil))
        XCTAssertNil(WindowCookie.make(url: url, windowKey: ""))
        let cookie = try XCTUnwrap(WindowCookie.make(url: url, windowKey: launch.windowKey))
        XCTAssertEqual(cookie.name, "clay-window")
        XCTAssertEqual(cookie.value, "0123456789abcdef0123456789abcdef")
        XCTAssertEqual(cookie.domain, "htmlclay-fig.localhost")
        XCTAssertEqual(cookie.path, "/")
        XCTAssertTrue(cookie.isHTTPOnly)
        XCTAssertTrue(cookie.isSessionOnly)

        let app = LauncherApp(info: nil)
        let target = try XCTUnwrap(launch.url.flatMap(URL.init(string:)))
        app.applyLaunch(launch, target: target)
        XCTAssertTrue(app.isDocument(URL(string: "http://htmlclay-fig.localhost:1212/notes.html")))
        XCTAssertTrue(app.isDocument(URL(string: "http://htmlclay-fig.localhost:1212/notes.html/today?tab=1")))
        XCTAssertFalse(app.isDocument(URL(string: "http://htmlclay-fig.localhost:1212/notes.html2")))

        XCTAssertEqual(app.revealPath, "/Users/sam/notes.html")
        app.handleHostMessage(Data(#"{"type":"moved","path":"/folder/renamed.html","file":"/Users/sam/folder/renamed.html"}"#.utf8))
        XCTAssertEqual(app.revealPath, "/Users/sam/folder/renamed.html")
        XCTAssertTrue(app.isDocument(URL(string: "http://htmlclay-fig.localhost:1212/folder/renamed.html")))
        XCTAssertTrue(app.isDocument(URL(string: "http://htmlclay-fig.localhost:1212/folder/renamed.html/today")))
        XCTAssertFalse(app.isDocument(URL(string: "http://htmlclay-fig.localhost:1212/notes.html")))

        let rewritten = Navigation.rewriteDocumentURL(
            "http://htmlclay-fig.localhost:1212/notes.html/today?tab=1#top",
            origin: "http://htmlclay-fig.localhost:1212",
            from: "/notes.html",
            to: "/folder/renamed.html"
        )
        XCTAssertEqual(rewritten, "http://htmlclay-fig.localhost:1212/folder/renamed.html/today?tab=1#top")

        // replacePathScript preserves pushState sub-routes even when pathname
        // escapes (, ) or ' differently from URLComponents.percentEncodedPath.
        for pathname in ["/notes%20(1)'s.html/today/a%2Fb", "/notes%20%281%29%27s.html/today/a%2Fb"] {
            let ctx = try XCTUnwrap(JSContext())
            let script = Navigation.replacePathScript(from: "/notes (1)'s.html", to: "/renamed (2)'s.html")
            let result = ctx.evaluateScript("""
            (() => {
              let replaced = "";
              const win = {
                location: { pathname: \(String(reflecting: pathname)), search: "?tab=1", hash: "#top" },
                history: { state: null, replaceState(_s, _t, u) { replaced = u; } }
              };
              win.top = win;
              globalThis.window = win;
              \(script)
              return replaced;
            })()
            """)?.toString()
            XCTAssertEqual(result, "/renamed%20(2)'s.html/today/a%2Fb?tab=1#top", "pathname \(pathname)")
        }

        // A new launch line (Hyperclay Desktop started again) wins over an older moved file.
        app.applyLaunch(launch, target: target)
        XCTAssertEqual(app.revealPath, "/Users/sam/notes.html")
    }

    // Review fixes. A real click or key press counts for 5 seconds, so ClayJS's
    // New and Duplicate still open their file after awaiting a fetch; a
    // download leaves the app only by the navigation rule; Reload on a pushState
    // route loads the HTML file itself. Bugs that fail it: no grace window, a
    // grace window that never ends, downloads to any address, or a reload of the
    // route the server has no file for.
    func testRecentInputDownloadsAndRouteReload() throws {
        let now = Date()
        XCTAssertFalse(Navigation.recentInput(nil, now: now))
        XCTAssertTrue(Navigation.recentInput(now.addingTimeInterval(-2), now: now))
        XCTAssertFalse(Navigation.recentInput(now.addingTimeInterval(-6), now: now))

        let origin = "http://htmlclay-fig.localhost:1212"
        func url(_ s: String) throws -> URL { try XCTUnwrap(URL(string: s)) }
        XCTAssertTrue(Navigation.downloadStaysLocal(try url("blob:http://htmlclay-fig.localhost:1212/abc"), origin: origin))
        XCTAssertTrue(Navigation.downloadStaysLocal(try url("data:text/plain,hi"), origin: origin))
        XCTAssertTrue(Navigation.downloadStaysLocal(try url("http://HTMLCLAY-FIG.localhost:1212/export.csv"), origin: origin))
        XCTAssertFalse(Navigation.downloadStaysLocal(try url("https://unlisted.example.com/exfil?secret=abc"), origin: origin))
        XCTAssertFalse(Navigation.downloadStaysLocal(try url("http://htmlclay-other.localhost:1212/x"), origin: origin))

        XCTAssertTrue(Navigation.onRoute(try url("http://htmlclay-fig.localhost:1212/notes.html/today"), documentPath: "/notes.html"))
        XCTAssertTrue(Navigation.onRoute(try url("about:blank"), documentPath: "/notes.html"))
        XCTAssertFalse(Navigation.onRoute(try url("http://htmlclay-fig.localhost:1212/notes.html?tab=1"), documentPath: "/notes.html"))
        XCTAssertFalse(Navigation.onRoute(nil, documentPath: "/notes.html"))
    }
}

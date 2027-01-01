import AppKit
import PreviewCore
import SwiftUI
import WebKit
import XCTest
@testable import AppShell

@MainActor
private final class SafariFakeHost: HostClient {
    var current: HostSnapshot
    private var listeners: [Int: @MainActor (HostSnapshot) -> Void] = [:]
    private var nextKey = 0

    init(_ snapshot: HostSnapshot) {
        self.current = snapshot
    }

    func load() async throws -> HostSnapshot { current }

    var performed: [HostAction] = []

    func perform(_ action: HostAction) async -> HostOutcome {
        performed.append(action)
        return .done(current)
    }

    func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> {
        .success(HostCheckAnswer())
    }

    func subscribe(_ onChange: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription {
        let key = nextKey
        nextKey += 1
        listeners[key] = onChange
        onChange(current)
        return HostSubscription { [weak self] in self?.listeners[key] = nil }
    }

    func push(_ snapshot: HostSnapshot) {
        current = snapshot
        listeners.values.forEach { $0(snapshot) }
    }
}

private final class RecordingContentController: WKUserContentController {
    var handlers: [String] = []

    override func add(_ scriptMessageHandler: any WKScriptMessageHandler, name: String) {
        handlers.append(name)
        super.add(scriptMessageHandler, name: name)
    }

    override func add(_ scriptMessageHandler: any WKScriptMessageHandler, contentWorld world: WKContentWorld, name: String) {
        handlers.append(name)
        super.add(scriptMessageHandler, contentWorld: world, name: name)
    }
}

@MainActor
final class SafariWindowTests: XCTestCase {
    private func makeManager(port: Int = 1212) -> (WindowManager, SafariFakeHost) {
        _ = NSApplication.shared
        var initial = HostSnapshot(rev: 1, epoch: "e-w4")
        initial.host.port = port
        initial.host.can = ["dashboard.open": true]
        let host = SafariFakeHost(initial)
        let model = AppModel(host: host, initial: initial)
        let windows = WindowManager(model: model)
        windows.safariDataStore = .nonPersistent()
        windows.presentsSafariWindows = false
        windows.loadsSafariPages = false
        return (windows, host)
    }

    private func closeAll(_ windows: WindowManager) {
        for item in Array(windows.safariWindows) {
            NotificationCenter.default.post(name: NSWindow.willCloseNotification, object: item.window)
        }
    }

    /// Behaviour guarded: `SafariWebController` configures `ProxyConfiguration`
    /// on its `WKWebsiteDataStore`, turns back/forward swipe gestures off,
    /// gesture-gated `window.open`, and leaves out both `"HTMLClayApp/"` in
    /// `applicationNameForUserAgent` and the `"clay"` script message handler so
    /// served HTML files behave identically to a browser tab (offering Install
    /// as app… and Open in app).
    /// Bugs that fail it: omitting `proxyConfigurations`, setting
    /// `applicationNameForUserAgent = "HTMLClayApp/2"`, or registering the
    /// `"clay"` script message handler on `userContentController`.
    func testWebViewConfigurationUsesLoopbackProxyWithoutAppUserAgentOrBridge() throws {
        let (windows, _) = makeManager(port: 1212)
        defer { closeAll(windows) }

        let recorder = RecordingContentController()
        let rawConfig = WKWebViewConfiguration()
        rawConfig.userContentController = recorder
        rawConfig.websiteDataStore = .nonPersistent()
        let popup = windows.openSafariWindow(for: nil, configuration: rawConfig, load: false, presentWindow: false)
        XCTAssertEqual(rawConfig.websiteDataStore.proxyConfigurations.count, 1)
        XCTAssertFalse((popup.webView.configuration.applicationNameForUserAgent ?? "").contains("HTMLClayApp"))
        XCTAssertTrue(recorder.handlers.isEmpty, "unexpected script message handlers: \(recorder.handlers)")
        XCTAssertTrue(recorder.userScripts.isEmpty, "unexpected user scripts: \(recorder.userScripts)")
        XCTAssertTrue(rawConfig.preferences.isElementFullscreenEnabled)
        XCTAssertTrue(rawConfig.preferences.javaScriptCanOpenWindowsAutomatically)

        let url = try XCTUnwrap(URL(string: "http://notes.htmlclay.localhost:1212/todo.html"))
        let controller = windows.openSafariWindow(for: url, load: false, presentWindow: false)
        XCTAssertFalse(controller.window.isVisible)
        XCTAssertEqual(controller.window.title, "todo.html")
        XCTAssertEqual(controller.webView.configuration.websiteDataStore.proxyConfigurations.count, 1)
        let uaName = controller.webView.configuration.applicationNameForUserAgent ?? ""
        XCTAssertFalse(uaName.contains("HTMLClayApp"), "unexpected app UA token: \(uaName)")
        XCTAssertTrue(controller.webView.configuration.userContentController.userScripts.isEmpty)
        // Swipes would leave a page without saving (W1's app window keeps them off too).
        XCTAssertFalse(controller.webView.allowsBackForwardNavigationGestures)
        XCTAssertTrue(controller.webView.configuration.preferences.javaScriptCanOpenWindowsAutomatically)
    }

    /// Behaviour guarded: `MainMenu.build` wires `Redo` (`⌘⇧Z`), `Reload`
    /// (`⌘R`), `Back` (`⌘[`), `Forward` (`⌘]`), `Copy Address` (`⌘⇧C`),
    /// `Find…` (`⌘F`), and `Print…` (`⌘P`), `SafariWebWindow.validateMenuItem`
    /// disables `Back`/`Forward` when history is empty while keeping `Reload`
    /// and `Copy Address` enabled, and `copyAddress` writes the ticket-stripped
    /// address to the pasteboard seam.
    /// Bugs that fail it: omitting `Redo` or `View` navigation shortcuts from
    /// `MainMenu`, enabling `Back`/`Forward` with no history, or copying a
    /// dashboard `/enter?ticket=...` credential onto the clipboard.
    func testMenuValidationCopyAddressAndMainMenuShortcuts() throws {
        let (windows, _) = makeManager(port: 1212)
        defer { closeAll(windows) }

        var copied: [String] = []
        windows.copyToPasteboard = { copied.append($0) }

        let dashTicket = try XCTUnwrap(URL(string: "http://htmlclay.localhost:1212/enter?ticket=secret-token"))
        let controller = windows.openSafariWindow(for: dashTicket, load: false, presentWindow: false)

        let menu = MainMenu.build(settingsTarget: nil, settingsAction: #selector(NSApplication.terminate(_:)))
        let submenus = Dictionary(uniqueKeysWithValues: menu.items.compactMap { item in
            item.submenu.map { ($0.title, $0) }
        })
        let fileMenu = try XCTUnwrap(submenus["File"])
        let editMenu = try XCTUnwrap(submenus["Edit"])
        let viewMenu = try XCTUnwrap(submenus["View"])

        XCTAssertTrue(editMenu.items.contains { $0.title == "Redo" && $0.keyEquivalent == "z" && $0.keyEquivalentModifierMask.contains(.shift) })
        XCTAssertTrue(editMenu.items.contains { $0.submenu?.title == Strings.SafariWindow.findMenu })

        let copyItem = try XCTUnwrap(fileMenu.items.first { $0.action == #selector(SafariWebWindow.safariCopyAddress(_:)) })
        let printItem = try XCTUnwrap(fileMenu.items.first { $0.action == #selector(SafariWebWindow.safariPrintPage(_:)) })
        let reloadItem = try XCTUnwrap(viewMenu.items.first { $0.action == #selector(SafariWebWindow.safariReloadPage(_:)) })
        let backItem = try XCTUnwrap(viewMenu.items.first { $0.action == #selector(SafariWebWindow.safariGoBack(_:)) })
        let forwardItem = try XCTUnwrap(viewMenu.items.first { $0.action == #selector(SafariWebWindow.safariGoForward(_:)) })

        XCTAssertEqual(printItem.keyEquivalent, "p")
        XCTAssertEqual(reloadItem.keyEquivalent, "r")
        XCTAssertEqual(backItem.keyEquivalent, "[")
        XCTAssertEqual(forwardItem.keyEquivalent, "]")

        XCTAssertTrue(controller.window.validateMenuItem(copyItem))
        XCTAssertTrue(controller.window.validateMenuItem(reloadItem))
        XCTAssertFalse(controller.window.validateMenuItem(backItem))
        XCTAssertFalse(controller.window.validateMenuItem(forwardItem))

        controller.window.safariCopyAddress(nil)
        XCTAssertEqual(copied, ["http://htmlclay.localhost:1212/"])
    }

    /// Behaviour guarded: `WindowManager` routes `*.localhost` opens to the
    /// Safari fallback window only when Safari is the default browser and
    /// `*.localhost` fails to resolve, reuses an open Dashboard window across
    /// Dashboard opens, keeps distinct HTML files in separate windows while
    /// reusing an already-open document's window, updates `hostPort` when the
    /// snapshot's port changes, and intercepts Settings `*.localhost` links via
    /// `interceptsSwiftUIOpenURL` while leaving external `https://` links to
    /// the system browser.
    /// Bugs that fail it: opening duplicate Dashboard windows, replacing an
    /// open file window when opening a second file, opening the fallback window
    /// when Chrome is default or `*.localhost` resolves, leaving stale proxy
    /// ports after `port.change`, or letting Settings served-folder links hit
    /// `NSWorkspace` directly on macOS 14/15.
    func testWindowManagerRoutingReusePortUpdateAndSettingsLinks() async throws {
        let (windows, host) = makeManager(port: 1212)
        defer { closeAll(windows) }

        var externalOpened: [URL] = []
        windows.openExternalURL = { externalOpened.append($0) }
        windows.defaultBrowserBundleID = { "com.apple.Safari" }
        windows.resolvesLocalhost = { _ in false }

        let dash1 = await windows.routeHostURL("http://htmlclay.localhost:1212/enter?ticket=one", presentWindow: false)
        let dash2 = await windows.routeHostURL("http://htmlclay.localhost:1212/enter?ticket=two", presentWindow: false)
        XCTAssertNotNil(dash1)
        XCTAssertTrue(dash1 === dash2)
        XCTAssertEqual(windows.safariWindows.count, 1)

        let fileA1 = await windows.routeHostURL("http://htmlclay1.localhost:1212/a.htmlclay", presentWindow: false)
        let fileB = await windows.routeHostURL("http://htmlclay2.localhost:1212/b.htmlclay", presentWindow: false)
        let fileA2 = await windows.routeHostURL("http://htmlclay1.localhost:1212/a.htmlclay", presentWindow: false)
        XCTAssertEqual(windows.safariWindows.count, 3)
        XCTAssertTrue(fileA1 === fileA2)
        XCTAssertFalse(fileA1 === fileB)
        XCTAssertTrue(externalOpened.isEmpty)

        // The host's open can name the new port before the snapshot does: the
        // open file's window is still reused.
        let fileAEarly = await windows.routeHostURL("http://htmlclay1.localhost:2424/a.htmlclay", presentWindow: false)
        XCTAssertTrue(fileAEarly === fileA1, "an open on the new port reuses the file's window")
        XCTAssertEqual(windows.safariWindows.count, 3)

        // Port change moves open windows to the new port (the host refuses the
        // old one through the proxy) and asks the host for a fresh Dashboard sign-in.
        var next = host.current
        next.rev += 1
        next.host.port = 2424
        host.push(next)
        for _ in 0..<50 {
            if windows.safariWindows.allSatisfy({ $0.hostPort == 2424 }) { break }
            await Task.yield()
        }
        XCTAssertTrue(windows.safariWindows.allSatisfy { $0.hostPort == 2424 })
        XCTAssertEqual(fileA1?.currentOrInitialURL?.absoluteString, "http://htmlclay1.localhost:2424/a.htmlclay")
        for _ in 0..<50 {
            if host.performed.contains(where: { if case .openDashboard = $0 { return true } else { return false } }) { break }
            await Task.yield()
        }
        XCTAssertTrue(host.performed.contains { if case .openDashboard = $0 { return true } else { return false } })
        let dash3 = await windows.routeHostURL("http://htmlclay.localhost:2424/enter?ticket=moved", presentWindow: false)
        XCTAssertTrue(dash3 === dash1, "the moved Dashboard window is reused on the new port")
        XCTAssertEqual(windows.safariWindows.count, 3)

        // Settings SwiftUI openURL intercepts *.localhost on the host port and leaves external links to the system.
        XCTAssertTrue(windows.interceptsSwiftUIOpenURL(try XCTUnwrap(URL(string: "http://notes.htmlclay.localhost:2424"))))
        for _ in 0..<50 {
            if windows.safariWindows.count == 4 { break }
            await Task.yield()
        }
        XCTAssertEqual(windows.safariWindows.count, 4)
        XCTAssertTrue(windows.safariWindows.allSatisfy { !$0.window.isVisible })
        XCTAssertFalse(windows.interceptsSwiftUIOpenURL(try XCTUnwrap(URL(string: "https://hyperclay.com/docs"))))

        // When Chrome is default or *.localhost resolves, routeHostURL opens in the default browser instead.
        windows.defaultBrowserBundleID = { "com.google.Chrome" }
        let chromeResult = await windows.routeHostURL("http://htmlclay.localhost:2424/enter?ticket=three", presentWindow: false)
        XCTAssertNil(chromeResult)
        XCTAssertEqual(externalOpened.map(\.absoluteString), ["http://htmlclay.localhost:2424/enter?ticket=three"])

        windows.defaultBrowserBundleID = { "com.apple.Safari" }
        windows.resolvesLocalhost = { _ in true }
        let resolvedResult = await windows.routeHostURL("http://htmlclay.localhost:2424/enter?ticket=four", presentWindow: false)
        XCTAssertNil(resolvedResult)
        XCTAssertEqual(externalOpened.count, 2)
    }

    func testReviewOpensNeedsYouAlsoWhileTheHostStarts() async {
        let (windows, host) = makeManager()
        var starting = host.current
        starting.rev += 1
        starting.host.can = [:]
        host.push(starting)
        windows.open(.needsYou)
        var ready = starting
        ready.rev += 1
        ready.host.can = ["dashboard.open": true]
        XCTAssertEqual(host.performed, [])
        host.push(ready)
        for _ in 0..<200 where host.performed.isEmpty { try? await Task.sleep(nanoseconds: 5_000_000) }
        XCTAssertEqual(host.performed, [.openDashboard(route: "/needs-you")])
        windows.open(.needsYou)
        for _ in 0..<200 where host.performed.count < 2 { try? await Task.sleep(nanoseconds: 5_000_000) }
        XCTAssertEqual(host.performed, [.openDashboard(route: "/needs-you"), .openDashboard(route: "/needs-you")])
    }

    /// Behaviour guarded: `handlePopupRequest` (`createWebViewWith` for
    /// `window.open` / `target="_blank"`) returns a child `WKWebView` backed by
    /// a new `SafariWebController` for user-initiated or `recentInput` local
    /// Hyperclay Desktop URLs (so ClayJS `New` and `Duplicate` get a real popup window
    /// instead of overwriting the parent page), opens outside `https://` popups
    /// in Safari on a gesture, and blocks uninitiated popups.
    /// Bugs that fail it: returning `nil` for local `window.open` (causing
    /// ClayJS `New` to navigate the current window via `location.assign`),
    /// opening external URLs inside the fallback window, or allowing popups
    /// without a gesture or recent input.
    func testCreateWebViewPopupOpensChildWindowForLocalAndBrowserForExternal() throws {
        let (windows, _) = makeManager(port: 1212)
        defer { closeAll(windows) }

        var externalOpened: [URL] = []
        windows.openExternalURL = { externalOpened.append($0) }

        let parentURL = try XCTUnwrap(URL(string: "http://htmlclay1.localhost:1212/notes.htmlclay"))
        let parent = windows.openSafariWindow(for: parentURL, load: false, presentWindow: false)
        let fixedNow = Date()
        parent.now = { fixedNow }
        parent.lastInput = fixedNow.addingTimeInterval(-1.5)

        let copyURL = try XCTUnwrap(URL(string: "http://htmlclay1.localhost:1212/notes-copy.htmlclay"))
        let blockedNoGesture = parent.handlePopupRequest(target: copyURL, gesture: false, configuration: WKWebViewConfiguration())
        XCTAssertNil(blockedNoGesture)
        XCTAssertEqual(windows.safariWindows.count, 1)

        let gesture = SafariNavigation.recentInput(parent.lastInput, now: parent.now())
        XCTAssertTrue(gesture)
        let childConfig = WKWebViewConfiguration()
        childConfig.websiteDataStore = windows.safariDataStore
        let childWeb = parent.handlePopupRequest(target: copyURL, gesture: gesture, configuration: childConfig)
        XCTAssertNotNil(childWeb)
        XCTAssertEqual(windows.safariWindows.count, 2)
        XCTAssertTrue(windows.safariWindows.last?.webView === childWeb)
        XCTAssertTrue(windows.safariWindows.last?.isScriptPopup == true)

        // One click allows one popup: a page looping window.open gets no more.
        let again = parent.handlePopupRequest(target: copyURL, gesture: true, configuration: WKWebViewConfiguration())
        XCTAssertNil(again)
        XCTAssertEqual(windows.safariWindows.count, 2)

        parent.lastInput = fixedNow.addingTimeInterval(-0.5)
        let extURL = try XCTUnwrap(URL(string: "https://changelog.hyperclay.com"))
        let extWeb = parent.handlePopupRequest(target: extURL, gesture: true, configuration: WKWebViewConfiguration())
        XCTAssertNil(extWeb)
        XCTAssertEqual(externalOpened, [extURL])
        _ = parent.handlePopupRequest(target: extURL, gesture: true, configuration: WKWebViewConfiguration())
        XCTAssertEqual(externalOpened, [extURL])
    }

    /// Behaviour guarded: the window answers WebKit's private before-unload
    /// question, so a page with unsaved edits (ClayJS, the Dashboard's editors)
    /// asks before a link, a script or a history step leaves it.
    /// Bug that fails it: dropping or misnaming the private delegate method,
    /// so WebKit leaves the page silently and the edits are lost.
    func testPageWithUnsavedEditsAsksBeforeLeaving() throws {
        let (windows, _) = makeManager(port: 1212)
        defer { closeAll(windows) }
        let url = try XCTUnwrap(URL(string: "http://htmlclay1.localhost:1212/notes.htmlclay"))
        let controller = windows.openSafariWindow(for: url, load: false, presentWindow: false)
        let selector = NSSelectorFromString("_webView:runBeforeUnloadConfirmPanelWithMessage:initiatedByFrame:completionHandler:")
        XCTAssertTrue(controller.responds(to: selector))

        var answers: [Bool] = []
        controller.askLeave = { false }
        controller._webView(controller.webView, runBeforeUnloadConfirmPanelWithMessage: "", initiatedByFrame: NSObject()) { answers.append($0) }
        controller.askLeave = { true }
        controller._webView(controller.webView, runBeforeUnloadConfirmPanelWithMessage: "", initiatedByFrame: NSObject()) { answers.append($0) }
        XCTAssertEqual(answers, [false, true])
    }

    /// Behaviour guarded: once the person chose Reload Anyway (or Leave Page),
    /// WebKit's before-unload question for that same step is answered for them,
    /// once and only moments later, so a later step still asks.
    /// Bug that fails it: the panel ignoring the person's answer, which asked a
    /// second time on one Reload (macOS VM recheck, K2).
    func testOneReloadAsksAboutUnsavedEditsOnce() throws {
        let (windows, _) = makeManager(port: 1212)
        defer { closeAll(windows) }
        let url = try XCTUnwrap(URL(string: "http://htmlclay1.localhost:1212/notes.htmlclay"))
        let controller = windows.openSafariWindow(for: url, load: false, presentWindow: false)
        var clock = Date(timeIntervalSince1970: 1_000)
        controller.now = { clock }
        var asked = 0
        controller.askLeave = { asked += 1; return false }
        var answers: [Bool] = []

        controller.leaveConfirmedAt = clock
        controller._webView(controller.webView, runBeforeUnloadConfirmPanelWithMessage: "", initiatedByFrame: NSObject()) { answers.append($0) }
        controller._webView(controller.webView, runBeforeUnloadConfirmPanelWithMessage: "", initiatedByFrame: NSObject()) { answers.append($0) }
        XCTAssertEqual(answers, [true, false])
        XCTAssertEqual(asked, 1)

        controller.leaveConfirmedAt = clock
        clock = clock.addingTimeInterval(5)
        controller._webView(controller.webView, runBeforeUnloadConfirmPanelWithMessage: "", initiatedByFrame: NSObject()) { answers.append($0) }
        XCTAssertEqual(answers, [true, false, false])
        XCTAssertEqual(asked, 2)
    }
}

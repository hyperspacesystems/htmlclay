import AppKit
import Foundation
import PreviewCore
import WebKit

/// Native `NSWindow` hosting a `WKWebView` for Hyperclay Desktop's Safari fallback on
/// macOS 14 and 15. Implements responder-chain menu actions and validation so
/// web menu items enable only when a `SafariWebWindow` is key.
@MainActor
public final class SafariWebWindow: NSWindow {
    weak var webController: SafariWebController?

    @objc public func safariReloadPage(_ sender: Any?) {
        let flags = NSApp.currentEvent?.modifierFlags ?? []
        let fromOrigin = !flags.intersection([.option, .shift]).isEmpty
        webController?.reload(fromOrigin: fromOrigin)
    }

    @objc public func safariGoBack(_ sender: Any?) {
        webController?.goBack()
    }

    @objc public func safariGoForward(_ sender: Any?) {
        webController?.goForward()
    }

    @objc public func safariCopyAddress(_ sender: Any?) {
        webController?.copyAddress()
    }

    @objc public func safariPrintPage(_ sender: Any?) {
        webController?.printPage()
    }

    @objc public func safariShowFind(_ sender: Any?) {
        webController?.setFindBar(visible: true)
    }

    @objc public func safariFindNext(_ sender: Any?) {
        webController?.findNext()
    }

    @objc public func safariFindPrevious(_ sender: Any?) {
        webController?.findPrevious()
    }

    @objc public func safariUseSelectionForFind(_ sender: Any?) {
        webController?.useSelectionForFind()
    }

    @objc public func safariActualSize(_ sender: Any?) {
        webController?.actualSize()
    }

    @objc public func safariZoomIn(_ sender: Any?) {
        webController?.zoomIn()
    }

    @objc public func safariZoomOut(_ sender: Any?) {
        webController?.zoomOut()
    }

    public override func validateMenuItem(_ menuItem: NSMenuItem) -> Bool {
        guard let controller = webController else {
            return super.validateMenuItem(menuItem)
        }
        switch menuItem.action {
        case #selector(safariGoBack(_:)):
            return controller.webView.canGoBack
        case #selector(safariGoForward(_:)):
            return controller.webView.canGoForward
        case #selector(safariCopyAddress(_:)):
            return controller.copyableAddress() != nil
        case #selector(safariReloadPage(_:)),
             #selector(safariPrintPage(_:)),
             #selector(safariShowFind(_:)),
             #selector(safariFindNext(_:)),
             #selector(safariFindPrevious(_:)),
             #selector(safariUseSelectionForFind(_:)),
             #selector(safariActualSize(_:)),
             #selector(safariZoomIn(_:)),
             #selector(safariZoomOut(_:)):
            return true
        default:
            return super.validateMenuItem(menuItem)
        }
    }
}

/// Owns every fallback window's downloads, so a download that outlives its
/// window still lands under a unique name and gets the web-download mark.
@MainActor
final class SafariDownloads: NSObject, WKDownloadDelegate {
    private let directory: () -> URL
    private var destinations: [WKDownload: URL] = [:]

    init(directory: @escaping () -> URL) {
        self.directory = directory
    }

    func adopt(_ download: WKDownload) {
        download.delegate = self
    }

    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse,
                  suggestedFilename: String) async -> URL? {
        let destination = SafariDownload.destination(
            in: directory(),
            suggestedFilename: suggestedFilename,
            response: response,
            excluding: Set(destinations.values)
        )
        if let destination {
            destinations[download] = destination
        } else if let window = await download.webView?.window {
            let alert = NSAlert()
            alert.messageText = Strings.SafariWindow.downloadFailed(SafariDownload.resolvedFilename(suggested: suggestedFilename, response: response))
            alert.beginSheetModal(for: window) { _ in }
        }
        return destination
    }

    func downloadDidFinish(_ download: WKDownload) {
        guard let destination = destinations.removeValue(forKey: download) else { return }
        SafariDownload.markDownloaded(destination, from: download.originalRequest?.url)
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        destinations.removeValue(forKey: download)
    }
}

@MainActor
final class SafariWebController: NSObject, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate {
    private static let zoomKey = "safariFallbackPageZoom"
    private static let zoomSteps: [CGFloat] = [0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3]
    private static let defaultSize = NSSize(width: 1120, height: 760)
    private static let minSize = NSSize(width: 480, height: 360)

    let window: SafariWebWindow
    let webView: WKWebView
    let isScriptPopup: Bool
    private(set) var hostPort: Int
    private(set) var initialURL: URL?
    private(set) var lastCommittedURL: URL?
    var lastInput: Date?
    var now: () -> Date = Date.init
    private var lastCrash: Date?
    var closingChecked = false
    var flushTimeout: TimeInterval = 6
    var askLeave: (() -> Bool)?
    /// When the person last chose to lose unsaved edits to leave, reload or
    /// step through history. WebKit's own before-unload question for that same
    /// step follows within moments and is answered for them, so they are asked once.
    var leaveConfirmedAt: Date?
    private var popupInput: Date?
    private var closedOnce = false
    private var eventMonitor: Any?
    private var titleObservation: NSKeyValueObservation?
    private let findBar = SafariFindBar()
    private var webAtTop: NSLayoutConstraint?
    private var webBelowBar: NSLayoutConstraint?

    let downloads: SafariDownloads
    var copyToPasteboard: (String) -> Void
    var openExternalURL: (URL) -> Void
    var openChildWindow: (URL?, WKWebViewConfiguration, Date?) -> WKWebView?
    var onWillClose: (SafariWebController) -> Void

    var currentOrInitialURL: URL? {
        if let url = webView.url, !url.absoluteString.isEmpty, url.absoluteString.lowercased() != "about:blank" {
            return url
        }
        return lastCommittedURL ?? initialURL
    }

    init(
        initialURL: URL?,
        hostPort: Int,
        dataStore: WKWebsiteDataStore,
        configuration: WKWebViewConfiguration? = nil,
        backgroundColor: NSColor,
        initialLastInput: Date? = nil,
        downloads: SafariDownloads,
        copyToPasteboard: @escaping (String) -> Void,
        openExternalURL: @escaping (URL) -> Void,
        openChildWindow: @escaping (URL?, WKWebViewConfiguration, Date?) -> WKWebView?,
        onWillClose: @escaping (SafariWebController) -> Void
    ) {
        self.initialURL = initialURL
        self.hostPort = hostPort
        self.isScriptPopup = configuration != nil
        self.lastInput = initialLastInput
        self.downloads = downloads
        self.copyToPasteboard = copyToPasteboard
        self.openExternalURL = openExternalURL
        self.openChildWindow = openChildWindow
        self.onWillClose = onWillClose

        let webConfig = configuration ?? WKWebViewConfiguration()
        Self.configureWebView(
            webConfig,
            dataStore: configuration == nil ? dataStore : nil,
            hostPort: hostPort
        )

        let web = WKWebView(frame: .zero, configuration: webConfig)
        web.allowsBackForwardNavigationGestures = false
        self.webView = web

        let win = SafariWebWindow(
            contentRect: NSRect(origin: .zero, size: Self.defaultSize),
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered,
            defer: false
        )
        win.contentMinSize = Self.minSize
        win.collectionBehavior.insert(.fullScreenPrimary)
        win.backgroundColor = backgroundColor
        win.isReleasedWhenClosed = false
        win.title = initialURL.map(SafariNavigation.initialTitle(for:)) ?? "Hyperclay Desktop"
        self.window = win

        super.init()

        win.webController = self
        win.delegate = self
        web.navigationDelegate = self
        web.uiDelegate = self

        findBar.isHidden = true
        let container = NSView()
        for view in [findBar, web] as [NSView] {
            view.translatesAutoresizingMaskIntoConstraints = false
            container.addSubview(view)
        }
        let atTop = web.topAnchor.constraint(equalTo: container.topAnchor)
        let belowBar = web.topAnchor.constraint(equalTo: findBar.bottomAnchor)
        NSLayoutConstraint.activate([
            findBar.topAnchor.constraint(equalTo: container.topAnchor),
            findBar.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            findBar.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            web.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            web.bottomAnchor.constraint(equalTo: container.bottomAnchor),
            atTop,
        ])
        webAtTop = atTop
        webBelowBar = belowBar
        win.contentView = container
        clampInitialFrame()
        win.center()

        findBar.onFind = { [weak self] text, backwards in self?.find(text, backwards: backwards) }
        findBar.onClose = { [weak self] in self?.setFindBar(visible: false) }

        let savedZoom = UserDefaults.standard.double(forKey: Self.zoomKey)
        if savedZoom > 0 { web.pageZoom = savedZoom }

        titleObservation = web.observe(\.title, options: [.new]) { [weak self] _, _ in
            Task { @MainActor [weak self] in
                self?.syncTitle()
            }
        }
        eventMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .keyDown]) { [weak self] event in
            MainActor.assumeIsolated {
                if let self, event.window === self.window {
                    self.lastInput = self.now()
                }
            }
            return event
        }
    }

    static func configureWebView(
        _ config: WKWebViewConfiguration,
        dataStore: WKWebsiteDataStore?,
        hostPort: Int
    ) {
        if let dataStore {
            config.websiteDataStore = dataStore
        }
        SafariFallback.configureLocalhostProxy(config.websiteDataStore, port: hostPort)
        // Intentionally do NOT set applicationNameForUserAgent to "HTMLClayApp/..."
        // and do NOT register a "clay" script message handler: served pages in
        // this window behave identically to a browser tab (offering Install as
        // app… and Open in app).
        config.preferences.isElementFullscreenEnabled = true
        config.preferences.javaScriptCanOpenWindowsAutomatically = true
    }

    private func clampInitialFrame() {
        guard let visible = (window.screen ?? NSScreen.main)?.visibleFrame, visible != .zero else { return }
        let chrome = window.frameRect(forContentRect: .zero).size
        let width = max(Self.minSize.width, min(Self.defaultSize.width, visible.width - chrome.width - 24))
        let height = max(Self.minSize.height, min(Self.defaultSize.height, visible.height - chrome.height - 24))
        window.setContentSize(NSSize(width: width, height: height))
    }

    /// Moves the window to Hyperclay Desktop's new port: the host refuses the old port
    /// through the proxy, so the page is loaded again at the same address on
    /// the new port. Returns true when the window shows the Dashboard, which
    /// needs a fresh sign-in from the host on the new port.
    @discardableResult
    func updateHostPort(_ port: Int) -> Bool {
        guard port > 0, port != hostPort else { return false }
        let old = hostPort
        hostPort = port
        SafariFallback.configureLocalhostProxy(webView.configuration.websiteDataStore, port: port)
        initialURL = initialURL.map { SafariNavigation.moved($0, from: old, to: port) ?? $0 }
        lastCommittedURL = lastCommittedURL.map { SafariNavigation.moved($0, from: old, to: port) ?? $0 }
        let showsDashboard = currentOrInitialURL.map { SafariNavigation.isDashboardHost($0.host) } ?? false
        if !showsDashboard, let current = webView.url, let moved = SafariNavigation.moved(current, from: old, to: port) {
            webView.load(URLRequest(url: moved))
        }
        return showsDashboard
    }

    /// Loads url after saving the current page, asking before unsaved edits are lost.
    func navigate(to url: URL) {
        Task {
            if await readyToLeave(lead: Strings.SafariWindow.leaveLead, button: Strings.SafariWindow.leaveAnyway) {
                load(url)
            }
        }
    }

    /// One click or key press allows one popup or Safari hand-off.
    func takeInput() -> Bool {
        guard let input = lastInput, input != popupInput else { return false }
        popupInput = input
        return true
    }

    func updateBackgroundColor(_ color: NSColor) {
        window.backgroundColor = color
    }

    func load(_ url: URL) {
        initialURL = url
        if (webView.title ?? "").isEmpty {
            window.title = SafariNavigation.initialTitle(for: url)
        }
        SafariFallback.configureLocalhostProxy(webView.configuration.websiteDataStore, port: hostPort)
        webView.load(URLRequest(url: url))
    }

    private func syncTitle() {
        if let title = webView.title?.trimmingCharacters(in: .whitespacesAndNewlines), !title.isEmpty {
            window.title = title
        } else if let url = currentOrInitialURL {
            window.title = SafariNavigation.initialTitle(for: url)
        }
    }

    func copyableAddress() -> String? {
        SafariNavigation.copyableAddress(currentURL: webView.url, fallbackURL: lastCommittedURL ?? initialURL)
    }

    @discardableResult
    func copyAddress() -> String? {
        guard let address = copyableAddress() else { return nil }
        copyToPasteboard(address)
        return address
    }

    func goBack() {
        guard webView.canGoBack else { return }
        Task {
            if await readyToLeave(lead: Strings.SafariWindow.reloadLead, button: Strings.SafariWindow.reloadAnyway) {
                _ = webView.goBack()
            }
        }
    }

    func goForward() {
        guard webView.canGoForward else { return }
        Task {
            if await readyToLeave(lead: Strings.SafariWindow.reloadLead, button: Strings.SafariWindow.reloadAnyway) {
                _ = webView.goForward()
            }
        }
    }

    func reload(fromOrigin: Bool = false) {
        Task {
            if await readyToLeave(lead: Strings.SafariWindow.reloadLead, button: Strings.SafariWindow.reloadAnyway) {
                reloadDocument(fromOrigin: fromOrigin)
            }
        }
    }

    func reloadDocument(fromOrigin: Bool = false) {
        if let target = SafariNavigation.reloadTarget(currentURL: webView.url, lastCommittedURL: lastCommittedURL ?? initialURL, port: hostPort) {
            webView.load(URLRequest(url: target))
        } else if fromOrigin {
            webView.reloadFromOrigin()
        } else {
            webView.reload()
        }
    }

    func printPage() {
        let info = (NSPrintInfo.shared.copy() as? NSPrintInfo) ?? NSPrintInfo.shared
        info.horizontalPagination = .fit
        info.verticalPagination = .automatic
        let operation = webView.printOperation(with: info)
        operation.view?.frame = webView.bounds
        NSApp.activate(ignoringOtherApps: true)
        operation.runModal(for: window, delegate: nil, didRun: nil, contextInfo: nil)
    }

    func setFindBar(visible: Bool) {
        findBar.isHidden = !visible
        webAtTop?.isActive = !visible
        webBelowBar?.isActive = visible
        if visible {
            window.makeFirstResponder(findBar.field)
        } else {
            findBar.show(found: nil)
            window.makeFirstResponder(webView)
        }
    }

    func findNext() {
        find(findBar.field.stringValue, backwards: false)
    }

    func findPrevious() {
        find(findBar.field.stringValue, backwards: true)
    }

    func useSelectionForFind() {
        Task {
            guard let text = try? await webView.evaluateJavaScript("String(window.getSelection())") as? String,
                  !text.isEmpty
            else { return }
            findBar.field.stringValue = text
            setFindBar(visible: true)
            find(text, backwards: false)
        }
    }

    private func find(_ text: String, backwards: Bool) {
        guard !text.isEmpty else {
            findBar.show(found: nil)
            return
        }
        let config = WKFindConfiguration()
        config.backwards = backwards
        config.wraps = true
        config.caseSensitive = false
        webView.find(text, configuration: config) { [weak self] result in
            self?.findBar.show(found: result.matchFound)
        }
    }

    func zoomIn() {
        let current = webView.pageZoom
        setZoom(Self.zoomSteps.first { $0 > current + 0.001 } ?? Self.zoomSteps.last!)
    }

    func zoomOut() {
        let current = webView.pageZoom
        setZoom(Self.zoomSteps.last { $0 < current - 0.001 } ?? Self.zoomSteps.first!)
    }

    func actualSize() {
        setZoom(1)
    }

    private func setZoom(_ zoom: CGFloat) {
        webView.pageZoom = zoom
        UserDefaults.standard.set(Double(zoom), forKey: Self.zoomKey)
    }

    // MARK: - Navigation & Downloads

    func decideNavigation(_ url: URL, mainFrame: Bool, gesture: Bool) -> Bool {
        switch SafariNavigation.decideInSafariWindow(target: url, port: hostPort, mainFrame: mainFrame, gesture: gesture) {
        case .allowInWindow:
            return true
        case .openInBrowser:
            if takeInput() { openExternalURL(url) }
            if isScriptPopup, mainFrame, lastCommittedURL == nil {
                closingChecked = true
                window.close()
            }
            return false
        case .askOpenInBrowser, .cancel:
            return false
        }
    }

    func handlePopupRequest(target: URL?, gesture: Bool, configuration: WKWebViewConfiguration) -> WKWebView? {
        if let url = target, !url.absoluteString.isEmpty, url.absoluteString.lowercased() != "about:blank" {
            switch SafariNavigation.decideInSafariWindow(target: url, port: hostPort, mainFrame: true, gesture: gesture) {
            case .allowInWindow:
                guard gesture, takeInput() else { return nil }
                return openChildWindow(url, configuration, lastInput)
            case .openInBrowser:
                if takeInput() { openExternalURL(url) }
                return nil
            case .askOpenInBrowser, .cancel:
                return nil
            }
        }
        guard gesture, takeInput() else { return nil }
        return openChildWindow(nil, configuration, lastInput)
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
        guard let url = action.request.url else { return .cancel }
        let mainFrame = action.targetFrame?.isMainFrame != false
        let gesture = SafariNavigation.isUserGesture(action, navigationType: action.navigationType)
            || SafariNavigation.recentInput(lastInput, now: now())
        if action.shouldPerformDownload && SafariNavigation.downloadStaysLocal(url, port: hostPort) {
            return .download
        }
        return decideNavigation(url, mainFrame: mainFrame, gesture: gesture) ? .allow : .cancel
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse) async -> WKNavigationResponsePolicy {
        if !response.canShowMIMEType || SafariDownload.isAttachment(response.response) {
            guard let url = response.response.url, SafariNavigation.downloadStaysLocal(url, port: hostPort) else {
                return .cancel
            }
            return .download
        }
        return .allow
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        leaveConfirmedAt = nil
    }

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        if let url = webView.url, !url.absoluteString.isEmpty, url.absoluteString.lowercased() != "about:blank" {
            lastCommittedURL = url
        }
        syncTitle()
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        syncTitle()
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        downloads.adopt(download)
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        downloads.adopt(download)
    }

    // MARK: - WKUIDelegate

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        let gesture = SafariNavigation.isUserGesture(action, navigationType: action.navigationType)
            || SafariNavigation.recentInput(lastInput, now: now())
        return handlePopupRequest(target: action.request.url, gesture: gesture, configuration: configuration)
    }

    func webViewDidClose(_ webView: WKWebView) {
        closingChecked = true
        window.close()
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        let current = now()
        defer { lastCrash = current }
        guard let last = lastCrash, current.timeIntervalSince(last) < 60 else {
            reloadDocument()
            return
        }
        let alert = NSAlert()
        alert.messageText = Strings.SafariWindow.crashedTitle(window.title)
        alert.informativeText = Strings.SafariWindow.crashedLead
        alert.addButton(withTitle: Strings.SafariWindow.reload)
        alert.addButton(withTitle: Strings.SafariWindow.close)
        NSApp.activate(ignoringOtherApps: true)
        if alert.runModal() == .alertFirstButtonReturn {
            reloadDocument()
        } else {
            closingChecked = true
            window.close()
        }
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo) async {
        let alert = NSAlert()
        alert.messageText = message
        NSApp.activate(ignoringOtherApps: true)
        alert.runModal()
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo) async -> Bool {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        NSApp.activate(ignoringOtherApps: true)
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
        NSApp.activate(ignoringOtherApps: true)
        return alert.runModal() == .alertFirstButtonReturn ? field.stringValue : nil
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo) async -> [URL]? {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        NSApp.activate(ignoringOtherApps: true)
        return panel.runModal() == .OK ? panel.urls : nil
    }

    // MARK: - Unsaved ClayJS Saves & Window Close

    /// Saves pending ClayJS edits, then asks the page's own `beforeunload`
    /// listeners (ClayJS, the Dashboard's editors) whether it may go. False when
    /// the page could not save, wants to stay, or does not answer in time.
    func flushed() async -> Bool {
        guard let url = webView.url, !url.absoluteString.isEmpty,
              url.absoluteString.lowercased() != "about:blank"
        else { return true }
        let script = """
        if (window.clay && window.clay.save && typeof window.clay.save.flush === "function") {
          try { await window.clay.save.flush({ timeoutMs: 4000 }); } catch (e) { return false; }
        }
        const leaving = new Event("beforeunload", { cancelable: true });
        window.dispatchEvent(leaving);
        return !leaving.defaultPrevented;
        """
        let web = webView
        let timeout = flushTimeout
        return await withCheckedContinuation { continuation in
            let gate = ResolverContinuationGate(continuation)
            Task { @MainActor in
                let result = try? await web.callAsyncJavaScript(script, contentWorld: .page)
                gate.finish((result as? Bool) ?? false)
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + timeout) { gate.finish(false) }
        }
    }

    /// WebKit's private before-unload question (`WKUIDelegatePrivate`). Without
    /// it WebKit lets a page go silently, so a link, a script or a history step
    /// would drop unsaved edits that ClayJS asks a browser to keep.
    @objc(_webView:runBeforeUnloadConfirmPanelWithMessage:initiatedByFrame:completionHandler:)
    func _webView(_ webView: WKWebView, runBeforeUnloadConfirmPanelWithMessage message: String,
                  initiatedByFrame frame: AnyObject, completionHandler: @escaping (Bool) -> Void) {
        if let confirmed = leaveConfirmedAt, now().timeIntervalSince(confirmed) < 2 {
            leaveConfirmedAt = nil
            return completionHandler(true)
        }
        let leave = askLeave?() ?? askLoseChanges(lead: Strings.SafariWindow.leaveLead, button: Strings.SafariWindow.leaveAnyway)
        completionHandler(leave)
    }

    /// Saves, or asks before losing what could not be saved, for a step that
    /// leaves the page. True means the step may go.
    func readyToLeave(lead: String, button: String) async -> Bool {
        if await flushed() { return true }
        guard askLoseChanges(lead: lead, button: button) else { return false }
        leaveConfirmedAt = now()
        return true
    }

    func askLoseChanges(lead: String, button: String) -> Bool {
        let alert = NSAlert()
        alert.messageText = Strings.SafariWindow.unsavedTitle
        alert.informativeText = lead
        alert.addButton(withTitle: Strings.SafariWindow.keepOpen)
        alert.addButton(withTitle: button)
        NSApp.activate(ignoringOtherApps: true)
        return alert.runModal() == .alertSecondButtonReturn
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if closingChecked { return true }
        Task {
            if await flushed() || askLoseChanges(lead: Strings.SafariWindow.closeLead, button: Strings.SafariWindow.closeAnyway) {
                closingChecked = true
                sender.close()
            }
        }
        return false
    }

    func windowWillClose(_ notification: Notification) {
        guard !closedOnce else { return }
        closedOnce = true
        if let eventMonitor {
            NSEvent.removeMonitor(eventMonitor)
            self.eventMonitor = nil
        }
        titleObservation?.invalidate()
        titleObservation = nil
        webView.navigationDelegate = nil
        webView.uiDelegate = nil
        window.webController = nil
        onWillClose(self)
    }
}

@MainActor
final class SafariFindBar: NSView, NSSearchFieldDelegate {
    let field = NSSearchField()
    private let status = NSTextField(labelWithString: "")
    var onFind: (String, Bool) -> Void = { _, _ in }
    var onClose: () -> Void = {}

    init() {
        super.init(frame: .zero)
        field.placeholderString = Strings.SafariWindow.findPlaceholder
        field.sendsWholeSearchString = false
        field.target = self
        field.action = #selector(search(_:))
        field.delegate = self
        field.controlSize = .small
        let previous = NSButton(
            image: NSImage(systemSymbolName: "chevron.left", accessibilityDescription: Strings.SafariWindow.findPrevious) ?? NSImage(),
            target: self,
            action: #selector(findPrevious(_:))
        )
        previous.bezelStyle = .inline
        previous.controlSize = .small
        let next = NSButton(
            image: NSImage(systemSymbolName: "chevron.right", accessibilityDescription: Strings.SafariWindow.findNext) ?? NSImage(),
            target: self,
            action: #selector(findNext(_:))
        )
        next.bezelStyle = .inline
        next.controlSize = .small
        let done = NSButton(title: Strings.SafariWindow.findDone, target: self, action: #selector(close(_:)))
        done.bezelStyle = .inline
        done.controlSize = .small
        status.textColor = .secondaryLabelColor
        status.font = .systemFont(ofSize: 12)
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

    func show(found: Bool?) {
        status.stringValue = found == false ? Strings.SafariWindow.findNone : ""
    }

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

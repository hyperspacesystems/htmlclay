import AppKit
import SwiftUI
import Observation
import PreviewCore
import PreviewUI
import WebKit

final class RequestPanel: NSPanel {
    override func cancelOperation(_ sender: Any?) { close() }
}

@MainActor
public final class WindowManager: NSObject, NSWindowDelegate {
    private let model: AppModel
    private var settings: NSWindow?
    private(set) var welcome: NSWindow?
    private(set) var request: RequestPanel?
    private(set) var safariWindows: [SafariWebController] = []
    private var shownItemID: String?
    private var notice: NSPanel?
    private var pendingDashboardRoute: String?
    lazy var safariDataStore: WKWebsiteDataStore = .default()
    lazy var safariDownloads = SafariDownloads(directory: { [weak self] in
        self?.downloadsDirectory() ?? FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
    })
    var presentsSafariWindows = true
    var loadsSafariPages = true
    var defaultBrowserBundleID: () -> String? = SafariFallback.liveDefaultBrowserBundleID
    var resolvesLocalhost: (String) async -> Bool = { await SafariFallback.resolvesToLoopback($0) }
    var openExternalURL: (URL) -> Void = { NSWorkspace.shared.open($0) }
    var downloadsDirectory: () -> URL = {
        FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
    }
    var copyToPasteboard: (String) -> Void = { text in
        let pb = NSPasteboard.general
        pb.clearContents()
        pb.setString(text, forType: .string)
    }
    var askingWindowFrame: (String) -> NSRect? = RequestWindow.liveAskingWindowFrame
    var visibleScreenFrames: () -> (screens: [NSRect], fallback: NSRect) = {
        let screens = NSScreen.screens.map(\.visibleFrame)
        return (screens, NSScreen.main?.visibleFrame ?? screens.first ?? .zero)
    }

    public init(model: AppModel) {
        self.model = model
        super.init()
        applyAppearance(model.snapshot.preferences.appearance)
        observeAppearance()
        observeRequests()
        observeHostReady()
        observeHostPort()
    }

    public static let welcomeDoneKey = "welcomeDone"

    private static let windowBackgroundColor = NSColor(name: nil) { appearance in
        if appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua {
            return NSColor(srgbRed: 0x1F / 255.0, green: 0x21 / 255.0, blue: 0x28 / 255.0, alpha: 1)
        }
        return NSColor(srgbRed: 0xF4 / 255.0, green: 0xF2 / 255.0, blue: 0xEC / 255.0, alpha: 1)
    }

    static func menuBarIcon() -> NSImage? {
        guard let url = Bundle.main.url(forResource: "tray-icon@2x", withExtension: "png"),
              let image = NSImage(contentsOf: url) else { return nil }
        image.size = NSSize(width: 18, height: 18)
        image.isTemplate = true
        return image
    }

    public static func film() -> String? {
        guard let url = Bundle.main.url(forResource: "icon-film", withExtension: "html") else { return nil }
        return try? String(contentsOf: url, encoding: .utf8)
    }

    public func openBundledDashboard(route: String = "") {
        if model.isSample {
            if !Browser.openBundledPage("dashboard-preview") { model.say(Strings.Preview.dashboardMissing) }
        } else if model.snapshot.hostStopped {
            pendingDashboardRoute = nil
            model.say(Strings.Panel.hostStopped)
        } else if model.snapshot.host.can.isEmpty {
            pendingDashboardRoute = route
            model.say(Strings.Panel.notReady)
        } else {
            pendingDashboardRoute = nil
            model.send(.openDashboard(route: route))
        }
    }

    private func observeHostReady() {
        withObservationTracking {
            _ = model.snapshot.host.can
            _ = model.snapshot.hostStopped
        } onChange: { [weak self] in
            DispatchQueue.main.async {
                guard let self else { return }
                self.flushPendingOpenDashboard()
                self.observeHostReady()
            }
        }
    }

    private func flushPendingOpenDashboard() {
        guard let route = pendingDashboardRoute else { return }
        if model.snapshot.hostStopped {
            pendingDashboardRoute = nil
            model.say(Strings.Panel.hostStopped)
            return
        }
        guard !model.snapshot.host.can.isEmpty else { return }
        pendingDashboardRoute = nil
        model.send(.openDashboard(route: route))
    }

    func applyAppearance(_ appearance: Appearance) {
        switch appearance {
        case .system: NSApp.appearance = nil
        case .light: NSApp.appearance = NSAppearance(named: .aqua)
        case .dark: NSApp.appearance = NSAppearance(named: .darkAqua)
        }
        settings?.backgroundColor = Self.windowBackgroundColor
        welcome?.backgroundColor = Self.windowBackgroundColor
        for web in safariWindows {
            web.updateBackgroundColor(Self.windowBackgroundColor)
        }
    }

    private func observeHostPort() {
        withObservationTracking {
            _ = model.snapshot.host.port
        } onChange: { [weak self] in
            DispatchQueue.main.async {
                guard let self else { return }
                let port = self.model.snapshot.host.port
                if port > 0 {
                    var dashboardMoved = false
                    for web in self.safariWindows where web.updateHostPort(port) {
                        dashboardMoved = true
                    }
                    if dashboardMoved { self.openBundledDashboard() }
                }
                self.observeHostPort()
            }
        }
    }

    private func observeAppearance() {
        withObservationTracking {
            _ = model.snapshot.preferences.appearance
        } onChange: { [weak self] in
            DispatchQueue.main.async {
                guard let self else { return }
                self.applyAppearance(self.model.snapshot.preferences.appearance)
                self.observeAppearance()
            }
        }
    }

    /// Watches the snapshot's questions for a raise: the dashboard can ask for
    /// the request window, and only the person can answer in it.
    private func observeRequests() {
        let previous = model.snapshot
        withObservationTracking {
            _ = model.snapshot.requests
        } onChange: { [weak self] in
            DispatchQueue.main.async {
                guard let self else { return }
                self.showRaisedRequest(from: previous, to: self.model.snapshot)
                self.observeRequests()
            }
        }
    }

    private func showRaisedRequest(from previous: HostSnapshot, to next: HostSnapshot) {
        guard let request = RequestAttention.raised(from: previous, to: next),
              let item = next.waiting.first(where: { $0.subjectID == request.id && $0.kind == .programRequest })
        else { return }
        showRequest(item)
    }

    public func showSettings(_ pane: SettingsPane) {
        showSettings(route: .pane(pane))
    }

    func showSettings(route: SettingsRoute) {
        model.route = route
        if settings == nil {
            settings = makeWindow(KilnRoot {
                SettingsView(actions: SettingsActions(
                    openDashboard: { [weak self] in self?.openBundledDashboard() },
                    showWelcome: { [weak self] in self?.showWelcome() },
                    answer: { [weak self] item in self?.showRequest(item) }
                ))
                .environment(\.openURL, OpenURLAction { [weak self] url in
                    guard let self else { return .systemAction }
                    return self.handleSwiftUIOpenURL(url)
                })
            }.environment(model), settingsStyle: true)
        }
        if let window = settings, !window.styleMask.contains(.fullScreen), let content = window.contentView {
            let fit = content.fittingSize
            settings?.setContentSize(NSSize(width: 840, height: min(max(490, fit.height), 640)))
        }
        welcome?.close()
        present(settings)
    }

    public func handleReopen() {
        if let web = safariWindows.last(where: { $0.window.isVisible }) {
            present(web.window)
        } else if let settings, settings.isVisible {
            present(settings)
        } else if let minimized = safariWindows.last(where: { $0.window.isMiniaturized }) {
            minimized.window.deminiaturize(nil)
            present(minimized.window)
        } else if UserDefaults.standard.bool(forKey: Self.welcomeDoneKey) {
            openBundledDashboard()
        } else {
            showWelcome()
        }
    }

    /// Routes a host `openURL` frame to the Safari fallback window when Safari
    /// is the default browser and the system cannot resolve `*.localhost`, or
    /// to the default browser otherwise.
    public func openHostURL(_ rawURL: String) {
        Task { [weak self] in
            guard let self else { return }
            await self.routeHostURL(rawURL, presentWindow: self.presentsSafariWindows)
        }
    }

    @discardableResult
    func routeHostURL(_ rawURL: String, presentWindow: Bool) async -> SafariWebController? {
        guard let url = URL(string: rawURL) else { return nil }
        // The host sends only its own current address, which can name a new
        // port before the snapshot does.
        let port = url.port ?? model.snapshot.host.port
        let useWindow = await SafariFallback.shouldUseWindow(
            for: url,
            hostPort: port,
            defaultBrowserBundleID: defaultBrowserBundleID,
            resolvesHost: resolvesLocalhost
        )
        if useWindow {
            return openSafariWindow(for: url, load: loadsSafariPages, presentWindow: presentWindow)
        }
        openExternalURL(url)
        return nil
    }

    func interceptsSwiftUIOpenURL(_ url: URL) -> Bool {
        guard !model.isSample, SafariNavigation.isHTMLClayLocalhost(url, port: model.snapshot.host.port) else {
            return false
        }
        openHostURL(url.absoluteString)
        return true
    }

    func handleSwiftUIOpenURL(_ url: URL) -> OpenURLAction.Result {
        interceptsSwiftUIOpenURL(url) ? .handled : .systemAction
    }

    @discardableResult
    func openSafariWindow(
        for url: URL?,
        configuration: WKWebViewConfiguration? = nil,
        load: Bool = true,
        initialLastInput: Date? = nil,
        presentWindow: Bool = false
    ) -> SafariWebController {
        let port = url?.port ?? model.snapshot.host.port
        if configuration == nil, let url {
            if let existing = safariWindows.last(where: {
                SafariNavigation.reusesDashboardWindow(target: url, current: $0.currentOrInitialURL, port: port)
            }) {
                existing.updateHostPort(port)
                if load { existing.navigate(to: url) }
                dismissWelcomeForActiveWork()
                if presentWindow { present(existing.window) }
                return existing
            }
            if let existing = safariWindows.last(where: {
                SafariNavigation.matchesOpenDocument(target: url, current: $0.currentOrInitialURL, port: port)
            }) {
                existing.updateHostPort(port)
                // Asking again downloads the HTML file as it is now.
                if load, SafariNavigation.isDownloadPage(url) { existing.navigate(to: url) }
                dismissWelcomeForActiveWork()
                if presentWindow { present(existing.window) }
                return existing
            }
        }

        let previousWindow = safariWindows.last?.window
        let controller = SafariWebController(
            initialURL: url,
            hostPort: port,
            dataStore: safariDataStore,
            configuration: configuration,
            backgroundColor: Self.windowBackgroundColor,
            initialLastInput: initialLastInput,
            downloads: safariDownloads,
            copyToPasteboard: copyToPasteboard,
            openExternalURL: { [weak self] external in self?.openExternalURL(external) },
            openChildWindow: { [weak self] childURL, childConfig, parentInput in
                guard let self else { return nil }
                let child = self.openSafariWindow(
                    for: childURL,
                    configuration: childConfig,
                    load: false,
                    initialLastInput: parentInput,
                    presentWindow: presentWindow
                )
                return child.webView
            },
            onWillClose: { [weak self] closed in
                self?.safariWindowWillClose(closed)
            }
        )
        if let previous = previousWindow {
            let cascaded = previous.cascadeTopLeft(from: NSPoint(x: previous.frame.minX, y: previous.frame.maxY))
            controller.window.setFrameTopLeftPoint(cascaded)
        }
        safariWindows.append(controller)
        dismissWelcomeForActiveWork()
        if load, let url {
            controller.load(url)
        }
        if presentWindow {
            present(controller.window)
        }
        return controller
    }

    private func dismissWelcomeForActiveWork() {
        guard welcome != nil else { return }
        UserDefaults.standard.set(true, forKey: Self.welcomeDoneKey)
        welcome?.close()
    }

    /// Saves pending ClayJS changes in every fallback window before Hyperclay Desktop
    /// quits. Returns false when a window could not save and the person keeps it open.
    public func flushSafariWindowsBeforeQuit() async -> Bool {
        let open = safariWindows
        for web in open where !(await web.flushed()) {
            if !web.askLoseChanges(lead: Strings.SafariWindow.quitLead, button: Strings.SafariWindow.quitAnyway) {
                return false
            }
        }
        return true
    }

    private func safariWindowWillClose(_ closed: SafariWebController) {
        safariWindows.removeAll { $0 === closed }
        scheduleAccessoryPolicyUpdate()
    }

    public func showWelcome() {
        welcome?.close()
        welcome = makeWindow(KilnRoot {
            WelcomeView(film: Self.film(),
                        menuBarIcon: Self.menuBarIcon(),
                        openFile: { [weak self] in self?.model.chooseAFile() },
                        openDashboard: { [weak self] in
                            UserDefaults.standard.set(true, forKey: Self.welcomeDoneKey)
                            self?.welcome?.close()
                            self?.openBundledDashboard()
                        })
        }.environment(model))
        welcome?.title = Strings.Welcome.windowTitle
        present(welcome)
    }

    public func showRequest(_ item: WaitingItem) {
        guard let panel = prepareRequestPanel(item) else { return }
        present(panel)
    }

    @discardableResult
    func prepareRequestPanel(_ item: WaitingItem) -> NSPanel? {
        guard PanelControls.showsAnswer(can: model.can(HostActionType.requestAnswer)) else { return nil }
        welcome?.close()
        shownItemID = item.id
        let askingFrame = RequestWindow.askingAppID(for: item.id, in: model.snapshot)
            .flatMap { askingWindowFrame($0) }
        let screenFrames = visibleScreenFrames()
        let visible = RequestWindow.visibleFrame(for: askingFrame, screens: screenFrames.screens, fallback: screenFrames.fallback)
        let hosting = NSHostingView(rootView: KilnRoot {
            RequestView(itemID: item.id, actions: RequestActions(
                answer: { [weak self] answered, request, answer, path, text in
                    self?.answer(answered, request: request, answer: answer, path: path, text: text)
                },
                close: { [weak self] in self?.request?.close() }))
        }.environment(model).ignoresSafeArea())
        hosting.sizingOptions = [.minSize, .intrinsicContentSize, .maxSize]
        if let panel = request {
            let top = panel.frame.maxY
            panel.contentView = hosting
            panel.setContentSize(hosting.fittingSize)
            if visible != .zero {
                panel.setFrame(RequestWindow.frame(panelSize: panel.frame.size, askingFrame: askingFrame, visibleFrame: visible), display: panel.isVisible)
            } else {
                panel.setFrameOrigin(NSPoint(x: panel.frame.minX, y: top - panel.frame.height))
            }
            return panel
        }
        let panel = RequestPanel(contentRect: .zero, styleMask: [.titled, .closable, .fullSizeContentView], backing: .buffered, defer: false)
        RequestWindow.configure(panel)
        panel.delegate = self
        panel.contentView = hosting
        panel.setContentSize(hosting.fittingSize)
        if visible != .zero {
            panel.setFrame(RequestWindow.frame(panelSize: panel.frame.size, askingFrame: askingFrame, visibleFrame: visible), display: false)
        } else {
            panel.center()
        }
        request = panel
        return panel
    }

    private func answer(_ item: WaitingItem, request answered: ProgramRequest, answer: String, path: String, text: String) {
        Task { [weak self] in
            guard let self else { return }
            switch await RequestFlow.answer(answer, path: path, text: text, request: answered, item: item, model: model) {
            case .stay:
                return
            case let .next(next):
                if let next { showRequest(next) } else { shownItemID = nil; request?.close() }
            }
        }
    }

    public func showNotificationFallback(_ note: SampleNotification) {
        showCard(NotificationCard(note: note))
    }

    /// Where a notice's button or click takes the person.
    public func open(_ target: HostNoticeTarget) {
        switch target {
        case let .dashboard(route): openBundledDashboard(route: route)
        case let .settings(pane): showSettings(pane)
        }
    }

    /// A host notice as a card in the corner, for when notifications are off.
    public func showNoticeFallback(_ notice: HostNotice) {
        let folder = notice.folderID.flatMap { model.snapshot.folder($0)?.name }
        showCard(NotificationCard(title: Strings.Notify.title(notice, folder: folder), body: Strings.Notify.body(notice),
                                  footnote: Strings.Notify.fallbackNoteLive,
                                  action: (label: Strings.Notify.open(notice), run: { [weak self] in
                                      self?.notice?.orderOut(nil)
                                      self?.open(notice.opens)
                                  })))
    }

    private func showCard(_ card: NotificationCard) {
        let hosting = NSHostingView(rootView: KilnRoot(fillsWindow: false) { card }
            .environment(model)
            .clipShape(RoundedRectangle(cornerRadius: 13)))
        let size = hosting.fittingSize
        let panel = NSPanel(contentRect: NSRect(origin: .zero, size: size), styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.level = .statusBar
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        panel.isReleasedWhenClosed = false
        panel.contentView = hosting
        let visible = NSScreen.main?.visibleFrame ?? .zero
        panel.setFrameOrigin(NSPoint(x: visible.maxX - size.width - 18, y: visible.maxY - size.height - 12))
        notice?.orderOut(nil)
        notice = panel
        panel.orderFrontRegardless()
        DispatchQueue.main.asyncAfter(deadline: .now() + 6) { [weak self, weak panel] in
            panel?.orderOut(nil)
            if let self, self.notice === panel { self.notice = nil }
        }
    }

    private func makeWindow<Content: View>(_ root: Content, settingsStyle: Bool = false) -> NSWindow {
        var mask: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .fullSizeContentView]
        if settingsStyle { mask.insert(.resizable) }
        let window = NSWindow(contentRect: .zero, styleMask: mask, backing: .buffered, defer: false)
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        window.isMovableByWindowBackground = false
        window.backgroundColor = Self.windowBackgroundColor
        if settingsStyle {
            window.toolbar = NSToolbar(identifier: "settings")
            window.toolbarStyle = .unified
            window.collectionBehavior.insert(.fullScreenPrimary)
            window.contentMinSize = NSSize(width: 840, height: 490)
        }
        window.isReleasedWhenClosed = false
        window.delegate = self
        let hosting = NSHostingView(rootView: root.ignoresSafeArea())
        hosting.sizingOptions = [.minSize, .intrinsicContentSize, .maxSize]
        window.contentView = hosting
        window.setContentSize(hosting.fittingSize)
        window.center()
        return window
    }

    private func present(_ window: NSWindow?) {
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
        window?.makeKeyAndOrderFront(nil)
    }

    public func windowWillClose(_ notification: Notification) {
        let closing = notification.object as? NSWindow
        if closing === welcome {
            UserDefaults.standard.set(true, forKey: Self.welcomeDoneKey)
        }
        if closing === request, let id = shownItemID {
            shownItemID = nil
            if let action = RequestFlow.closeAction(itemID: id, in: model.snapshot) { model.send(action) }
        }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            if let closing, closing === self.welcome, !closing.isVisible { self.welcome = nil }
            if let closing, closing === self.request, !closing.isVisible { self.request = nil }
            self.updateActivationPolicyIfIdle()
        }
    }

    private func scheduleAccessoryPolicyUpdate() {
        DispatchQueue.main.async { [weak self] in
            self?.updateActivationPolicyIfIdle()
        }
    }

    private func updateActivationPolicyIfIdle() {
        let windows = [settings, welcome, request].compactMap { $0 } + safariWindows.map(\.window)
        let open = windows.contains { $0.isVisible || $0.isMiniaturized }
        if !open { NSApp.setActivationPolicy(.accessory) }
    }
}

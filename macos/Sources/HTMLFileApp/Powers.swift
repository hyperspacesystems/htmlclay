import AppKit
import Carbon.HIToolbox
import UserNotifications

/// One key combination a page names, parsed exactly like the host's
/// htmlfileapps.ParseAccelerator, so both agree on what a page may take.
struct KeyCombo: Equatable {
    var ctrl = false, alt = false, shift = false, cmd = false
    var key = ""

    init?(_ text: String) {
        let trimmed = text.trimmingCharacters(in: .whitespaces)
        guard !trimmed.isEmpty, trimmed.utf8.count <= 64 else { return nil }
        let parts = trimmed.components(separatedBy: "+")
        for (index, part) in parts.enumerated() {
            let name = part.trimmingCharacters(in: .whitespaces).lowercased()
            if index == parts.count - 1 {
                guard let key = Self.keys[name] else { return nil }
                self.key = key
                break
            }
            switch name {
            case "cmd", "command", "cmdorctrl", "commandorcontrol", "meta", "super":
                guard !cmd else { return nil }
                cmd = true
            case "ctrl", "control":
                guard !ctrl else { return nil }
                ctrl = true
            case "alt", "option":
                guard !alt else { return nil }
                alt = true
            case "shift":
                guard !shift else { return nil }
                shift = true
            default:
                return nil
            }
        }
    }

    /// The combination in Mac symbols, in Apple's order, as the host names it.
    var text: String {
        let symbols = ["Return": "↩", "Escape": "⎋", "Up": "↑", "Down": "↓", "Left": "←", "Right": "→"]
        return (ctrl ? "⌃" : "") + (alt ? "⌥" : "") + (shift ? "⇧" : "") + (cmd ? "⌘" : "") + (symbols[key] ?? key)
    }

    /// A global shortcut needs ⌘, ⌃ or ⌥; ⌘ with one key belongs to the app in
    /// front; macOS keeps ⌘⌥⎋, ⇧⌘Q and ⌃⌘Q.
    var globalAllowed: Bool {
        guard cmd || ctrl || alt else { return false }
        if cmd && !ctrl && !alt && !shift { return false }
        if cmd && alt && !ctrl && !shift && key == "Escape" { return false }
        if cmd && shift && !ctrl && !alt && key == "Q" { return false }
        if cmd && ctrl && !alt && !shift && key == "Q" { return false }
        return true
    }

    /// A page menu item needs ⌘ or ⌃, and ⌘Q, ⌘W, ⌘H and ⌘M stay the window's.
    var menuAllowed: Bool {
        guard cmd || ctrl else { return false }
        return !(cmd && !ctrl && !alt && !shift && ["Q", "W", "H", "M"].contains(key))
    }

    var carbonModifiers: UInt32 {
        (cmd ? UInt32(cmdKey) : 0) | (ctrl ? UInt32(controlKey) : 0) | (alt ? UInt32(optionKey) : 0) | (shift ? UInt32(shiftKey) : 0)
    }

    var menuModifiers: NSEvent.ModifierFlags {
        var flags: NSEvent.ModifierFlags = []
        if cmd { flags.insert(.command) }
        if ctrl { flags.insert(.control) }
        if alt { flags.insert(.option) }
        if shift { flags.insert(.shift) }
        return flags
    }

    var keyCode: UInt32 { UInt32(Self.codes[key] ?? 0) }

    /// The menu item's key equivalent for this key.
    var keyEquivalent: String {
        func function(_ code: Int) -> String { String(Character(UnicodeScalar(UInt32(code))!)) }
        switch key {
        case "Space": return " "
        case "Return": return "\r"
        case "Escape": return "\u{1b}"
        case "Up": return function(NSUpArrowFunctionKey)
        case "Down": return function(NSDownArrowFunctionKey)
        case "Left": return function(NSLeftArrowFunctionKey)
        case "Right": return function(NSRightArrowFunctionKey)
        default:
            if key.hasPrefix("F"), let n = Int(key.dropFirst()) { return function(NSF1FunctionKey + n - 1) }
            return key.lowercased()
        }
    }

    static let keys: [String: String] = {
        var keys: [String: String] = [
            "space": "Space", "return": "Return", "enter": "Return", "escape": "Escape", "esc": "Escape",
            "up": "Up", "down": "Down", "left": "Left", "right": "Right",
            "-": "-", "=": "=", "[": "[", "]": "]", ";": ";", "'": "'", ",": ",", ".": ".", "/": "/", "\\": "\\", "`": "`",
        ]
        for scalar in UnicodeScalar("a").value...UnicodeScalar("z").value {
            let letter = String(Character(UnicodeScalar(scalar)!))
            keys[letter] = letter.uppercased()
        }
        for digit in 0...9 { keys[String(digit)] = String(digit) }
        for n in 1...12 { keys["f\(n)"] = "F\(n)" }
        return keys
    }()

    static let codes: [String: Int] = [
        "A": kVK_ANSI_A, "B": kVK_ANSI_B, "C": kVK_ANSI_C, "D": kVK_ANSI_D, "E": kVK_ANSI_E, "F": kVK_ANSI_F, "G": kVK_ANSI_G,
        "H": kVK_ANSI_H, "I": kVK_ANSI_I, "J": kVK_ANSI_J, "K": kVK_ANSI_K, "L": kVK_ANSI_L, "M": kVK_ANSI_M, "N": kVK_ANSI_N,
        "O": kVK_ANSI_O, "P": kVK_ANSI_P, "Q": kVK_ANSI_Q, "R": kVK_ANSI_R, "S": kVK_ANSI_S, "T": kVK_ANSI_T, "U": kVK_ANSI_U,
        "V": kVK_ANSI_V, "W": kVK_ANSI_W, "X": kVK_ANSI_X, "Y": kVK_ANSI_Y, "Z": kVK_ANSI_Z,
        "0": kVK_ANSI_0, "1": kVK_ANSI_1, "2": kVK_ANSI_2, "3": kVK_ANSI_3, "4": kVK_ANSI_4,
        "5": kVK_ANSI_5, "6": kVK_ANSI_6, "7": kVK_ANSI_7, "8": kVK_ANSI_8, "9": kVK_ANSI_9,
        "-": kVK_ANSI_Minus, "=": kVK_ANSI_Equal, "[": kVK_ANSI_LeftBracket, "]": kVK_ANSI_RightBracket,
        ";": kVK_ANSI_Semicolon, "'": kVK_ANSI_Quote, ",": kVK_ANSI_Comma, ".": kVK_ANSI_Period,
        "/": kVK_ANSI_Slash, "\\": kVK_ANSI_Backslash, "`": kVK_ANSI_Grave,
        "Space": kVK_Space, "Return": kVK_Return, "Escape": kVK_Escape,
        "Up": kVK_UpArrow, "Down": kVK_DownArrow, "Left": kVK_LeftArrow, "Right": kVK_RightArrow,
        "F1": kVK_F1, "F2": kVK_F2, "F3": kVK_F3, "F4": kVK_F4, "F5": kVK_F5, "F6": kVK_F6,
        "F7": kVK_F7, "F8": kVK_F8, "F9": kVK_F9, "F10": kVK_F10, "F11": kVK_F11, "F12": kVK_F12,
    ]
}

/// The smaller powers in this window: global shortcuts, notifications, the
/// clipboard, a menu bar item, the window level and the page's own menus. A
/// call reaches act only after the host replied native for its id.
@MainActor
final class Powers: NSObject, UNUserNotificationCenterDelegate {
    weak var window: NSWindow?
    var appName = ""
    /// Delivers one launcher signal to the page.
    var signal: (_ name: String, _ id: String) -> Void = { _, _ in }
    /// Quits the app, saving first.
    var quit: () -> Void = {}
    /// Brings the window back.
    var open: () -> Void = {}

    private static let hotKeySignature: OSType = 0x48434C59 // "HCLY"
    private static let ok: [String: Any] = ["ok": true, "value": NSNull()]
    private var hotKeys: [String: EventHotKeyRef] = [:]
    private var hotKeyIDs: [UInt32: String] = [:]
    private var nextHotKey: UInt32 = 1
    private var handler: EventHandlerRef?
    private var statusItem: NSStatusItem?
    private var pageMenus: [NSMenuItem] = []
    private var activity: NSObjectProtocol?
    /// The page's menu bar item keeps the app running after its window closes.
    private(set) var keepRunning = false
    /// The window is hidden in the menu bar (not minimized or hidden with ⌘H):
    /// set by hide, cleared when the window is shown again.
    var hiddenInMenuBar = false
    private var lastUserGesture = Date.distantPast
    private var statusTitle = ""
    private var statusTooltip: String?
    private var statusEntries: [[String: Any]] = []

    static let calls: Set<String> = [
        "notifications.show", "clipboard.writeText", "clipboard.readText",
        "shortcuts.register", "shortcuts.unregister", "shortcuts.unregisterAll",
        "menu-bar.set", "menu-bar.remove", "always-on-top.set", "app.setMenu",
    ]

    /// Acts on one approved call and returns the page's answer.
    func act(_ power: String, _ method: String, _ args: [String: Any]) async -> [String: Any] {
        switch "\(power).\(method)" {
        case "notifications.show":
            return await notify(args)
        case "clipboard.writeText":
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(args["text"] as? String ?? "", forType: .string)
            return Self.ok
        case "clipboard.readText":
            return ["ok": true, "value": NSPasteboard.general.string(forType: .string) ?? ""]
        case "shortcuts.register":
            return register(args["accelerator"] as? String ?? "")
        case "shortcuts.unregister":
            unregister(args["id"] as? String ?? "")
            return Self.ok
        case "shortcuts.unregisterAll":
            unregisterAll()
            return Self.ok
        case "menu-bar.set":
            setStatusItem(args)
            return Self.ok
        case "menu-bar.remove":
            // A hidden window comes back, so the app never runs with no way
            // to reach it.
            let hidden = hiddenInMenuBar
            removeStatusItem()
            if hidden { open() }
            return Self.ok
        case "always-on-top.set":
            window?.level = args["on"] as? Bool == true ? .floating : .normal
            return Self.ok
        case "app.setMenu":
            setPageMenus(args["sections"] as? [[String: Any]] ?? [])
            return Self.ok
        default:
            return ["ok": false, "code": "invalid"]
        }
    }

    // MARK: notifications

    private func notify(_ args: [String: Any]) async -> [String: Any] {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        // macOS asks the person once, under this app's own name.
        let granted = (try? await center.requestAuthorization(options: [.alert, .sound])) ?? false
        guard granted else { return ["ok": false, "code": "permission_denied", "message": Words.notificationsOff] }
        let content = UNMutableNotificationContent()
        content.title = String((args["title"] as? String ?? "").prefix(200))
        content.body = String((args["body"] as? String ?? "").prefix(2000))
        let tag = String((args["tag"] as? String ?? "").prefix(100))
        content.userInfo = ["tag": tag]
        let request = UNNotificationRequest(identifier: tag.isEmpty ? UUID().uuidString : "tag-\(tag)", content: content, trigger: nil)
        do {
            try await center.add(request)
        } catch {
            return ["ok": false, "code": "io_error"]
        }
        return Self.ok
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let tag = response.notification.request.content.userInfo["tag"] as? String ?? ""
        await MainActor.run {
            self.open()
            self.signal("notification", tag)
        }
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        [.banner, .list, .sound]
    }

    // MARK: global shortcuts

    private func register(_ text: String) -> [String: Any] {
        guard let combo = KeyCombo(text), combo.globalAllowed else { return ["ok": false, "code": "invalid"] }
        installHotKeyHandler()
        let number = nextHotKey
        nextHotKey += 1
        var ref: EventHotKeyRef?
        let status = RegisterEventHotKey(combo.keyCode, combo.carbonModifiers, EventHotKeyID(signature: Self.hotKeySignature, id: number),
                                         GetApplicationEventTarget(), 0, &ref)
        guard status == noErr, let ref else {
            return ["ok": false, "code": "unavailable", "message": Words.shortcutTaken]
        }
        let id = "s\(number)"
        hotKeys[id] = ref
        hotKeyIDs[number] = id
        return ["ok": true, "value": ["id": id]]
    }

    private func installHotKeyHandler() {
        guard handler == nil else { return }
        var spec = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
        InstallEventHandler(GetApplicationEventTarget(), { _, event, userData in
            guard let event, let userData else { return noErr }
            var hotKey = EventHotKeyID()
            GetEventParameter(event, EventParamName(kEventParamDirectObject), EventParamType(typeEventHotKeyID), nil,
                              MemoryLayout<EventHotKeyID>.size, nil, &hotKey)
            let powers = Unmanaged<Powers>.fromOpaque(userData).takeUnretainedValue()
            let number = hotKey.id
            MainActor.assumeIsolated { powers.pressed(number) }
            return noErr
        }, 1, &spec, Unmanaged.passUnretained(self).toOpaque(), &handler)
    }

    private func pressed(_ number: UInt32) {
        guard let id = hotKeyIDs[number] else { return }
        lastUserGesture = Date()
        signal("shortcut", id)
    }

    /// Consumes a recent shortcut or menu bar click so a page handler calling
    /// app.focus() right after it brings the window forward once.
    func consumeUserGesture() -> Bool {
        guard Date().timeIntervalSince(lastUserGesture) < 2 else { return false }
        lastUserGesture = .distantPast
        return true
    }

    private func unregister(_ id: String) {
        guard let ref = hotKeys.removeValue(forKey: id) else { return }
        UnregisterEventHotKey(ref)
        hotKeyIDs = hotKeyIDs.filter { $0.value != id }
    }

    private func unregisterAll() {
        for ref in hotKeys.values { UnregisterEventHotKey(ref) }
        hotKeys = [:]
        hotKeyIDs = [:]
    }

    // MARK: the menu bar item

    /// Shows or updates the page's item. A field the page leaves out keeps
    /// its value, so a timer can update only the title every second.
    private func setStatusItem(_ args: [String: Any]) {
        if let title = args["title"] as? String { statusTitle = String(title.prefix(30)) }
        if let tooltip = args["tooltip"] as? String { statusTooltip = String(tooltip.prefix(120)) }
        if let entries = args["menu"] as? [[String: Any]] { statusEntries = Array(entries.prefix(24)) }
        let item = statusItem ?? NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        statusItem = item
        if let button = item.button {
            button.title = statusTitle
            button.image = statusTitle.isEmpty ? Self.statusIcon() : nil
            button.toolTip = statusTooltip
        }
        let menu = NSMenu()
        menu.autoenablesItems = false
        for entry in statusEntries {
            menu.addItem(menuItem(entry, action: #selector(statusPicked(_:))))
        }
        if menu.numberOfItems > 0 { menu.addItem(.separator()) }
        let openItem = menu.addItem(withTitle: Words.statusOpen(appName), action: #selector(openPicked(_:)), keyEquivalent: "")
        openItem.target = self
        let quitItem = menu.addItem(withTitle: Words.statusQuit(appName), action: #selector(quitPicked(_:)), keyEquivalent: "")
        quitItem.target = self
        item.menu = menu
        if let keep = args["keepRunning"] as? Bool { setKeepRunning(keep) }
    }

    private func removeStatusItem() {
        if let statusItem { NSStatusBar.system.removeStatusItem(statusItem) }
        statusItem = nil
        statusTitle = ""
        statusTooltip = nil
        statusEntries = []
        setKeepRunning(false)
    }

    private func setKeepRunning(_ on: Bool) {
        keepRunning = on
        if on, activity == nil {
            // Without this, App Nap would stop the page's timers once the
            // window is closed.
            activity = ProcessInfo.processInfo.beginActivity(options: [.userInitiatedAllowingIdleSystemSleep],
                                                             reason: "Keeps \(appName) running in the menu bar")
        } else if !on, let activity {
            ProcessInfo.processInfo.endActivity(activity)
            self.activity = nil
        }
    }

    private static func statusIcon() -> NSImage? {
        guard let icon = NSApp.applicationIconImage?.copy() as? NSImage else { return nil }
        icon.size = NSSize(width: 18, height: 18)
        return icon
    }

    /// Hides the window instead of closing it, for an app that keeps running in
    /// the menu bar: no Dock icon while hidden, and the page stays loaded.
    func hide(_ window: NSWindow) {
        hiddenInMenuBar = true
        window.orderOut(nil)
        NSApp.setActivationPolicy(.accessory)
    }

    // MARK: the page's own menus

    /// Replaces the page's menus, which sit between View and Window.
    private func setPageMenus(_ sections: [[String: Any]]) {
        guard let main = NSApp.mainMenu else { return }
        for item in pageMenus { main.removeItem(item) }
        pageMenus = []
        var at = NSApp.windowsMenu.flatMap { windows in main.items.firstIndex { $0.submenu === windows } } ?? main.numberOfItems
        for section in sections.prefix(4) {
            let label = String((section["label"] as? String ?? "").prefix(60)).trimmingCharacters(in: .whitespaces)
            let title = label.isEmpty ? Words.actionsMenu : label
            let menu = NSMenu(title: title)
            menu.autoenablesItems = false
            for entry in (section["items"] as? [[String: Any]] ?? []).prefix(24) {
                menu.addItem(menuItem(entry, action: #selector(pagePicked(_:))))
            }
            let top = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            top.submenu = menu
            main.insertItem(top, at: at)
            at += 1
            pageMenus.append(top)
        }
    }

    private func menuItem(_ entry: [String: Any], action: Selector) -> NSMenuItem {
        let item = NSMenuItem(title: String((entry["label"] as? String ?? "").prefix(60)), action: action, keyEquivalent: "")
        item.target = self
        item.representedObject = String((entry["id"] as? String ?? "").prefix(64))
        if let text = entry["accelerator"] as? String, let combo = KeyCombo(text), combo.menuAllowed {
            item.keyEquivalent = combo.keyEquivalent
            item.keyEquivalentModifierMask = combo.menuModifiers
        }
        item.isEnabled = entry["enabled"] as? Bool ?? true
        item.state = entry["checked"] as? Bool == true ? .on : .off
        return item
    }

    @objc private func statusPicked(_ sender: NSMenuItem) {
        lastUserGesture = Date()
        signal("menu-bar", sender.representedObject as? String ?? "")
    }
    @objc private func pagePicked(_ sender: NSMenuItem) { signal("menu", sender.representedObject as? String ?? "") }
    @objc private func openPicked(_ sender: Any?) { open() }
    @objc private func quitPicked(_ sender: Any?) { quit() }

    // MARK: ending

    /// A new page load starts with none of the old load's powers in effect. A
    /// window hidden in the menu bar comes back, so the app never runs unseen
    /// with no way to reach it.
    func dropAll() {
        lastUserGesture = .distantPast
        unregisterAll()
        removeStatusItem()
        window?.level = .normal
        setPageMenus([])
        if hiddenInMenuBar { open() }
    }

    /// The person revoked these powers in Settings: stop what each holds. A
    /// hidden menu bar app quits, as Stop in Running now does.
    func drop(_ powers: [String]) {
        if powers.contains("shortcuts") { unregisterAll() }
        if powers.contains("always-on-top") { window?.level = .normal }
        if powers.contains("menu-bar") {
            let hidden = hiddenInMenuBar
            removeStatusItem()
            if hidden { quit() }
        }
    }
}

import AppKit
import CoreGraphics
import SwiftUI
import PreviewCore

/// When a question's answers may be used. Answers that grant, install or change
/// something wait `RequestWindow.buttonDelay` after each `rearm()`, which runs
/// when a question appears or changes and whenever a Hyperclay Desktop window becomes
/// key again, so a page's alert that covered the question cannot pass a click
/// through to it. Refusals never wait.
@MainActor
final class RequestArming: ObservableObject {
    @Published private(set) var armed = false
    private var generation = 0
    let delay: TimeInterval

    init(delay: TimeInterval = RequestWindow.buttonDelay) {
        self.delay = delay
    }

    func allows(_ answer: String) -> Bool {
        armed || !RequestWindow.isGrantAnswer(answer)
    }

    @discardableResult
    func disarm() -> Int {
        generation += 1
        armed = false
        return generation
    }

    func rearm() async {
        let mine = disarm()
        try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
        if mine == generation && !Task.isCancelled { armed = true }
    }
}

/// Window level and placement rules for Hyperclay Desktop's Mac question panel.
///
/// Installed app windows may float at `.floating` (`always-on-top.set` needs no
/// permission), so the question panel sits at `.modalPanel`: strictly above
/// `.floating`, yet equal to `NSOpenPanel.runModal()` so file and folder pickers
/// opened from a question still appear in front of it. When an installed app's
/// window is on screen, the panel is centered horizontally on it with its top
/// edge sitting inside the asking window's 28 pt native title bar, where web
/// content cannot draw a fake question.
public enum RequestWindow {
    public static let appWindowMaxLevel: NSWindow.Level = .floating
    public static let level: NSWindow.Level = .modalPanel
    public static let bundlePrefix = "com.htmlclay.htmlfileapp."
    public static let titleBarHeight: CGFloat = 28
    public static let titleBarTopInset: CGFloat = 6
    /// Answers that grant, install or change something wait this long after a
    /// question appears or changes, so a page cannot time a click against it.
    public static let buttonDelay: TimeInterval = 0.7

    /// Whether `answer` grants or changes something; refusals never wait.
    public static func isGrantAnswer(_ answer: String) -> Bool {
        switch answer {
        case RequestAnswer.deny, RequestAnswer.denyDocument, RequestAnswer.never:
            return false
        default:
            return true
        }
    }

    @MainActor
    public static func configure(_ panel: NSPanel) {
        panel.title = Strings.Request.windowTitle
        panel.titlebarAppearsTransparent = true
        panel.titleVisibility = .hidden
        panel.level = level
        panel.collectionBehavior = [.moveToActiveSpace]
        panel.hidesOnDeactivate = false
        panel.isReleasedWhenClosed = false
    }

    public static func isAppID(_ text: String) -> Bool {
        guard text.utf8.count == 16 else { return false }
        return text.utf8.allSatisfy { ($0 >= 0x30 && $0 <= 0x39) || ($0 >= 0x61 && $0 <= 0x66) }
    }

    public static func askingAppID(for itemID: String, in snapshot: HostSnapshot) -> String? {
        guard let item = snapshot.waiting.first(where: { $0.id == itemID }),
              let request = snapshot.requests.first(where: { $0.id == item.subjectID })
        else { return nil }
        if isAppID(request.program) {
            return request.program
        }
        guard !request.document.isEmpty else { return nil }
        return snapshot.installedApps.first(where: { $0.path == request.document && isAppID($0.id) })?.id
    }

    public static func firstAskingWindowFrame(
        in windowInfoList: [[String: Any]],
        pids: Set<pid_t>,
        primaryScreenHeight: CGFloat
    ) -> NSRect? {
        guard !pids.isEmpty, primaryScreenHeight > 0 else { return nil }
        let maxLayer = appWindowMaxLevel.rawValue
        for entry in windowInfoList {
            guard let pidNumber = entry[kCGWindowOwnerPID as String] as? NSNumber,
                  pids.contains(pidNumber.int32Value)
            else { continue }
            let layer = (entry[kCGWindowLayer as String] as? NSNumber)?.intValue ?? -1
            guard layer >= NSWindow.Level.normal.rawValue && layer <= maxLayer else { continue }
            let alpha = (entry[kCGWindowAlpha as String] as? NSNumber)?.doubleValue ?? 1.0
            guard alpha > 0 else { continue }
            guard let rawBounds = entry[kCGWindowBounds as String] as? NSDictionary,
                  let cgRect = CGRect(dictionaryRepresentation: rawBounds),
                  cgRect.width >= 100, cgRect.height >= 100
            else { continue }
            let appKitY = primaryScreenHeight - cgRect.origin.y - cgRect.height
            return NSRect(x: cgRect.origin.x, y: appKitY, width: cgRect.width, height: cgRect.height)
        }
        return nil
    }

    @MainActor
    public static func liveAskingWindowFrame(appID: String) -> NSRect? {
        guard isAppID(appID) else { return nil }
        let apps = NSRunningApplication.runningApplications(withBundleIdentifier: bundlePrefix + appID)
        let pids = Set(apps.map(\.processIdentifier).filter { $0 > 0 })
        guard !pids.isEmpty,
              let primaryHeight = NSScreen.screens.first?.frame.height,
              let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]]
        else { return nil }
        return firstAskingWindowFrame(in: list, pids: pids, primaryScreenHeight: primaryHeight)
    }

    public static func visibleFrame(for askingFrame: NSRect?, screens: [NSRect], fallback: NSRect) -> NSRect {
        guard let askingFrame else { return fallback }
        var best = fallback
        var bestArea: CGFloat = 0
        for candidate in screens {
            let overlap = askingFrame.intersection(candidate)
            guard !overlap.isNull else { continue }
            let area = overlap.width * overlap.height
            if area > bestArea {
                bestArea = area
                best = candidate
            }
        }
        return best
    }

    public static func frame(panelSize: NSSize, askingFrame: NSRect?, visibleFrame: NSRect) -> NSRect {
        let rawX: CGFloat
        let rawY: CGFloat
        if let askingFrame {
            rawX = round(askingFrame.midX - panelSize.width / 2)
            rawY = round(askingFrame.maxY - titleBarTopInset - panelSize.height)
        } else {
            rawX = round(visibleFrame.midX - panelSize.width / 2)
            rawY = round(visibleFrame.midY - panelSize.height / 2)
        }
        let x = clamp(rawX, min: visibleFrame.minX, max: visibleFrame.maxX - panelSize.width)
        let y = clamp(rawY, min: visibleFrame.minY, max: visibleFrame.maxY - panelSize.height)
        return NSRect(origin: NSPoint(x: x, y: y), size: panelSize)
    }

    private static func clamp(_ value: CGFloat, min lo: CGFloat, max hi: CGFloat) -> CGFloat {
        Swift.min(Swift.max(value, lo), Swift.max(lo, hi))
    }
}

public struct RequestActions {
    public var answer: (WaitingItem, ProgramRequest, String, String, String) -> Void
    public var close: () -> Void
    public init(answer: @escaping (WaitingItem, ProgramRequest, String, String, String) -> Void = { _, _, _, _, _ in },
                close: @escaping () -> Void = {}) {
        self.answer = answer; self.close = close
    }
}

public struct RequestView: View {
    private let itemID: String
    private let actions: RequestActions
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln
    public init(itemID: String, actions: RequestActions = RequestActions()) {
        self.itemID = itemID
        self.actions = actions
    }
    public var body: some View {
        if let item = model.snapshot.waiting.first(where: { $0.id == itemID }),
           let request = model.snapshot.requests.first(where: { $0.id == item.subjectID }) {
            let p = RequestQueue.position(of: itemID, in: model.snapshot)
            RequestBody(request: request, item: item, position: p.position, total: p.total, actions: actions)
                .id(RequestIdentity(request))
        } else {
            VStack(spacing: 0) {
                RequestTitleBar(position: 1, total: 1)
                Text(Strings.Request.ended)
                    .font(.system(size: 13.5))
                    .foregroundStyle(kiln.ink2)
                    .padding(22)
            }
            .frame(width: 460)
            .task {
                try? await Task.sleep(nanoseconds: 1_500_000_000)
                actions.close()
            }
        }
    }
}

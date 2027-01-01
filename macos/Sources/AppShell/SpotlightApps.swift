import AppKit
import CoreSpotlight
import PreviewCore
import UniformTypeIdentifiers

/// Where Spotlight entries go. The real app uses Core Spotlight; tests use a fake.
@MainActor
public protocol SpotlightIndex: AnyObject {
    func index(_ items: [CSSearchableItem])
    func delete(ids: [String])
    func deleteAll(domain: String)
}

@MainActor
public final class CoreSpotlightIndex: SpotlightIndex {
    public init() {}
    private var index: CSSearchableIndex { CSSearchableIndex.default() }
    public func index(_ items: [CSSearchableItem]) { index.indexSearchableItems(items) { _ in } }
    public func delete(ids: [String]) { index.deleteSearchableItems(withIdentifiers: ids) { _ in } }
    public func deleteAll(domain: String) { index.deleteSearchableItems(withDomainIdentifiers: [domain]) { _ in } }
}

/// Hands Spotlight one entry per installed HTML file app and keeps them in step
/// with the host's list: a new or renamed app is indexed again, an uninstalled
/// one is removed. Picking an entry opens the app through Hyperclay Desktop, waiting for
/// the host's list when the pick is what started Hyperclay Desktop.
@MainActor
public final class SpotlightApps {
    public static let domain = "installed-apps"
    private let spotlight: SpotlightIndex
    private let open: (String) -> Void
    private var shown: [String: String]?
    private var pendingOpen: String?

    public init(index: SpotlightIndex? = nil, open: @escaping (String) -> Void) {
        self.spotlight = index ?? CoreSpotlightIndex()
        self.open = open
    }

    public func update(_ apps: [InstalledApp]) {
        var next: [String: String] = [:]
        var changed: [InstalledApp] = []
        for app in apps {
            let signature = app.name + "\u{0}" + app.launcher
            next[app.id] = signature
            if shown?[app.id] != signature { changed.append(app) }
        }
        if shown == nil {
            spotlight.deleteAll(domain: Self.domain)
        } else if let gone = shown?.keys.filter({ next[$0] == nil }), !gone.isEmpty {
            spotlight.delete(ids: gone.sorted())
        }
        if !changed.isEmpty { spotlight.index(changed.map(Self.item)) }
        shown = next
        if let id = pendingOpen, next[id] != nil {
            pendingOpen = nil
            open(id)
        }
    }

    /// Handles a Spotlight pick. Returns false for any other activity.
    public func continueActivity(_ activity: NSUserActivity) -> Bool {
        guard activity.activityType == CSSearchableItemActionType,
              let id = activity.userInfo?[CSSearchableItemActivityIdentifier] as? String else { return false }
        if shown?[id] != nil {
            open(id)
        } else {
            pendingOpen = id
        }
        return true
    }

    static func item(_ app: InstalledApp) -> CSSearchableItem {
        let attrs = CSSearchableItemAttributeSet(contentType: .application)
        attrs.title = app.name
        attrs.displayName = app.name
        attrs.contentDescription = Strings.Apps.spotlightDescription
        attrs.keywords = app.name.split(separator: " ").map(String.init)
        if !app.launcher.isEmpty {
            let icon = NSWorkspace.shared.icon(forFile: app.launcher)
            icon.size = NSSize(width: 256, height: 256)
            if let tiff = icon.tiffRepresentation, let rep = NSBitmapImageRep(data: tiff) {
                attrs.thumbnailData = rep.representation(using: .png, properties: [:])
            }
        }
        let item = CSSearchableItem(uniqueIdentifier: app.id, domainIdentifier: domain, attributeSet: attrs)
        item.expirationDate = .distantFuture
        return item
    }
}

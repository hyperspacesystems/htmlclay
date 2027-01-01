import Foundation

/// The app's icons in the Dock. The Dock knows an app by its folder, and an update puts another folder in its
/// place. Then only the path is left, which the Dock does not follow through a link, so a kept icon goes dead
/// when the app takes its new name.
public enum DockIcon {
    /// The lists in the Dock's preferences: the icons a person keeps, and the apps used lately.
    public static let lists = ["persistent-apps", "recent-apps"]
    public typealias Tile = [String: Any]

    /// The list with each icon at one of the `old` paths opening `app`, or nil when it has none.
    public static func moved(_ list: [Tile], from old: [String], to app: String) -> [Tile]? {
        let places = list.map(path)
        guard places.contains(where: { $0.map(old.contains) ?? false }) else { return nil }
        var isThere = places.contains(app)
        return zip(list, places).compactMap { tile, place in
            guard let place, old.contains(place) else { return tile }
            defer { isThere = true }
            return isThere ? nil : opening(app, tile)
        }
    }

    private static func path(_ tile: Tile) -> String? {
        guard let file = (tile["tile-data"] as? Tile)?["file-data"] as? Tile, let text = file["_CFURLString"] as? String else { return nil }
        let url = text.hasPrefix("file:") ? URL(string: text) : URL(fileURLWithPath: text)
        return url?.path
    }

    private static func opening(_ app: String, _ tile: Tile) -> Tile {
        let url = URL(fileURLWithPath: app, isDirectory: true)
        var data = tile["tile-data"] as? Tile ?? [:]
        // What the Dock remembers of the folder that is gone. It fills these in again.
        for key in ["book", "file-mod-date", "parent-mod-date"] { data[key] = nil }
        data["file-data"] = ["_CFURLString": url.absoluteString, "_CFURLStringType": 15] as Tile
        data["file-label"] = url.deletingPathExtension().lastPathComponent
        var tile = tile
        tile["tile-data"] = data
        return tile
    }
}

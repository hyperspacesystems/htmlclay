import Foundation

/// New App's Choose a location, the dashboard's rule: the person's choice, else the workspace folder Hyperclay Desktop made, else the first served folder.
public enum NewAppControls {
    public struct Place: Equatable, Sendable {
        public let id: String
        public let name: String
        public let served: Bool
        public let local: Bool
        public init(id: String, name: String, served: Bool, local: Bool) {
            self.id = id; self.name = name; self.served = served; self.local = local
        }
    }

    public static func folderID(_ places: [Place], chosen: String?) -> String? {
        let served = places.filter(\.served)
        if let chosen, served.contains(where: { $0.id == chosen }) { return chosen }
        return (served.first(where: { $0.name == "workspace" && $0.local }) ?? served.first)?.id
    }

    public static func places(_ folders: [Folder]) -> [Place] {
        folders.map { Place(id: $0.id, name: $0.name, served: $0.served, local: $0.origin == .local) }
    }
}

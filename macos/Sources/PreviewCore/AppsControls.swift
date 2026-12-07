import Foundation
import UniformTypeIdentifiers

public enum AppsControls {
    public static let htmlTypes: [UTType] = [.html] + [UTType(filenameExtension: "htmlclay")].compactMap { $0 }

    public static func originLabel(_ origin: String?) -> String? {
        switch origin {
        case "mine": return Strings.Apps.originMine
        case "ecosystem": return Strings.Apps.originEcosystem
        case "team": return Strings.Apps.originTeam
        case "unknown": return Strings.Apps.originUnknown
        default: return nil
        }
    }

    public static func subtitle(_ app: InstalledApp) -> String {
        let path = (app.path as NSString).abbreviatingWithTildeInPath
        guard let origin = originLabel(app.origin) else { return path }
        return "\(origin) · \(path)"
    }

    /// The install question's lines under its lead: where the file came from,
    /// what the app may ask for, and that installing grants nothing yet.
    public static func installLines(_ request: ProgramRequest) -> [String] {
        var lines: [String] = []
        if let origin = originLabel(request.origin) { lines.append(origin) }
        let asks = (request.mayAskFor ?? []).compactMap(Strings.Apps.mayAskLine)
        lines.append(contentsOf: asks)
        if !asks.isEmpty { lines.append(Strings.Apps.mayAskNote) }
        return lines
    }
}

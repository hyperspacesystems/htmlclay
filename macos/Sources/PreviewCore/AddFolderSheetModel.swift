import Foundation
import Observation

/// The Add Folder sheet, shown only when the host's check names a service that
/// shares the folder. Its switch starts off; Add serves the folder and turns the
/// switch on only when the person turned it on. A refusal keeps the sheet open.
@MainActor
@Observable
public final class AddFolderSheetModel {
    public let path: String
    public let service: String
    public var shared = false
    public private(set) var problem: String?
    public private(set) var adding = false
    public var name: String { (path as NSString).lastPathComponent }
    public var serviceName: String { RequestControls.cleanText(service) }
    public var ready: Bool { !adding }

    private let model: AppModel

    public init(path: String, service: String, model: AppModel) {
        self.path = path
        self.service = service
        self.model = model
    }

    /// True when the host served the folder (the sheet closes).
    public func add() async -> Bool {
        adding = true
        defer { adding = false }
        switch await model.submit(.serveFolder(path: path, name: "", shared: shared)) {
        case .done:
            return true
        case let .refused(refusal):
            if refusal.code == "duplicate" || refusal.code == "queued" { return false }
            problem = refusal.text
            return false
        }
    }
}

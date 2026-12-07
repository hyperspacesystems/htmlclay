import SwiftUI
import PreviewCore

struct SettingsSheetView: View {
    @Environment(AppModel.self) private var model
    let sheet: PreviewSheet
    let actions: SettingsActions

    var body: some View {
        Group {
            switch sheet {
            case let .trustFolder(name, path): TrustSheet(name: name, path: path, model: model)
            case .connect: ConnectSheet(model: model)
            case let .accountFolder(username): AccountFolderSheet(username: username, model: model)
            case let .teamSetup(folderID): TeamSetupSheet(folderID: folderID, model: model)
            case .customCommand: CustomCommandSheet(model: model)
            case .changePort: ChangePortSheet(model: model)
            case let .relinkFolder(folderID, path): FolderRelinkSheet(folderID: folderID, path: path, model: model)
            case let .merge(childID): MergeSheet(childID: childID, model: model)
            case .moveFromLocal: MoveSheet()
            case .movedFromLocal: MovedSheet(actions: actions)
            case let .addFolder(path, service): AddFolderSheet(path: path, service: service, model: model)
            }
        }
        .onExitCommand { model.sheet = nil }
    }
}

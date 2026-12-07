import SwiftUI
import PreviewCore

/// The shared switch row on a folder and on an app's detail: named after the
/// service, sending the move at once with no confirmation (the dashboard's row).
struct SharedSwitchRow: View {
    let shared: FolderShared
    let toggle: FolderToggle
    let subtitle: String
    let send: (Bool) -> Void

    var body: some View {
        let title = Strings.FolderPage.sharedTitle(RequestControls.cleanText(shared.service))
        KilnRow(title: title, subtitle: subtitle) {
            Toggle(isOn: Binding(get: { toggle.value }, set: { send($0) })) {
                Text(title)
            }
            .toggleStyle(KilnSwitchStyle())
            .disabled(!toggle.enabled)
        }
    }
}

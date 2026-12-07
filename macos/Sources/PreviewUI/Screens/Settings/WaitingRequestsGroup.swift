import SwiftUI
import PreviewCore

/// The questions waiting under one Settings pane, each with its Answer button.
struct WaitingRequestsGroup: View {
    let pane: SettingsPane
    let actions: SettingsActions
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln

    var body: some View {
        let items = SettingsControls.waitingRequests(model.snapshot, pane: pane)
        if !items.isEmpty {
            KilnGroupTitle(Strings.Programs.waitingForYou)
            KilnCard(kind: .warn) {
                ForEach(Array(items.enumerated()), id: \.element.id) { index, item in
                    if index > 0 { KilnRowDivider() }
                    KilnRow(title: RequestControls.cleanText(item.title), leading: {
                        Image(systemName: "questionmark.circle")
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(kiln.warnFg)
                    }, trailing: {
                        Button(Strings.Programs.answer) { actions.answer(item) }
                            .buttonStyle(KilnButtonStyle(.primary))
                    })
                }
            }
            .padding(.bottom, 12)
        }
    }
}

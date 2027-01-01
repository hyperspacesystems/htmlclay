import SwiftUI
import PreviewCore

/// A one-time notice about something Hyperclay Desktop retires, with Got it.
struct RetiredNotice: View {
    let text: String
    let dismiss: () -> Void
    @Environment(\.kiln) private var kiln

    init(_ text: String, dismiss: @escaping () -> Void) {
        self.text = text
        self.dismiss = dismiss
    }

    var body: some View {
        KilnCard {
            VStack(alignment: .leading, spacing: 10) {
                Text(text)
                    .font(.system(size: 13))
                    .foregroundStyle(kiln.ink)
                    .fixedSize(horizontal: false, vertical: true)
                HStack {
                    Spacer()
                    Button(Strings.Apps.retiredDismiss, action: dismiss)
                        .buttonStyle(KilnButtonStyle(.primary))
                }
            }
            .padding(12)
        }
    }
}

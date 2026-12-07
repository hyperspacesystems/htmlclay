import SwiftUI
import PreviewCore

/// The HTML files the person answered Don't allow on, each offered Ask again.
struct BlockedFilesGroup: View {
    @Environment(AppModel.self) private var model
    @Environment(\.kiln) private var kiln

    var body: some View {
        let docs = model.snapshot.deniedDocuments
        if !docs.isEmpty {
            KilnGroupTitle(Strings.Programs.blockedDocuments)
            KilnCard {
                ForEach(Array(docs.enumerated()), id: \.element) { index, document in
                    if index > 0 {
                        KilnRowDivider()
                    }
                    KilnRow(title: ProgramControls.documentLabel(document), subtitle: document, leading: {
                        Image(systemName: Symbols.doc)
                            .font(.system(size: 14))
                            .foregroundStyle(kiln.muted)
                    }, trailing: {
                        if model.isSample || model.can(HostActionType.programAskAgain) {
                            Button(Strings.Programs.askAgain) {
                                Task { _ = await ProgramFlow.askDocumentAgain(document, model: model) }
                            }
                            .buttonStyle(KilnButtonStyle(.plain))
                        }
                    })
                }
            }
        }
    }
}

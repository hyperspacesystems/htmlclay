import WebKit

/// window.print() from the page. WebKit on the Mac ignores it in an app's own
/// window, so a page script hands it to the launcher, which prints the way
/// File > Print does.
@MainActor
final class PrintRequest: NSObject, WKScriptMessageHandler {
    static let name = "clayPrint"
    static let script = #"(() => { const post = window.webkit.messageHandlers.clayPrint; Object.defineProperty(window, "print", { value: function print() { post.postMessage(null); }, writable: true, configurable: true }); })();"#

    private let onPrint: () -> Void

    init(_ onPrint: @escaping () -> Void) {
        self.onPrint = onPrint
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.frameInfo.isMainFrame else { return }
        onPrint()
    }
}

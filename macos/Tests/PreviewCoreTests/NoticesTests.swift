import XCTest
@testable import PreviewCore

@MainActor
private final class PagedHost: HostClient {
    func load() async throws -> HostSnapshot { HostSnapshot() }
    func perform(_ action: HostAction) async -> HostOutcome { .done(HostSnapshot()) }
    func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> { .failure(HostRefusal(code: "unsupported", text: "")) }
    func subscribe(_ onChange: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription { HostSubscription {} }
    func folderHistory(_ folderID: String, before: String?) async -> HistoryPage? {
        HistoryPage(entries: [HistoryEntry(id: folderID, kind: .settled, title: "", detail: "", time: "")], next: nil)
    }
}

/// 08-sync.md 8.45: the C6 notice frame, what each card says and where its button goes.
@MainActor
final class NoticesTests: XCTestCase {
    private func line(_ json: String) -> Data { Data(json.utf8) }

    func testTheStreamPassesKnownNoticesAndLeavesTheRest() throws {
        var state = HostStreamState()
        XCTAssertEqual(try state.receive(line: line(#"{"type":"notice","id":"keyStopped:2026-11-15T10:00:00Z","kind":"keyStopped","folderID":null,"name":"","detail":""}"#)),
                       [.notice(HostNotice(id: "keyStopped:2026-11-15T10:00:00Z", kind: .keyStopped))])
        XCTAssertEqual(try state.receive(line: line(#"{"type":"notice","id":"addedToTeam:7","kind":"addedToTeam","folderID":"0dd3adfe2b553e75","name":"Marketing","detail":""}"#)),
                       [.notice(HostNotice(id: "addedToTeam:7", kind: .addedToTeam, folderID: "0dd3adfe2b553e75", name: "Marketing"))])
        // Exactly as appscripts.go sends it when Pin These Scripts or Copy Into File could not save.
        XCTAssertEqual(try state.receive(line: line(#"{"type":"notice","id":"scripts-not-fixed-a1","kind":"scriptsNotFixed","folderID":null,"name":"Journal","detail":""}"#)),
                       [.notice(HostNotice(id: "scripts-not-fixed-a1", kind: .scriptsNotFixed, name: "Journal"))])
        XCTAssertEqual(try state.receive(line: line(#"{"type":"notice","id":"app-stop:a1:/usr/local/bin/deploy","kind":"appFirstCommandAfterEdit","folderID":null,"name":"Journal","detail":"/usr/local/bin/deploy"}"#)),
                       [.notice(HostNotice(id: "app-stop:a1:/usr/local/bin/deploy", kind: .appFirstCommandAfterEdit, name: "Journal", detail: "/usr/local/bin/deploy"))])
        XCTAssertEqual(try state.receive(line: line(#"{"type":"notice","id":"n","kind":"later"}"#)), [])
        XCTAssertEqual(try state.receive(line: line(#"{"type":"notice","kind":"conflict"}"#)), [])
        XCTAssertEqual(state.rev, -1, "a notice is not a snapshot")
    }

    /// Update on a browser page reaches the app as the host's restartToUpdate frame, exactly as Go encodes it.
    func testUpdateOnAPageAsksTheAppToRestartIntoItsUpdate() throws {
        var state = HostStreamState()
        XCTAssertEqual(try state.receive(line: line(#"{"type":"restartToUpdate","id":"","kind":"","folderID":null,"name":"","detail":""}"#)),
                       [.restartToUpdate])
    }

    func testAConflictCardOpensNeedsYouInTheBrowser() {
        XCTAssertEqual(HostNotice(id: "c", kind: .conflict).opens, .dashboard(route: "/needs-you"))
        XCTAssertEqual(HostNotice(id: "k", kind: .keyStopped).opens, .settings(.sync))
        XCTAssertEqual(HostNotice(id: "t", kind: .addedToTeam).opens, .settings(.folders))
        XCTAssertEqual(HostNotice(id: "s", kind: .scriptsNotFixed).opens, .settings(.apps))
        XCTAssertEqual(HostNotice(id: "n", kind: .newAppFailed, name: "A timer that rings").opens, .settings(.aiEditing))
        XCTAssertEqual(HostNotice(id: "e", kind: .appFirstCommandAfterEdit, name: "Journal", detail: "git").opens, .settings(.apps))
    }

    func testEachCardNamesWhatItIsAbout() {
        let conflict = HostNotice(id: "c", kind: .conflict, folderID: "f", name: "apps/index.html")
        XCTAssertTrue(Strings.Notify.title(conflict, folder: "Design Team").hasPrefix("Design Team: apps/index.html"))
        XCTAssertTrue(Strings.Notify.title(conflict, folder: nil).hasPrefix("apps/index.html"))
        XCTAssertTrue(Strings.Notify.title(HostNotice(id: "t", kind: .addedToTeam, name: "Marketing"), folder: nil).contains("Marketing"))
        XCTAssertTrue(Strings.Notify.title(HostNotice(id: "s", kind: .scriptsNotFixed, name: "Journal"), folder: nil).contains("Journal"))
        XCTAssertTrue(Strings.Notify.title(HostNotice(id: "n", kind: .newAppFailed, name: "A timer that rings"), folder: nil).contains("A timer that rings"))
        let stopTitle = Strings.Notify.title(HostNotice(id: "e", kind: .appFirstCommandAfterEdit, name: "Journal\u{202E}", detail: "rsync"), folder: nil)
        XCTAssertTrue(stopTitle.contains("Journal") && stopTitle.contains("rsync"), stopTitle)
        XCTAssertFalse(stopTitle.contains("\u{202E}"))
        for kind in [HostNotice.Kind.conflict, .keyStopped, .addedToTeam, .scriptsNotFixed, .newAppFailed, .appFirstCommandAfterEdit] {
            let notice = HostNotice(id: "n", kind: kind)
            XCTAssertFalse(Strings.Notify.body(notice).isEmpty)
            XCTAssertFalse(Strings.Notify.open(notice).isEmpty)
        }
    }

    func testTheRelayForwardsFolderHistory() async {
        let relay = RelayHostClient()
        let before = await relay.folderHistory("0dd3adfe2b553e75", before: nil)
        XCTAssertNil(before, "no host attached yet")
        await relay.attach(PagedHost()) { _ in }
        let page = await relay.folderHistory("0dd3adfe2b553e75", before: nil)
        XCTAssertEqual(page?.entries.map(\.id), ["0dd3adfe2b553e75"])
    }
}

import XCTest
@testable import PreviewCore

/// A host that answers sync.connect with a refusal or a connection, and records what it got.
@MainActor
private final class ConnectHost: HostClient {
    var answer: HostOutcome = .refused(HostRefusal(code: "sync-key-refused", text: "Hyperclay didn't accept that sync key."))
    private(set) var performed: [HostAction] = []

    func load() async throws -> HostSnapshot { HostSnapshot() }
    func perform(_ action: HostAction) async -> HostOutcome {
        performed.append(action)
        return answer
    }
    func check(_ action: HostAction) async -> Result<HostCheckAnswer, HostRefusal> { .failure(HostRefusal(code: "unsupported", text: "")) }
    func subscribe(_ onChange: @escaping @MainActor (HostSnapshot) -> Void) -> HostSubscription { HostSubscription {} }
}

@MainActor
final class ConnectSheetTests: XCTestCase {
    private let key = "hcsk_" + String(repeating: "ab", count: 32)

    private func sheet() -> (ConnectHost, AppModel, ConnectSheetModel) {
        let host = ConnectHost()
        let model = AppModel(host: host, initial: HostSnapshot())
        let form = ConnectSheetModel(model: model)
        form.username = "maya"
        return (host, model, form)
    }

    func testConnectSendsSyncConnectWithTheKeyAndUsername() async {
        let (host, _, form) = sheet()
        form.key = key
        _ = await form.connect()
        XCTAssertEqual(host.performed, [.connect(username: "maya", key: key, server: "hyperclay.com")])
        XCTAssertEqual(HostActionWire.wire(HostAction.connect(username: "maya", key: key))?.type, "sync.connect")
    }

    func testConnectSendsTheServerAsTyped() async {
        let (host, _, form) = sheet()
        form.server = "acme.com/_/team"
        form.key = key
        _ = await form.connect()
        XCTAssertEqual(host.performed, [.connect(username: "maya", key: key, server: "acme.com/_/team")])
        XCTAssertEqual(HostActionWire.wire(host.performed[0])?.args["server"], .string("acme.com/_/team"))
        XCTAssertNil(HostActionWire.wire(HostAction.connect(username: "maya", key: key))?.args["server"], "no server means hyperclay.com")
    }

    func testAWrongAddressKeepsTheKey() async {
        let (host, _, form) = sheet()
        form.server = "acme.com"
        for code in ["sync-server-address", "sync-server-unknown"] {
            form.key = key
            host.answer = .refused(HostRefusal(code: code, text: "wrong address"))
            _ = await form.connect()
            XCTAssertEqual(form.key, key, "only the address was wrong")
            XCTAssertEqual(form.refusal, "wrong address")
        }
        form.server = "acme.org"
        XCTAssertNil(form.refusal, "typing another address clears the refusal")
    }

    func testTheServerFieldStartsWithTheConnectedServer() {
        var snapshot = HostSnapshot()
        XCTAssertEqual(ConnectSheetModel(model: AppModel(host: ConnectHost(), initial: snapshot)).server, "hyperclay.com")
        snapshot.sync = SyncState(connected: true, username: "owner", server: "acme.com", serverURL: "https://acme.com")
        XCTAssertEqual(ConnectSheetModel(model: AppModel(host: ConnectHost(), initial: snapshot)).server, "acme.com")
        snapshot.sync.serverURL = "http://localhost:8845"
        XCTAssertEqual(ConnectSheetModel(model: AppModel(host: ConnectHost(), initial: snapshot)).server, "http://localhost:8845")
    }

    func testGetASyncKeyOpensThePageOnTheTypedServer() {
        let (_, _, form) = sheet()
        for (typed, page, name) in [
            ("hyperclay.com", Strings.Connect.keyPageURL, ""),
            ("https://www.hyperclay.com/dashboard", Strings.Connect.keyPageURL, ""),
            ("acme.com", "https://acme.com/sync-keys", "acme.com"),
            (" https://ACME.com/_/team/x?a=1#b ", "https://acme.com/sync-keys", "acme.com"),
            ("http://localhost:8845", "http://localhost:8845/sync-keys", "localhost:8845"),
        ] {
            form.server = typed
            XCTAssertEqual(form.keyPageURL?.absoluteString, page, typed)
            XCTAssertEqual(form.serverName, name, typed)
        }
        for typed in ["", "javascript:alert(1)://x", "https://user@acme.com"] {
            form.server = typed
            XCTAssertNil(form.keyPageURL, typed)
        }
    }

    func testASentenceNamesTheConnectedServer() {
        let own = SyncState(connected: true, server: "acme.com", serverURL: "https://acme.com")
        XCTAssertEqual(own.text("Hyperclay Desktop couldn't reach Hyperclay."), "Hyperclay Desktop couldn't reach acme.com.")
        XCTAssertEqual(own.text(Strings.Sync.disconnectTitle), "Disconnect from acme.com?")
        XCTAssertEqual(own.siteURL, "https://acme.com/dashboard")
        XCTAssertTrue(Strings.Sync.connected(keySuffix: "1111", server: own.server).contains("acme.com"))
        XCTAssertEqual(SyncState(connected: true).text(Strings.Sync.disconnectTitle), Strings.Sync.disconnectTitle)
        XCTAssertEqual(SyncState(connected: true).siteURL, Strings.Connect.keyPageURL)
    }

    func testARefusalShowsItsLineAndTheKeyIsCleared() async {
        let (_, _, form) = sheet()
        form.key = key
        let connected = await form.connect()
        XCTAssertFalse(connected)
        XCTAssertEqual(form.refusal, "Hyperclay didn't accept that sync key.")
        XCTAssertEqual(form.key, "", "the key is cleared")
        XCTAssertFalse(form.ready)
        form.key = key
        XCTAssertNil(form.refusal, "typing again clears the refusal")
    }

    func testAConnectionAnswersTrueAndKeepsNoKey() async {
        let (host, _, form) = sheet()
        host.answer = .done(HostSnapshot())
        form.key = key
        let connected = await form.connect()
        XCTAssertTrue(connected)
        XCTAssertEqual(form.key, "")
        XCTAssertNil(form.refusal)
    }

    func testSetUpOpensTheSheetThatTakesAFolderWithFilesForThePersonsOwnFolder() {
        let own = Folder(id: "f1", name: "maya", path: "", origin: .account(username: "maya"), onThisMac: false)
        let team = Folder(id: "f2", name: "Studio", path: "", origin: .team(name: "studio"), onThisMac: false)
        XCTAssertEqual(ConnectSheetModel.setUpSheet(for: own), .accountFolder(username: "maya"))
        XCTAssertEqual(ConnectSheetModel.setUpSheet(for: team), .teamSetup(folderID: "f2"))
    }

    func testAfterAConnectTheAccountFolderSheetUsesTheHostsUsername() {
        var snapshot = HostSnapshot()
        snapshot.sync.connected = true
        snapshot.sync.username = "maya"
        snapshot.folders = [Folder(id: "f1", name: "maya", path: "", origin: .account(username: "maya"), onThisMac: false)]
        let apart = HostSnapshot()
        var before = snapshot
        XCTAssertEqual(ConnectSheetModel.nextSheet(after: snapshot, before: apart), .accountFolder(username: "maya"))
        XCTAssertNil(ConnectSheetModel.nextSheet(after: snapshot, before: before), "replacing a key opens nothing")
        before.sync.serverURL = "https://acme.com"
        XCTAssertEqual(ConnectSheetModel.nextSheet(after: snapshot, before: before), .accountFolder(username: "maya"), "another server is a new connection")
        snapshot.folders[0].onThisMac = true
        XCTAssertNil(ConnectSheetModel.nextSheet(after: snapshot, before: apart), "a folder already on this Mac opens nothing")
    }

    func testAWrongUsernameKeepsTheKeyAndAnyOtherRefusalClearsIt() async {
        let (host, _, form) = sheet()
        form.username = "mia"
        form.key = key
        host.answer = .refused(HostRefusal(code: "sync-wrong-account", text: "other account"))
        _ = await form.connect()
        XCTAssertEqual(form.key, key, "only the username was wrong")
        XCTAssertEqual(form.refusal, "other account", "the message says why")
        host.answer = .refused(HostRefusal(code: "sync-key-refused", text: "refused"))
        _ = await form.connect()
        XCTAssertEqual(form.key, "", "a refused key is not kept")
    }

    func testClosingClearsTheKey() {
        let (_, _, form) = sheet()
        form.key = key
        form.close()
        XCTAssertEqual(form.key, "")
    }

    func testTheKeyIsNeverPartOfTheModelsInFlightKey() {
        XCTAssertEqual(AppModel.slot(of: .connect(username: "maya", key: key)), "sync.connect")
    }

    func testTheKeyAndSignUpLinksGoToHyperclay() {
        XCTAssertEqual(URL(string: Strings.Connect.keyPageURL)?.host, "hyperclay.com")
        XCTAssertEqual(Strings.Connect.signUpURL, "https://hyperclay.com")
        XCTAssertEqual(Strings.Connect.introLead + Strings.Connect.signUpLink,
                       "Hyperclay is a platform that lets you sync your local HTML files to the web, so you can open and collaborate on them from anywhere. Sign up ↗")
    }
}

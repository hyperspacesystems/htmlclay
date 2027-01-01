import Foundation
import HTMLFileAppLoaderCore
import XCTest

/// The loader in every installed Mac app. A bug here is frozen into each
/// bundle, so every refusal the loader makes has a case that fails without it.
final class LoaderCoreTests: XCTestCase {
    private var folder: URL!

    override func setUpWithError() throws {
        folder = FileManager.default.temporaryDirectory.appendingPathComponent("loader-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws {
        try? FileManager.default.removeItem(at: folder)
    }

    /// A team ID is written into a signature requirement, so only the shape
    /// Apple issues may pass. Bug that fails it: no check, which lets a quote
    /// in app.json turn the requirement into "or identifier ...".
    func testTeamIDMustBeTenCapitalsOrDigits() {
        XCTAssertEqual(HFATeamIDValid("JC7YGGXYKH"), 1)
        for bad in ["", "JC7YGGXYK", "jc7yggxykh", "JC7YGGXYKHX", #"X" or identifier "evil"#, "JC7YGG XYK"] {
            XCTAssertEqual(HFATeamIDValid(bad), 0, bad)
        }
    }

    /// The loader tries Hyperclay Desktop in /Applications first, then the one in the
    /// home Applications folder, then the rest, and never one in a Trash.
    /// Bugs that fail it: taking the first path Launch Services lists,
    /// missing the Trash of another disk (.Trashes), or taking a folder that
    /// only starts like the home folder.
    func testHostsAreTriedApplicationsFirstAndNeverFromTheTrash() {
        func order(_ paths: [String]) -> [Int] {
            let c = paths.map { strdup($0) }
            defer { c.forEach { free($0) } }
            var out = [Int](repeating: -1, count: max(paths.count, 1))
            let n = c.map { UnsafePointer($0) }.withUnsafeBufferPointer { p in
                out.withUnsafeMutableBufferPointer { HFAOrderHosts(p.baseAddress, p.count, "/Users/a", $0.baseAddress) }
            }
            return Array(out.prefix(n))
        }
        XCTAssertEqual(order(["/Users/a/.Trash/Hyperclay Desktop.app", "/Users/a/Downloads/Hyperclay Desktop.app", "/Applications/Hyperclay Desktop.app", "/Users/a/Applications/Hyperclay Desktop.app"]), [2, 3, 1])
        XCTAssertEqual(order(["/Users/ab/Applications/Hyperclay Desktop.app", "/Users/a/Applications/Hyperclay Desktop.app"]), [1, 0])
        XCTAssertEqual(order(["/Users/a/.Trash/Hyperclay Desktop.app", "/Volumes/Disk/.Trashes/501/Hyperclay Desktop.app"]), [])
        XCTAssertEqual(order([]), [])
    }

    /// app.json must name both the host and a well-formed team. Bugs that
    /// fail it: reading a missing or non-string field as empty and going on,
    /// or taking a team Apple never issues.
    func testAppJSONNeedsTheHostAndATeam() throws {
        func read(_ text: String?) -> (Int32, String, String) {
            let url = folder.appendingPathComponent("app-\(UUID().uuidString).json")
            if let text { try? text.write(to: url, atomically: true, encoding: .utf8) }
            var host = [CChar](repeating: 0, count: 256), team = [CChar](repeating: 0, count: 16)
            let status = HFAReadAppJSON(url.path, &host, host.count, &team, team.count)
            return (status, String(cString: host), String(cString: team))
        }
        let good = read(#"{"entry":1,"appId":"0123456789abcdef","hostBundleId":"com.htmlclay.HTMLClay","teamId":"JC7YGGXYKH"}"#)
        XCTAssertEqual(good.0, Int32(HFAReady))
        XCTAssertEqual(good.1, "com.htmlclay.HTMLClay")
        XCTAssertEqual(good.2, "JC7YGGXYKH")
        for bad in [nil, "not json", "[]", #"{"hostBundleId":"com.htmlclay.HTMLClay"}"#,
                    #"{"hostBundleId":"com.htmlclay.HTMLClay","teamId":""}"#,
                    #"{"hostBundleId":"com.htmlclay.HTMLClay","teamId":"jc7yggxykh"}"#,
                    #"{"hostBundleId":7,"teamId":"JC7YGGXYKH"}"#,
                    #"{"hostBundleId":"","teamId":"JC7YGGXYKH"}"#] {
            XCTAssertEqual(read(bad).0, Int32(HFAAppJSONUnreadable), bad ?? "missing file")
        }
    }

    /// The loader checks its own bundle before it trusts app.json, so an
    /// app.json edited after Hyperclay Desktop signed the bundle is refused. A custom
    /// Finder icon is not an edit. Bug that fails it: no bundle check.
    func testBundleEditedAfterSigningIsRefused() throws {
        let bundle = try signedBundle()
        XCTAssertEqual(HFACheckBundle(bundle.path), Int32(HFAReady))
        FileManager.default.createFile(atPath: bundle.appendingPathComponent("Icon\r").path, contents: Data())
        XCTAssertEqual(HFACheckBundle(bundle.path), Int32(HFAReady), "a custom icon refused the app")
        try #"{"entry":1,"hostBundleId":"com.example.other","teamId":"ABCDE12345"}"#
            .write(to: bundle.appendingPathComponent("Contents/Resources/app.json"), atomically: true, encoding: .utf8)
        XCTAssertEqual(HFACheckBundle(bundle.path), Int32(HFABundleRefused))
    }

    /// Only our team's library with our identifier loads. Bugs that fail it:
    /// a requirement without the anchor and team (an ad hoc library loads),
    /// or without the identifier (any code Apple signed loads).
    func testLibraryCheckRefusesEveryOtherSigner() throws {
        let adhoc = try copySigned(identity: "-", identifier: HFA_LIBRARY_IDENTIFIER)
        XCTAssertEqual(HFACheckLibrary(adhoc.path, "JC7YGGXYKH"), Int32(HFALibraryRefused), "ad hoc")
        XCTAssertEqual(HFACheckLibrary("/usr/bin/true", "JC7YGGXYKH"), Int32(HFALibraryRefused), "Apple's own, another identifier")
        XCTAssertEqual(HFACheckLibrary(folder.appendingPathComponent("missing").path, "JC7YGGXYKH"), Int32(HFALibraryRefused), "missing")
        guard let identity = ProcessInfo.processInfo.environment["HTMLFILEAPP_TEST_SIGN_IDENTITY"] else { return }
        let ours = try copySigned(identity: identity, identifier: HFA_LIBRARY_IDENTIFIER)
        XCTAssertEqual(HFACheckLibrary(ours.path, "JC7YGGXYKH"), Int32(HFAReady), "our team")
        let broken = try host(library: adhoc), good = try host(library: ours)
        var library = [CChar](repeating: 0, count: Int(PATH_MAX))
        let hosts = [strdup(broken.path), strdup(good.path)]
        defer { hosts.forEach { free($0) } }
        let first = hosts.map { UnsafePointer($0!) }.withUnsafeBufferPointer { HFAFirstLibrary($0.baseAddress, $0.count, &library, library.count) }
        XCTAssertEqual(first, Int32(HFAReady), "a broken Hyperclay Desktop hid a good one")
        XCTAssertEqual(String(cString: library), good.appendingPathComponent(HFA_LIBRARY_IN_HOST).path)
        XCTAssertEqual(HFACheckLibrary(ours.path, "ABCDE12345"), Int32(HFALibraryRefused), "another team")
        let other = try copySigned(identity: identity, identifier: "com.htmlclay.framework.other")
        XCTAssertEqual(HFACheckLibrary(other.path, "JC7YGGXYKH"), Int32(HFALibraryRefused), "another identifier")
        var bytes = try Data(contentsOf: ours)
        bytes[bytes.count / 2] ^= 0xff
        try bytes.write(to: ours)
        XCTAssertEqual(HFACheckLibrary(ours.path, "JC7YGGXYKH"), Int32(HFALibraryRefused), "tampered")
    }

    /// Hyperclay Desktop is found through Launch Services, and an unknown ID finds
    /// nothing. The loader then stops in order: its bundle, app.json, Hyperclay
    /// Desktop, the library. Bug that fails it: checking the library before the
    /// bundle, which trusts an edited app.json.
    func testFindLibraryStopsAtTheFirstFailedStep() throws {
        var path = [CChar](repeating: 0, count: Int(PATH_MAX))
        XCTAssertEqual(HFAFindHost("com.apple.Safari", &path, path.count), Int32(HFAReady))
        XCTAssertTrue(String(cString: path).hasSuffix("/Safari.app"), String(cString: path))
        XCTAssertEqual(HFAFindHost("com.htmlclay.test.no-such-app", &path, path.count), Int32(HFAHostMissing))

        func find(_ appJSON: String, edit: Bool = false) throws -> Int32 {
            let bundle = try signedBundle(appJSON: appJSON)
            if edit { FileManager.default.createFile(atPath: bundle.appendingPathComponent("Contents/Resources/extra").path, contents: Data("x".utf8)) }
            var library = [CChar](repeating: 0, count: Int(PATH_MAX))
            return HFAFindLibrary(bundle.path, bundle.appendingPathComponent("Contents/Resources/app.json").path, &library, library.count)
        }
        let safari = #"{"entry":1,"appId":"0123456789abcdef","hostBundleId":"com.apple.Safari","teamId":"JC7YGGXYKH"}"#
        XCTAssertEqual(try find(safari, edit: true), Int32(HFABundleRefused))
        XCTAssertEqual(try find(#"{"hostBundleId":"com.apple.Safari"}"#), Int32(HFAAppJSONUnreadable))
        XCTAssertEqual(try find(#"{"hostBundleId":"com.htmlclay.test.no-such-app","teamId":"JC7YGGXYKH"}"#), Int32(HFAHostMissing))
        XCTAssertEqual(try find(safari), Int32(HFALibraryRefused))
    }

    private func codesign(_ arguments: [String]) throws {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/codesign")
        p.arguments = arguments
        p.standardError = FileHandle.nullDevice
        try p.run()
        p.waitUntilExit()
        if p.terminationStatus != 0 { throw NSError(domain: "codesign", code: Int(p.terminationStatus)) }
    }

    private func copySigned(identity: String, identifier: String) throws -> URL {
        let url = folder.appendingPathComponent("lib-\(UUID().uuidString).dylib")
        try FileManager.default.copyItem(at: URL(fileURLWithPath: "/usr/bin/true"), to: url)
        try codesign(["--force", "--sign", identity, "--identifier", identifier, "--options", "runtime", "--timestamp=none", url.path])
        return url
    }

    /// A folder shaped like Hyperclay Desktop.app holding library as its window library.
    private func host(library: URL) throws -> URL {
        let app = folder.appendingPathComponent("Host-\(UUID().uuidString).app")
        let target = app.appendingPathComponent(HFA_LIBRARY_IN_HOST)
        try FileManager.default.createDirectory(at: target.deletingLastPathComponent(), withIntermediateDirectories: true)
        try FileManager.default.copyItem(at: library, to: target)
        return app
    }

    /// A bundle signed the way Hyperclay Desktop signs an installed app's bundle.
    private func signedBundle(appJSON: String = #"{"entry":1}"#) throws -> URL {
        let bundle = folder.appendingPathComponent("App-\(UUID().uuidString).app")
        let contents = bundle.appendingPathComponent("Contents")
        for dir in ["MacOS", "Resources"] {
            try FileManager.default.createDirectory(at: contents.appendingPathComponent(dir), withIntermediateDirectories: true)
        }
        try FileManager.default.copyItem(at: URL(fileURLWithPath: "/usr/bin/true"), to: contents.appendingPathComponent("MacOS/HTMLFileApp"))
        try #"<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.htmlclay.htmlfileapp.0123456789abcdef</string><key>CFBundleExecutable</key><string>HTMLFileApp</string></dict></plist>"#
            .write(to: contents.appendingPathComponent("Info.plist"), atomically: true, encoding: .utf8)
        try appJSON.write(to: contents.appendingPathComponent("Resources/app.json"), atomically: true, encoding: .utf8)
        try codesign(["--force", "--sign", "-", "--options", "runtime", "--timestamp=none", bundle.path])
        return bundle
    }
}

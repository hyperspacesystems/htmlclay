import Foundation
import XCTest
@testable import HTMLFileApp

@MainActor
final class DownloadTests: XCTestCase {
    /// An app window saves a download under its own name, numbered past files
    /// already there, and saves nothing for a refused answer. Fails when a 403
    /// (a link to a file outside the page's folder) is saved as a file holding
    /// the error's JSON (macOS VM recheck, K1).
    func testARefusedDownloadIsNotSaved() throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("app-dl-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: folder) }
        let url = try XCTUnwrap(URL(string: "http://notes.localhost:1212/Documents/dlsrc/plain.txt"))
        let ok = HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: nil)
        let refused = HTTPURLResponse(url: url, statusCode: 403, httpVersion: "HTTP/1.1", headerFields: nil)

        let first = try XCTUnwrap(LauncherApp.downloadDestination(in: folder, suggestedFilename: "plain-dl.txt", response: ok))
        XCTAssertEqual(first.lastPathComponent, "plain-dl.txt")
        try Data("one".utf8).write(to: first)
        XCTAssertEqual(LauncherApp.downloadDestination(in: folder, suggestedFilename: "plain-dl.txt", response: ok)?.lastPathComponent, "plain-dl 2.txt")
        XCTAssertNil(LauncherApp.downloadDestination(in: folder, suggestedFilename: "plain-dl.txt", response: refused))
    }
}

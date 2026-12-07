import XCTest
import PreviewCore
@testable import PreviewUI

@MainActor
final class M3RequestNameTests: XCTestCase {
    private func asking() throws -> HostSnapshot {
        let transcript = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appendingPathComponent("PreviewCoreTests/Fixtures/v1/events.v1.ndjson")
        let snapshots = try Data(contentsOf: transcript).split(separator: 0x0A).compactMap { line in
            try HostWireCoding.decoder().decode(WireEvent.self, from: Data(line)).snapshot
        }
        let asked = try XCTUnwrap(snapshots.first { !$0.requests.isEmpty })
        return HostSnapshotAdapter.snapshot(from: asked)
    }

    func testATeamRequestNamesTheDocumentThatAsks() throws {
        var request = try XCTUnwrap(try asking().requests.first)
        XCTAssertTrue(request.document.hasPrefix("/"))
        XCTAssertEqual(request.program, ProgramControls.aiEditID)
        XCTAssertEqual(RequestBody.teamTitle(request),
                       Strings.Request.useAIEditing(document: "essay.htmlclay"))
        request.program = "todo-search"
        XCTAssertEqual(RequestBody.teamTitle(request),
                       Strings.Request.runNamed(document: "essay.htmlclay", program: "todo-search"))
    }
}
